package main

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"sort"
	"strings"
	"sync/atomic"
	"time"

	"github.com/google/uuid"
	"github.com/joho/godotenv"
	"github.com/sergleq/chirpy/internal/auth"
	"github.com/sergleq/chirpy/internal/database"

	_ "github.com/lib/pq"
)

type User struct {
	Id           uuid.UUID `json:"id"`
	CreatedAt    time.Time `json:"created_at"`
	UpdatedAt    time.Time `json:"updated_at"`
	Email        string    `json:"email"`
	Token        string    `json:"token"`
	RefreshToken string    `json:"refresh_token"`
	IsChirpyRed  bool      `json:"is_chirpy_red"`
}

type Chirp struct {
	Id        uuid.UUID `json:"id"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
	Body      string    `json:"body"`
	User_id   uuid.UUID `json:"user_id"`
}

type apiConfig struct {
	fileserverHits atomic.Int32
	DB             *database.Queries
	Platform       string
	JWTSecret      string
	PolkaKey       string
}

var apiCfg apiConfig

func main() {
	godotenv.Load()
	dbURL := os.Getenv("DB_URL")
	db, err := sql.Open("postgres", dbURL)
	if err != nil {
		fmt.Println("не загрузилась база данных: ", err)
	}
	apiCfg.DB = database.New(db)
	apiCfg.Platform = os.Getenv("PLATFORM")
	apiCfg.JWTSecret = os.Getenv("JWT_SECRET")
	apiCfg.PolkaKey = os.Getenv("POLKA_KEY")

	mux := http.NewServeMux()
	mux.Handle("/app/", apiCfg.middlewareMetricsInc(http.StripPrefix("/app/", http.FileServer(http.Dir(".")))))
	mux.HandleFunc("GET /api/healthz", healthzHandler)
	mux.HandleFunc("GET /admin/metrics", apiCfg.metricsHandler)
	mux.HandleFunc("POST /admin/reset", apiCfg.resetHandler)
	mux.HandleFunc("POST /api/chirps", apiCfg.chirpsHandler)
	mux.HandleFunc("GET /api/chirps", apiCfg.getAllChirpsHandler)
	mux.HandleFunc("POST /api/users", apiCfg.createUserHandler)
	mux.HandleFunc("GET /api/chirps/{chirpID}", apiCfg.getChirpHandler)
	mux.HandleFunc("POST /api/login", apiCfg.loginHandler)
	mux.HandleFunc("POST /api/refresh", apiCfg.refreshHandler)
	mux.HandleFunc("POST /api/revoke", apiCfg.revokeHandler)
	mux.HandleFunc("PUT /api/users", apiCfg.updateUserHandler)
	mux.HandleFunc("DELETE /api/chirps/{chirpID}", apiCfg.deleteChirpHundler)
	mux.HandleFunc("POST /api/polka/webhooks", apiCfg.levelUpHandler)

	server := http.Server{
		Addr:    ":8080",
		Handler: mux,
	}
	server.ListenAndServe()
}

func (cfg *apiConfig) levelUpHandler(w http.ResponseWriter, r *http.Request) {
	type webhookRequest struct {
		Event string `json:"event"`
		Data  struct {
			UserID string `json:"user_id"`
		} `json:"data"`
	}
	var req webhookRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request")
		return
	}

	apiKey, err := auth.GetAPIKey(r.Header)
	if err != nil {
		writeError(w, http.StatusUnauthorized, fmt.Sprintf("%v", err))
		return
	}
	if apiKey != cfg.PolkaKey {
		writeError(w, http.StatusUnauthorized, "access denied")
		return
	}

	parsID, err := uuid.Parse(req.Data.UserID)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid user ID")
		return
	}
	if req.Event != "user.upgraded" {
		writeError(w, http.StatusNoContent, "event does not match the expected")
		return
	} else {
		if err := cfg.DB.IncreaseLevelToRed(r.Context(), parsID); err != nil {
			writeError(w, http.StatusNotFound, "user not found")
			return
		}
	}
	writeJSON(w, http.StatusNoContent, "")
}

func (cfg *apiConfig) deleteChirpHundler(w http.ResponseWriter, r *http.Request) {
	// Парсим ID сообщения из URL.
	parsedChirpID, err := uuid.Parse(r.PathValue("chirpID"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid chirp ID")
		return
	}
	// Получаем токен доступа пользователя из заголовка.
	tkn, err := auth.GetBearerToken(r.Header)
	if err != nil {
		writeError(w, http.StatusUnauthorized, "missing or invalid Authorization header")
		return
	}
	// Находим ID пользователя по токену доступа.
	validUserID, err := auth.ValidateJWT(tkn, cfg.JWTSecret)
	if err != nil {
		writeError(w, http.StatusUnauthorized, "missing or invalid Authorization header")
		return
	}
	// Запрашиваем сообщение(чирп) по ID из базы данных.
	dbChirp, err := cfg.DB.GetChirp(r.Context(), parsedChirpID)
	if err != nil {
		writeError(w, http.StatusNotFound, "Chirp is not found")
		return
	}
	// Проверяем является ли полльзователь автором сообщения.
	if dbChirp.UserID != validUserID {
		writeError(w, http.StatusForbidden, "chirp removal is prohibited")
		return
	}
	// Удаляем сообщение из базы данных.
	if err := cfg.DB.DeleteChirp(r.Context(), dbChirp.ID); err != nil {
		writeError(w, http.StatusInternalServerError, "chirp removal failed")
		return
	}

	writeJSON(w, http.StatusNoContent, "")
}

func (cfg *apiConfig) updateUserHandler(w http.ResponseWriter, r *http.Request) {
	type updateRequest struct {
		Email    string `json:"email"`
		Password string `json:"password"`
	}
	// Декодируем тело запроса в экземпляр структуры updateRequest.
	var req updateRequest
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(&req); err != nil || req.Email == "" || req.Password == "" {
		writeError(w, http.StatusBadRequest, "invalid request")
		return
	}
	// Получаем токен из заголовка.
	tkn, err := auth.GetBearerToken(r.Header)
	if err != nil {
		writeError(w, http.StatusUnauthorized, "missing or invalid Authorization header")
		return
	}
	// Находим ID пользователя по токену доступа.
	validUserID, err := auth.ValidateJWT(tkn, cfg.JWTSecret)
	if err != nil {
		writeError(w, http.StatusUnauthorized, "missing or invalid Authorization header")
		return
	}
	// Хеширем новый пароль пользователя.
	hashPswd, err := auth.HashPassword(req.Password)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to hash password")
		return
	}
	// Обновляем данные в базе и получаем обновленные данные.
	updateUser, err := cfg.DB.UpdateUserByID(r.Context(), database.UpdateUserByIDParams{
		ID:             validUserID,
		Email:          req.Email,
		HashedPassword: hashPswd,
	})
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to update user")
		return
	}

	resp := User{
		Id:          updateUser.ID,
		CreatedAt:   updateUser.CreatedAt,
		UpdatedAt:   updateUser.UpdatedAt,
		Email:       updateUser.Email,
		IsChirpyRed: updateUser.IsChirpyRed,
	}

	writeJSON(w, http.StatusOK, resp)
}

func (cfg *apiConfig) revokeHandler(w http.ResponseWriter, r *http.Request) {
	// Получаем токен из заголовка.
	tkn, err := auth.GetBearerToken(r.Header)
	if err != nil {
		writeError(w, http.StatusUnauthorized, "missing or invalid Authorization header")
		return
	}
	// Отзываем токен.
	if err := cfg.DB.RevokeRefreshToken(r.Context(), tkn); err != nil {
		writeError(w, http.StatusInternalServerError, "failed to revoke token")
		return
	}
	writeJSON(w, http.StatusNoContent, "")
}

func (cfg *apiConfig) refreshHandler(w http.ResponseWriter, r *http.Request) {
	// Получаем токен из заголовка.
	tkn, err := auth.GetBearerToken(r.Header)
	if err != nil {
		writeError(w, http.StatusUnauthorized, "missing or invalid Authorization header")
		return
	}
	// Находим пользователя в базе данных по обновляемому токену.
	dbUser, err := cfg.DB.GetUserFromRefreshToken(r.Context(), tkn)
	if err != nil {
		writeError(w, http.StatusUnauthorized, "invalid refresh token")
		return
	}
	// Проверяем токен.
	dbRT, err := cfg.DB.GetRefreshToken(r.Context(), tkn)
	if err != nil || dbRT.RevokedAt.Valid {
		writeError(w, http.StatusUnauthorized, "invalid refresh token")
		return
	}
	if time.Now().UTC().After(dbRT.ExpiresAt) {
		writeError(w, http.StatusUnauthorized, "refresh token expired")
		return
	}
	// Выдаём новый токен доступа на час.
	newAccess, err := auth.MakeJWT(dbUser.ID, cfg.JWTSecret, time.Hour)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to create token")
		return
	}

	resp := struct {
		Token string `json:"token"`
	}{
		Token: newAccess,
	}

	writeJSON(w, http.StatusOK, resp)
}

// loginHandler обрабатывает вход по email+password и выдаёт access JWT.
// Внимание: параметр expires_in_seconds поддержан, но ограничен сверху defaultAccessTTL.
func (cfg *apiConfig) loginHandler(w http.ResponseWriter, r *http.Request) {
	const (
		maxBodyBytes     = 1 << 20 // 1 MB
		defaultAccessTTL = time.Hour
	)

	type loginRequest struct {
		Email            string `json:"email"`
		Password         string `json:"password"`
		ExpiresInSeconds int    `json:"expires_in_seconds,omitempty"`
	}

	// Ограничим размер тела и запретим неизвестные поля.
	r.Body = http.MaxBytesReader(w, r.Body, maxBodyBytes)
	defer r.Body.Close()

	var req loginRequest
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()

	if err := dec.Decode(&req); err != nil || req.Email == "" || req.Password == "" {
		writeError(w, http.StatusBadRequest, "invalid request")
		return
	}

	// Ищем пользователя.
	dbUser, err := cfg.DB.GetUserByEmail(r.Context(), req.Email)
	if err != nil {
		// Одинаковое сообщение для email/пароля — не раскрываем лишнего.
		writeError(w, http.StatusUnauthorized, "Incorrect email or password")
		return
	}

	// Проверяем пароль.
	if err := auth.CheckPasswordHash(req.Password, dbUser.HashedPassword); err != nil {
		writeError(w, http.StatusUnauthorized, "Incorrect email or password")
		return
	}

	// TTL токена: по умолчанию 1 час; если клиент просит меньше — позволяем.
	ttl := defaultAccessTTL
	if req.ExpiresInSeconds > 0 {
		if d := time.Duration(req.ExpiresInSeconds) * time.Second; d < defaultAccessTTL {
			ttl = d
		}
	}

	token, err := auth.MakeJWT(dbUser.ID, cfg.JWTSecret, ttl)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to create token")
		return
	}
	// Создаём обновляемый токен.
	refreshToken, err := auth.MakeRefreshToken()
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to create refresh token")
		return
	}
	// Срок действия обновляемого токена 60 дней.
	expiresAt := time.Now().UTC().Add(24 * 60 * time.Hour)

	// Записываем обновляемый токен в базу данных.
	if err := cfg.DB.CreateRefreshToken(r.Context(), database.CreateRefreshTokenParams{
		Token:     refreshToken,
		UserID:    dbUser.ID,
		ExpiresAt: expiresAt,
	}); err != nil {
		writeError(w, http.StatusInternalServerError, "failed to create refresh token")
		return
	}

	// У нас есть тип User для ответа.
	resp := User{
		Id:           dbUser.ID,
		CreatedAt:    dbUser.CreatedAt,
		UpdatedAt:    dbUser.UpdatedAt,
		Email:        dbUser.Email,
		Token:        token,
		RefreshToken: refreshToken,
		IsChirpyRed:  dbUser.IsChirpyRed,
	}

	writeJSON(w, http.StatusOK, resp)
}

// Унифицированные помощники.

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeError(w http.ResponseWriter, status int, msg string) {
	type errResp struct {
		Error string `json:"error"`
	}
	writeJSON(w, status, errResp{Error: msg})
}

func (cfg *apiConfig) getChirpHandler(w http.ResponseWriter, r *http.Request) {
	parsedChirpID, err := uuid.Parse(r.PathValue("chirpID"))
	if err != nil {
		http.Error(w, `{"error":"invalid chirp ID"}`, http.StatusBadRequest)
		return
	}
	dbChirp, err := cfg.DB.GetChirp(r.Context(), parsedChirpID)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			http.Error(w, `{"error":"chirp not found"}`, http.StatusNotFound)
			return
		}
		http.Error(w, `{"error":"database error"}`, http.StatusInternalServerError)
		return
	}
	chirp := Chirp{
		Id:        dbChirp.ID,
		CreatedAt: dbChirp.CreatedAt,
		UpdatedAt: dbChirp.UpdatedAt,
		Body:      dbChirp.Body,
		User_id:   dbChirp.UserID,
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	json.NewEncoder(w).Encode(chirp)

}

func (cfg *apiConfig) getAllChirpsHandler(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	authorID := q.Get("author_id")

	sortBy := q.Get("sort")

	var (
		dbChirps []database.Chirp
		err      error
	)

	if authorID != "" {
		uid, err := uuid.Parse(authorID)
		if err != nil {
			writeError(w, http.StatusBadRequest, "invalid user_id")
			return
		}
		dbChirps, err = cfg.DB.GetAllChirpsByUserID(r.Context(), uid)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "could not get chirps by user")
			return
		}
	} else {
		dbChirps, err = cfg.DB.GetAllChirps(r.Context())
		if err != nil {
			writeError(w, http.StatusInternalServerError, "could not get chirps")
			return
		}
	}
	if sortBy == "asc" {
		chirps := toChirpsResponse(dbChirps)
		writeJSON(w, http.StatusOK, chirps)
	}
	if sortBy == "desc" {
		chirps := toChirpsResponse(dbChirps)
		sort.Slice(chirps, func(i, j int) bool {
			return chirps[i].CreatedAt.After(chirps[j].CreatedAt)
		})
		writeJSON(w, http.StatusOK, chirps)
	}
}

func toChirpsResponse(rows []database.Chirp) []Chirp {
	out := make([]Chirp, 0, len(rows))
	for _, c := range rows {
		out = append(out, Chirp{
			Id:        c.ID,
			CreatedAt: c.CreatedAt,
			UpdatedAt: c.UpdatedAt,
			Body:      c.Body,
			User_id:   c.UserID,
		})
	}
	return out
}

func (cfg *apiConfig) createUserHandler(w http.ResponseWriter, r *http.Request) {
	type request struct {
		Email    string `json:"email"`
		Password string `json:"password"`
	}
	var req request
	err := json.NewDecoder(r.Body).Decode(&req)
	if err != nil || req.Email == "" {
		http.Error(w, `{"error":"invalid request"}`, http.StatusBadRequest)
		return
	}
	hsspswd, err := auth.HashPassword(req.Password)
	if err != nil {
		http.Error(w, `{"error":"password not hashed"}`, http.StatusInternalServerError)
		return
	}
	dbUser, err := cfg.DB.CreateUser(r.Context(), database.CreateUserParams{
		Email:          req.Email,
		HashedPassword: hsspswd,
	})
	if err != nil {
		http.Error(w, `{"error":"could not create user"}`, http.StatusInternalServerError)
		return
	}

	user := User{
		Id:          dbUser.ID,
		CreatedAt:   dbUser.CreatedAt,
		UpdatedAt:   dbUser.UpdatedAt,
		Email:       dbUser.Email,
		IsChirpyRed: dbUser.IsChirpyRed,
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusCreated)
	json.NewEncoder(w).Encode(user)
}

func replaceBadWords(s string) string {
	badWords := map[string]struct{}{
		"kerfuffle": {}, "sharbert": {}, "fornax": {},
	}
	words := strings.Fields(s)
	for i, word := range words {
		if _, found := badWords[strings.ToLower(word)]; found {
			words[i] = "****"
		}
	}
	return strings.Join(words, " ")
}

func (cfg *apiConfig) chirpsHandler(w http.ResponseWriter, r *http.Request) {
	type validRequest struct {
		Body string `json:"body"`
	}
	type errorResponse struct {
		Error string `json:"error"`
	}

	w.Header().Set("Content-Type", "application/json")

	// 1) Bearer
	tokenString, err := auth.GetBearerToken(r.Header)
	if err != nil {
		w.WriteHeader(http.StatusUnauthorized)
		_ = json.NewEncoder(w).Encode(errorResponse{Error: "missing or invalid Authorization header"})
		return
	}

	tokenUserID, err := auth.ValidateJWT(tokenString, cfg.JWTSecret)
	if err != nil {
		w.WriteHeader(http.StatusUnauthorized)
		_ = json.NewEncoder(w).Encode(errorResponse{Error: "invalid token"})
		return
	}

	// 2) JSON
	var req validRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		w.WriteHeader(http.StatusBadRequest)
		_ = json.NewEncoder(w).Encode(errorResponse{Error: "invalid JSON"})
		return
	}

	// 3) Валидация контента
	body := strings.TrimSpace(req.Body)
	if body == "" {
		w.WriteHeader(http.StatusBadRequest)
		_ = json.NewEncoder(w).Encode(errorResponse{Error: "chirp body is empty"})
		return
	}
	if len(body) > 140 {
		w.WriteHeader(http.StatusBadRequest)
		_ = json.NewEncoder(w).Encode(errorResponse{Error: "Chirp is too long"})
		return
	}

	body = replaceBadWords(body)

	// 4) Создание
	dbChirp, err := cfg.DB.CreateChirp(r.Context(), database.CreateChirpParams{
		Body:   body,
		UserID: tokenUserID,
	})
	if err != nil {
		w.WriteHeader(http.StatusInternalServerError)
		_ = json.NewEncoder(w).Encode(errorResponse{Error: "could not create chirp"})
		return
	}

	// 5) Ответ
	resp := struct {
		ID        uuid.UUID `json:"id"`
		CreatedAt time.Time `json:"created_at"`
		UpdatedAt time.Time `json:"updated_at"`
		Body      string    `json:"body"`
		UserID    uuid.UUID `json:"user_id"`
	}{
		ID:        dbChirp.ID,
		CreatedAt: dbChirp.CreatedAt.UTC(),
		UpdatedAt: dbChirp.UpdatedAt.UTC(),
		Body:      dbChirp.Body,
		UserID:    dbChirp.UserID,
	}

	w.WriteHeader(http.StatusCreated)
	_ = json.NewEncoder(w).Encode(resp)
}

func healthzHandler(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	w.Write([]byte("OK"))
}

func (cfg *apiConfig) middlewareMetricsInc(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cfg.fileserverHits.Add(1)
		next.ServeHTTP(w, r)
	})
}

func (cfg *apiConfig) metricsHandler(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	w.Write([]byte(fmt.Sprintf(`
		<html>
		<body>
			<h1>Welcome, Chirpy Admin</h1>
			<p>Chirpy has been visited %d times!</p>
		</body>
		</html>`, cfg.fileserverHits.Load())))
}

func (cfg *apiConfig) resetHandler(w http.ResponseWriter, r *http.Request) {
	cfg.fileserverHits.Store(0)

	if cfg.Platform != "dev" {
		http.Error(w, "Forbidden", http.StatusForbidden)
		return
	}

	err := cfg.DB.DeleteAllUsers(r.Context())
	if err != nil {
		http.Error(w, "Failed to reset", http.StatusInternalServerError)
		return
	}

	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	w.Write([]byte("Hits counter and users reset\n"))
}

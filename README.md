# Chirpy — учебный Twitter-like API на Go

Минимальный REST API для «чирпов» (коротких сообщений) с регистрацией, логином по email+паролю, JWT-доступом, refresh-токенами, апгрейдом статуса через вебхук и простыми админ-эндпоинтами.

## Возможности

* Регистрация пользователя и обновление профиля (email+пароль, bcrypt)
* Логин с выдачей `access JWT` + `refresh token`
* Обновление и отзыв refresh-токенов
* Создание/чтение/удаление чирпов
* Фильтрация и сортировка списка чирпов
* Вебхук «повышения уровня» пользователя (Chirpy Red)
* Healthcheck и HTML-метрика хитов
* Admin reset (dev-режим)

---

## Быстрый старт

### Требования

* Go 1.22+
* PostgreSQL 13+
* `make` (опционально)

### Установка и запуск

1. Склонировать репозиторий:

```bash
git clone https://github.com/sergleq/chirpy.git
cd chirpy
```

2. Подготовить переменные окружения (`.env`):

```env
DB_URL=postgres://user:pass@localhost:5432/chirpy?sslmode=disable
JWT_SECRET=super_secret_string
POLKA_KEY=secret_webhook_key
PLATFORM=dev
```

3. Применить миграции БД (если у вас есть миграции в папке проекта):

```bash
# пример через golang-migrate (если используете его)
migrate -path migrations -database "$DB_URL" up
```

4. Запуск:

```bash
go run .
# или
go build -o chirpy && ./chirpy
```

Сервер слушает `:8080`.

---

## Переменные окружения

| Имя          | Описание                               |
| ------------ | -------------------------------------- |
| `DB_URL`     | Строка подключения к PostgreSQL        |
| `JWT_SECRET` | Секрет для подписи JWT (HMAC)          |
| `POLKA_KEY`  | Ключ проверки вебхука «апгрейда»       |
| `PLATFORM`   | Если `dev`, разрешается `/admin/reset` |

---

## Структура проекта (схематично)

```
.
├── internal/
│   ├── auth/        # JWT, bcrypt, парсинг заголовков
│   └── database/    # sqlc-сгенерированный слой работы с БД
├── main.go          # HTTP-сервер и хендлеры
└── migrations/      # SQL-миграции (если есть)
```

---

## Формат ошибок

Все ошибки API отдаются в JSON:

```json
{ "error": "сообщение об ошибке" }
```

---

## Аутентификация

* **Access JWT** — токен доступа, кладётся в заголовок:

  ```
  Authorization: Bearer <ACCESS_TOKEN>
  ```
* **Refresh token** — обычная строка, тоже передаётся в `Authorization: Bearer ...` для эндпоинтов `/api/refresh` и `/api/revoke`.

---

## Эндпоинты

### Health

**GET** `/api/healthz` → `200 OK`
Тело: `OK` (text/plain)

---

### Метрики и reset

**GET** `/admin/metrics` → `200 OK` (HTML с количеством хитов)

**POST** `/admin/reset` → `200 OK`
Сбрасывает счётчик и удаляет всех пользователей. **Доступно только при** `PLATFORM=dev`.

---

### Пользователи

#### Регистрация

**POST** `/api/users` → `201 Created`

```json
// запрос
{ "email": "user@example.com", "password": "secret" }

// ответ
{
  "id": "UUID",
  "created_at": "RFC3339",
  "updated_at": "RFC3339",
  "email": "user@example.com",
  "is_chirpy_red": false
}
```

#### Логин (выдача токенов)

**POST** `/api/login` → `200 OK`

```json
// запрос
{
  "email": "user@example.com",
  "password": "secret",
  "expires_in_seconds": 900 // опционально; если меньше 1 часа — применим
}

// ответ
{
  "id": "UUID",
  "created_at": "RFC3339",
  "updated_at": "RFC3339",
  "email": "user@example.com",
  "token": "<ACCESS_JWT>",
  "refresh_token": "<REFRESH_TOKEN>",
  "is_chirpy_red": false
}
```

#### Обновление профиля (email+пароль)

**PUT** `/api/users` → `200 OK`
Требует `Authorization: Bearer <ACCESS_JWT>`.

```json
// запрос
{ "email": "new@example.com", "password": "new-secret" }

// ответ
{
  "id": "UUID",
  "created_at": "RFC3339",
  "updated_at": "RFC3339",
  "email": "new@example.com",
  "is_chirpy_red": false
}
```

---

### Токены

#### Обновить access по refresh

**POST** `/api/refresh` → `200 OK`
Заголовок: `Authorization: Bearer <REFRESH_TOKEN>`

```json
// ответ
{ "token": "<NEW_ACCESS_JWT>" }
```

Ошибки:

* `401` если refresh не найден/просрочен/отозван.

#### Отозвать refresh

**POST** `/api/revoke` → `204 No Content`
Заголовок: `Authorization: Bearer <REFRESH_TOKEN>`

---

### Чирпы

#### Создать чирп

**POST** `/api/chirps` → `201 Created`
Требует `Authorization: Bearer <ACCESS_JWT>`.

```json
// запрос
{ "body": "Hello, world" }

// ответ
{
  "id": "UUID",
  "created_at": "RFC3339",
  "updated_at": "RFC3339",
  "body": "Hello, world",
  "user_id": "UUID"
}
```

Валидация:

* `body` не пуст
* длина ≤ 140
* слова `kerfuffle`, `sharbert`, `fornax` заменяются на `****`

#### Получить чирп по ID

**GET** `/api/chirps/{chirpID}` → `200 OK`

```json
{
  "id": "UUID",
  "created_at": "RFC3339",
  "updated_at": "RFC3339",
  "body": "text",
  "user_id": "UUID"
}
```

#### Список чирпов

**GET** `/api/chirps?author_id=<uuid>&sort=asc|desc` → `200 OK`

* `author_id` — опционально (фильтр по автору)
* `sort` — `asc` (по возрастанию даты создания) или `desc` (по убыванию).
  По умолчанию — как вернёт БД (если параметр не передан).

Пример ответа:

```json
[
  {
    "id": "UUID",
    "created_at": "RFC3339",
    "updated_at": "RFC3339",
    "body": "text",
    "user_id": "UUID"
  }
]
```

#### Удалить чирп

**DELETE** `/api/chirps/{chirpID}` → `204 No Content`
Требует `Authorization: Bearer <ACCESS_JWT>`.
Удалить может только автор.

---

### Вебхук апгрейда

**POST** `/api/polka/webhooks` → `204 No Content`
Заголовок: `Authorization: ApiKey <POLKA_KEY>`
Тело:

```json
{
  "event": "user.upgraded",
  "data": { "user_id": "UUID" }
}
```

Если `event` не `user.upgraded` — вернёт `204 No Content` без изменений.
При успешном апгрейде у пользователя `is_chirpy_red = true`.

---

## Примеры cURL

Регистрация:

```bash
curl -X POST http://localhost:8080/api/users \
  -H "Content-Type: application/json" \
  -d '{"email":"lane@example.com","password":"04234"}'
```

Логин:

```bash
curl -X POST http://localhost:8080/api/login \
  -H "Content-Type: application/json" \
  -d '{"email":"lane@example.com","password":"04234","expires_in_seconds":900}'
```

Создать чирп:

```bash
curl -X POST http://localhost:8080/api/chirps \
  -H "Authorization: Bearer <ACCESS_JWT>" \
  -H "Content-Type: application/json" \
  -d '{"body":"my first chirp"}'
```

Обновить access:

```bash
curl -X POST http://localhost:8080/api/refresh \
  -H "Authorization: Bearer <REFRESH_TOKEN>"
```

Удалить чирп:

```bash
curl -X DELETE http://localhost:8080/api/chirps/<ID> \
  -H "Authorization: Bearer <ACCESS_JWT>"
```

Вебхук апгрейда:

```bash
curl -X POST http://localhost:8080/api/polka/webhooks \
  -H "Authorization: ApiKey $POLKA_KEY" \
  -H "Content-Type: application/json" \
  -d '{"event":"user.upgraded","data":{"user_id":"<UUID>"}}'
```

Reset (dev):

```bash
curl -X POST http://localhost:8080/admin/reset
```

---

## Безопасность и заметки

* Используйте HTTPS в продакшене (пароли идут внутри TLS).
* Храните `JWT_SECRET` и `POLKA_KEY` в секретах окружения.
* Refresh-токены имеют срок жизни **60 дней**, access-токены — по умолчанию **1 час** (можно запросить меньше при логине).
* В продакшен-окружении **не задавайте** `PLATFORM=dev`.

---

## Лицензия

MIT или другая — на ваше усмотрение. Добавьте файл `LICENSE` при публикации.

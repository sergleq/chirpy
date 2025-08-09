package auth_test

import (
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/sergleq/chirpy/internal/auth"
)

func TestJWTValid(t *testing.T) {
	secret := "supersecret"
	userID := uuid.New()
	duration := 2 * time.Minute

	token, err := auth.MakeJWT(userID, secret, duration)
	if err != nil {
		t.Fatalf("MakeJWT error: %v", err)
	}

	gotID, err := auth.ValidateJWT(token, secret)
	if err != nil {
		t.Fatalf("ValidateJWT error: %v", err)
	}

	if gotID != userID {
		t.Errorf("expected userID %v, got %v", userID, gotID)
	}
}

func TestJWTExpired(t *testing.T) {
	secret := "supersecret"
	userID := uuid.New()

	token, err := auth.MakeJWT(userID, secret, -1*time.Minute)
	if err != nil {
		t.Fatalf("MakeJWT error: %v", err)
	}

	_, err = auth.ValidateJWT(token, secret)
	if err == nil {
		t.Error("expected error for expired token, got none")
	}
}

func TestJWTWrongSecret(t *testing.T) {
	userID := uuid.New()
	token, err := auth.MakeJWT(userID, "secret1", time.Minute)
	if err != nil {
		t.Fatalf("MakeJWT error: %v", err)
	}

	_, err = auth.ValidateJWT(token, "wrongsecret")
	if err == nil {
		t.Error("expected error for invalid secret, got none")
	}
}

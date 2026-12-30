package handler

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/johnwmail/e2mail/backend/internal/api/middleware"
	"github.com/johnwmail/e2mail/backend/internal/config"
	"github.com/johnwmail/e2mail/backend/internal/crypto"
	"github.com/johnwmail/e2mail/backend/internal/session"
	"github.com/johnwmail/e2mail/backend/internal/storage"
)

func onboardingContext(email string, dek []byte) context.Context {
	sess := &session.Session{Email: email}
	ctx := context.WithValue(context.Background(), middleware.SessionContextKey, sess)
	return context.WithValue(ctx, middleware.AuthContextKey, &middleware.AuthContext{
		Session: sess,
		DEK:     dek,
	})
}

func runOnboardingGate(h *AuthHandler, ctx context.Context, method, path string) int {
	next := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	})
	req := httptest.NewRequest(method, path, nil).WithContext(ctx)
	rec := httptest.NewRecorder()
	h.RequireOnboarding(next).ServeHTTP(rec, req)
	return rec.Code
}

func TestRequireOnboardingBlocksMailUntil2FA(t *testing.T) {
	h := newTestAuthHandler(t)
	h.cfg = &config.ServerConfig{Require2FA: true}
	ctx := onboardingContext("gate@example.com", nil)

	if got := runOnboardingGate(h, ctx, http.MethodGet, "/api/mail/messages"); got != http.StatusForbidden {
		t.Fatalf("mail before 2FA status = %d, want 403", got)
	}
	for _, tc := range []struct {
		method string
		path   string
	}{
		{http.MethodGet, "/api/auth/me"},
		{http.MethodGet, "/api/onboarding/status"},
		{http.MethodGet, "/api/2fa/status"},
		{http.MethodPost, "/api/2fa/setup"},
		{http.MethodPost, "/api/auth/logout"},
		{http.MethodGet, "/api/pgp/keyring"},
	} {
		if got := runOnboardingGate(h, ctx, tc.method, tc.path); got != http.StatusNoContent {
			t.Fatalf("%s %s status = %d, want 204", tc.method, tc.path, got)
		}
	}

	if err := h.storage.SaveTwoFA(&storage.TwoFA{OwnerEmail: "gate@example.com", Secret: "enc"}); err != nil {
		t.Fatalf("SaveTwoFA: %v", err)
	}
	if got := runOnboardingGate(h, ctx, http.MethodGet, "/api/mail/messages"); got != http.StatusNoContent {
		t.Fatalf("mail after 2FA status = %d, want 204", got)
	}
}

func TestRequireOnboardingBlocksMailUntilPGP(t *testing.T) {
	h := newTestAuthHandler(t)
	h.cfg = &config.ServerConfig{RequirePGP: true}
	dek, err := crypto.GenerateDEK()
	if err != nil {
		t.Fatalf("GenerateDEK: %v", err)
	}
	ctx := onboardingContext("pgp-gate@example.com", dek)

	if got := runOnboardingGate(h, ctx, http.MethodGet, "/api/mail/messages"); got != http.StatusForbidden {
		t.Fatalf("mail before keyring status = %d, want 403", got)
	}
	if err := h.storage.SaveKeyring(&storage.Keyring{
		Email:                      "pgp-gate@example.com",
		PublicKeyArmored:           "pub",
		EncryptedPrivateKeyArmored: "priv",
	}, dek); err != nil {
		t.Fatalf("SaveKeyring: %v", err)
	}
	if got := runOnboardingGate(h, ctx, http.MethodGet, "/api/mail/messages"); got != http.StatusNoContent {
		t.Fatalf("mail after keyring status = %d, want 204", got)
	}
}

func TestRequireOnboardingNoOpWhenNotRequired(t *testing.T) {
	h := newTestAuthHandler(t)
	ctx := onboardingContext("gate@example.com", nil)

	if got := runOnboardingGate(h, ctx, http.MethodGet, "/api/mail/messages"); got != http.StatusNoContent {
		t.Fatalf("nil cfg status = %d, want 204", got)
	}
	h.cfg = &config.ServerConfig{}
	if got := runOnboardingGate(h, ctx, http.MethodGet, "/api/mail/messages"); got != http.StatusNoContent {
		t.Fatalf("disabled cfg status = %d, want 204", got)
	}
}

func TestRequireOnboardingMissingAuthContext(t *testing.T) {
	h := newTestAuthHandler(t)
	h.cfg = &config.ServerConfig{Require2FA: true}

	next := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	})
	req := httptest.NewRequest(http.MethodGet, "/api/mail/messages", nil)
	rec := httptest.NewRecorder()
	h.RequireOnboarding(next).ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("missing context status = %d, want 401", rec.Code)
	}
}

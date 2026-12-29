package handler

import (
	"net/http"
	"testing"
)

func TestVerifyPassword(t *testing.T) {
	h := newTestAuthHandler(t)
	seedMasterCredential(t, h, "test@example.com", testMasterPassword)
	ctx := sessionContext("test@example.com")

	if w := call(t, h.VerifyPassword, ctx, map[string]string{"password": testMasterPassword}); w.Code != http.StatusOK {
		t.Fatalf("correct password status = %d, body %s", w.Code, w.Body.String())
	}
	if w := call(t, h.VerifyPassword, ctx, map[string]string{"password": "wrong-password"}); w.Code != http.StatusUnauthorized {
		t.Fatalf("wrong password status = %d, want 401", w.Code)
	}
	if w := call(t, h.VerifyPassword, ctx, map[string]string{}); w.Code != http.StatusBadRequest {
		t.Fatalf("missing password status = %d, want 400", w.Code)
	}
	if w := call(t, h.VerifyPassword, nil, map[string]string{"password": testMasterPassword}); w.Code != http.StatusUnauthorized {
		t.Fatalf("no session status = %d, want 401", w.Code)
	}
}

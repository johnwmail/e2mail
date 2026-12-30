package middleware

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/johnwmail/e2mail/backend/internal/session"
	"github.com/johnwmail/e2mail/backend/internal/storage"
)

func accountAccessContext() context.Context {
	return context.WithValue(context.Background(), SessionContextKey, &session.Session{
		Email: "user@example.com",
		Accounts: []storage.Account{
			{ID: "acc-1", IsDefault: true},
			{ID: "acc-2"},
		},
	})
}

func TestRequireAccountAccessUnknownQuery(t *testing.T) {
	next := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) })
	h := RequireAccountAccess(next)

	req := httptest.NewRequest(http.MethodGet, "/api/mail/messages?account=acc-unknown", nil).WithContext(accountAccessContext())
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("unknown query account status = %d, want 404", rec.Code)
	}

	req = httptest.NewRequest(http.MethodGet, "/api/mail/messages?account=acc-2", nil).WithContext(accountAccessContext())
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("known query account status = %d, want 204", rec.Code)
	}
}

func TestRequireAccountAccessUnknownHeader(t *testing.T) {
	next := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) })
	h := RequireAccountAccess(next)

	req := httptest.NewRequest(http.MethodGet, "/api/mail/messages", nil).WithContext(accountAccessContext())
	req.Header.Set("X-Account", "acc-unknown")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("unknown header account status = %d, want 404", rec.Code)
	}
}

func TestRequireAccountAccessUnknownPath(t *testing.T) {
	next := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) })
	h := RequireAccountAccess(next)

	for _, tc := range []struct {
		method string
		path   string
		want   int
	}{
		{http.MethodGet, "/api/accounts/acc-unknown/folders", http.StatusNotFound},
		{http.MethodGet, "/api/accounts/acc-2/folders", http.StatusNoContent},
		{http.MethodPost, "/api/accounts/test", http.StatusNoContent},
		{http.MethodGet, "/api/accounts/test/folders", http.StatusNotFound},
		{http.MethodGet, "/api/accounts/test/folders/prefs", http.StatusNotFound},
		{http.MethodGet, "/api/accounts/test/folders/order", http.StatusNotFound},
		{http.MethodPost, "/api/accounts/test/default", http.StatusNotFound},
		{http.MethodGet, "/api/accounts/", http.StatusNoContent},
	} {
		req := httptest.NewRequest(tc.method, tc.path, nil).WithContext(accountAccessContext())
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != tc.want {
			t.Fatalf("%s %s status = %d, want %d", tc.method, tc.path, rec.Code, tc.want)
		}
	}
}

func TestGetCurrentAccountRejectsUnknownExplicitID(t *testing.T) {
	sess := &session.Session{
		Email:    "user@example.com",
		Accounts: []storage.Account{{ID: "acc-1", IsDefault: true}},
	}
	ctx := context.WithValue(context.Background(), AuthContextKey, &AuthContext{Session: sess})

	req := httptest.NewRequest(http.MethodGet, "/api/mail/messages?account=missing", nil)
	if _, acc := GetCurrentAccount(ctx, req); acc != nil {
		t.Fatalf("explicit unknown account returned %+v, want nil", acc)
	}

	req = httptest.NewRequest(http.MethodGet, "/api/accounts/missing/folders", nil)
	if _, acc := GetCurrentAccount(ctx, req); acc != nil {
		t.Fatalf("explicit unknown path account returned %+v, want nil", acc)
	}

	req = httptest.NewRequest(http.MethodGet, "/api/accounts/acc-1/folders", nil)
	if _, acc := GetCurrentAccount(ctx, req); acc == nil || acc.ID != "acc-1" {
		t.Fatalf("path account = %+v, want acc-1", acc)
	}

	req = httptest.NewRequest(http.MethodGet, "/api/mail/messages", nil)
	if _, acc := GetCurrentAccount(ctx, req); acc == nil || acc.ID != "acc-1" {
		t.Fatalf("default account = %+v, want acc-1", acc)
	}
}

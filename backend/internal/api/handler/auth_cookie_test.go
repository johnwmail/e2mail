package handler

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/johnwmail/e2mail/backend/internal/api/middleware"
)

func TestSessionCookieAlwaysSecure(t *testing.T) {
	h := &AuthHandler{sessionTTL: time.Hour}
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "http://example.test/", nil)
	h.setSessionCookie(rec, req, "session-id")

	cookies := rec.Result().Cookies()
	if len(cookies) != 1 {
		t.Fatalf("cookies = %d, want 1", len(cookies))
	}
	c := cookies[0]
	if c.Name != middleware.SessionCookieName || c.Value != "session-id" {
		t.Fatalf("cookie = %+v", c)
	}
	if !c.Secure || !c.HttpOnly || c.SameSite != http.SameSiteLaxMode {
		t.Fatalf("cookie flags = secure:%v httponly:%v samesite:%v", c.Secure, c.HttpOnly, c.SameSite)
	}
}

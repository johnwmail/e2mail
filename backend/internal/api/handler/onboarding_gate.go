package handler

import (
	"net/http"
	"strings"

	"github.com/johnwmail/e2mail/backend/internal/api/middleware"
	"github.com/johnwmail/e2mail/backend/pkg/response"
)

// RequireOnboarding 喺 Auth 之後檢查必要嘅安全設定（REQUIRE_2FA / REQUIRE_PGP）。
// 未完成前只放行 onboarding 所需嘅 endpoint，避免客戶端繞過 wizard 直接呼叫 API。
func (h *AuthHandler) RequireOnboarding(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if h.cfg == nil || (!h.cfg.Require2FA && !h.cfg.RequirePGP) {
			next.ServeHTTP(w, r)
			return
		}

		authCtx := middleware.GetAccountContext(r.Context())
		if authCtx == nil || authCtx.Session == nil {
			response.Unauthorized(w, "unauthorized")
			return
		}

		email := normalizeEmail(authCtx.Session.Email)
		done, err := h.onboardingComplete(authCtx, email)
		if err != nil {
			respondInternalError(w, "failed to check onboarding status", err)
			return
		}
		if done || onboardingPathAllowed(r) {
			next.ServeHTTP(w, r)
			return
		}

		response.Forbidden(w, "complete mandatory security setup before accessing mail")
	})
}

func (h *AuthHandler) onboardingComplete(authCtx *middleware.AuthContext, email string) (bool, error) {
	if h.cfg.Require2FA {
		twoFA, err := h.storage.GetTwoFA(email)
		if err != nil {
			return false, err
		}
		passkeys, err := h.storage.CountWebAuthnCredentials(email)
		if err != nil {
			return false, err
		}
		if twoFA == nil && passkeys == 0 {
			return false, nil
		}
	}
	if h.cfg.RequirePGP {
		keyring, err := h.storage.GetKeyring(email, authCtx.DEK)
		if err != nil {
			return false, err
		}
		if keyring == nil {
			return false, nil
		}
	}
	return true, nil
}

// onboardingPathAllowed 只保留完成 onboarding（啟用 2FA / 上傳 PGP keyring）所需端點。
func onboardingPathAllowed(r *http.Request) bool {
	path := strings.TrimSpace(r.URL.Path)
	switch r.Method {
	case http.MethodGet:
		switch path {
		case "/api/auth/me", "/api/onboarding/status", "/api/2fa/status", "/api/2fa/webauthn", "/api/pgp/keyring":
			return true
		}
	case http.MethodPost:
		switch path {
		case "/api/auth/logout", "/api/auth/verify-password",
			"/api/2fa/setup", "/api/2fa/enable",
			"/api/2fa/webauthn/register/begin", "/api/2fa/webauthn/register/finish",
			"/api/pgp/keyring":
			return true
		}
	case http.MethodDelete:
		if path == "/api/pgp/keyring" {
			return true
		}
	}
	return false
}

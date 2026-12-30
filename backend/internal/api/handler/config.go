package handler

import (
	"net/http"

	"github.com/johnwmail/e2mail/backend/internal/config"
	"github.com/johnwmail/e2mail/backend/pkg/response"
)

// ServerConfigHandler 對外公開伺服器預設值（無需認證，登入頁面用以預填表單）
type ServerConfigHandler struct {
	cfg *config.ServerConfig
}

// NewServerConfigHandler 初始化 ServerConfigHandler
func NewServerConfigHandler(cfg *config.ServerConfig) *ServerConfigHandler {
	return &ServerConfigHandler{cfg: cfg}
}

// Get 取得登入頁預填所需嘅伺服器設定（公開端點）。
// 只暴露 fixedServers 同 default IMAP/SMTP hosts；LDAP/onboarding capability
// 移至已登入後嘅 endpoint。
func (h *ServerConfigHandler) Get(w http.ResponseWriter, r *http.Request) {
	resp := map[string]any{
		"fixedServers": h.cfg != nil && h.cfg.HasFixedServers(),
		"defaults":     nil,
	}
	if h.cfg != nil && h.cfg.HasDefaults() {
		resp["defaults"] = map[string]any{
			"imapHost":              h.cfg.DefaultIMAPHost,
			"imapPort":              h.cfg.DefaultIMAPPort,
			"smtpHost":              h.cfg.DefaultSMTPHost,
			"smtpPort":              h.cfg.DefaultSMTPPort,
			"allowInsecureTls":      h.cfg.DefaultAllowInsecureTLS,
			"sieveHost":             h.cfg.DefaultSieveHost,
			"sievePort":             h.cfg.DefaultSievePort,
			"sieveUseTls":           h.cfg.DefaultSieveUseTLS,
			"sieveAllowInsecureTls": h.cfg.DefaultSieveAllowInsecureTLS,
		}
	}
	response.Success(w, resp)
}

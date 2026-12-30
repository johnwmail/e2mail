package handler

import (
	"log"
	"net/http"

	"github.com/johnwmail/e2mail/backend/pkg/response"
)

// respondInternalError 將詳細錯誤只寫 server log，對外回傳固定訊息，
// 避免洩漏 IMAP／SMTP／LDAP／Sieve 等內部連線細節。
func respondInternalError(w http.ResponseWriter, publicMsg string, err error) {
	if err != nil {
		log.Printf("[API ERROR] %s: %v", publicMsg, err)
	}
	response.InternalServerError(w, publicMsg)
}

func respondNotFound(w http.ResponseWriter, publicMsg string, err error) {
	if err != nil {
		log.Printf("[API NOT FOUND] %s: %v", publicMsg, err)
	}
	response.NotFound(w, publicMsg)
}

// calc_token.go — проверка подписанного токена расчётного API.
//
// Токен выдаёт site-cloud на GET /api/defaults?calc_token=1 (handleCalcToken).
// Формат: base64url(JSON {"e":unixtime,"i":"IP"}) + "." + base64url(HMAC-SHA256).
// Секрет — общий API_TOKEN_SECRET в env site-cloud и astro-core. Без секрета
// сервис работает в прежнем режиме (проверка браузерного контекста): так
// живут dev-стенды и тесты до настройки env.
package main

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"os"
	"strings"
	"time"
)

// calcTokenHeader — заголовок с токеном от js/core/api-token.js.
const calcTokenHeader = "X-Astro-Token"

// calcTokenSecret — общий секрет подписи (env API_TOKEN_SECRET).
func calcTokenSecret() string {
	return strings.TrimSpace(os.Getenv("API_TOKEN_SECRET"))
}

// apiTokenValid проверяет подпись, срок и привязку к IP.
func apiTokenValid(r *http.Request, secret string) bool {
	tok := strings.TrimSpace(r.Header.Get(calcTokenHeader))
	if tok == "" {
		return false
	}
	payload, sig, ok := strings.Cut(tok, ".")
	if !ok || payload == "" || sig == "" {
		return false
	}

	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(payload))
	want := base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
	if !hmac.Equal([]byte(want), []byte(sig)) {
		return false
	}

	raw, err := base64.RawURLEncoding.DecodeString(payload)
	if err != nil {
		return false
	}
	var claims struct {
		Exp int64  `json:"e"`
		IP  string `json:"i"`
	}
	if err := json.Unmarshal(raw, &claims); err != nil {
		return false
	}
	if time.Now().Unix() > claims.Exp {
		return false
	}
	// Токен, выданный на конкретный IP, с другого адреса не принимаем.
	if claims.IP != "" {
		if ip := strings.TrimSpace(r.Header.Get("X-Real-IP")); ip != "" && ip != claims.IP {
			return false
		}
	}
	return true
}

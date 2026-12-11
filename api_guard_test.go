package main

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestAPIRequestAllowed(t *testing.T) {
	cases := []struct {
		name    string
		remote  string
		headers map[string]string
		want    bool
	}{
		{
			name:   "внутренний вызов по loopback",
			remote: "127.0.0.1:5555",
			want:   true,
		},
		{
			name:   "внутренний вызов по IPv6-loopback",
			remote: "[::1]:5555",
			want:   true,
		},
		{
			name:    "curl снаружи через nginx",
			remote:  "127.0.0.1:5555",
			headers: map[string]string{"X-Real-IP": "203.0.113.5"},
			want:    false,
		},
		{
			name:   "не loopback и без X-Real-IP",
			remote: "192.0.2.10:5555",
			want:   false,
		},
		{
			name:    "браузер на сайте",
			remote:  "127.0.0.1:5555",
			headers: map[string]string{"X-Real-IP": "203.0.113.5", "Sec-Fetch-Site": "same-origin"},
			want:    true,
		},
		{
			name:    "чужой сайт в браузере",
			remote:  "127.0.0.1:5555",
			headers: map[string]string{"X-Real-IP": "203.0.113.5", "Sec-Fetch-Site": "cross-site"},
			want:    false,
		},
		{
			name:    "другой поддомен (same-site)",
			remote:  "127.0.0.1:5555",
			headers: map[string]string{"X-Real-IP": "203.0.113.5", "Sec-Fetch-Site": "same-site"},
			want:    false,
		},
		{
			name:    "браузер без Sec-Fetch, Referer сайта",
			remote:  "127.0.0.1:5555",
			headers: map[string]string{"X-Real-IP": "203.0.113.5", "Referer": "https://astro3d.ru/radix2D.html"},
			want:    true,
		},
		{
			name:    "браузер без Sec-Fetch, стенд dev",
			remote:  "127.0.0.1:5555",
			headers: map[string]string{"X-Real-IP": "203.0.113.5", "Referer": "https://dev.astro3d.ru/calendar2D.html"},
			want:    true,
		},
		{
			name:    "браузер без Sec-Fetch, Origin сайта",
			remote:  "127.0.0.1:5555",
			headers: map[string]string{"X-Real-IP": "203.0.113.5", "Origin": "https://astro3d.ru"},
			want:    true,
		},
		{
			name:    "Referer чужого сайта",
			remote:  "127.0.0.1:5555",
			headers: map[string]string{"X-Real-IP": "203.0.113.5", "Referer": "https://evil.example/hack"},
			want:    false,
		},
		{
			name:    "подделка домена в Referer",
			remote:  "127.0.0.1:5555",
			headers: map[string]string{"X-Real-IP": "203.0.113.5", "Referer": "https://astro3d.ru.evil.example/"},
			want:    false,
		},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			r := httptest.NewRequest(http.MethodGet, "/api/v1/natal", nil)
			r.RemoteAddr = c.remote
			for k, v := range c.headers {
				r.Header.Set(k, v)
			}
			if got := apiRequestAllowed(r); got != c.want {
				t.Fatalf("apiRequestAllowed() = %v, ожидалось %v", got, c.want)
			}
		})
	}
}

// mintTestToken собирает токен того же формата, что выдаёт site-cloud.
func mintTestToken(t *testing.T, secret, ip string, ttl time.Duration) string {
	t.Helper()
	payload, err := json.Marshal(map[string]any{
		"e": time.Now().Add(ttl).Unix(),
		"i": ip,
		"n": "test",
	})
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	p := base64.RawURLEncoding.EncodeToString(payload)
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(p))
	return p + "." + base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}

func guardedRequest(remote, token string, headers map[string]string) (*httptest.ResponseRecorder, bool) {
	called := false
	h := apiGuard(func(w http.ResponseWriter, r *http.Request) {
		called = true
		w.WriteHeader(http.StatusOK)
	})
	r := httptest.NewRequest(http.MethodGet, "/api/v1/natal", nil)
	r.RemoteAddr = remote
	for k, v := range headers {
		r.Header.Set(k, v)
	}
	if token != "" {
		r.Header.Set(calcTokenHeader, token)
	}
	w := httptest.NewRecorder()
	h(w, r)
	return w, called
}

func TestAPIGuardFallbackWithoutSecret(t *testing.T) {
	t.Setenv("API_TOKEN_SECRET", "")
	if w, called := guardedRequest("127.0.0.1:4444", "", map[string]string{"X-Real-IP": "203.0.113.5"}); called || w.Code != http.StatusForbidden {
		t.Fatalf("без секрета внешний запрос: called=%v код=%d, ожидался 403", called, w.Code)
	}
	if w, called := guardedRequest("127.0.0.1:4444", "", map[string]string{
		"X-Real-IP": "203.0.113.5", "Sec-Fetch-Site": "same-origin",
	}); !called || w.Code != http.StatusOK {
		t.Fatalf("без секрета браузер: called=%v код=%d, ожидался 200", called, w.Code)
	}
}

func TestAPIGuardRequiresToken(t *testing.T) {
	const secret = "test-secret"
	t.Setenv("API_TOKEN_SECRET", secret)

	cases := []struct {
		name   string
		token  string
		ip     string
		want   int
		called bool
	}{
		{"без токена, даже с браузерными заголовками", "", "203.0.113.5", http.StatusUnauthorized, false},
		{"валидный токен", mintTestToken(t, secret, "203.0.113.5", 10*time.Minute), "203.0.113.5", http.StatusOK, true},
		{"просроченный", mintTestToken(t, secret, "203.0.113.5", -time.Minute), "203.0.113.5", http.StatusUnauthorized, false},
		{"чужой IP", mintTestToken(t, secret, "198.51.100.7", 10*time.Minute), "203.0.113.5", http.StatusUnauthorized, false},
		{"другая подпись", mintTestToken(t, "not-the-secret", "203.0.113.5", 10*time.Minute), "203.0.113.5", http.StatusUnauthorized, false},
		{"мусор", "a.b", "203.0.113.5", http.StatusUnauthorized, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			headers := map[string]string{"X-Real-IP": c.ip, "Sec-Fetch-Site": "same-origin"}
			w, called := guardedRequest("127.0.0.1:4444", c.token, headers)
			if w.Code != c.want || called != c.called {
				t.Fatalf("код=%d called=%v, ожидалось %d/%v", w.Code, called, c.want, c.called)
			}
		})
	}
}

func TestAPIGuardInternalWithoutToken(t *testing.T) {
	t.Setenv("API_TOKEN_SECRET", "test-secret")
	w, called := guardedRequest("127.0.0.1:4444", "", nil)
	if !called || w.Code != http.StatusOK {
		t.Fatalf("внутренний вызов: called=%v код=%d, ожидался 200", called, w.Code)
	}
	if got := w.Header().Get("X-Accel-Expires"); got != "0" {
		t.Fatalf("X-Accel-Expires=%q, ожидалось 0", got)
	}
}

func TestAPIGuardErrorBody(t *testing.T) {
	t.Setenv("API_TOKEN_SECRET", "test-secret")
	w, _ := guardedRequest("127.0.0.1:4444", "", map[string]string{"X-Real-IP": "203.0.113.5"})
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("код %d, ожидался 401", w.Code)
	}
	if !strings.Contains(w.Body.String(), "токен") {
		t.Fatalf("в ошибке нет пояснения: %s", w.Body.String())
	}
}

package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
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
			name:   "loopback без X-Real-IP, но не с loopback-адреса",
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
		{
			name:    "пустой Sec-Fetch, пустой Referer",
			remote:  "127.0.0.1:5555",
			headers: map[string]string{"X-Real-IP": "203.0.113.5", "Sec-Fetch-Site": "", "Referer": ""},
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

func TestAPIGuardBlocksExternal(t *testing.T) {
	called := false
	h := apiGuard(func(w http.ResponseWriter, r *http.Request) {
		called = true
		w.WriteHeader(http.StatusOK)
	})
	r := httptest.NewRequest(http.MethodGet, "/api/v1/period", nil)
	r.RemoteAddr = "127.0.0.1:4444"
	r.Header.Set("X-Real-IP", "203.0.113.5")

	w := httptest.NewRecorder()
	h(w, r)

	if called {
		t.Fatal("обработчик расчёта не должен вызываться для чужого запроса")
	}
	if w.Code != http.StatusForbidden {
		t.Fatalf("код %d, ожидался 403", w.Code)
	}
	if got := w.Header().Get("Cache-Control"); got != "no-store" {
		t.Fatalf("Cache-Control=%q, ожидалось no-store", got)
	}
	if !strings.Contains(w.Body.String(), "браузере") {
		t.Fatalf("в ошибке нет пояснения: %s", w.Body.String())
	}
}

func TestAPIGuardAllowsBrowser(t *testing.T) {
	called := false
	h := apiGuard(func(w http.ResponseWriter, r *http.Request) {
		called = true
		w.WriteHeader(http.StatusOK)
	})
	r := httptest.NewRequest(http.MethodGet, "/api/v1/natal", nil)
	r.RemoteAddr = "127.0.0.1:4444"
	r.Header.Set("X-Real-IP", "203.0.113.5")
	r.Header.Set("Sec-Fetch-Site", "same-origin")

	w := httptest.NewRecorder()
	h(w, r)

	if !called {
		t.Fatal("браузерный запрос должен доходить до расчёта")
	}
	if w.Code != http.StatusOK {
		t.Fatalf("код %d, ожидался 200", w.Code)
	}
	// Иначе nginx закэширует ответ и отдаст его чужим запросам мимо гварда.
	if got := w.Header().Get("X-Accel-Expires"); got != "0" {
		t.Fatalf("X-Accel-Expires=%q, ожидалось 0", got)
	}
}

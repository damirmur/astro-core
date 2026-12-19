package main

// timers_report.go — отправка итога фонового таймера на админ-страницу
// «Таймеры» site-cloud (внутренний loopback /internal/timers/report).
// Ошибки отчёта намеренно не влияют на работу таймера и не логируются,
// чтобы недоступный site-cloud не залил журнал каждые 15 секунд.

import (
	"bytes"
	"encoding/json"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"
)

var timerHTTP = &http.Client{Timeout: 3 * time.Second}

func timerSiteCloudURL() string {
	if u := strings.TrimSpace(os.Getenv("SITE_CLOUD_URL")); u != "" {
		return strings.TrimRight(u, "/")
	}
	port := "8085"
	raw := strings.TrimSpace(os.Getenv("ASTRO_PORT"))
	if raw == "" {
		raw = "8084"
	}
	if i := strings.LastIndex(raw, ":"); i >= 0 {
		raw = raw[i+1:]
	}
	if n, err := strconv.Atoi(raw); err == nil && n >= 1000 {
		port = strconv.Itoa(n + 1)
	}
	return "http://127.0.0.1:" + port
}

func timerReport(id string, ok bool, message string) {
	key := strings.TrimSpace(os.Getenv("NOTIFY_KEY"))
	if key == "" {
		return
	}
	body, err := json.Marshal(map[string]any{
		"id":      id,
		"ok":      ok,
		"message": message,
	})
	if err != nil {
		return
	}
	go func() {
		req, err := http.NewRequest(http.MethodPost, timerSiteCloudURL()+"/internal/timers/report", bytes.NewReader(body))
		if err != nil {
			return
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Internal-Key", key)
		resp, err := timerHTTP.Do(req)
		if err != nil {
			return
		}
		_ = resp.Body.Close()
	}()
}

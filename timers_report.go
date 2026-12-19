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
	"strings"
	"time"
)

var timerHTTP = &http.Client{Timeout: 3 * time.Second}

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
		req, err := http.NewRequest(http.MethodPost, siteCloudURL()+"/internal/timers/report", bytes.NewReader(body))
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

package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// TestInterpretRejectsBadTextAndRetries — первый ответ модели с иероглифами
// не принимается: та же модель получает повтор с усиленным требованием языка.
func TestInterpretRejectsBadTextAndRetries(t *testing.T) {
	calls := 0
	prompts := make([]string, 0, 2)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		var req struct {
			Messages []struct {
				Content string `json:"content"`
			} `json:"messages"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		if len(req.Messages) > 0 {
			prompts = append(prompts, req.Messages[0].Content)
		}
		content := "Утро спокойное, вечер подходит для встреч. Вывод дня: берегите силы."
		if calls == 1 {
			content = "Утро спокойное 今日适合 встреч. Вывод дня: берегите силы."
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []any{map[string]any{
				"message":       map[string]any{"content": content},
				"finish_reason": "stop",
			}},
		})
	}))
	defer srv.Close()
	withSiteCloudSettings(t, srv.URL+"/api/v1", "some/model")
	t.Setenv("DAILY_LLM_API_KEY", "key-1")

	text, model, err := interpretWithPromptLang(map[string]any{"max_tokens": 2000}, "промпт", "ru")
	if err != nil {
		t.Fatalf("после повтора ожидался годный текст: %v", err)
	}
	if model != "some/model" || !strings.Contains(text, "Утро спокойное") || strings.Contains(text, "今") {
		t.Fatalf("text=%q model=%q", text, model)
	}
	if calls != 2 || len(prompts) != 2 || !strings.Contains(prompts[1], "отбракован") {
		t.Fatalf("повтор не сработал: calls=%d prompts=%q", calls, prompts)
	}
}

// TestInterpretAllBadTextFails — если модель дважды вернула мусор, прогноз
// не пишется как есть: возвращается ошибка.
func TestInterpretAllBadTextFails(t *testing.T) {
	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []any{map[string]any{
				"message":       map[string]any{"content": "Утро спокойное 今日适合 встреч. Вывод дня: берегите силы."},
				"finish_reason": "stop",
			}},
		})
	}))
	defer srv.Close()
	withSiteCloudSettings(t, srv.URL+"/api/v1", "some/model")
	t.Setenv("DAILY_LLM_API_KEY", "key-1")

	_, _, err := interpretWithPromptLang(map[string]any{"max_tokens": 2000}, "промпт", "ru")
	if err == nil || !strings.Contains(err.Error(), "отбракован") {
		t.Fatalf("ожидалась ошибка отбраковки, получили %v", err)
	}
	if calls != 2 {
		t.Fatalf("ожидалось 2 попытки (оригинал + повтор), было %d", calls)
	}
}

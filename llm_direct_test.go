package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// withClosedSiteCloud — изоляция от настоящего site-cloud на стенде: эндпоинт
// настроек недоступен, работают env и константы.
func withClosedSiteCloud(t *testing.T) {
	t.Helper()
	t.Setenv("SITE_CLOUD_URL", "http://127.0.0.1:1")
	resetDailySettingsCache()
	t.Cleanup(resetDailySettingsCache)
}

func TestDailyBaseURL(t *testing.T) {
	t.Setenv("DAILY_LLM_API_URL", "")
	if got := dailyBaseURL(); got != "https://routerai.ru/api/v1" {
		t.Fatalf("дефолт: %q", got)
	}
	t.Setenv("DAILY_LLM_API_URL", "https://example.com/api/v1/")
	if got := dailyBaseURL(); got != "https://example.com/api/v1" {
		t.Fatalf("env: %q", got)
	}
}

func TestLLMURL(t *testing.T) {
	cases := map[string]string{
		"https://routerai.ru/api/v1":      "https://routerai.ru/api/v1/chat/completions",
		"https://api.example.com/api/v1/": "https://api.example.com/api/v1/chat/completions",
	}
	for base, want := range cases {
		if got := llmURL(base, "/chat/completions"); got != want {
			t.Errorf("llmURL(%q) = %q, ожидалось %q", base, got, want)
		}
	}
	if got := llmURL("", "/models"); got != "" {
		t.Errorf("пустой URL: %q", got)
	}
}

func TestDailySettingsFromSiteCloud(t *testing.T) {
	var gotKey, gotPath string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotKey, gotPath = r.Header.Get("X-Internal-Key"), r.URL.Path
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"ok": true,
			"daily": map[string]any{
				"base_url": "https://example.com/api/v1/",
				"models":   []string{"a/one", "b/two"},
			},
		})
	}))
	defer srv.Close()
	t.Setenv("SITE_CLOUD_URL", srv.URL)
	t.Setenv("NOTIFY_KEY", "internal-key")
	t.Setenv("DAILY_LLM_MODELS", "env/model")
	resetDailySettingsCache()
	t.Cleanup(resetDailySettingsCache)

	base, models := dailyLLMConfig()
	if base != "https://example.com/api/v1" || len(models) != 2 || models[0] != "a/one" {
		t.Fatalf("настройки: base=%q models=%v", base, models)
	}
	if gotPath != "/internal/llm-settings" || gotKey != "internal-key" {
		t.Fatalf("запрос: path=%q key=%q", gotPath, gotKey)
	}
	// Админка важнее env-фолбэка.
	if got := resolveChatModels(map[string]any{"llm_models": []any{"p/one"}}); len(got) != 2 || got[0] != "a/one" {
		t.Fatalf("resolveChatModels: %v", got)
	}
}

func TestDailySettingsFallback(t *testing.T) {
	withClosedSiteCloud(t)
	t.Setenv("DAILY_LLM_MODELS", "env/one, env/two")
	t.Setenv("DAILY_LLM_API_URL", "")
	base, models := dailyLLMConfig()
	if base != "https://routerai.ru/api/v1" || len(models) != 2 || models[1] != "env/two" {
		t.Fatalf("фолбэк: base=%q models=%v", base, models)
	}
}

func TestResolveChatModelsPriority(t *testing.T) {
	withClosedSiteCloud(t)
	t.Setenv("DAILY_LLM_MODELS", "env/one")
	if got := resolveChatModels(map[string]any{"llm_models": []any{"p/one"}}); len(got) != 1 || got[0] != "env/one" {
		t.Fatalf("env должен быть первым: %v", got)
	}

	t.Setenv("DAILY_LLM_MODELS", "")
	resetDailySettingsCache()
	if got := resolveChatModels(map[string]any{"llm_models": []any{"p/one"}}); len(got) != 1 || got[0] != "p/one" {
		t.Fatalf("params.llm_models: %v", got)
	}

	// Ни админки, ни env, ни задачи, ни автопоиска (ключа нет) — последняя
	// константа, чтобы задача не осталась вообще без модели.
	t.Setenv("DAILY_LLM_API_KEY", "")
	if got := resolveChatModels(map[string]any{}); len(got) != 1 || got[0] != dailyLLMFallbackModel {
		t.Fatalf("ожидалась константа %q: %v", dailyLLMFallbackModel, got)
	}
}

func TestChatCompleteLLMNoKey(t *testing.T) {
	withClosedSiteCloud(t)
	t.Setenv("DAILY_LLM_API_KEY", "")
	_, err := chatCompleteLLM("some/model", "промпт", 100, 0.2)
	if err == nil || !strings.Contains(err.Error(), "DAILY_LLM_API_KEY") {
		t.Fatalf("ожидалась ошибка про DAILY_LLM_API_KEY, получили %v", err)
	}
}

func TestChatCompleteLLMDirect(t *testing.T) {
	withClosedSiteCloud(t)
	var gotPath, gotAuth string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath, gotAuth = r.URL.Path, r.Header.Get("Authorization")
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []any{map[string]any{"message": map[string]any{"content": "ответ"}}},
		})
	}))
	defer srv.Close()
	t.Setenv("DAILY_LLM_API_URL", srv.URL+"/api/v1")
	t.Setenv("DAILY_LLM_API_KEY", "key-1")

	text, err := chatCompleteLLM("some/model", "промпт", 100, 0.2)
	if err != nil || text != "ответ" {
		t.Fatalf("text=%q err=%v", text, err)
	}
	if gotPath != "/api/v1/chat/completions" || gotAuth != "Bearer key-1" {
		t.Fatalf("path=%q auth=%q", gotPath, gotAuth)
	}
}

// TestInterpretRetriesOnLength — reasoning-модель съела max_tokens, пришёл
// пустой content с finish_reason=length: должен быть повтор с удвоенным
// лимитом, а не «день без текста».
func TestInterpretRetriesOnLength(t *testing.T) {
	withClosedSiteCloud(t)
	calls := 0
	var limits []int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		var req struct {
			MaxTokens int `json:"max_tokens"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		limits = append(limits, req.MaxTokens)
		w.Header().Set("Content-Type", "application/json")
		if calls == 1 {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"choices": []any{map[string]any{
					"message":       map[string]any{"content": ""},
					"finish_reason": "length",
				}},
				"usage": map[string]any{"completion_tokens_details": map[string]any{"reasoning_tokens": 2500}},
			})
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []any{map[string]any{
				"message":       map[string]any{"content": "готовый текст"},
				"finish_reason": "stop",
			}},
		})
	}))
	defer srv.Close()
	t.Setenv("SITE_CLOUD_URL", "http://127.0.0.1:1")
	t.Setenv("DAILY_LLM_API_URL", srv.URL+"/api/v1")
	t.Setenv("DAILY_LLM_API_KEY", "key-1")
	t.Setenv("DAILY_LLM_MODELS", "some/model")
	resetDailySettingsCache()
	t.Cleanup(resetDailySettingsCache)

	text, model, err := interpretWithPrompt(map[string]any{"max_tokens": 2500}, "промпт")
	if err != nil || text != "готовый текст" || model != "some/model" {
		t.Fatalf("text=%q model=%q err=%v", text, model, err)
	}
	if calls != 2 || len(limits) != 2 || limits[0] != 2500 || limits[1] != 5000 {
		t.Fatalf("повтор не сработал: calls=%d limits=%v", calls, limits)
	}
}

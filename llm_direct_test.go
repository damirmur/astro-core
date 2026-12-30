package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// withClosedSiteCloud — изоляция от настоящего site-cloud на стенде: эндпоинт
// настроек недоступен, моделей нет.
func withClosedSiteCloud(t *testing.T) {
	t.Helper()
	t.Setenv("SITE_CLOUD_URL", "http://127.0.0.1:1")
	resetDailySettingsCache()
	t.Cleanup(resetDailySettingsCache)
}

// withSiteCloudSettings — фейковый site-cloud с настройками daily из БД.
func withSiteCloudSettings(t *testing.T, baseURL string, models ...string) {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"ok": true,
			"daily": map[string]any{
				"base_url": baseURL,
				"models":   models,
			},
		})
	}))
	t.Cleanup(srv.Close)
	t.Setenv("SITE_CLOUD_URL", srv.URL)
	t.Setenv("NOTIFY_KEY", "internal-key")
	resetDailySettingsCache()
	t.Cleanup(resetDailySettingsCache)
}

func TestLLMURL(t *testing.T) {
	cases := map[string]string{
		"https://example.com/api/v1":      "https://example.com/api/v1/chat/completions",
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
	if got := resolveChatModels(); len(got) != 2 || got[0] != "a/one" {
		t.Fatalf("resolveChatModels: %v", got)
	}
}

func TestDailySettingsUnavailable(t *testing.T) {
	withClosedSiteCloud(t)
	// Старые env-фолбэки больше не действуют: источник только bl_site_defaults.
	t.Setenv("DAILY_LLM_MODELS", "env/one, env/two")
	t.Setenv("DAILY_LLM_API_URL", "https://example.com/api/v1")
	base, models := dailyLLMConfig()
	if base != "" || len(models) != 0 {
		t.Fatalf("ожидались пустые настройки: base=%q models=%v", base, models)
	}
	if got := resolveChatModels(); len(got) != 0 {
		t.Fatalf("ожидался пустой список моделей: %v", got)
	}
	_, _, err := interpretWithPrompt(map[string]any{"llm_models": []any{"p/one"}}, "промпт")
	if err == nil || !strings.Contains(err.Error(), "bl_site_defaults") {
		t.Fatalf("ожидалась ошибка про bl_site_defaults, получили %v", err)
	}
}

func TestChatCompleteLLMNoBaseURLOrModel(t *testing.T) {
	withSiteCloudSettings(t, "", "some/model")
	t.Setenv("DAILY_LLM_API_KEY", "key-1")
	if _, err := chatCompleteLLM("some/model", "промпт", 100, 0.2); err == nil ||
		!strings.Contains(err.Error(), "daily.llm.base_url / ai.default.base_url") {
		t.Fatalf("ожидалась ошибка про base_url, получили %v", err)
	}
	withSiteCloudSettings(t, "https://example.com/api/v1")
	t.Setenv("DAILY_LLM_API_KEY", "key-1")
	if _, err := chatCompleteLLM("", "промпт", 100, 0.2); err == nil ||
		!strings.Contains(err.Error(), "daily.llm.models / ai.default.model") {
		t.Fatalf("ожидалась ошибка про модель, получили %v", err)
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
	var gotPath, gotAuth string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath, gotAuth = r.URL.Path, r.Header.Get("Authorization")
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []any{map[string]any{"message": map[string]any{"content": "ответ"}}},
		})
	}))
	defer srv.Close()
	withSiteCloudSettings(t, srv.URL+"/api/v1", "some/model")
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
	withSiteCloudSettings(t, srv.URL+"/api/v1", "some/model")
	t.Setenv("DAILY_LLM_API_KEY", "key-1")

	text, model, err := interpretWithPrompt(map[string]any{"max_tokens": 2500}, "промпт")
	if err != nil || text != "готовый текст" || model != "some/model" {
		t.Fatalf("text=%q model=%q err=%v", text, model, err)
	}
	if calls != 2 || len(limits) != 2 || limits[0] != 2500 || limits[1] != 5000 {
		t.Fatalf("повтор не сработал: calls=%d limits=%v", calls, limits)
	}
}

func TestFetchDailySettingsArticles(t *testing.T) {
	var payload string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/internal/llm-settings" || r.Header.Get("X-Internal-Key") != "test-key" {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		_, _ = w.Write([]byte(payload))
	}))
	defer srv.Close()
	t.Setenv("SITE_CLOUD_URL", srv.URL)
	t.Setenv("NOTIFY_KEY", "test-key")

	// Явные articles.llm.* приходят в секции articles.
	payload = `{"ok":true,"daily":{"base_url":"https://cloud/api/v1","models":["cloud"]},"articles":{"base_url":"http://10.66.66.5:8080/v1","models":["gemma-4-26b-a4b","gemma-4-12b"]}}`
	st, err := fetchDailySettings()
	if err != nil {
		t.Fatalf("fetchDailySettings: %v", err)
	}
	if st.ArticlesBaseURL != "http://10.66.66.5:8080/v1" || len(st.ArticlesModels) != 2 ||
		st.ArticlesModels[0] != "gemma-4-26b-a4b" || st.ArticlesModels[1] != "gemma-4-12b" {
		t.Fatalf("articles: %q %v", st.ArticlesBaseURL, st.ArticlesModels)
	}
	if st.BaseURL != "https://cloud/api/v1" || len(st.Models) != 1 || st.Models[0] != "cloud" {
		t.Fatalf("daily: %q %v", st.BaseURL, st.Models)
	}

	// Пустая секция articles — локальная модель не настроена.
	payload = `{"ok":true,"daily":{"base_url":"https://cloud/api/v1","models":["cloud"]},"articles":{"base_url":"","models":[]}}`
	st, err = fetchDailySettings()
	if err != nil {
		t.Fatalf("fetchDailySettings пустой articles: %v", err)
	}
	if st.ArticlesBaseURL != "" || len(st.ArticlesModels) != 0 {
		t.Fatalf("ожидали пустые articles: %q %v", st.ArticlesBaseURL, st.ArticlesModels)
	}

	// Ошибка HTTP — ошибка, без подстановки daily.
	srv.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "no", http.StatusInternalServerError)
	})
	if _, err := fetchDailySettings(); err == nil || !strings.Contains(err.Error(), "HTTP 500") {
		t.Fatalf("ошибка HTTP не проброшена: %v", err)
	}
}

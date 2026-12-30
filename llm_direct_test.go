package main

import (
	"context"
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

// withSiteCloudProfiles — фейковый site-cloud с двумя профилями: daily
// (локальная Gemma для ежедневного контура) и routerai (ai.default.*).
func withSiteCloudProfiles(t *testing.T, dailyBase string, dailyModels []string, routerBase string, routerModels []string) {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"ok":       true,
			"daily":    map[string]any{"base_url": dailyBase, "models": dailyModels},
			"routerai": map[string]any{"base_url": routerBase, "models": routerModels},
		})
	}))
	t.Cleanup(srv.Close)
	t.Setenv("SITE_CLOUD_URL", srv.URL)
	t.Setenv("NOTIFY_KEY", "internal-key")
	resetDailySettingsCache()
	t.Cleanup(resetDailySettingsCache)
}

func TestLLMEngineOf(t *testing.T) {
	cases := []struct {
		in   string
		want string
		ok   bool
	}{
		{"", llmEngineRouterAI, true},
		{"routerai", llmEngineRouterAI, true},
		{"RouterAI", llmEngineRouterAI, true},
		{" local ", llmEngineLocal, true},
		{"LOCAL", llmEngineLocal, true},
		{"gemma", "", false},
	}
	for _, c := range cases {
		got, ok := llmEngineOf(c.in)
		if got != c.want || ok != c.ok {
			t.Errorf("llmEngineOf(%q) = (%q,%v), ждали (%q,%v)", c.in, got, ok, c.want, c.ok)
		}
	}
}

func TestLLMEngineProfilesAndKeys(t *testing.T) {
	var routerAuth, routerPath, localAuth, localPath string
	routerSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		routerAuth, routerPath = r.Header.Get("Authorization"), r.URL.Path
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []any{map[string]any{"message": map[string]any{"content": "router"}}},
		})
	}))
	defer routerSrv.Close()
	localSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		localAuth, localPath = r.Header.Get("Authorization"), r.URL.Path
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []any{map[string]any{"message": map[string]any{"content": "local"}}},
		})
	}))
	defer localSrv.Close()

	withSiteCloudProfiles(t,
		localSrv.URL+"/v1", []string{"gemma-4-26b-a4b", "gemma-4-12b"},
		routerSrv.URL+"/api/v1", []string{"~deepseek/deepseek-v4-flash-latest"})
	t.Setenv("DAILY_LLM_API_KEY", "")
	t.Setenv("LOCAL_LLM_API_KEY", "key-local")
	t.Setenv("ROUTERAI_API_KEY", "key-router")
	t.Setenv("AI_DEFAULT_KEY", "")

	// Ежедневный контур остаётся на Gemma (daily.llm.*).
	if got := resolveChatModels(); len(got) != 2 || got[0] != "gemma-4-26b-a4b" {
		t.Fatalf("resolveChatModels (daily/Gemma): %v", got)
	}
	// Прогнозы по умолчанию — routerai (ai.default.*), local — только явно.
	if got := resolveForecastModels(""); len(got) != 1 || got[0] != "~deepseek/deepseek-v4-flash-latest" {
		t.Fatalf("resolveForecastModels(по умолчанию): %v", got)
	}
	if got := resolveForecastModels("routerai"); len(got) != 1 || got[0] != "~deepseek/deepseek-v4-flash-latest" {
		t.Fatalf("resolveForecastModels(routerai): %v", got)
	}
	if got := resolveForecastModels("local"); len(got) != 2 || got[0] != "gemma-4-26b-a4b" {
		t.Fatalf("resolveForecastModels(local): %v", got)
	}

	if text, err := chatCompleteLLMExCtx(context.Background(), "gemma-4-26b-a4b", "p", 10, 0.2); err != nil || text.Text != "local" {
		t.Fatalf("daily/Gemma: text=%+v err=%v", text, err)
	}
	if localAuth != "Bearer key-local" || localPath != "/v1/chat/completions" {
		t.Fatalf("daily/Gemma запрос: auth=%q path=%q", localAuth, localPath)
	}
	if text, err := chatCompleteLLMEngineCtx(context.Background(), "routerai", "~deepseek/deepseek-v4-flash-latest", "p", 10, 0.2); err != nil || text.Text != "router" {
		t.Fatalf("routerai: text=%+v err=%v", text, err)
	}
	if routerAuth != "Bearer key-router" || routerPath != "/api/v1/chat/completions" {
		t.Fatalf("routerai запрос: auth=%q path=%q", routerAuth, routerPath)
	}
	// AI_DEFAULT_KEY — фолбэк ключа RouterAI, если ROUTERAI_API_KEY не задан.
	t.Setenv("ROUTERAI_API_KEY", "")
	t.Setenv("AI_DEFAULT_KEY", "key-ai")
	if _, err := chatCompleteLLMEngineCtx(context.Background(), "routerai", "~deepseek/deepseek-v4-flash-latest", "p", 10, 0.2); err != nil || routerAuth != "Bearer key-ai" {
		t.Fatalf("routerai AI_DEFAULT_KEY: auth=%q err=%v", routerAuth, err)
	}
	t.Setenv("AI_DEFAULT_KEY", "")
	// local идёт на daily.llm.* + LOCAL_LLM_API_KEY.
	localAuth = ""
	if text, err := chatCompleteLLMEngineCtx(context.Background(), "local", "gemma-4-26b-a4b", "p", 10, 0.2); err != nil || text.Text != "local" {
		t.Fatalf("local: text=%+v err=%v", text, err)
	}
	if localAuth != "Bearer key-local" || localPath != "/v1/chat/completions" {
		t.Fatalf("local запрос: auth=%q path=%q", localAuth, localPath)
	}

	// Ключи не смешиваются: routerai без ключа не берёт LOCAL_LLM_API_KEY.
	t.Setenv("ROUTERAI_API_KEY", "")
	t.Setenv("AI_DEFAULT_KEY", "")
	if _, err := chatCompleteLLMEngineCtx(context.Background(), "routerai", "m", "p", 10, 0.2); err == nil || !strings.Contains(err.Error(), "ROUTERAI_API_KEY") {
		t.Fatalf("routerai без ключа: %v", err)
	}
	// local без LOCAL_LLM_API_KEY (даже если DAILY_LLM_API_KEY есть) — своя ошибка.
	t.Setenv("DAILY_LLM_API_KEY", "daily-key")
	t.Setenv("LOCAL_LLM_API_KEY", "")
	if _, err := chatCompleteLLMEngineCtx(context.Background(), "local", "gemma-4-26b-a4b", "p", 10, 0.2); err == nil || !strings.Contains(err.Error(), "LOCAL_LLM_API_KEY") {
		t.Fatalf("local без ключа: %v", err)
	}
	// local без daily.llm.base_url не подставляет routerai-профиль.
	withSiteCloudProfiles(t, "", nil, routerSrv.URL+"/api/v1", []string{"~deepseek/deepseek-v4-flash-latest"})
	t.Setenv("LOCAL_LLM_API_KEY", "key-local")
	if _, err := chatCompleteLLMEngineCtx(context.Background(), "local", "gemma-4-26b-a4b", "p", 10, 0.2); err == nil || !strings.Contains(err.Error(), "daily.llm.base_url") {
		t.Fatalf("local без base_url: %v", err)
	}
	// routerai без ai.default.base_url — ошибка про ai.default.base_url.
	withSiteCloudProfiles(t, localSrv.URL+"/v1", []string{"gemma-4-26b-a4b"}, "", nil)
	t.Setenv("ROUTERAI_API_KEY", "key-router")
	if _, err := chatCompleteLLMEngineCtx(context.Background(), "routerai", "m", "p", 10, 0.2); err == nil || !strings.Contains(err.Error(), "ai.default.base_url") {
		t.Fatalf("routerai без base_url: %v", err)
	}
	// local с внешним (RouterAI) URL из фолбэка daily.llm.* → ошибка, ключ никуда не уходит.
	withSiteCloudProfiles(t, "https://routerai.ru/api/v1", []string{"gemma-4-26b-a4b"},
		routerSrv.URL+"/api/v1", []string{"~deepseek/deepseek-v4-flash-latest"})
	t.Setenv("LOCAL_LLM_API_KEY", "key-local")
	if _, err := chatCompleteLLMEngineCtx(context.Background(), "local", "gemma-4-26b-a4b", "p", 10, 0.2); err == nil || !strings.Contains(err.Error(), "локальным") {
		t.Fatalf("local с внешним URL: %v", err)
	}
}

// Публичная/раннерная генерация по умолчанию идёт в RouterAI (ai.default.*),
// а не в локальную Gemma из daily.llm.*.
func TestForecastPublicCallUsesRouterAI(t *testing.T) {
	var gotAuth, gotPath, gotModel string
	routerSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth, gotPath = r.Header.Get("Authorization"), r.URL.Path
		var req struct {
			Model string `json:"model"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		gotModel = req.Model
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []any{map[string]any{
				"finish_reason": "stop",
				"message":       map[string]any{"content": `{"summary":"Тема года.","highlights":[]}`},
			}},
			"usage": map[string]any{},
		})
	}))
	defer routerSrv.Close()
	localCalls := 0
	localSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		localCalls++
		http.Error(w, "local must not be called", http.StatusInternalServerError)
	}))
	defer localSrv.Close()

	withSiteCloudProfiles(t,
		localSrv.URL+"/v1", []string{"gemma-4-26b-a4b"},
		routerSrv.URL+"/api/v1", []string{"~deepseek/deepseek-v4-flash-latest"})
	t.Setenv("DAILY_LLM_API_KEY", "")
	t.Setenv("LOCAL_LLM_API_KEY", "key-local")
	t.Setenv("ROUTERAI_API_KEY", "key-router")
	t.Setenv("AI_DEFAULT_KEY", "")

	usage := &forecastUsage{}
	unit, model, err := forecastCallUnitLLM(context.Background(), "prompt", nil, false, usage)
	if err != nil {
		t.Fatalf("forecastCallUnitLLM: %v", err)
	}
	if model != "~deepseek/deepseek-v4-flash-latest" || unit.Summary != "Тема года." {
		t.Fatalf("model=%q unit=%+v", model, unit)
	}
	if gotAuth != "Bearer key-router" || gotPath != "/api/v1/chat/completions" || gotModel != "~deepseek/deepseek-v4-flash-latest" {
		t.Fatalf("routerai: auth=%q path=%q model=%q", gotAuth, gotPath, gotModel)
	}
	if localCalls != 0 {
		t.Fatalf("локальная Gemma вызывалась %d раз", localCalls)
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

	// Явные articles.llm.* приходят в секции articles и приоритетны для local.
	payload = `{"ok":true,"daily":{"base_url":"https://cloud/api/v1","models":["cloud"]},"routerai":{"base_url":"https://router/api/v1","models":["router"]},"articles":{"base_url":"http://10.66.66.5:8080/v1","models":["gemma-4-26b-a4b","gemma-4-12b"]}}`
	st, err := fetchDailySettings()
	if err != nil {
		t.Fatalf("fetchDailySettings: %v", err)
	}
	if st.ArticlesBaseURL != "http://10.66.66.5:8080/v1" || len(st.ArticlesModels) != 2 ||
		st.ArticlesModels[0] != "gemma-4-26b-a4b" || st.ArticlesModels[1] != "gemma-4-12b" {
		t.Fatalf("articles: %q %v", st.ArticlesBaseURL, st.ArticlesModels)
	}
	if st.BaseURL != "https://cloud/api/v1" || st.RouterBaseURL != "https://router/api/v1" {
		t.Fatalf("daily/routerai: %q %q", st.BaseURL, st.RouterBaseURL)
	}
	resetDailySettingsCache()
	base, models := localLLMConfig()
	if base != "http://10.66.66.5:8080/v1" || len(models) != 2 || models[0] != "gemma-4-26b-a4b" {
		t.Fatalf("localLLMConfig должен брать articles: %q %v", base, models)
	}

	// Пустая секция articles — локальная модель берёт daily (если он локальный).
	payload = `{"ok":true,"daily":{"base_url":"http://10.66.66.5:8080/v1","models":["gemma-4-12b"]},"articles":{"base_url":"","models":[]}}`
	resetDailySettingsCache()
	st, err = fetchDailySettings()
	if err != nil {
		t.Fatalf("fetchDailySettings пустой articles: %v", err)
	}
	if st.ArticlesBaseURL != "" || len(st.ArticlesModels) != 0 {
		t.Fatalf("ожидали пустые articles: %q %v", st.ArticlesBaseURL, st.ArticlesModels)
	}
	resetDailySettingsCache()
	base, models = localLLMConfig()
	if base != "http://10.66.66.5:8080/v1" || len(models) != 1 || models[0] != "gemma-4-12b" {
		t.Fatalf("localLLMConfig fallback daily: %q %v", base, models)
	}

	// Ошибка HTTP — ошибка, без подстановки daily.
	srv.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "no", http.StatusInternalServerError)
	})
	if _, err := fetchDailySettings(); err == nil || !strings.Contains(err.Error(), "HTTP 500") {
		t.Fatalf("ошибка HTTP не проброшена: %v", err)
	}
}

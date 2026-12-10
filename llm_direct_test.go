package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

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

func TestResolveChatModelsPriority(t *testing.T) {
	t.Setenv("DAILY_LLM_MODELS", "a/one, b/two")
	got := resolveChatModels(map[string]any{"llm_models": []any{"c/three"}})
	if len(got) != 2 || got[0] != "a/one" || got[1] != "b/two" {
		t.Fatalf("env должен быть первым: %v", got)
	}

	t.Setenv("DAILY_LLM_MODELS", "")
	got = resolveChatModels(map[string]any{"llm_models": []any{"c/three"}})
	if len(got) != 1 || got[0] != "c/three" {
		t.Fatalf("params.llm_models: %v", got)
	}

	// Ни env, ни задачи — автопоиск без ключа честно возвращает пусто.
	t.Setenv("DAILY_LLM_API_KEY", "")
	if got := resolveChatModels(map[string]any{}); len(got) != 0 {
		t.Fatalf("без ключа ожидался пустой список: %v", got)
	}
}

func TestChatCompleteLLMNoKey(t *testing.T) {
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

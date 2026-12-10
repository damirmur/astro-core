package main

// llm_direct.go — прямой вызов LLM для фоновой задачи daily_calendar
// (ежедневный прогноз; рассылка daily_digest живёт в site-cloud и модели не вызывает).
//
// Категория «прогноз дня» ходит к поставщику напрямую: свой базовый URL, ключ и
// список моделей. Шлюза между astro-core и поставщиком нет, поэтому без ключа
// задача честно падает в лог, а не уходит молча на чужой адрес.

import (
	"os"
	"strings"
)

// dailyLLMDefaultURL — RouterAI, OpenAI-совместимый API (уже с /api/v1).
const dailyLLMDefaultURL = "https://routerai.ru/api/v1"

// dailyBaseURL — базовый URL прямого API ежедневного прогноза.
func dailyBaseURL() string {
	if u := strings.TrimSpace(os.Getenv("DAILY_LLM_API_URL")); u != "" {
		return strings.TrimRight(u, "/")
	}
	return dailyLLMDefaultURL
}

// dailyKey — ключ поставщика для ежедневного прогноза (только env, без фолбэков).
func dailyKey() string {
	return strings.TrimSpace(os.Getenv("DAILY_LLM_API_KEY"))
}

// llmURL собирает адрес метода от базового URL. База обязана включать версию
// API (/api/v1, /v1): путь просто дописывается.
func llmURL(base, path string) string {
	base = strings.TrimRight(strings.TrimSpace(base), "/")
	if base == "" {
		return ""
	}
	return base + path
}

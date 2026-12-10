package main

// llm_direct.go — прямой вызов LLM для фоновой задачи daily_calendar
// (ежедневный прогноз; рассылка daily_digest живёт в site-cloud и модели не вызывает).
//
// Модели и базовый URL редактируются в админке (bl_site_defaults) и приходят
// сюда от site-cloud по loopback-эндпоинту /internal/llm-settings — без ключей.
// Ключ поставщика — только env (DAILY_LLM_API_KEY). Шлюза между astro-core и
// поставщиком нет, поэтому без ключа задача честно падает в лог.

import (
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"
)

// dailyLLMDefaultURL — RouterAI, OpenAI-совместимый API (уже с /api/v1).
const dailyLLMDefaultURL = "https://routerai.ru/api/v1"

// dailySettingsTTL — как часто перечитывать модели из админки.
const dailySettingsTTL = 5 * time.Minute

// dailyLLMFallbackModel — последний фолбэк, когда нет ни админки, ни env,
// ни params.llm_models, ни *free*-моделей у поставщика.
const dailyLLMFallbackModel = "~deepseek/deepseek-v4-flash-latest"

// dailyBaseURL — базовый URL прямого API ежедневного прогноза (фолбэк env).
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

// siteCloudURL — адрес site-cloud для внутреннего эндпоинта настроек.
func siteCloudURL() string {
	if u := strings.TrimSpace(os.Getenv("SITE_CLOUD_URL")); u != "" {
		return strings.TrimRight(u, "/")
	}
	return "http://127.0.0.1:8085"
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

// dailySettings — несекретная часть настроек LLM из админки.
type dailySettings struct {
	BaseURL string
	Models  []string
}

// internalHTTP — общий клиент внутренних вызовов, таймаут обязателен.
var internalHTTP = &http.Client{Timeout: 5 * time.Second}

var dailySettingsCache = struct {
	sync.Mutex
	at  time.Time
	hit bool
	val dailySettings
}{}

// fetchDailySettings — GET /internal/llm-settings у site-cloud (loopback,
// X-Internal-Key = NOTIFY_KEY). Отдаёт только URL и модели, без ключей.
func fetchDailySettings() (dailySettings, error) {
	req, err := http.NewRequest(http.MethodGet, siteCloudURL()+"/internal/llm-settings", nil)
	if err != nil {
		return dailySettings{}, err
	}
	req.Header.Set("X-Internal-Key", strings.TrimSpace(os.Getenv("NOTIFY_KEY")))
	resp, err := internalHTTP.Do(req)
	if err != nil {
		return dailySettings{}, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return dailySettings{}, err
	}
	if resp.StatusCode != http.StatusOK {
		return dailySettings{}, fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	var out struct {
		Daily struct {
			BaseURL string   `json:"base_url"`
			Models  []string `json:"models"`
		} `json:"daily"`
	}
	if err := json.Unmarshal(body, &out); err != nil {
		return dailySettings{}, err
	}
	var models []string
	for _, m := range out.Daily.Models {
		if m = strings.TrimSpace(m); m != "" {
			models = append(models, m)
		}
	}
	return dailySettings{
		BaseURL: strings.TrimRight(strings.TrimSpace(out.Daily.BaseURL), "/"),
		Models:  models,
	}, nil
}

// dailySettingsCurrent — настройки из админки с кэшем на 5 минут. При
// недоступности site-cloud возвращаем прошлое значение (или пустое — тогда
// работают env и константы); ошибку кэшируем на тот же срок, чтобы не дёргать
// loopback на каждый вызов.
func dailySettingsCurrent() dailySettings {
	dailySettingsCache.Lock()
	fresh := dailySettingsCache.hit && time.Since(dailySettingsCache.at) < dailySettingsTTL
	v := dailySettingsCache.val
	dailySettingsCache.Unlock()
	if fresh {
		return v
	}
	nv, err := fetchDailySettings()
	if err != nil {
		log.Printf("astro: настройки LLM из site-cloud недоступны: %v (env/константы)", err)
		nv = v
	}
	dailySettingsCache.Lock()
	dailySettingsCache.at, dailySettingsCache.hit, dailySettingsCache.val = time.Now(), true, nv
	dailySettingsCache.Unlock()
	return nv
}

// resetDailySettingsCache — сброс кэша (юнит-тесты).
func resetDailySettingsCache() {
	dailySettingsCache.Lock()
	dailySettingsCache.hit, dailySettingsCache.val = false, dailySettings{}
	dailySettingsCache.Unlock()
}

// dailyLLMConfig — базовый URL и модели: админка → env → константа.
func dailyLLMConfig() (baseURL string, models []string) {
	st := dailySettingsCurrent()
	baseURL = st.BaseURL
	if baseURL == "" {
		baseURL = dailyBaseURL()
	}
	models = st.Models
	if len(models) == 0 {
		models = envDailyModels()
	}
	return baseURL, models
}

// envDailyModels — фолбэк DAILY_LLM_MODELS (через запятую).
func envDailyModels() []string {
	raw := strings.TrimSpace(os.Getenv("DAILY_LLM_MODELS"))
	if raw == "" {
		return nil
	}
	var out []string
	for _, p := range strings.Split(raw, ",") {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

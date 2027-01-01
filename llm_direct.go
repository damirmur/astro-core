package main

// llm_direct.go — прямой вызов LLM для фоновой задачи daily_calendar
// (ежедневный прогноз; рассылка daily_digest живёт в site-cloud и модели не вызывает).
//
// Модели и базовый URL редактируются только в админке (bl_site_defaults) и
// приходят сюда от site-cloud по loopback-эндпоинту /internal/llm-settings —
// без ключей. Констант моделей/провайдера в коде нет: без настроек в БД задача
// не вызывает ИИ и пишет понятную ошибку в лог. Ключ поставщика — только env
// (DAILY_LLM_API_KEY). Шлюза между astro-core и поставщиком нет.

import (
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"
)

// dailySettingsTTL — как часто перечитывать модели из админки.
const dailySettingsTTL = 5 * time.Minute

// Движки ИИ. RouterAI — по умолчанию; локальная Gemma (llama-server) — только
// при явном engine=local.
const (
	llmEngineRouterAI = "routerai"
	llmEngineLocal    = "local"
)

// llmEngineOf нормализует имя движка; неизвестное значение → false.
func llmEngineOf(v string) (string, bool) {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "", llmEngineRouterAI:
		return llmEngineRouterAI, true
	case llmEngineLocal:
		return llmEngineLocal, true
	default:
		return "", false
	}
}

// dailyKey — ключ ежедневного контура (Gemma/бесплатные вызовы): как раньше,
// DAILY_LLM_API_KEY, иначе LOCAL_LLM_API_KEY.
func dailyKey() string {
	if k := strings.TrimSpace(os.Getenv("DAILY_LLM_API_KEY")); k != "" {
		return k
	}
	return strings.TrimSpace(os.Getenv("LOCAL_LLM_API_KEY"))
}

// localKey — ключ локального llama-server (engine=local в прогнозах).
func localKey() string {
	return strings.TrimSpace(os.Getenv("LOCAL_LLM_API_KEY"))
}

// routeraiKey — ключ RouterAI для прогнозов (по умолчанию). AI_DEFAULT_KEY —
// фолбэк, если в astro-core задано общее имя ключа чата.
func routeraiKey() string {
	if k := strings.TrimSpace(os.Getenv("ROUTERAI_API_KEY")); k != "" {
		return k
	}
	return strings.TrimSpace(os.Getenv("AI_DEFAULT_KEY"))
}

// siteCloudURL — адрес site-cloud для внутренних эндпоинтов (настройки LLM,
// отчёты таймеров). SITE_CLOUD_URL важнее; без него порт соседа на стенде —
// ASTRO_PORT+1 (8084 → 8085, 8184 → 8185, 8284 → 8285).
func siteCloudURL() string {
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
	BaseURL       string
	Models        []string
	RouterBaseURL string
	RouterModels  []string
	// ArticlesBaseURL/ArticlesModels — локальная модель статей
	// (articles.llm.*); её же использует админская генерация календаря.
	ArticlesBaseURL string
	ArticlesModels  []string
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
		RouterAI struct {
			BaseURL string   `json:"base_url"`
			Models  []string `json:"models"`
		} `json:"routerai"`
		Articles struct {
			BaseURL string   `json:"base_url"`
			Models  []string `json:"models"`
		} `json:"articles"`
	}
	if err := json.Unmarshal(body, &out); err != nil {
		return dailySettings{}, err
	}
	clean := func(in []string) []string {
		var resp []string
		for _, m := range in {
			if m = strings.TrimSpace(m); m != "" {
				resp = append(resp, m)
			}
		}
		return resp
	}
	return dailySettings{
		BaseURL:         strings.TrimRight(strings.TrimSpace(out.Daily.BaseURL), "/"),
		Models:          clean(out.Daily.Models),
		RouterBaseURL:   strings.TrimRight(strings.TrimSpace(out.RouterAI.BaseURL), "/"),
		RouterModels:    clean(out.RouterAI.Models),
		ArticlesBaseURL: strings.TrimRight(strings.TrimSpace(out.Articles.BaseURL), "/"),
		ArticlesModels:  clean(out.Articles.Models),
	}, nil
}

// dailySettingsCurrent — настройки из админки с кэшем на 5 минут. При
// недоступности site-cloud возвращаем прошлое значение (или пустое — тогда ИИ
// не вызывается); ошибку кэшируем на тот же срок, чтобы не дёргать loopback на
// каждый вызов.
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
		log.Printf("astro: настройки LLM из site-cloud недоступны: %v (модели ИИ не заданы)", err)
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

// dailyLLMConfig — базовый URL и модели только из bl_site_defaults
// (через site-cloud). Без них возвращаются пустые значения.
func dailyLLMConfig() (baseURL string, models []string) {
	st := dailySettingsCurrent()
	return st.BaseURL, st.Models
}

// localLLMConfig — профиль локальной Gemma: сначала articles.llm.*
// (как при создании статей; без констант в коде), иначе daily.llm.*
// (тот же локальный llama-server у ежедневного контура). На routerai не
// фолбэкает.
func localLLMConfig() (baseURL string, models []string) {
	st := dailySettingsCurrent()
	if strings.TrimSpace(st.ArticlesBaseURL) != "" && len(st.ArticlesModels) > 0 {
		return st.ArticlesBaseURL, st.ArticlesModels
	}
	return st.BaseURL, st.Models
}

// forecastLocalModelConfig — конфигурация локальной модели для admin-генераций
// календаря. Требует непустые URL/модели и локальный (loopback/private IP) адрес:
// облачный URL в local-режиме запрещён, чтобы не было молчаливого фолбэка на
// облачную модель.
func forecastLocalModelConfig() (string, []string, error) {
	base, models := localLLMConfig()
	if strings.TrimSpace(base) == "" || len(models) == 0 {
		return "", nil, fmt.Errorf("Локальная модель не настроена: задайте articles.llm.base_url и articles.llm.model в bl_site_defaults")
	}
	if !forecastIsLocalURL(base) {
		return "", nil, fmt.Errorf("Локальная модель должна быть на локальном адресе (articles.llm.base_url), получено: %s", base)
	}
	return base, models, nil
}

// routeraiLLMConfig — профиль RouterAI для прогнозов (по умолчанию):
// ai.default.base_url / ai.default.model.
func routeraiLLMConfig() (baseURL string, models []string) {
	st := dailySettingsCurrent()
	return st.RouterBaseURL, st.RouterModels
}

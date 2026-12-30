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

// dailyKey — ключ поставщика для ежедневного прогноза (только env, без фолбэков).
func dailyKey() string {
	if k := strings.TrimSpace(os.Getenv("DAILY_LLM_API_KEY")); k != "" {
		return k
	}
	// Локальная Gemma: платный ключ DAILY_LLM_API_KEY можно очистить, а ключ
	// локального llama-server держать отдельно.
	return strings.TrimSpace(os.Getenv("LOCAL_LLM_API_KEY"))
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
	BaseURL string
	Models  []string
	// ArticlesBaseURL/ArticlesModels — конфигурация статей (articles.llm.*):
	// её использует локальная модель админской генерации календаря.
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
		Articles struct {
			BaseURL string   `json:"base_url"`
			Models  []string `json:"models"`
		} `json:"articles"`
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
	var artModels []string
	for _, m := range out.Articles.Models {
		if m = strings.TrimSpace(m); m != "" {
			artModels = append(artModels, m)
		}
	}
	return dailySettings{
		BaseURL:         strings.TrimRight(strings.TrimSpace(out.Daily.BaseURL), "/"),
		Models:          models,
		ArticlesBaseURL: strings.TrimRight(strings.TrimSpace(out.Articles.BaseURL), "/"),
		ArticlesModels:  artModels,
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

// articlesLLMConfig — базовый URL и цепочка моделей статей (локальная Gemma
// для админской генерации календаря). Без констант в коде: всё из
// bl_site_defaults через /internal/llm-settings.
func articlesLLMConfig() (baseURL string, models []string) {
	st := dailySettingsCurrent()
	return st.ArticlesBaseURL, st.ArticlesModels
}

// forecastLocalModelConfig — конфигурация локальной модели для admin-генераций
// (articles.llm.* из bl_site_defaults). Требует непустые URL/модели и локальный
// (loopback/private IP) адрес: облачный URL в local-режиме запрещён, чтобы не
// было молчаливого фолбэка на облачную модель.
func forecastLocalModelConfig() (string, []string, error) {
	base, models := articlesLLMConfig()
	if strings.TrimSpace(base) == "" || len(models) == 0 {
		return "", nil, fmt.Errorf("Локальная модель не настроена: задайте articles.llm.base_url и articles.llm.model в bl_site_defaults")
	}
	if !forecastIsLocalURL(base) {
		return "", nil, fmt.Errorf("Локальная модель должна быть на локальном адресе (articles.llm.base_url), получено: %s", base)
	}
	return base, models, nil
}

// localKey — ключ локального llama-server (может быть пустым у самого
// сервера, но HTTP-клиент требует непустой ключ: подставляем заглушку).
func localKey() string {
	for _, name := range []string{"LOCAL_LLM_API_KEY", "ARTICLES_LLM_API_KEY", "DAILY_LLM_API_KEY"} {
		if k := strings.TrimSpace(os.Getenv(name)); k != "" {
			return k
		}
	}
	return "local"
}

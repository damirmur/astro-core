package main

// forecast_http.go — расчётная ручка личного годового прогноза.
//
// GET /api/v1/forecast/personal?year=&date=&time=&lat=&lon=&hsys=&lang=&with_text=
// Параметры натала — как у /api/v1/natal (date/time/hsys, lat+lon или city,
// utc_offset). Возвращает {ok, data:{facts, text}}; text — только при with_text=1.

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/damirmur/swisseph_build/pkg/astro"
	"github.com/damirmur/swisseph_build/pkg/interactive"
)

// forecastPersonalTimeout — сколько пишет ответ ручка личного прогноза:
// внутри идут ИИ-вызовы (год + 12 месяцев), поэтому штатный WriteTimeout
// сервера (120 с) для неё мал.
const forecastPersonalTimeout = 16 * time.Minute

func handleForecastPersonal(w http.ResponseWriter, r *http.Request) {
	if rc := http.NewResponseController(w); rc != nil {
		_ = rc.SetWriteDeadline(time.Now().Add(forecastPersonalTimeout))
	}
	q := r.URL.Query()
	engine, okEngine := llmEngineOf(q.Get("engine"))
	if !okEngine {
		writeJSONError(w, http.StatusBadRequest, fmt.Sprintf("Неизвестный движок ИИ: %q", q.Get("engine")))
		return
	}
	// local=1 (или engine=local) — генерация только локальной моделью
	// (articles.llm.* из bl_site_defaults), без фолбэка на облачный API.
	localMode := false
	if v := strings.ToLower(strings.TrimSpace(q.Get("local"))); v == "1" || v == "true" || v == "yes" {
		localMode = true
	}
	if engine == llmEngineLocal {
		localMode = true
	}
	if localMode {
		engine = llmEngineLocal
	}
	genCtx := r.Context()
	if localMode {
		base, models, cfgErr := forecastLocalModelConfig()
		if cfgErr != nil {
			writeJSONError(w, http.StatusServiceUnavailable, cfgErr.Error())
			return
		}
		genCtx = withForecastLLMOverride(genCtx, &forecastLLMOverride{
			BaseURL: base, Models: models, Key: localKey(),
		})
	}
	date := strings.TrimSpace(q.Get("date"))
	timeVal := strings.TrimSpace(q.Get("time"))
	hsys := strings.TrimSpace(q.Get("hsys"))
	if hsys == "" {
		hsys = "P"
	}
	if date == "" {
		writeJSONError(w, http.StatusBadRequest, "Parameter 'date' (YYYY-MM-DD) is required")
		return
	}
	if timeVal == "" {
		timeVal = "12:00"
	}
	year := time.Now().Year()
	if ys := strings.TrimSpace(q.Get("year")); ys != "" {
		y, err := strconv.Atoi(ys)
		if err != nil || y < 1900 || y > 2200 {
			writeJSONError(w, http.StatusBadRequest, fmt.Sprintf("Неверный параметр 'year': %q", ys))
			return
		}
		year = y
	}
	if _, perr := time.Parse("2006-01-02", date); perr != nil {
		writeJSONError(w, http.StatusBadRequest, "Invalid date format. Expected YYYY-MM-DD")
		return
	}
	if _, perr := time.Parse("15:04", timeVal); perr != nil {
		writeJSONError(w, http.StatusBadRequest, "Invalid time format. Expected HH:MM")
		return
	}
	if len([]rune(hsys)) != 1 || astro.HouseDict[hsys] == "" {
		writeJSONError(w, http.StatusBadRequest, fmt.Sprintf("Неизвестная система домов: %q", hsys))
		return
	}
	// Личный прогноз поддерживает все языки сайта: ru генерируется, остальные
	// (en/fr/de/es/pt-br/it) получаются переводом готовых RU-юнитов.
	lang := forecastPublicLang(q.Get("lang"))
	variant := forecastNormalizeVariantDetail(q.Get("style"), q.Get("school"), q.Get("detail"))
	promptOpts := ForecastPromptOptions{
		Variant:       variant,
		PersonaPrompt: strings.TrimSpace(q.Get("persona")),
		Engine:        engine,
	}
	withText := true
	if v := strings.TrimSpace(q.Get("with_text")); v == "0" || v == "false" {
		withText = false
	}
	utcOffset, offErr := optionalUTCOffset(q, "utc_offset")
	if offErr != nil {
		writeJSONError(w, http.StatusBadRequest, offErr.Error())
		return
	}
	personalOpts, optsErr := forecastPersonalOptionsFromQuery(q)
	if optsErr != nil {
		writeJSONError(w, http.StatusBadRequest, optsErr.Error())
		return
	}
	// Профиль пола/возраста: дата рождения — birth_date (локальная дата
	// карты, если фронт её передал), иначе date; пол и аудитория — из query
	// (sex=M/W/-, audience=child/teen/adult).
	profileDate := date
	if bd := strings.TrimSpace(q.Get("birth_date")); bd != "" {
		if _, perr := time.Parse("2006-01-02", bd); perr == nil {
			profileDate = bd
		}
	}
	personalOpts.Profile = forecastBuildProfile(profileDate, year, q.Get("sex"), q.Get("audience"))

	latVal := strings.TrimSpace(q.Get("lat"))
	lonVal := strings.TrimSpace(q.Get("lon"))
	var gd *interactive.GeoData
	var utcTime time.Time
	var err error
	if latVal != "" && lonVal != "" {
		latF, err1 := strconv.ParseFloat(latVal, 64)
		lonF, err2 := strconv.ParseFloat(lonVal, 64)
		if err1 != nil || err2 != nil {
			writeJSONError(w, http.StatusBadRequest, "Invalid lat/lon")
			return
		}
		if latF < -90 || latF > 90 || lonF < -180 || lonF > 180 {
			writeJSONError(w, http.StatusBadRequest, "lat/lon вне диапазона")
			return
		}
		loc := time.UTC
		if utcOffset != nil {
			loc = fixedZone(*utcOffset)
		}
		utcTime, err = time.ParseInLocation("2006-01-02 15:04", date+" "+timeVal, loc)
		if err != nil {
			writeJSONError(w, http.StatusBadRequest, "Invalid date/time format. Expected YYYY-MM-DD HH:MM")
			return
		}
		utcTime = utcTime.UTC()
		gd = &interactive.GeoData{
			City:      requestPlace(q, "Coordinates Mode"),
			Latitude:  latF,
			Longitude: lonF,
			Timezone:  "UTC",
			UTCOffset: 0,
		}
		if utcOffset != nil {
			gd.Timezone = utcOffsetLabel(*utcOffset)
			gd.UTCOffset = *utcOffset
		}
	} else {
		city := strings.TrimSpace(q.Get("city"))
		if city == "" {
			writeJSONError(w, http.StatusBadRequest, "Parameter 'city' or 'lat'+'lon' is required")
			return
		}
		if len([]rune(city)) > 200 {
			writeJSONError(w, http.StatusBadRequest, "Слишком длинное название города")
			return
		}
		gd, utcTime, err = resolveGeoAndTimeAt(city, date, timeVal, utcOffset)
		if err != nil {
			writeJSONError(w, http.StatusBadRequest, fmt.Sprintf("Failed to resolve geo/time: %v", err))
			return
		}
	}

	cacheKey := generateCacheKey("forecast-personal", q)
	// Ответ с ИИ-текстом не кэшируем: каждая платная генерация должна
	// возвращать свежий расход токенов (иначе списание было бы повторным).
	if !withText {
		if cachedData, found := cache.Get(cacheKey); found {
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set("X-Cache", "HIT")
			w.WriteHeader(http.StatusOK)
			w.Write(cachedData)
			return
		}
	}

	calc := astro.NewCalculator(GetEphePath())
	defer calc.Close()
	release, ok := heavy.acquire(w)
	if !ok {
		return
	}
	facts, err := forecastComputePersonalFacts(r.Context(), calc, utcTime.UTC(), gd.Latitude, gd.Longitude, hsys, year, personalOpts)
	release()
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, fmt.Sprintf("Personal forecast calculation error: %v", err))
		return
	}
	if facts.ChartHash == "" {
		facts.ChartHash = forecastPersonalHash(utcTime, gd.Latitude, gd.Longitude, hsys, forecastPersonalOrbsKey(personalOpts))
	}
	var text *PersonalTextFile
	var usage *forecastUsage
	if withText {
		text, usage, err = forecastGeneratePersonalTextsEx(genCtx, facts, lang, promptOpts)
		if err != nil {
			writeJSONError(w, http.StatusBadGateway, fmt.Sprintf("Personal forecast text error: %v", err))
			return
		}
	}
	resp := map[string]any{"ok": true, "data": map[string]any{"facts": facts, "local": localMode}}
	if text != nil {
		resp["data"].(map[string]any)["text"] = text
	}
	if usage != nil {
		resp["data"].(map[string]any)["usage"] = usage.Map()
	}
	jsonBytes, _ := json.Marshal(resp)
	if !withText {
		cache.Set(cacheKey, jsonBytes, 30*time.Minute)
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("X-Cache", "MISS")
	w.WriteHeader(http.StatusOK)
	w.Write(jsonBytes)
}

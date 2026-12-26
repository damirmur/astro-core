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

func handleForecastPersonal(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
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
	lang := strings.ToLower(strings.TrimSpace(q.Get("lang")))
	if lang != "en" {
		lang = "ru"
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
		utcTime, err = time.Parse("2006-01-02 15:04", date+" "+timeVal)
		if err != nil {
			writeJSONError(w, http.StatusBadRequest, "Invalid date/time format. Expected YYYY-MM-DD HH:MM")
			return
		}
		gd = &interactive.GeoData{
			City:      requestPlace(q, "Coordinates Mode"),
			Latitude:  latF,
			Longitude: lonF,
			Timezone:  "UTC",
			UTCOffset: 0,
		}
	} else {
		city := strings.TrimSpace(q.Get("city"))
		if city == "" {
			writeJSONError(w, http.StatusBadRequest, "Parameter 'city' or 'lat'+'lon' is required")
			return
		}
		gd, utcTime, err = resolveGeoAndTimeAt(city, date, timeVal, utcOffset)
		if err != nil {
			writeJSONError(w, http.StatusBadRequest, fmt.Sprintf("Failed to resolve geo/time: %v", err))
			return
		}
	}

	cacheKey := generateCacheKey("forecast-personal", q)
	if cachedData, found := cache.Get(cacheKey); found {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("X-Cache", "HIT")
		w.WriteHeader(http.StatusOK)
		w.Write(cachedData)
		return
	}

	calc := astro.NewCalculator(GetEphePath())
	defer calc.Close()
	facts, err := forecastComputePersonalFacts(r.Context(), calc, utcTime.UTC(), gd.Latitude, gd.Longitude, hsys, year)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, fmt.Sprintf("Personal forecast calculation error: %v", err))
		return
	}
	if facts.ChartHash == "" {
		facts.ChartHash = forecastPersonalHash(utcTime, gd.Latitude, gd.Longitude, hsys)
	}
	var text *PersonalTextFile
	if withText {
		text, err = forecastGeneratePersonalTexts(r.Context(), facts, lang)
		if err != nil {
			writeJSONError(w, http.StatusBadGateway, fmt.Sprintf("Personal forecast text error: %v", err))
			return
		}
	}
	resp := map[string]any{"ok": true, "data": map[string]any{"facts": facts}}
	if text != nil {
		resp["data"].(map[string]any)["text"] = text
	}
	jsonBytes, _ := json.Marshal(resp)
	cache.Set(cacheKey, jsonBytes, 30*time.Minute)
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("X-Cache", "MISS")
	w.WriteHeader(http.StatusOK)
	w.Write(jsonBytes)
}

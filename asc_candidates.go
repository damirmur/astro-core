package main

// asc_candidates.go — GET /api/v1/asc-candidates.
//
// Кандидаты Асцендента за местные сутки: какие знаки поднимались над
// горизонтом и в какие окна времени (с шагом step_min). Нужен ИИ-чату, когда
// в комплексном разборе по фото есть дата и место рождения, но нет точного
// времени: визуальные кандидаты Асцендента сопоставляются с окнами восхода
// знаков. Это не ректификация и не точный расчёт: реальная граница знака
// находится в пределах шага.
//
// GET /api/v1/asc-candidates?date=YYYY-MM-DD&city=…|lat=..&lon=..&utc_offset=..&hsys=P&step=10
// → {ok, date, geo, meta:{hsys,step_min,offset_hours,signs:[...]}, candidates:[{sign,name,from,to,asc_from,asc_to}]}

import (
	"encoding/json"
	"fmt"
	"log"
	"math"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/damirmur/swisseph_build/pkg/astro"
	"github.com/damirmur/swisseph_build/pkg/interactive"
)

func handleAscCandidates(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeJSONError(w, http.StatusMethodNotAllowed, "Метод не поддерживается")
		return
	}
	q := r.URL.Query()
	date := strings.TrimSpace(q.Get("date"))
	if date == "" {
		writeJSONError(w, http.StatusBadRequest, "Parameter 'date' (YYYY-MM-DD) is required")
		return
	}
	dateParsed, err := time.Parse("2006-01-02", date)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, "Invalid date format. Expected YYYY-MM-DD")
		return
	}
	hsys := strings.TrimSpace(q.Get("hsys"))
	if hsys == "" {
		hsys = "P"
	}
	step := 10
	if raw := strings.TrimSpace(q.Get("step")); raw != "" {
		n, perr := strconv.Atoi(raw)
		if perr != nil || n < 5 || n > 60 {
			writeJSONError(w, http.StatusBadRequest, "step must be an integer from 5 to 60 minutes")
			return
		}
		step = n
	}
	utcOffset, offErr := optionalUTCOffset(q, "utc_offset")
	if offErr != nil {
		writeJSONError(w, http.StatusBadRequest, offErr.Error())
		return
	}
	city := strings.TrimSpace(q.Get("city"))
	latVal := strings.TrimSpace(q.Get("lat"))
	lonVal := strings.TrimSpace(q.Get("lon"))

	var gd *interactive.GeoData
	var offset float64
	switch {
	case city != "":
		gd, _, err = resolveGeoAndTimeAt(city, date, "12:00", utcOffset)
		if err != nil || gd == nil {
			writeJSONError(w, http.StatusBadRequest, fmt.Sprintf("Failed to resolve geo/time: %v", err))
			return
		}
		offset = gd.UTCOffset
		if utcOffset != nil {
			offset = *utcOffset
		}
	case latVal != "" && lonVal != "":
		latF, lerr := strconv.ParseFloat(latVal, 64)
		lonF, lerr2 := strconv.ParseFloat(lonVal, 64)
		if lerr != nil || lerr2 != nil || math.IsNaN(latF) || math.IsNaN(lonF) ||
			math.IsInf(latF, 0) || math.IsInf(lonF, 0) || latF < -90 || latF > 90 || lonF < -180 || lonF > 180 {
			writeJSONError(w, http.StatusBadRequest, "Invalid lat/lon")
			return
		}
		offset = 0
		if utcOffset != nil {
			offset = *utcOffset
		}
		gd = &interactive.GeoData{
			City:      requestPlace(q, "Coordinates Mode"),
			Latitude:  latF,
			Longitude: lonF,
			Timezone:  utcOffsetLabel(offset),
			UTCOffset: offset,
		}
	default:
		writeJSONError(w, http.StatusBadRequest, "Parameter 'city' or lat+lon is required")
		return
	}

	key := generateCacheKey("asc-candidates", q)
	if cached, ok := cache.Get(key); ok {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("X-Cache", "HIT")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(cached)
		return
	}

	// Местные сутки в выбранной зоне → UTC-интервал [start, start+24h).
	loc := fixedZone(offset)
	startLocal := time.Date(dateParsed.Year(), dateParsed.Month(), dateParsed.Day(), 0, 0, 0, 0, loc)
	startUTC := startLocal.UTC()
	stepDur := time.Duration(step) * time.Minute
	steps := (24 * 60) / step

	calc := astro.NewCalculator(GetEphePath())
	defer calc.Close()

	type ascInterval struct {
		Sign    int     `json:"sign"`
		Name    string  `json:"name"`
		From    string  `json:"from"`
		To      string  `json:"to"`
		AscFrom float64 `json:"asc_from"`
		AscTo   float64 `json:"asc_to"`
	}
	candidates := make([]ascInterval, 0, 16)
	var curSign = -1
	var curAscFrom float64
	var curFrom time.Time
	lastLon := 0.0
	for i := 0; i < steps; i++ {
		sample := startUTC.Add(stepDur * time.Duration(i))
		res, cerr := calc.ComputeNatal(r.Context(), sample, gd.Latitude, gd.Longitude, hsys)
		if cerr != nil {
			log.Printf("astro: asc-candidates %s: %v", date, cerr)
			writeJSONError(w, http.StatusInternalServerError, fmt.Sprintf("Calculation error: %v", cerr))
			return
		}
		ascLon := 0.0
		if len(res.Houses) > 0 {
			ascLon = res.Houses[0].Longitude
		}
		ascLon = math.Mod(math.Mod(ascLon, 360)+360, 360)
		sign := int(ascLon/30) % 12
		if curSign < 0 {
			curSign = sign
			curAscFrom = ascLon
			curFrom = sample
		} else if sign != curSign {
			candidates = append(candidates, ascInterval{
				Sign: curSign, Name: ascSignNamesRU[curSign],
				From: curFrom.In(loc).Format("15:04"), To: sample.In(loc).Format("15:04"),
				AscFrom: math.Round(curAscFrom*10) / 10, AscTo: math.Round(ascLon*10) / 10,
			})
			curSign = sign
			curAscFrom = ascLon
			curFrom = sample
		}
		lastLon = ascLon
	}
	if curSign >= 0 {
		candidates = append(candidates, ascInterval{
			Sign: curSign, Name: ascSignNamesRU[curSign],
			From: curFrom.In(loc).Format("15:04"), To: "24:00",
			AscFrom: math.Round(curAscFrom*10) / 10, AscTo: math.Round(lastLon*10) / 10,
		})
	}

	resp := map[string]any{
		"ok":   true,
		"date": date,
		"geo":  geoFrom(gd, utcOffset),
		"meta": map[string]any{
			"hsys":         hsys,
			"step_min":     step,
			"offset_hours": offset,
			"signs":        ascSignNamesRU,
		},
		"candidates": candidates,
	}
	raw, _ := json.Marshal(resp)
	cache.Set(key, raw, CacheDuration)
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("X-Cache", "MISS")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(raw)
}

var ascSignNamesRU = []string{
	"Овен", "Телец", "Близнецы", "Рак", "Лев", "Дева",
	"Весы", "Скорпион", "Стрелец", "Козерог", "Водолей", "Рыбы",
}

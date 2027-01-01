package main

// forecast_sign_field_http.go — поле знака натального Солнца («река») для
// интерпретаций периода/месяца вне сохранённого личного прогноза.
//
// GET /api/v1/forecast/sign-field?year=&sun_sign=&month=&calendar_orbs=
// или с параметрами натала (date/time/lat/lon/city/utc_offset/hsys) — тогда
// знак Солнца определяется по карте. Возвращает {ok, data:{field}}.

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/damirmur/swisseph_build/pkg/astro"
	"github.com/damirmur/swisseph_build/pkg/interactive"
)

func handleForecastSignField(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	year := time.Now().Year()
	if ys := strings.TrimSpace(q.Get("year")); ys != "" {
		y, err := strconv.Atoi(ys)
		if err != nil || y < 1900 || y > 2200 {
			writeJSONError(w, http.StatusBadRequest, fmt.Sprintf("Неверный параметр 'year': %q", ys))
			return
		}
		year = y
	}
	if ms := strings.TrimSpace(q.Get("month")); ms != "" {
		m, err := strconv.Atoi(ms)
		if err != nil || m < 1 || m > 12 {
			writeJSONError(w, http.StatusBadRequest, fmt.Sprintf("Неверный параметр 'month': %q", ms))
			return
		}
	}
	personalOpts, optsErr := forecastPersonalOptionsFromQuery(q)
	if optsErr != nil {
		writeJSONError(w, http.StatusBadRequest, optsErr.Error())
		return
	}

	sunSign := -1
	if ss := strings.TrimSpace(q.Get("sun_sign")); ss != "" {
		v, err := strconv.Atoi(ss)
		if err != nil || v < 0 || v > 11 {
			writeJSONError(w, http.StatusBadRequest, fmt.Sprintf("Неверный параметр 'sun_sign': %q", ss))
			return
		}
		sunSign = v
	} else {
		date := strings.TrimSpace(q.Get("date"))
		timeVal := strings.TrimSpace(q.Get("time"))
		hsys := strings.TrimSpace(q.Get("hsys"))
		if hsys == "" {
			hsys = "P"
		}
		if date == "" {
			writeJSONError(w, http.StatusBadRequest, "Нужен 'sun_sign' или параметр 'date' (YYYY-MM-DD)")
			return
		}
		if timeVal == "" {
			timeVal = "12:00"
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
		utcOffset, offErr := optionalUTCOffset(q, "utc_offset")
		if offErr != nil {
			writeJSONError(w, http.StatusBadRequest, offErr.Error())
			return
		}
		var gd *interactive.GeoData
		var utcTime time.Time
		var err error
		latVal := strings.TrimSpace(q.Get("lat"))
		lonVal := strings.TrimSpace(q.Get("lon"))
		if latVal != "" && lonVal != "" {
			latF, err1 := strconv.ParseFloat(latVal, 64)
			lonF, err2 := strconv.ParseFloat(lonVal, 64)
			if err1 != nil || err2 != nil || latF < -90 || latF > 90 || lonF < -180 || lonF > 180 {
				writeJSONError(w, http.StatusBadRequest, "Invalid lat/lon")
				return
			}
			utcTime, err = time.Parse("2006-01-02 15:04", date+" "+timeVal)
			if err != nil {
				writeJSONError(w, http.StatusBadRequest, "Invalid date/time format. Expected YYYY-MM-DD HH:MM")
				return
			}
			gd = &interactive.GeoData{Latitude: latF, Longitude: lonF, Timezone: "UTC"}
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
		calc := astro.NewCalculator(GetEphePath())
		defer calc.Close()
		release, ok := heavy.acquire(w)
		if !ok {
			return
		}
		natal, nerr := calc.ComputeNatal(r.Context(), utcTime.UTC(), gd.Latitude, gd.Longitude, hsys)
		release()
		if nerr != nil {
			writeJSONError(w, http.StatusInternalServerError, fmt.Sprintf("Natal calculation error: %v", nerr))
			return
		}
		for _, p := range forecastBuildPoints(natal) {
			if p.Key == "sun" {
				sunSign = p.Sign
				break
			}
		}
		if sunSign < 0 || sunSign > 11 {
			writeJSONError(w, http.StatusInternalServerError, "Не удалось определить знак Солнца")
			return
		}
	}

	calc := astro.NewCalculator(GetEphePath())
	defer calc.Close()
	release, ok := heavy.acquire(w)
	if !ok {
		return
	}
	field, err := forecastSignFieldFor(r.Context(), calc, year, sunSign, personalOpts.CalendarOrbs)
	release()
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, fmt.Sprintf("Sign field calculation error: %v", err))
		return
	}
	resp := map[string]any{"ok": true, "data": map[string]any{"field": field}}
	jsonBytes, _ := json.Marshal(resp)
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	w.Write(jsonBytes)
}

// forecastSignFieldFor — поле знака из кэша фактов (или считается в памяти
// при нестандартных calendar_orbs); nil, если факты знака не готовы.
func forecastSignFieldFor(ctx context.Context, calc *astro.Calculator, year, sunSign int, calendarOrbs map[float64]float64) (*PersonalSignField, error) {
	if sunSign < 0 || sunSign > 11 {
		return nil, nil
	}
	custom := len(calendarOrbs) > 0 && !orbsAreCalendarDefault(calendarOrbs)
	if custom {
		_, signs, err := forecastComputeFactsWithOrbs(ctx, calc, year, calendarOrbs)
		if err != nil {
			return nil, err
		}
		return forecastBuildSignField(forecastPickSignFacts(signs, sunSign), sunSign), nil
	}
	sf, err := forecastLoadSign(year, sunSign)
	if err != nil {
		_, signs, cerr := forecastComputeFacts(ctx, calc, year)
		if cerr != nil {
			return nil, cerr
		}
		sf = forecastPickSignFacts(signs, sunSign)
	}
	return forecastBuildSignField(sf, sunSign), nil
}

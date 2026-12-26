package main

// Производные (условные) расчётные ручки astro-core: точки и малые тела,
// профекции, вторичные прогрессии, дирекции, композит/Дэвисон, средние точки.
// Как и остальные расчёты, закрыты apiGuard и кэшируются по значимым параметрам.

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/damirmur/swisseph_build/pkg/astro"
	"github.com/damirmur/swisseph_build/pkg/interactive"
)

func isoUTC(t time.Time) string {
	return t.UTC().Format(time.RFC3339)
}

// parseTargetDate разбирает целевую дату (YYYY-MM-DD или YYYY-MM-DD HH:MM).
// Пустая строка — сегодня (12:00 UTC).
func parseTargetDate(raw string) (time.Time, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		now := time.Now().UTC()
		return time.Date(now.Year(), now.Month(), now.Day(), 12, 0, 0, 0, time.UTC), nil
	}
	for _, layout := range []string{"2006-01-02 15:04", "2006-01-02T15:04", time.RFC3339} {
		if t, err := time.Parse(layout, raw); err == nil {
			return t.UTC(), nil
		}
	}
	t, err := time.Parse("2006-01-02", raw)
	if err != nil {
		return time.Time{}, fmt.Errorf("некорректная дата %q (ожидается YYYY-MM-DD)", raw)
	}
	return time.Date(t.Year(), t.Month(), t.Day(), 12, 0, 0, 0, time.UTC), nil
}

// derivedAspectConfigs — аспекты и орбисы для прогрессий/дирекций/средних
// точек: orbs=angle:orb (как в натале), aspects=углы, max_orb (по умолчанию
// defaultOrb).
func derivedAspectConfigs(q url.Values, defaultOrb float64) ([]astro.AspectConfig, error) {
	if orbs, err := parseOrbMap(q.Get("orbs")); err != nil {
		return nil, err
	} else if len(orbs) > 0 {
		return astro.AspectConfigsForOrbs(orbs), nil
	}
	angles := parseAngleList(q.Get("aspects"))
	if len(angles) == 0 {
		angles = astro.MajorAspectAngles
	}
	orb := defaultOrb
	if s := strings.TrimSpace(q.Get("max_orb")); s != "" {
		v, err := strconv.ParseFloat(s, 64)
		if err != nil || v < 0 || v > 15 {
			return nil, fmt.Errorf("некорректный max_orb %q (0..15)", s)
		}
		orb = v
	}
	return astro.AspectConfigs(angles, orb), nil
}

// parsePlanetIDList — список кодов планет через запятую (или имена).
func parsePlanetIDList(s string) ([]int, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return nil, nil
	}
	out := []int{}
	seen := map[int]bool{}
	for _, part := range strings.Split(s, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		n, err := strconv.Atoi(part)
		if err != nil || n < 0 || n > 20 {
			return nil, fmt.Errorf("некорректный код планеты %q", part)
		}
		if !seen[n] {
			seen[n] = true
			out = append(out, n)
		}
	}
	return out, nil
}

// resolveDerivedNatal — разобрать параметры одной натальной карты (как в
// /api/v1/natal): city/date/time или lat/lon, utc_offset.
func resolveDerivedNatal(q url.Values, housesNone bool) (*interactive.GeoData, time.Time, *float64, error) {
	date := strings.TrimSpace(q.Get("date"))
	if date == "" {
		return nil, time.Time{}, nil, fmt.Errorf("параметр date (YYYY-MM-DD) обязателен")
	}
	timeVal := strings.TrimSpace(q.Get("time"))
	if timeVal == "" {
		timeVal = "12:00"
	}
	utcOffset, err := optionalUTCOffset(q, "utc_offset")
	if err != nil {
		return nil, time.Time{}, nil, err
	}
	latVal := strings.TrimSpace(q.Get("lat"))
	lonVal := strings.TrimSpace(q.Get("lon"))
	if latVal != "" && lonVal != "" {
		latF, err1 := strconv.ParseFloat(latVal, 64)
		lonF, err2 := strconv.ParseFloat(lonVal, 64)
		if err1 != nil || err2 != nil {
			return nil, time.Time{}, nil, fmt.Errorf("некорректные координаты lat/lon")
		}
		utcTime, perr := time.Parse("2006-01-02 15:04", date+" "+timeVal)
		if perr != nil {
			return nil, time.Time{}, nil, fmt.Errorf("некорректные дата/время: %s %s", date, timeVal)
		}
		gd := &interactive.GeoData{
			City:      requestPlace(q, "Coordinates Mode"),
			Latitude:  latF,
			Longitude: lonF,
			Timezone:  "UTC",
			UTCOffset: 0,
		}
		return gd, utcTime, utcOffset, nil
	}
	city := strings.TrimSpace(q.Get("city"))
	if city == "" {
		return nil, time.Time{}, nil, fmt.Errorf("нужен город (city) или координаты (lat и lon) места рождения")
	}
	gd, utcTime, err := resolveGeoAndTimeAt(city, date, timeVal, utcOffset)
	if err != nil {
		return nil, time.Time{}, nil, fmt.Errorf("геокодер/время: %w", err)
	}
	return gd, utcTime, utcOffset, nil
}

// derivedCachedJSON — общий ответ с кэшем.
func derivedCachedJSON(w http.ResponseWriter, r *http.Request, cacheKey string, build func() (any, error)) {
	if cached, ok := cache.Get(cacheKey); ok {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("X-Cache", "HIT")
		w.WriteHeader(http.StatusOK)
		w.Write(cached)
		return
	}
	payload, err := build()
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, "не удалось собрать ответ: "+err.Error())
		return
	}
	cache.Set(cacheKey, raw, CacheDuration)
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("X-Cache", "MISS")
	w.WriteHeader(http.StatusOK)
	w.Write(raw)
}

// ============================================================================
// /api/v1/points
// ============================================================================

type pointsData struct {
	Planets  []astro.PlanetPoint   `json:"planets"`
	Cusps    []float64             `json:"cusps,omitempty"`
	Aspects  []astro.Aspect        `json:"aspects,omitempty"`
	Balance  astro.Balance         `json:"balance"`
	Patterns astro.PatternSet      `json:"patterns"`
	Points   []astro.PointPosition `json:"points"`
	Sect     string                `json:"sect"`
	Asc      float64               `json:"asc"`
	MC       float64               `json:"mc"`
	Vertex   float64               `json:"vertex,omitempty"`
	Bodies   []string              `json:"bodies"`
}

func handlePoints(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	housesNone, hErr := parseHousesMode(q)
	if hErr != nil {
		writeJSONError(w, http.StatusBadRequest, hErr.Error())
		return
	}
	var housePoints []int
	if !housesNone {
		var hpErr error
		housePoints, hpErr = parseHousePoints(q)
		if hpErr != nil {
			writeJSONError(w, http.StatusBadRequest, hpErr.Error())
			return
		}
	}
	orbs, houseOrbs, orbErr := parseOrbParams(q)
	if orbErr != nil {
		writeJSONError(w, http.StatusBadRequest, orbErr.Error())
		return
	}
	patternOrbs, patErr := parseOrbMap(q.Get("pattern_orbs"))
	if patErr != nil {
		writeJSONError(w, http.StatusBadRequest, "pattern_orbs: "+patErr.Error())
		return
	}
	bodies, err := astro.ParseBodies(q.Get("bodies"))
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	gd, utcTime, off, err := resolveDerivedNatal(q, housesNone)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	hsys := strings.TrimSpace(q.Get("hsys"))
	if hsys == "" {
		hsys = "P"
	}
	cacheKey := generateCacheKey("points", q)
	derivedCachedJSON(w, r, cacheKey, func() (any, error) {
		ctx := r.Context()
		reqBodies := append([]astro.PointInfo(nil), bodies...)
		// Дополнительные астероиды: сначала точное положение из JPL Horizons
		// (эклиптика даты, с возмущениями), при недоступности — кеплеров расчёт
		// по элементам (встроенная таблица или JPL SBDB). Внешние запросы идут
		// только при промахе кэша ответа.
		for i := range reqBodies {
			if reqBodies[i].Category != "extra_asteroid" {
				continue
			}
			if lon, speed, ok := resolveHorizonsAsteroid(ctx, utcTime, reqBodies[i].Number); ok {
				reqBodies[i].OverrideLon = &lon
				if speed != 0 {
					reqBodies[i].OverrideSpeed = &speed
				}
			}
			if reqBodies[i].Elements == nil && reqBodies[i].OverrideLon == nil {
				a, aerr := resolveAsteroidElements(ctx, reqBodies[i].Number)
				if aerr != nil {
					return nil, aerr
				}
				reqBodies[i].Elements = &a
			}
			if reqBodies[i].Name == "" || strings.HasPrefix(reqBodies[i].Name, "Asteroid ") {
				if a, ok := astro.BuiltinAsteroid(reqBodies[i].Number); ok {
					reqBodies[i].Name = a.Name
				} else if reqBodies[i].Elements != nil {
					reqBodies[i].Name = reqBodies[i].Elements.Name
				} else if a, aerr := resolveAsteroidElements(ctx, reqBodies[i].Number); aerr == nil {
					reqBodies[i].Name = a.Name
					reqBodies[i].Elements = &a
				}
			}
		}
		calc := astro.NewCalculator(GetEphePath())
		defer calc.Close()
		nb, cerr := calc.ComputeNatalWithBodies(ctx, utcTime, gd.Latitude, gd.Longitude, hsys, reqBodies, housePoints,
			astro.AspectOptions{Orbs: orbs, HouseOrbs: houseOrbs}, housesNone)
		if cerr != nil {
			return nil, cerr
		}
		nd := astro.ToNatalData(nb.Result)
		if len(patternOrbs) > 0 {
			nd.Patterns = astro.DetectPatternsWithOrbs(nd.Planets, patternOrbs)
		}
		data := pointsData{
			Planets:  nd.Planets,
			Aspects:  nd.Aspects,
			Balance:  nd.Balance,
			Patterns: nd.Patterns,
			Points:   nb.Points,
			Sect:     nb.Sect,
			Asc:      nb.Asc,
			MC:       nb.MC,
		}
		if !housesNone {
			data.Cusps = nd.Cusps
			data.Vertex = nb.Vertex
		}
		for _, b := range bodies {
			data.Bodies = append(data.Bodies, b.Code)
		}
		return astro.NewEnvelope(astro.PointsSchema, astro.NewPointsMeta(), geoFrom(gd, off), data), nil
	})
}

// ============================================================================
// /api/v1/profections
// ============================================================================

type profectionMonthOut struct {
	Index int    `json:"index"`
	House int    `json:"house"`
	Sign  int    `json:"sign"`
	Lord  int    `json:"lord_id"`
	From  string `json:"from"`
	To    string `json:"to"`
}

type profectionYearOut struct {
	Age   int    `json:"age,omitempty"`
	House int    `json:"house"`
	Sign  int    `json:"sign"`
	Lord  int    `json:"lord_id"`
	From  string `json:"from,omitempty"`
	To    string `json:"to,omitempty"`
}

type profectionsData struct {
	Planets  []astro.PlanetPoint  `json:"planets"`
	Cusps    []float64            `json:"cusps,omitempty"`
	Age      int                  `json:"age"`
	House    int                  `json:"house"`
	Sign     int                  `json:"sign"`
	LordID   int                  `json:"lord_id"`
	YearFrom string               `json:"year_from"`
	YearTo   string               `json:"year_to"`
	Target   string               `json:"target_date"`
	AscSign  int                  `json:"asc_sign"`
	Sect     string               `json:"sect"`
	Months   []profectionMonthOut `json:"months"`
	Years    []profectionYearOut  `json:"years"`
	Cycle    []profectionYearOut  `json:"cycle"`
}

func handleProfections(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	gd, utcTime, off, err := resolveDerivedNatal(q, false)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	target, err := parseTargetDate(q.Get("target_date"))
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	years, _ := strconv.Atoi(strings.TrimSpace(q.Get("years")))
	hsys := strings.TrimSpace(q.Get("hsys"))
	if hsys == "" {
		hsys = "P"
	}
	cacheKey := generateCacheKey("profections", q)
	derivedCachedJSON(w, r, cacheKey, func() (any, error) {
		calc := astro.NewCalculator(GetEphePath())
		defer calc.Close()
		natal, nerr := calc.ComputeNatal(r.Context(), utcTime, gd.Latitude, gd.Longitude, hsys)
		if nerr != nil {
			return nil, nerr
		}
		if len(natal.Houses) != 12 {
			return nil, fmt.Errorf("для профекций нужна карта с домами (дом) — проверьте время и место рождения")
		}
		res, perr := calc.ComputeProfections(r.Context(), utcTime, gd.Latitude, gd.Longitude, hsys, target, years)
		if perr != nil {
			return nil, perr
		}
		nd := astro.ToNatalData(natal)
		data := profectionsData{
			Planets:  nd.Planets,
			Cusps:    nd.Cusps,
			Age:      res.Age,
			House:    res.House,
			Sign:     res.Sign,
			LordID:   res.Lord,
			YearFrom: isoUTC(res.YearFrom),
			YearTo:   isoUTC(res.YearTo),
			Target:   target.Format("2006-01-02"),
			AscSign:  res.AscSign,
			Sect:     res.Sect,
		}
		for _, m := range res.Months {
			data.Months = append(data.Months, profectionMonthOut{
				Index: m.Index, House: m.House, Sign: m.Sign, Lord: m.Lord,
				From: isoUTC(m.From), To: isoUTC(m.To),
			})
		}
		for _, y := range res.Years {
			data.Years = append(data.Years, profectionYearOut{
				Age: y.Age, House: y.House, Sign: y.Sign, Lord: y.Lord,
				From: isoUTC(y.From), To: isoUTC(y.To),
			})
		}
		for _, c := range res.Cycle {
			data.Cycle = append(data.Cycle, profectionYearOut{Age: c.Age, House: c.House, Sign: c.Sign, Lord: c.Lord})
		}
		return astro.NewEnvelope(astro.ProfectionsSchema, astro.NewProfectionsMeta(), geoFrom(gd, off), data), nil
	})
}

// ============================================================================
// /api/v1/progressions
// ============================================================================

type chartMini struct {
	Planets []astro.PlanetPoint `json:"planets"`
	Cusps   []float64           `json:"cusps,omitempty"`
}

type progressionsData struct {
	Natal             chartMini           `json:"natal"`
	Planets           []astro.PlanetPoint `json:"planets"`
	Cusps             []float64           `json:"cusps,omitempty"`
	Aspects           []astro.CrossAspect `json:"aspects"`
	Events            []astro.CrossEvent  `json:"events,omitempty"`
	TargetDate        string              `json:"target_date"`
	AgeYears          float64             `json:"age_years"`
	ProgressedTime    string              `json:"progressed_time"`
	ProgressedSunLon  float64             `json:"progressed_sun_lon"`
	ProgressedMoonLon float64             `json:"progressed_moon_lon"`
	SolarArc          float64             `json:"solar_arc"`
	MoonPhase         string              `json:"moon_phase"`
	MoonPhaseAngle    float64             `json:"moon_phase_angle"`
}

func handleProgressions(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	gd, utcTime, off, err := resolveDerivedNatal(q, false)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	target, err := parseTargetDate(q.Get("target_date"))
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	cfgs, err := derivedAspectConfigs(q, 1.0)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	hsys := strings.TrimSpace(q.Get("hsys"))
	if hsys == "" {
		hsys = "P"
	}
	start, end, evErr := parseOptionalRange(q)
	if evErr != nil {
		writeJSONError(w, http.StatusBadRequest, evErr.Error())
		return
	}
	progIDs, err := parsePlanetIDList(q.Get("planets"))
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	cacheKey := generateCacheKey("progressions", q)
	derivedCachedJSON(w, r, cacheKey, func() (any, error) {
		calc := astro.NewCalculator(GetEphePath())
		defer calc.Close()
		natal, nerr := calc.ComputeNatal(r.Context(), utcTime, gd.Latitude, gd.Longitude, hsys)
		if nerr != nil {
			return nil, nerr
		}
		res, perr := calc.ComputeProgressions(r.Context(), utcTime, target, gd.Latitude, gd.Longitude, hsys, cfgs)
		if perr != nil {
			return nil, perr
		}
		nd := astro.ToNatalData(natal)
		data := progressionsData{
			Natal:             chartMini{Planets: nd.Planets, Cusps: nd.Cusps},
			Planets:           toPlanetPoints(res.Planets),
			TargetDate:        target.Format("2006-01-02"),
			AgeYears:          math.Round(res.AgeYears*10000) / 10000,
			ProgressedTime:    isoUTC(res.ProgressedTime),
			ProgressedSunLon:  res.ProgressedSun,
			ProgressedMoonLon: res.ProgressedMoon,
			SolarArc:          math.Round(res.SolarArc*10000) / 10000,
			MoonPhase:         res.MoonPhase,
			MoonPhaseAngle:    math.Round(res.MoonPhaseAngle*100) / 100,
			Aspects:           res.Aspects,
		}
		if len(res.Houses) == 12 {
			for _, h := range res.Houses {
				data.Cusps = append(data.Cusps, h.Longitude)
			}
		}
		if !start.IsZero() && !end.IsZero() {
			ev, eerr := calc.ComputeProgressedEvents(r.Context(), utcTime, start, end, gd.Latitude, gd.Longitude, hsys, nil, progIDs, cfgs)
			if eerr != nil {
				return nil, eerr
			}
			if len(ev) > 150 {
				ev = ev[:150]
			}
			data.Events = ev
		}
		return astro.NewEnvelope(astro.ProgressionsSchema, astro.NewProgressionsMeta(), geoFrom(gd, off), data), nil
	})
}

func toPlanetPoints(ps []astro.Position) []astro.PlanetPoint {
	out := make([]astro.PlanetPoint, 0, len(ps))
	for _, p := range ps {
		out = append(out, astro.PlanetPoint{ID: p.ID, Longitude: p.Longitude, Speed: p.Speed})
	}
	return out
}

// parseOptionalRange — start/end из query (обе даты или ни одной).
func parseOptionalRange(q url.Values) (time.Time, time.Time, error) {
	s := strings.TrimSpace(q.Get("start"))
	e := strings.TrimSpace(q.Get("end"))
	if s == "" && e == "" {
		return time.Time{}, time.Time{}, nil
	}
	if s == "" || e == "" {
		return time.Time{}, time.Time{}, fmt.Errorf("для окна событий нужны обе даты start и end (YYYY-MM-DD)")
	}
	st, err := parseTargetDate(s)
	if err != nil {
		return time.Time{}, time.Time{}, fmt.Errorf("start: %w", err)
	}
	en, err := parseTargetDate(e)
	if err != nil {
		return time.Time{}, time.Time{}, fmt.Errorf("end: %w", err)
	}
	if !en.After(st) {
		return time.Time{}, time.Time{}, fmt.Errorf("end должен быть позже start")
	}
	return st, en, nil
}

// ============================================================================
// /api/v1/directions
// ============================================================================

type directionsData struct {
	Natal    chartMini           `json:"natal"`
	Planets  []astro.PlanetPoint `json:"planets"`
	Cusps    []float64           `json:"cusps,omitempty"`
	Aspects  []astro.CrossAspect `json:"aspects"`
	Events   []astro.CrossEvent  `json:"events,omitempty"`
	Key      string              `json:"key"`
	Arc      float64             `json:"arc"`
	AgeYears float64             `json:"age_years"`
	Target   string              `json:"target_date"`
}

func handleDirections(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	gd, utcTime, off, err := resolveDerivedNatal(q, false)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	target, err := parseTargetDate(q.Get("target_date"))
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	key := strings.ToLower(strings.TrimSpace(q.Get("key")))
	if key == "" {
		key = "solar_arc"
	}
	if key != "solar_arc" && key != "ptolemy" && key != "naibod" {
		writeJSONError(w, http.StatusBadRequest, "неизвестный ключ дирекций (доступно: solar_arc, ptolemy, naibod)")
		return
	}
	cfgs, err := derivedAspectConfigs(q, 1.0)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	hsys := strings.TrimSpace(q.Get("hsys"))
	if hsys == "" {
		hsys = "P"
	}
	start, end, evErr := parseOptionalRange(q)
	if evErr != nil {
		writeJSONError(w, http.StatusBadRequest, evErr.Error())
		return
	}
	dirIDs, err := parsePlanetIDList(q.Get("planets"))
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	cacheKey := generateCacheKey("directions", q)
	derivedCachedJSON(w, r, cacheKey, func() (any, error) {
		calc := astro.NewCalculator(GetEphePath())
		defer calc.Close()
		natal, nerr := calc.ComputeNatal(r.Context(), utcTime, gd.Latitude, gd.Longitude, hsys)
		if nerr != nil {
			return nil, nerr
		}
		res, derr := calc.ComputeDirections(r.Context(), utcTime, target, gd.Latitude, gd.Longitude, hsys, key, cfgs)
		if derr != nil {
			return nil, derr
		}
		nd := astro.ToNatalData(natal)
		data := directionsData{
			Natal:    chartMini{Planets: nd.Planets, Cusps: nd.Cusps},
			Planets:  toPlanetPoints(res.Planets),
			Cusps:    res.Cusps,
			Key:      res.Key,
			Arc:      math.Round(res.Arc*10000) / 10000,
			AgeYears: math.Round(res.AgeYears*10000) / 10000,
			Target:   target.Format("2006-01-02"),
			Aspects:  res.Aspects,
		}
		if !start.IsZero() && !end.IsZero() {
			ev, eerr := calc.ComputeDirectionEvents(r.Context(), utcTime, start, end, gd.Latitude, gd.Longitude, hsys, key, nil, dirIDs, cfgs)
			if eerr != nil {
				return nil, eerr
			}
			if len(ev) > 150 {
				ev = ev[:150]
			}
			data.Events = ev
		}
		return astro.NewEnvelope(astro.DirectionsSchema, astro.NewDirectionsMeta(), geoFrom(gd, off), data), nil
	})
}

// ============================================================================
// /api/v1/composite (композит и карта Дэвисона)
// ============================================================================

type compositeInput struct {
	gd  *interactive.GeoData
	utc time.Time
	off *float64
}

// resolveCompositeInputs — две карты по параметрам как в синастрии.
func resolveCompositeInputs(q url.Values) (*compositeInput, *compositeInput, error) {
	date1, date2 := strings.TrimSpace(q.Get("date1")), strings.TrimSpace(q.Get("date2"))
	time1, time2 := strings.TrimSpace(q.Get("time1")), strings.TrimSpace(q.Get("time2"))
	if date1 == "" || date2 == "" {
		return nil, nil, fmt.Errorf("нужны даты рождения обоих людей: date1 и date2")
	}
	if time1 == "" {
		time1 = "12:00"
	}
	if time2 == "" {
		time2 = "12:00"
	}
	off1, err := optionalUTCOffset(q, "utc_offset")
	if err != nil {
		return nil, nil, err
	}
	off2, err := optionalUTCOffset(q, "utc_offset2")
	if err != nil {
		return nil, nil, err
	}
	if off2 == nil {
		off2 = off1
	}
	city1, city2 := strings.TrimSpace(q.Get("city1")), strings.TrimSpace(q.Get("city2"))
	latVal, lonVal := strings.TrimSpace(q.Get("lat")), strings.TrimSpace(q.Get("lon"))
	lat2Val, lon2Val := strings.TrimSpace(q.Get("lat2")), strings.TrimSpace(q.Get("lon2"))
	var gd1, gd2 *interactive.GeoData
	var t1, t2 time.Time
	if city1 != "" || city2 != "" {
		// Один город без второго — ошибка, а не молчаливая подстановка Москвы.
		if city1 == "" || city2 == "" {
			return nil, nil, fmt.Errorf("нужны города обоих людей (city1 и city2) либо координаты (lat/lon и lat2/lon2)")
		}
		gd1, t1, err = resolveGeoAndTimeAt(city1, date1, time1, off1)
		if err != nil {
			return nil, nil, fmt.Errorf("первая карта: %w", err)
		}
		gd2, t2, err = resolveGeoAndTimeAt(city2, date2, time2, off2)
		if err != nil {
			return nil, nil, fmt.Errorf("вторая карта: %w", err)
		}
	} else {
		if latVal == "" || lonVal == "" {
			return nil, nil, fmt.Errorf("нужны города (city1, city2) или координаты (lat, lon)")
		}
		lat1, e1 := strconv.ParseFloat(latVal, 64)
		lon1, e2 := strconv.ParseFloat(lonVal, 64)
		if e1 != nil || e2 != nil {
			return nil, nil, fmt.Errorf("некорректные координаты первой карты")
		}
		latB, lonB := lat1, lon1
		if lat2Val != "" && lon2Val != "" {
			latB, e1 = strconv.ParseFloat(lat2Val, 64)
			lonB, e2 = strconv.ParseFloat(lon2Val, 64)
			if e1 != nil || e2 != nil {
				return nil, nil, fmt.Errorf("некорректные координаты второй карты")
			}
		}
		t1, err = time.Parse("2006-01-02 15:04", date1+" "+time1)
		if err != nil {
			return nil, nil, fmt.Errorf("некорректные дата/время первой карты")
		}
		t2, err = time.Parse("2006-01-02 15:04", date2+" "+time2)
		if err != nil {
			return nil, nil, fmt.Errorf("некорректные дата/время второй карты")
		}
		gd1 = &interactive.GeoData{City: requestPlace(q, "Coordinates Mode"), Latitude: lat1, Longitude: lon1, Timezone: "UTC"}
		gd2 = &interactive.GeoData{City: requestPlace(q, "Coordinates Mode"), Latitude: latB, Longitude: lonB, Timezone: "UTC"}
	}
	return &compositeInput{gd: gd1, utc: t1, off: off1}, &compositeInput{gd: gd2, utc: t2, off: off2}, nil
}

type compositeData struct {
	Method    string              `json:"method"`
	Planets   []astro.PlanetPoint `json:"planets"`
	Cusps     []float64           `json:"cusps,omitempty"`
	Aspects   []astro.Aspect      `json:"aspects,omitempty"`
	Balance   astro.Balance       `json:"balance"`
	Patterns  astro.PatternSet    `json:"patterns"`
	Moment    string              `json:"moment,omitempty"`
	Latitude  float64             `json:"latitude,omitempty"`
	Longitude float64             `json:"longitude,omitempty"`
}

func handleComposite(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	method := strings.ToLower(strings.TrimSpace(q.Get("method")))
	if method == "" {
		method = "composite"
	}
	if method != "composite" && method != "davison" {
		writeJSONError(w, http.StatusBadRequest, "method принимает только composite или davison")
		return
	}
	hsys := strings.TrimSpace(q.Get("hsys"))
	if hsys == "" {
		hsys = "P"
	}
	cfgs, err := derivedAspectConfigs(q, 6.0)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	in1, in2, err := resolveCompositeInputs(q)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	cacheKey := generateCacheKey("composite", q)
	derivedCachedJSON(w, r, cacheKey, func() (any, error) {
		calc := astro.NewCalculator(GetEphePath())
		defer calc.Close()
		ch1 := astro.ChartInput{Time: in1.utc, Lat: in1.gd.Latitude, Lon: in1.gd.Longitude}
		ch2 := astro.ChartInput{Time: in2.utc, Lat: in2.gd.Latitude, Lon: in2.gd.Longitude}
		var res *astro.CompositeResult
		var cerr error
		if method == "davison" {
			res, cerr = calc.ComputeDavison(r.Context(), ch1, ch2, hsys, cfgs)
		} else {
			res, cerr = calc.ComputeComposite(r.Context(), ch1, ch2, hsys, cfgs)
		}
		if cerr != nil {
			return nil, cerr
		}
		pp := toPlanetPoints(res.Planets)
		data := compositeData{
			Method:   method,
			Planets:  pp,
			Aspects:  res.Aspects,
			Balance:  astro.ComputeBalance(pp),
			Patterns: astro.DetectPatterns(pp),
		}
		for _, h := range res.Houses {
			data.Cusps = append(data.Cusps, h.Longitude)
		}
		if method == "davison" {
			data.Moment = isoUTC(res.Moment)
			data.Latitude = res.Lat
			data.Longitude = res.Lon
		}
		geo := geoInfoPair{Chart1: geoFrom(in1.gd, in1.off), Chart2: geoFrom(in2.gd, in2.off)}
		return astro.NewEnvelope(astro.CompositeSchema, astro.NewCompositeMeta(), geo, data), nil
	})
}

// ============================================================================
// /api/v1/midpoints
// ============================================================================

// parseFocusPoint — фокусная точка средних: код 0–9, 101 (Asc), 110 (MC),
// или имя (sun, moon, …, asc, mc).
func parseFocusPoint(s string) (int, error) {
	s = strings.ToLower(strings.TrimSpace(s))
	if s == "" {
		return 0, nil // по умолчанию Солнце
	}
	names := map[string]int{
		"sun": 0, "солнце": 0, "moon": 1, "луна": 1, "mercury": 2, "меркурий": 2,
		"venus": 3, "венера": 3, "mars": 4, "марс": 4, "jupiter": 5, "юпитер": 5,
		"saturn": 6, "сатурн": 6, "uranus": 7, "уран": 7, "neptune": 8, "нептун": 8,
		"pluto": 9, "плутон": 9, "asc": 101, "ascendant": 101, "асцендент": 101,
		"mc": 110, "зенит": 110,
	}
	if id, ok := names[s]; ok {
		return id, nil
	}
	if n, err := strconv.Atoi(s); err == nil && ((n >= 0 && n <= 9) || n == 101 || n == 110) {
		return n, nil
	}
	return 0, fmt.Errorf("неизвестная фокусная точка %q (код планеты 0–9, asc или mc)", s)
}

func handleMidpoints(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	gd, utcTime, off, err := resolveDerivedNatal(q, false)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	focusID, err := parseFocusPoint(q.Get("focus"))
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	orb := 1.5
	if s := strings.TrimSpace(q.Get("orb")); s != "" {
		v, verr := strconv.ParseFloat(s, 64)
		if verr != nil || v <= 0 || v > 10 {
			writeJSONError(w, http.StatusBadRequest, "орбис orb должен быть числом 0.1–10")
			return
		}
		orb = v
	}
	full := false
	switch strings.ToLower(strings.TrimSpace(q.Get("full"))) {
	case "1", "true", "yes", "on":
		full = true
	}
	hsys := strings.TrimSpace(q.Get("hsys"))
	if hsys == "" {
		hsys = "P"
	}
	cacheKey := generateCacheKey("midpoints", q)
	derivedCachedJSON(w, r, cacheKey, func() (any, error) {
		calc := astro.NewCalculator(GetEphePath())
		defer calc.Close()
		res, merr := calc.ComputeMidpoints(r.Context(), utcTime, gd.Latitude, gd.Longitude, hsys, focusID, orb, full)
		if merr != nil {
			return nil, merr
		}
		return astro.NewEnvelope(astro.MidpointsSchema, astro.NewMidpointsMeta(), geoFrom(gd, off), res), nil
	})
}

// ============================================================================
// Дополнительные астероиды по номеру: JPL Horizons / SBDB (с кэшем в памяти)
// ============================================================================

type asteroidElementCache struct {
	mu sync.Mutex
	m  map[int]astro.AsteroidElements
}

var asteroidElementsCache = asteroidElementCache{m: map[int]astro.AsteroidElements{}}

// resolveAsteroidElements — элементы астероида: встроенная таблица популярных
// или запрос к JPL Small-Body Database (кэш в памяти, не больше 300 номеров).
func resolveAsteroidElements(ctx context.Context, num int) (astro.AsteroidElements, error) {
	if a, ok := astro.BuiltinAsteroid(num); ok {
		return a, nil
	}
	asteroidElementsCache.mu.Lock()
	if a, ok := asteroidElementsCache.m[num]; ok {
		asteroidElementsCache.mu.Unlock()
		return a, nil
	}
	asteroidElementsCache.mu.Unlock()
	client := &http.Client{Timeout: 4 * time.Second}
	u := fmt.Sprintf("https://ssd-api.jpl.nasa.gov/sbdb.api?sstr=%d&full-prec=1", num)
	req, rerr := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if rerr != nil {
		return astro.AsteroidElements{}, fmt.Errorf("астероид %d: запрос к JPL SBDB: %v", num, rerr)
	}
	resp, err := client.Do(req)
	if err != nil {
		return astro.AsteroidElements{}, fmt.Errorf("астероид %d: нет связи с JPL SBDB (%v); доступны популярные: eros, psyche, sappho, eris, lilith, amor, diana, urania…", num, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return astro.AsteroidElements{}, fmt.Errorf("астероид %d не найден в JPL SBDB (HTTP %d)", num, resp.StatusCode)
	}
	var doc struct {
		Object struct {
			Fullname  string `json:"fullname"`
			Shortname string `json:"shortname"`
		} `json:"object"`
		Orbit struct {
			Epoch    float64 `json:"epoch"`
			Elements []struct {
				Name  string `json:"name"`
				Value string `json:"value"`
			} `json:"elements"`
		} `json:"orbit"`
	}
	if derr := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&doc); derr != nil {
		return astro.AsteroidElements{}, fmt.Errorf("астероид %d: некорректный ответ JPL SBDB", num)
	}
	el := map[string]float64{}
	for _, e := range doc.Orbit.Elements {
		if v, perr := strconv.ParseFloat(e.Value, 64); perr == nil {
			el[e.Name] = v
		}
	}
	for _, k := range []string{"e", "a", "i", "om", "w", "ma", "n"} {
		if _, ok := el[k]; !ok {
			return astro.AsteroidElements{}, fmt.Errorf("астероид %d: в ответе JPL SBDB нет элемента %s", num, k)
		}
	}
	if doc.Orbit.Epoch <= 0 {
		return astro.AsteroidElements{}, fmt.Errorf("астероид %d: в ответе JPL SBDB нет эпохи элементов", num)
	}
	name := strings.TrimSpace(doc.Object.Fullname)
	if name == "" {
		name = strings.TrimSpace(doc.Object.Shortname)
	}
	if name == "" {
		name = fmt.Sprintf("Asteroid %d", num)
	}
	a := astro.AsteroidElements{
		Number: num, Name: name, Epoch: doc.Orbit.Epoch,
		E: el["e"], A: el["a"], I: el["i"], Om: el["om"], W: el["w"], Ma: el["ma"], N: el["n"],
	}
	asteroidElementsCache.mu.Lock()
	if len(asteroidElementsCache.m) >= 300 {
		for k := range asteroidElementsCache.m {
			delete(asteroidElementsCache.m, k)
			if len(asteroidElementsCache.m) < 200 {
				break
			}
		}
	}
	asteroidElementsCache.m[num] = a
	asteroidElementsCache.mu.Unlock()
	return a, nil
}

// horizonsCache — кэш точных положений астероидов из JPL Horizons
// (ключ «номер|unix-секунда»). Ограничен, чтобы не расти бесконечно.
var horizonsCache = struct {
	sync.Mutex
	m map[string][2]float64
}{m: map[string][2]float64{}}

// resolveHorizonsAsteroid — точная геоцентрическая эклиптическая долгота и
// суточная скорость астероида на момент t из JPL Horizons API (QUANTITIES=31,
// эклиптика даты). При недоступности сети возвращает ok=false — вызывающий
// использует кеплеров приближённый расчёт.
func resolveHorizonsAsteroid(ctx context.Context, t time.Time, num int) (lon, speed float64, ok bool) {
	t = t.UTC().Truncate(time.Minute)
	key := fmt.Sprintf("%d|%d", num, t.Unix())
	horizonsCache.Lock()
	if v, found := horizonsCache.m[key]; found {
		horizonsCache.Unlock()
		return v[0], v[1], true
	}
	horizonsCache.Unlock()
	q := url.Values{}
	q.Set("format", "text")
	q.Set("COMMAND", fmt.Sprintf("'%d'", num))
	q.Set("OBJ_DATA", "NO")
	q.Set("MAKE_EPHEM", "YES")
	q.Set("EPHEM_TYPE", "OBSERVER")
	q.Set("CENTER", "'500@399'")
	q.Set("START_TIME", "'"+t.Format("2006-01-02 15:04")+"'")
	q.Set("STOP_TIME", "'"+t.Add(2*time.Minute).Format("2006-01-02 15:04")+"'")
	q.Set("STEP_SIZE", "'1 m'")
	q.Set("QUANTITIES", "'31'")
	client := &http.Client{Timeout: 4 * time.Second}
	req, rerr := http.NewRequestWithContext(ctx, http.MethodGet, "https://ssd.jpl.nasa.gov/api/horizons.api?"+q.Encode(), nil)
	if rerr != nil {
		return 0, 0, false
	}
	resp, err := client.Do(req)
	if err != nil {
		return 0, 0, false
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return 0, 0, false
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return 0, 0, false
	}
	s := string(body)
	a := strings.Index(s, "$$SOE")
	b := strings.Index(s, "$$EOE")
	if a < 0 || b < 0 || b <= a {
		return 0, 0, false
	}
	block := strings.TrimSpace(s[a+len("$$SOE") : b])
	lines := strings.Split(block, "\n")
	var lons []float64
	for _, ln := range lines {
		fields := strings.Fields(ln)
		if len(fields) < 4 {
			continue
		}
		v, perr := strconv.ParseFloat(fields[2], 64)
		if perr != nil {
			continue
		}
		lons = append(lons, v)
		if len(lons) >= 2 {
			break
		}
	}
	if len(lons) == 0 {
		return 0, 0, false
	}
	lon = astro.Norm360(lons[0])
	if len(lons) >= 2 {
		d := math.Mod(lons[1]-lons[0]+540, 360) - 180
		speed = d * 1440 // за 1 минуту → за сутки
	}
	horizonsCache.Lock()
	if len(horizonsCache.m) > 500 {
		for k := range horizonsCache.m {
			delete(horizonsCache.m, k)
			if len(horizonsCache.m) <= 250 {
				break
			}
		}
	}
	horizonsCache.m[key] = [2]float64{lon, speed}
	horizonsCache.Unlock()
	return lon, speed, true
}

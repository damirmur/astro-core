package main

// geo_search.go — поиск населённых пунктов с русскими подписями, регионом и
// страной.
//
// Основной источник — локальный индекс GeoNames v2 (города, русские имена,
// регион admin1, страна, координаты, IANA-таймзона): отвечает за миллисекунды
// и не зависит от сети. Nominatim — только фолбэк для запросов, которых нет в
// локальном индексе (например «город, область» или деревня <1000 жителей), и
// для обратного геокодера по координатам.
//
// Nominatim: не больше 1 запроса в секунду и обязательный User-Agent. Ответы
// кэшируем в памяти, чтобы подтверждение и повторный поиск не били по лимиту.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/damirmur/swisseph_build/pkg/interactive"
)

var (
	geoNominatimBase = "https://nominatim.openstreetmap.org"
	geoUserAgent     = "astro3d.ru geo confirm (support@astro3d.ru)"
	geoHTTP          = &http.Client{Timeout: 4 * time.Second}

	geoRateMu   sync.Mutex
	geoRateLast time.Time
	geoCacheMu  sync.Mutex
	geoCache    = map[string]geoCacheEntry{}

	// geoLocalSearchFn — локальный поиск по префиксу (GeoNames). Вынесен в
	// переменную, чтобы тесты могли подменять его без индекса.
	geoLocalSearchFn = geoLocalFromIndex

	// Короткий circuit breaker: если Nominatim не ответил/упал, 45 секунд
	// не ждём его снова, а сразу отдаём локальные подсказки.
	geoNetMu        sync.Mutex
	geoNetDownUntil time.Time
)

const (
	geoCacheTTL     = 24 * time.Hour
	geoCacheMax     = 500
	geoNominatimGap = time.Second
	// Поиск для автодополнения не должен ждать Nominatim дольше ~1.8 с:
	// пользователь печатает дальше, быстрее показать локальные подсказки.
	geoSearchTimeout  = 1800 * time.Millisecond
	geoReverseTimeout = 3500 * time.Millisecond
	geoNetCooldown    = 45 * time.Second
)

func geoNetRecentlyDown() bool {
	geoNetMu.Lock()
	defer geoNetMu.Unlock()
	return time.Now().Before(geoNetDownUntil)
}

func geoNetMarkDown() {
	geoNetMu.Lock()
	geoNetDownUntil = time.Now().Add(geoNetCooldown)
	geoNetMu.Unlock()
}

func geoNetMarkUp() {
	geoNetMu.Lock()
	geoNetDownUntil = time.Time{}
	geoNetMu.Unlock()
}

type geoCacheEntry struct {
	at     time.Time
	data   []map[string]any
	source string
}

// geoCandidate — один вариант выбора. City/Region/Country — для человека,
// DisplayName — полная строка Nominatim (для подсказки), Source — откуда взяли.
type geoCandidate struct {
	City        string  `json:"city"`
	Region      string  `json:"region,omitempty"`
	Country     string  `json:"country,omitempty"`
	CountryCode string  `json:"country_code,omitempty"`
	DisplayName string  `json:"display_name,omitempty"`
	Lat         float64 `json:"lat"`
	Lon         float64 `json:"lon"`
	Timezone    string  `json:"timezone,omitempty"`
	Source      string  `json:"source,omitempty"`
}

func init() {
	if v := strings.TrimRight(strings.TrimSpace(os.Getenv("NOMINATIM_URL")), "/"); v != "" {
		geoNominatimBase = v
	}
}

// GET /api/v1/geo/search?q=<город, регион, страна>&limit=5
// → {ok, query, candidates:[{city, region, country, lat, lon, ...}]}
func handleGeoSearch(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeJSONError(w, http.StatusMethodNotAllowed, "Метод не поддерживается")
		return
	}
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	if q == "" {
		writeJSONError(w, http.StatusBadRequest, "Не указан запрос (query q)")
		return
	}
	limit := 5
	if v, err := strconv.Atoi(r.URL.Query().Get("limit")); err == nil && v > 0 {
		limit = v
	}
	if limit > 10 {
		limit = 10
	}

	key := "search|" + strings.ToLower(q) + "|" + strconv.Itoa(limit)
	if items, src, ok := geoCacheGet(key); ok {
		resp := map[string]any{"ok": true, "query": q, "candidates": items, "cached": true}
		if src != "" {
			resp["source"] = src
		}
		writeGeoJSON(w, resp)
		return
	}

	// 1. Локальный индекс — основной путь: город, русские подписи, регион и
	// страна уже в индексе, сеть не нужна.
	local := geoLocalCandidates(q, limit)
	if len(local) > 0 {
		items := geoCandidatesToMaps(local)
		geoCachePut(key, items, "local")
		writeGeoJSON(w, map[string]any{"ok": true, "query": q, "candidates": items, "source": "local"})
		return
	}

	// 2. Локально не нашли (запрос «город, область», деревня вне дампа) —
	// спрашиваем Nominatim с коротким таймаутом и circuit breaker.
	var cands []geoCandidate
	var err error
	triedNet := false
	if geoNetRecentlyDown() {
		err = errNominatimCooldown
	} else {
		triedNet = true
		ctx, cancel := context.WithTimeout(r.Context(), geoSearchTimeout)
		cands, err = geoNominatimSearch(ctx, q, limit)
		cancel()
	}
	if err != nil {
		if triedNet && !errors.Is(err, errNominatimWait) && r.Context().Err() == nil {
			log.Printf("astro: geo/search %q: %v", q, err)
			geoNetMarkDown()
		}
		writeJSONError(w, http.StatusBadGateway, "Поиск населённых пунктов недоступен")
		return
	}
	geoNetMarkUp()
	if len(cands) == 0 {
		// Пустой результат для автодополнения — не ошибка: промежуточные
		// префиксы не должны давать 404 и тост в консоли. Кэшируем и пустой
		// ответ, чтобы не долбить Nominatim (1 req/s).
		items := []map[string]any{}
		geoCachePut(key, items, "")
		writeGeoJSON(w, map[string]any{"ok": true, "query": q, "candidates": items})
		return
	}
	items := geoCandidatesToMaps(cands)
	geoCachePut(key, items, "")
	writeGeoJSON(w, map[string]any{"ok": true, "query": q, "candidates": items})
}

// geoLocalFromIndex — быстрые локальные подсказки из GeoNames по префиксу:
// русское имя, регион и страна из индекса v2 (для v1 подписи будут пустыми).
func geoLocalFromIndex(q string, limit int) []geoCandidate {
	return geoLocalResultsToCandidates(interactive.LocalGeoSearch(q, limit))
}

// geoLocalResultsToCandidates превращает результаты локального индекса в
// кандидатов API: убирает дубли региона для городов федерального значения и
// собирает display_name.
func geoLocalResultsToCandidates(res []interactive.GeoSearchResult) []geoCandidate {
	if len(res) == 0 {
		return nil
	}
	out := make([]geoCandidate, 0, len(res))
	for _, x := range res {
		city := strings.TrimSpace(x.City)
		if city == "" {
			continue
		}
		region := strings.TrimSpace(x.Region)
		// «Москва, Москва, Россия» / «Санкт-Петербург, Санкт-Петербург, Россия»
		// не дублируем: для городов федерального значения регион совпадает.
		if strings.EqualFold(region, city) {
			region = ""
		}
		countryName := strings.TrimSpace(x.CountryName)
		displayParts := make([]string, 0, 3)
		for _, part := range []string{city, region, countryName} {
			if part != "" {
				displayParts = append(displayParts, part)
			}
		}
		out = append(out, geoCandidate{
			City: city, Region: region, Country: countryName,
			CountryCode: x.Country, DisplayName: strings.Join(displayParts, ", "),
			Lat: x.Latitude, Lon: x.Longitude, Timezone: x.Timezone, Source: "local",
		})
	}
	return out
}

// geoLocalCandidates — локальные подсказки (подменяемый поиск для тестов).
func geoLocalCandidates(q string, limit int) []geoCandidate {
	if geoLocalSearchFn == nil {
		return nil
	}
	res := geoLocalSearchFn(q, limit)
	if len(res) == 0 {
		return nil
	}
	out := make([]geoCandidate, 0, len(res))
	for _, x := range res {
		if strings.TrimSpace(x.City) != "" {
			out = append(out, x)
		}
	}
	return out
}

// GET /api/v1/geo/reverse?lat=..&lon=..
// → {ok, candidate:{city, region, country, lat, lon, ...}}
func handleGeoReverse(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeJSONError(w, http.StatusMethodNotAllowed, "Метод не поддерживается")
		return
	}
	lat, errLat := strconv.ParseFloat(strings.TrimSpace(r.URL.Query().Get("lat")), 64)
	lon, errLon := strconv.ParseFloat(strings.TrimSpace(r.URL.Query().Get("lon")), 64)
	if errLat != nil || errLon != nil || lat < -90 || lat > 90 || lon < -180 || lon > 180 {
		writeJSONError(w, http.StatusBadRequest, "Нужны корректные lat и lon")
		return
	}
	key := fmt.Sprintf("reverse|%.4f|%.4f", lat, lon)
	if items, _, ok := geoCacheGet(key); ok && len(items) > 0 {
		writeGeoJSON(w, map[string]any{"ok": true, "candidate": items[0], "cached": true})
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), geoReverseTimeout)
	cand, err := geoNominatimReverse(ctx, lat, lon)
	cancel()
	if err != nil {
		log.Printf("astro: geo/reverse %.4f,%.4f: %v", lat, lon, err)
		writeJSONError(w, http.StatusBadGateway, "Обратный геокодер недоступен")
		return
	}
	items := geoCandidatesToMaps([]geoCandidate{cand})
	geoCachePut(key, items, "")
	writeGeoJSON(w, map[string]any{"ok": true, "candidate": items[0]})
}

// geoNominatimSearch — поиск с addressdetails и русскими названиями.
// Ответ Nominatim jsonv2: display_name + address{...}; класса/типа может не быть,
// поэтому фильтруем по наличию населённого пункта в address.
var (
	errNominatimCooldown = errors.New("nominatim cooldown")
	errNominatimWait     = errors.New("nominatim rate wait")
)

func geoNominatimSearch(ctx context.Context, q string, limit int) ([]geoCandidate, error) {
	if err := geoNominatimWait(ctx); err != nil {
		return nil, fmt.Errorf("%w: %v", errNominatimWait, err)
	}
	u := geoNominatimBase + "/search?" + url.Values{
		"q":               {q},
		"format":          {"jsonv2"},
		"addressdetails":  {"1"},
		"limit":           {strconv.Itoa(limit)},
		"featuretype":     {"city"},
		"accept-language": {"ru"},
	}.Encode()
	var raw []struct {
		Lat         string         `json:"lat"`
		Lon         string         `json:"lon"`
		DisplayName string         `json:"display_name"`
		Address     map[string]any `json:"address"`
		Type        string         `json:"type"`
		Category    string         `json:"category"`
	}
	if err := geoNominatimGet(ctx, u, &raw); err != nil {
		return nil, err
	}
	out := make([]geoCandidate, 0, len(raw))
	seen := map[string]bool{}
	for _, it := range raw {
		lat, err1 := strconv.ParseFloat(it.Lat, 64)
		lon, err2 := strconv.ParseFloat(it.Lon, 64)
		if err1 != nil || err2 != nil {
			continue
		}
		// Только населённые пункты/административные границы, не POI и не улицы.
		if it.Category != "" && it.Category != "place" && it.Category != "boundary" {
			continue
		}
		if it.Type != "" && (it.Type == "house" || it.Type == "road" || it.Type == "shop" ||
			it.Type == "amenity" || it.Type == "building" || it.Type == "highway") {
			continue
		}
		addr := it.Address
		city := geoAddressCity(addr)
		if city == "" {
			// Улицы/домены без населённого пункта не предлагаем: карта
			// должна выбирать город, а не магазин.
			continue
		}
		region := geoFirst(addr, "state", "region", "county", "state_district")
		country := geoFirst(addr, "country")
		cc := strings.ToUpper(geoFirst(addr, "country_code"))
		key := strings.ToLower(city + "|" + region + "|" + country)
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, geoCandidate{
			City: city, Region: region, Country: country, CountryCode: cc,
			DisplayName: it.DisplayName, Lat: lat, Lon: lon, Source: "nominatim",
		})
		if len(out) >= limit {
			break
		}
	}
	return out, nil
}

func geoNominatimReverse(ctx context.Context, lat, lon float64) (geoCandidate, error) {
	if err := geoNominatimWait(ctx); err != nil {
		return geoCandidate{}, fmt.Errorf("%w: %v", errNominatimWait, err)
	}
	u := geoNominatimBase + "/reverse?" + url.Values{
		"lat":             {strconv.FormatFloat(lat, 'f', 6, 64)},
		"lon":             {strconv.FormatFloat(lon, 'f', 6, 64)},
		"format":          {"jsonv2"},
		"addressdetails":  {"1"},
		"zoom":            {"14"},
		"accept-language": {"ru"},
	}.Encode()
	var raw struct {
		Lat         string         `json:"lat"`
		Lon         string         `json:"lon"`
		DisplayName string         `json:"display_name"`
		Address     map[string]any `json:"address"`
	}
	if err := geoNominatimGet(ctx, u, &raw); err != nil {
		return geoCandidate{}, err
	}
	addr := raw.Address
	city := geoAddressCity(addr)
	if city == "" {
		city = raw.DisplayName
	}
	return geoCandidate{
		City: city, Region: geoFirst(addr, "state", "region", "county", "state_district"),
		Country: geoFirst(addr, "country"), CountryCode: strings.ToUpper(geoFirst(addr, "country_code")),
		DisplayName: raw.DisplayName, Lat: lat, Lon: lon, Source: "nominatim",
	}, nil
}

func geoNominatimWait(ctx context.Context) error {
	// Ждём свободный слот 1 req/s, не бронируя будущее заранее: отменённый
	// запрос не должен сдвигать очередь для следующих.
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		geoRateMu.Lock()
		now := time.Now()
		ready := geoRateLast.IsZero() || !now.Before(geoRateLast.Add(geoNominatimGap))
		if ready {
			geoRateLast = now
			geoRateMu.Unlock()
			return nil
		}
		wait := time.Until(geoRateLast.Add(geoNominatimGap))
		geoRateMu.Unlock()
		timer := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			timer.Stop()
			return ctx.Err()
		case <-timer.C:
		}
	}
}
func geoNominatimGet(ctx context.Context, u string, out any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", geoUserAgent)
	req.Header.Set("Accept", "application/json")
	resp, err := geoHTTP.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("nominatim HTTP %d", resp.StatusCode)
	}
	return json.NewDecoder(resp.Body).Decode(out)
}

func geoAddressCity(addr map[string]any) string {
	return geoFirst(addr, "city", "town", "village", "hamlet", "locality", "municipality")
}

func geoFirst(addr map[string]any, keys ...string) string {
	for _, k := range keys {
		if v, ok := addr[k]; ok {
			if s := strings.TrimSpace(fmt.Sprint(v)); s != "" && s != "<nil>" {
				return s
			}
		}
	}
	return ""
}

func geoCandidatesToMaps(cands []geoCandidate) []map[string]any {
	out := make([]map[string]any, 0, len(cands))
	for _, c := range cands {
		out = append(out, map[string]any{
			"city": c.City, "region": c.Region, "country": c.Country,
			"country_code": c.CountryCode, "display_name": c.DisplayName,
			"lat": c.Lat, "lon": c.Lon, "timezone": c.Timezone, "source": c.Source,
		})
	}
	return out
}

func geoCacheGet(key string) ([]map[string]any, string, bool) {
	geoCacheMu.Lock()
	defer geoCacheMu.Unlock()
	e, ok := geoCache[key]
	if !ok || time.Since(e.at) > geoCacheTTL {
		if ok {
			delete(geoCache, key)
		}
		return nil, "", false
	}
	return e.data, e.source, true
}

func geoCachePut(key string, data []map[string]any, source string) {
	geoCacheMu.Lock()
	defer geoCacheMu.Unlock()
	if len(geoCache) >= geoCacheMax {
		// Простейшая эвикция: удаляем самый старый по времени.
		var oldestKey string
		var oldest time.Time
		for k, e := range geoCache {
			if oldestKey == "" || e.at.Before(oldest) {
				oldestKey, oldest = k, e.at
			}
		}
		if oldestKey != "" {
			delete(geoCache, oldestKey)
		}
	}
	geoCache[key] = geoCacheEntry{at: time.Now(), data: data, source: source}
}

func writeGeoJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	if err := json.NewEncoder(w).Encode(v); err != nil {
		log.Printf("astro: geo json: %v", err)
	}
}

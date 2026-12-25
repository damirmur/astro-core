package main

// geo_timezone.go — часовой пояс точки на карте через TimeZoneDB.
//
// Ключ TimeZoneDB живёт только в env astro-core (TIMEZONEDB_API_KEY):
// клиенту он недоступен. Запрос приходит на тот же точный
// location = /api/v1/geo (отдельный /api/v1/geo/tz перехватил бы regex
// шлюза llm-1c): ?tz=1&lat=..&lon=..&time=<unix-секунды>.
//
// Ответ — прежний контракт клиентской Source.def.findTZByLngLat:
// {timezone, country, tzMin, city}. tzMin — в конвенции
// Date.getTimezoneOffset() (Москва UTC+3 → -180), как было у клиента.
//
// Кэш в памяти: ключ учитывает координаты, момент времени (DST и
// исторические даты) и адрес апстрима; TTL 24 ч, вытеснение по давности
// использования (LRU), как у geoCache.

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"math"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"
)

var geoTimeZoneDBBase = "https://api.timezonedb.com"

var geoTimeZoneTimeout = 3500 * time.Millisecond

const (
	geoTimeZoneCacheTTL = 24 * time.Hour
	geoTimeZoneCacheMax = 500
	// Unix-время в секундах до 3000 года: больше — считаем миллисекундами
	// (Date.getTime), в том числе для дат до 1970 года.
	geoTimeZoneMsThreshold = 32503680000
	geoTimeZoneMaxUnix     = 253402300799 // 9999-12-31T23:59:59Z
	// Текущее время (параметр time не передан) кэшируем бакетом 5 минут,
	// иначе ключ менялся бы каждую секунду и кэш не работал.
	geoTimeZoneNowBucket = int64(300)
)

type geoTimeZoneResult struct {
	Timezone string  `json:"timezone"`
	Country  string  `json:"country"`
	TzMin    float64 `json:"tzMin"`
	City     string  `json:"city"`
}

type geoTimeZoneCacheEntry struct {
	fetchedAt time.Time
	usedAt    time.Time // LRU: продлевается обращением, TTL — по fetchedAt
	val       geoTimeZoneResult
}

var (
	geoTimeZoneCacheMu sync.Mutex
	geoTimeZoneCache   = map[string]geoTimeZoneCacheEntry{}
)

// geoTimeZoneBaseURL — адрес TimeZoneDB; TIMEZONEDB_URL подменяет его
// в тестах (mock через env-URL) и не нужен в проде.
func geoTimeZoneBaseURL() string {
	if v := strings.TrimRight(strings.TrimSpace(os.Getenv("TIMEZONEDB_URL")), "/"); v != "" {
		return v
	}
	return strings.TrimRight(strings.TrimSpace(geoTimeZoneDBBase), "/")
}

func geoTimeZoneCacheGet(key string) (geoTimeZoneResult, bool) {
	geoTimeZoneCacheMu.Lock()
	defer geoTimeZoneCacheMu.Unlock()
	e, ok := geoTimeZoneCache[key]
	if !ok || time.Since(e.fetchedAt) > geoTimeZoneCacheTTL {
		if ok {
			delete(geoTimeZoneCache, key)
		}
		return geoTimeZoneResult{}, false
	}
	// LRU: обращение обновляет только usedAt, жёсткий TTL не продлевается.
	e.usedAt = time.Now()
	geoTimeZoneCache[key] = e
	return e.val, true
}

func geoTimeZoneCachePut(key string, val geoTimeZoneResult) {
	geoTimeZoneCacheMu.Lock()
	defer geoTimeZoneCacheMu.Unlock()
	if _, exists := geoTimeZoneCache[key]; !exists && len(geoTimeZoneCache) >= geoTimeZoneCacheMax {
		var oldestKey string
		var oldest time.Time
		for k, e := range geoTimeZoneCache {
			if oldestKey == "" || e.usedAt.Before(oldest) {
				oldestKey, oldest = k, e.usedAt
			}
		}
		if oldestKey != "" {
			delete(geoTimeZoneCache, oldestKey)
		}
	}
	now := time.Now()
	geoTimeZoneCache[key] = geoTimeZoneCacheEntry{fetchedAt: now, usedAt: now, val: val}
}

// parseGeoTimeZoneUnix — unix-время запроса в секундах. Понимает и
// миллисекунды (Date.getTime), чтобы клиент не привязывался к масштабу.
func parseGeoTimeZoneUnix(raw string, now time.Time) (int64, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return now.Unix(), nil
	}
	f, err := strconv.ParseFloat(raw, 64)
	if err != nil || math.IsNaN(f) || math.IsInf(f, 0) {
		return 0, fmt.Errorf("некорректное время")
	}
	abs := math.Abs(f)
	// Миллисекунды (Date.getTime, в том числе отрицательные для дат до 1970)
	// переводим в секунды, но отсекаем мусор за пределами 9999 года.
	if abs > geoTimeZoneMsThreshold {
		if abs > geoTimeZoneMaxUnix*1000 {
			return 0, fmt.Errorf("время вне диапазона")
		}
		f /= 1000
		abs /= 1000
	}
	if abs > geoTimeZoneMaxUnix {
		return 0, fmt.Errorf("время вне диапазона")
	}
	return int64(f), nil
}

// handleGeoTimeZone — GET /api/v1/geo?tz=1&lat=..&lon=..[&time=..].
// 400 — некорректные координаты/время, 502 — апстрим недоступен/ошибка,
// 503 — не задан TIMEZONEDB_API_KEY.
func handleGeoTimeZone(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeJSONError(w, http.StatusMethodNotAllowed, "Метод не поддерживается")
		return
	}
	q := r.URL.Query()
	lat, errLat := strconv.ParseFloat(strings.TrimSpace(q.Get("lat")), 64)
	lon, errLon := strconv.ParseFloat(strings.TrimSpace(q.Get("lon")), 64)
	if errLat != nil || errLon != nil ||
		math.IsNaN(lat) || math.IsNaN(lon) || math.IsInf(lat, 0) || math.IsInf(lon, 0) ||
		lat < -90 || lat > 90 || lon < -180 || lon > 180 {
		writeJSONError(w, http.StatusBadRequest, "Нужны корректные lat и lon")
		return
	}
	rawTime := strings.TrimSpace(q.Get("time"))
	ts, err := parseGeoTimeZoneUnix(rawTime, time.Now())
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, "Нужно корректное время (unix-секунды)")
		return
	}
	apiKey := strings.TrimSpace(os.Getenv("TIMEZONEDB_API_KEY"))
	if apiKey == "" {
		writeJSONError(w, http.StatusServiceUnavailable, "Часовые пояса не настроены")
		return
	}

	cacheTS := ts
	if rawTime == "" {
		// floor к началу 5-минутного бакета (корректно и для отрицательных).
		cacheTS = ts - ((ts%geoTimeZoneNowBucket)+geoTimeZoneNowBucket)%geoTimeZoneNowBucket
	}
	base := geoTimeZoneBaseURL()
	key := fmt.Sprintf("tz|%s|%.6f|%.6f|%d", base, lat, lon, cacheTS)
	if res, ok := geoTimeZoneCacheGet(key); ok {
		writeGeoJSON(w, res)
		return
	}

	res, err := fetchGeoTimeZone(r.Context(), base, apiKey, lat, lon, ts)
	if err != nil {
		// Ключ и URL апстрима в лог не попадают.
		log.Printf("astro: geo tz %.6f,%.6f @%d: %v", lat, lon, ts, err)
		writeJSONError(w, http.StatusBadGateway, "Сервис часовых поясов недоступен")
		return
	}
	geoTimeZoneCachePut(key, res)
	writeGeoJSON(w, res)
}

// geoRedactKey вычищает ключ из текста ошибки: url.Error печатает полный
// URL вместе с query, и ключ иначе попал бы в лог.
func geoRedactKey(msg, apiKey string) string {
	if apiKey == "" {
		return msg
	}
	msg = strings.ReplaceAll(msg, apiKey, "***")
	if esc := url.QueryEscape(apiKey); esc != apiKey {
		msg = strings.ReplaceAll(msg, esc, "***")
	}
	return msg
}

func fetchGeoTimeZone(parent context.Context, base, apiKey string, lat, lon float64, ts int64) (geoTimeZoneResult, error) {
	ctx, cancel := context.WithTimeout(parent, geoTimeZoneTimeout)
	defer cancel()

	u := base + "/v2.1/get-time-zone?" + url.Values{
		"key":    {apiKey},
		"format": {"json"},
		"by":     {"position"},
		"lat":    {strconv.FormatFloat(lat, 'f', 6, 64)},
		"lng":    {strconv.FormatFloat(lon, 'f', 6, 64)},
		"time":   {strconv.FormatInt(ts, 10)},
	}.Encode()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return geoTimeZoneResult{}, fmt.Errorf("запрос: %s", geoRedactKey(err.Error(), apiKey))
	}
	req.Header.Set("Accept", "application/json")
	resp, err := geoHTTP.Do(req)
	if err != nil {
		return geoTimeZoneResult{}, fmt.Errorf("сеть: %s", geoRedactKey(err.Error(), apiKey))
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		return geoTimeZoneResult{}, fmt.Errorf("timezonedb HTTP %d", resp.StatusCode)
	}
	var raw struct {
		Status      string  `json:"status"`
		Message     string  `json:"message"`
		ZoneName    string  `json:"zoneName"`
		CountryCode string  `json:"countryCode"`
		GmtOffset   float64 `json:"gmtOffset"`
		CityName    string  `json:"cityName"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&raw); err != nil {
		return geoTimeZoneResult{}, fmt.Errorf("JSON апстрима: %w", err)
	}
	if !strings.EqualFold(strings.TrimSpace(raw.Status), "OK") {
		msg := strings.TrimSpace(raw.Message)
		if len(msg) > 200 {
			msg = msg[:200]
		}
		return geoTimeZoneResult{}, fmt.Errorf("timezonedb status %q: %s", raw.Status, msg)
	}
	if strings.TrimSpace(raw.ZoneName) == "" {
		return geoTimeZoneResult{}, fmt.Errorf("timezonedb: пустая таймзона")
	}
	return geoTimeZoneResult{
		Timezone: raw.ZoneName,
		Country:  raw.CountryCode,
		TzMin:    -raw.GmtOffset / 60,
		City:     raw.CityName,
	}, nil
}

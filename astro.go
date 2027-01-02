package main

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"log"
	"math"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/damirmur/swisseph_build/pkg/astro"
	"github.com/damirmur/swisseph_build/pkg/interactive"
)

// Длительность кэша астро-ответов (как в монолите).
const CacheDuration = 24 * time.Hour

// Пределы кэша. Ключ зависит только от значимых параметров (см. cacheParams),
// но даже при этом поток уникальных запросов не должен съедать память:
// на 1 ГБ RAM кэш ограничен по числу записей и по объёму.
const (
	cacheMaxEntries = 4000
	cacheMaxBytes   = 64 << 20 // 64 МБ
)

// Структура для кэширования ответов в памяти
type CacheEntry struct {
	Response   []byte
	Expiration time.Time
}

type MemoryCache struct {
	mu         sync.RWMutex
	items      map[string]CacheEntry
	maxEntries int
	maxBytes   int64
	bytes      int64
}

func newMemoryCache(maxEntries int, maxBytes int64) *MemoryCache {
	return &MemoryCache{
		items:      make(map[string]CacheEntry),
		maxEntries: maxEntries,
		maxBytes:   maxBytes,
	}
}

func NewMemoryCache() *MemoryCache {
	cache := newMemoryCache(cacheMaxEntries, cacheMaxBytes)
	go cache.startCleanupTimer()
	return cache
}

func (c *MemoryCache) Get(key string) ([]byte, bool) {
	c.mu.RLock()
	defer c.mu.RUnlock()
	item, found := c.items[key]
	if !found {
		return nil, false
	}
	if time.Now().After(item.Expiration) {
		return nil, false
	}
	return item.Response, true
}

func (c *MemoryCache) Set(key string, response []byte, duration time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if old, ok := c.items[key]; ok {
		c.bytes -= int64(len(old.Response))
	}
	c.items[key] = CacheEntry{
		Response:   response,
		Expiration: time.Now().Add(duration),
	}
	c.bytes += int64(len(response))
	c.evictLocked()
}

// evictLocked удаляет просроченное, затем самые старые записи, пока кэш
// не вернётся в пределы. Вызывается под Lock.
func (c *MemoryCache) evictLocked() {
	if len(c.items) <= c.maxEntries && c.bytes <= c.maxBytes {
		return
	}
	now := time.Now()
	for k, v := range c.items {
		if now.After(v.Expiration) {
			c.bytes -= int64(len(v.Response))
			delete(c.items, k)
		}
	}
	if len(c.items) <= c.maxEntries && c.bytes <= c.maxBytes {
		return
	}
	// Оставляем 90 % от лимитов: иначе следующая вставка снова упрётся в край.
	targetEntries := c.maxEntries * 9 / 10
	if targetEntries < 1 {
		targetEntries = 1
	}
	targetBytes := c.maxBytes * 9 / 10
	type pair struct {
		key string
		exp time.Time
	}
	all := make([]pair, 0, len(c.items))
	for k, v := range c.items {
		all = append(all, pair{k, v.Expiration})
	}
	sort.Slice(all, func(i, j int) bool { return all[i].exp.Before(all[j].exp) })
	for _, p := range all {
		if len(c.items) <= targetEntries && c.bytes <= targetBytes {
			break
		}
		if v, ok := c.items[p.key]; ok {
			c.bytes -= int64(len(v.Response))
			delete(c.items, p.key)
		}
	}
}

func (c *MemoryCache) startCleanupTimer() {
	ticker := time.NewTicker(1 * time.Hour)
	for range ticker.C {
		c.mu.Lock()
		now := time.Now()
		for k, v := range c.items {
			if now.After(v.Expiration) {
				c.bytes -= int64(len(v.Response))
				delete(c.items, k)
			}
		}
		c.mu.Unlock()
		timerReport("astro_cache_cleanup", true, "просроченные записи удалены")
	}
}

// Глобальный кэш
var cache = NewMemoryCache()

// cacheParams — параметры, которые действительно влияют на ответ каждой ручки.
// Всё остальное (случайный &x=, utm-метки) в ключ не попадает: иначе один и тот
// же расчёт с уникальным мусором в query каждый раз промахивается и оседает
// в кэше до истечения TTL.
var cacheParams = map[string]map[string]bool{
	"natal":          setOf("city", "date", "time", "hsys", "lat", "lon", "houses", "max_orb", "orbs", "house_orbs", "pattern_orbs", "planets", "aspects", "house_points", "utc_offset"),
	"synastry":       setOf("city1", "date1", "time1", "city2", "date2", "time2", "lat", "lon", "hsys", "houses", "max_orb", "orbs", "house_orbs", "pattern_orbs", "planets", "aspects", "house_points", "utc_offset", "utc_offset2"),
	"period":         setOf("start", "end", "step", "flag", "city", "houses", "max_orb", "orbs", "planets", "aspects", "utc_offset"),
	"period-series":  setOf("start", "end", "step", "flag", "city", "houses", "max_orb", "orbs", "planets", "aspects", "utc_offset"),
	"natal-period":   setOf("date", "time", "hsys", "city", "lat", "lon", "houses", "start", "end", "step", "max_orb", "orbs", "pattern_orbs", "planets", "aspects", "house_points", "utc_offset", "period_utc_offset"),
	"returns":        setOf("city", "date", "time", "hsys", "lat", "lon", "ref_date", "ref_time", "ref_city", "ref_lat", "ref_lon", "utc_offset", "ref_utc_offset"),
	"calendar":       setOf("year", "month", "city", "sign", "start", "end", "event_types", "max_orb", "orbs", "planets", "aspects", "utc_offset"),
	"translate":      setOf("q", "tl", "sl"),
	"asc-candidates": setOf("city", "date", "lat", "lon", "utc_offset", "hsys", "step", "place"),
	"points":         setOf("city", "date", "time", "hsys", "lat", "lon", "houses", "max_orb", "orbs", "house_orbs", "pattern_orbs", "aspects", "house_points", "utc_offset", "bodies"),
	"profections":    setOf("city", "date", "time", "hsys", "lat", "lon", "utc_offset", "target_date", "years"),
	"progressions":   setOf("city", "date", "time", "hsys", "lat", "lon", "utc_offset", "target_date", "start", "end", "planets", "aspects", "max_orb", "orbs"),
	"directions":     setOf("city", "date", "time", "hsys", "lat", "lon", "utc_offset", "target_date", "start", "end", "planets", "aspects", "max_orb", "orbs", "key"),
	"composite":      setOf("city1", "date1", "time1", "city2", "date2", "time2", "lat", "lon", "lat2", "lon2", "hsys", "method", "max_orb", "orbs", "aspects", "utc_offset", "utc_offset2"),
	"midpoints":      setOf("city", "date", "time", "hsys", "lat", "lon", "utc_offset", "focus", "orb", "full"),
}

func setOf(keys ...string) map[string]bool {
	m := make(map[string]bool, len(keys))
	for _, k := range keys {
		m[k] = true
	}
	return m
}

// requestPlace — подпись места для координатного режима (релокация). Время
// в этом режиме по-прежнему трактуется как UTC, а lat/lon задают дома; place
// нужен только чтобы geo.city не был «Coordinates Mode» и ИИ-промпты не
// теряли город проживания. В ключ кэша не входит (cacheParams).
func requestPlace(q url.Values, fallback string) string {
	p := strings.TrimSpace(q.Get("place"))
	if p == "" {
		return fallback
	}
	// Подпись приходит из браузера: ограничиваем длину, чтобы не раздувать
	// ответ и не давать километровые строки в промптах.
	if r := []rune(p); len(r) > 80 {
		p = string(r[:80])
	}
	return p
}

// Вспомогательная функция для генерации ключа кэша
func generateCacheKey(prefix string, params url.Values) string {
	filtered := url.Values{}
	if allowed := cacheParams[prefix]; allowed != nil {
		for k, v := range params {
			if allowed[k] {
				filtered[k] = v
			}
		}
	} else {
		filtered = params
	}
	hash := sha256.Sum256([]byte(prefix + "?" + filtered.Encode()))
	return fmt.Sprintf("%x", hash)
}

// GetExecutableDir возвращает абсолютный путь к папке, где лежит исполняемый файл
func GetExecutableDir() string {
	exePath, err := os.Executable()
	if err != nil {
		log.Printf("Ошибка получения пути процесса: %v, используем текущую директорию", err)
		return "."
	}
	return filepath.Dir(exePath)
}

// GetEphePath возвращает путь к папке ephe с поддержкой различных сред выполнения
func GetEphePath() string {
	// 1. Проверяем переменную окружения EPHE_PATH
	if envPath := os.Getenv("EPHE_PATH"); envPath != "" {
		if _, err := os.Stat(envPath); err == nil {
			return envPath
		}
	}

	// 2. Проверяем путь относительно исполняемого файла (для продакшна)
	if exePath, err := os.Executable(); err == nil {
		path := filepath.Join(filepath.Dir(exePath), "ephe")
		if _, err := os.Stat(path); err == nil {
			return path
		}
	}

	// 3. Проверяем путь относительно текущей рабочей директории (для go run и локальной разработки)
	if _, err := os.Stat("ephe"); err == nil {
		return "ephe"
	}

	// Дефолтный фолбек
	return "ephe"
}

// Парсинг конфигурации фильтров из URL-запроса
// parseLocalTime разбирает момент времени из query-параметра. Для форматов со
// часовым поясом возвращает абсолютное время, приведённое к loc; для форматов без
// зоны трактует показания часов как локальные для loc.
func parseLocalTime(s string, loc *time.Location) (time.Time, error) {
	layouts := []string{
		"2006-01-02T15:04:05Z07:00",
		"2006-01-02T15:04Z07:00",
		"2006-01-02T15:04",
		"2006-01-02",
	}
	for _, l := range layouts {
		if t, err := time.Parse(l, s); err == nil {
			if l == "2006-01-02T15:04" || l == "2006-01-02" {
				return time.Date(t.Year(), t.Month(), t.Day(), t.Hour(), t.Minute(), 0, 0, loc), nil
			}
			return t.In(loc), nil
		}
	}
	return time.Time{}, fmt.Errorf("неизвестный формат времени: %s", s)
}

func parseFilterConfig(q url.Values) astro.FilterConfig {
	cfg := astro.FilterConfig{}

	// 1. Фильтр по точности (орбису)
	if maxOrbStr := q.Get("max_orb"); maxOrbStr != "" {
		if val, err := strconv.ParseFloat(maxOrbStr, 64); err == nil {
			cfg.MaxOrb = &val
		}
	}

	// 2. Фильтр по планетам (Sun,Moon,Mars или 0,1,4)
	if planetsStr := q.Get("planets"); planetsStr != "" {
		cfg.Planets = make(map[string]bool)
		for _, p := range strings.Split(planetsStr, ",") {
			p = strings.TrimSpace(p)
			if p != "" {
				cfg.Planets[p] = true
			}
		}
	}

	// 3. Фильтр по типам аспектов. Фронтенд и API передают углы
	// (0,60,90...), а ApplyFilter сравнивает английские имена (Trine...),
	// поэтому принимаем оба вида и нормализуем к имени.
	if aspectsStr := q.Get("aspects"); aspectsStr != "" {
		cfg.AspectTypes = make(map[string]bool)
		for _, a := range strings.Split(aspectsStr, ",") {
			a = strings.TrimSpace(a)
			if a == "" {
				continue
			}
			cfg.AspectTypes[a] = true
			if v, err := strconv.ParseFloat(a, 64); err == nil {
				if name := astro.AspectNameForAngle(v); name != "" {
					cfg.AspectTypes[name] = true
				}
			}
		}
	}

	// 4. Фильтр по типам событий (lunD,noC,chS,exA)
	if eventTypesStr := q.Get("event_types"); eventTypesStr != "" {
		cfg.EventTypes = make(map[string]bool)
		for _, e := range strings.Split(eventTypesStr, ",") {
			e = strings.TrimSpace(e)
			if e != "" {
				cfg.EventTypes[e] = true
			}
		}
	}

	return cfg
}

// Вспомогательная структура для возврата метаданных
type ResponseMeta struct {
	City               string  `json:"city,omitempty"`
	Latitude           float64 `json:"lat"`
	Longitude          float64 `json:"lon"`
	Timezone           string  `json:"timezone,omitempty"`
	UTCOffset          float64 `json:"utc_offset"`
	CalculationTimeUTC string  `json:"calculation_time_utc"`
	City2              string  `json:"city2,omitempty"`
	Latitude2          float64 `json:"lat2,omitempty"`
	Longitude2         float64 `json:"lon2,omitempty"`
	Timezone2          string  `json:"timezone2,omitempty"`
	UTCOffset2         float64 `json:"utc_offset2,omitempty"`
	CalculationTimeB   string  `json:"calculation_time_b,omitempty"`
	// Ручное смещение UTC вместо пояса города: подпись пояса — UTC±N,
	// фактический пояс города — в city_timezone (см. tz_override.go).
	CityTimezone string `json:"city_timezone,omitempty"`
	TZOverride   bool   `json:"tz_override,omitempty"`
}

type APIResponse struct {
	Meta    ResponseMeta          `json:"meta"`
	Planets []astro.Position      `json:"planets,omitempty"`
	Houses  []astro.House         `json:"houses,omitempty"`
	Aspects []astro.Aspect        `json:"aspects,omitempty"`
	Events  []astro.CalendarEvent `json:"events,omitempty"`
	Slices  []astro.TimeSlice     `json:"slices,omitempty"`
}

// CalendarAPIResponse — самоописываемая огибающая /api/v1/calendar.
// meta содержит словари и описание структуры (источник типов), data — готовые события.
type CalendarAPIResponse struct {
	Schema  string               `json:"schema"`
	Meta    astro.Meta           `json:"meta"`
	Geo     ResponseMeta         `json:"geo,omitempty"`
	AscSign *int                 `json:"asc_sign,omitempty"`
	Data    []astro.CompactEvent `json:"data"`
}

// geoCityVariants — варианты запроса к геокодеру для строки «город + регион».
// Локальный индекс GeoNames хранит только название пункта, поэтому
// «Большой Камень Приморский край» точным именем не находится. Для запросов
// с областью/краем/районом сначала пробуем короткие варианты («Большой
// Камень»), потом полную строку: иначе геокодер уходит в сеть на 10 секунд.
// Обычные названия («Москва», «Нижний Новгород») идут полной строкой первой.
func geoCityVariants(city string) []string {
	city = strings.TrimSpace(city)
	if city == "" {
		return nil
	}
	seen := map[string]bool{}
	add := func(dst *[]string, s string) {
		s = strings.TrimSpace(strings.Trim(s, ",;"))
		if s == "" {
			return
		}
		key := strings.ToLower(s)
		if seen[key] {
			return
		}
		seen[key] = true
		*dst = append(*dst, s)
	}

	// fallback — короткие варианты: часть до запятой, затем «город» без
	// региона, затем срезаем хвостовые слова (не больше трёх).
	var fallback []string
	if i := strings.IndexAny(city, ",;"); i > 0 {
		add(&fallback, city[:i])
	}
	if stripped, ok := geoStripRegion(city); ok {
		add(&fallback, stripped)
	}
	parts := strings.Fields(city)
	for n := 2; n < len(parts) && len(parts)-n <= 3; n++ {
		add(&fallback, strings.Join(parts[:n], " "))
	}
	hasRegion := strings.ContainsAny(city, ",;")
	if !hasRegion {
		_, hasRegion = geoStripRegion(city)
	}

	var out []string
	if hasRegion {
		out = append(out, fallback...)
		add(&out, city)
		if len(out) == 0 {
			add(&out, city)
		}
		return out
	}
	add(&out, city)
	for _, v := range fallback {
		add(&out, v)
	}
	return out
}

// geoStripRegion отрезает хвост «<регион> <область/край/…>». Если перед
// региональным словом стоит прилагательное («Приморский край», «Воронежской
// области»), срезаем и его: иначе остаётся «Большой Камень Приморский» —
// такого пункта в индексе нет. Город из одного слова не трогаем.
func geoStripRegion(city string) (string, bool) {
	parts := strings.Fields(strings.TrimSpace(city))
	if len(parts) < 2 {
		return "", false
	}
	regionNouns := map[string]bool{
		"область": true, "области": true, "обл.": true, "обл": true,
		"край": true, "края": true, "крае": true,
		"республика": true, "республики": true, "респ.": true, "респ": true,
		"район": true, "района": true, "р-н": true,
		"округ": true, "округа": true, "ао": true,
	}
	last := strings.ToLower(parts[len(parts)-1])
	if !regionNouns[last] {
		return "", false
	}
	n := len(parts) - 1
	if n > 1 && geoRegionAdjective(parts[n-1]) {
		n--
	}
	if n < 1 {
		return "", false
	}
	return strings.Join(parts[:n], " "), true
}

// geoRegionAdjective — грубая проверка прилагательного региона по окончанию.
// Точная морфология здесь не нужна: список слов перед «область/край» короткий
// и почти всегда заканчивается на -ий/-ый/-ой/-ая/-яя.
func geoRegionAdjective(s string) bool {
	s = strings.ToLower(strings.TrimSpace(s))
	for _, suf := range []string{"ий", "ый", "ой", "ая", "яя", "ое", "ее", "ская", "цкая", "ской", "цкой"} {
		if strings.HasSuffix(s, suf) {
			return true
		}
	}
	return false
}

// Функция для получения геоданных и автоматического перевода локального времени в UTC
func resolveGeoAndTime(city string, dateStr string, timeStr string) (*interactive.GeoData, time.Time, error) {
	// Если город не передан, то считаем по дефолту UTC+0 и координаты Москвы
	if city == "" {
		t, err := time.Parse("2006-01-02 15:04", dateStr+" "+timeStr)
		if err != nil {
			return nil, time.Time{}, err
		}
		return &interactive.GeoData{
			City:      "UTC Mode",
			Latitude:  55.7558,
			Longitude: 37.6173,
			Timezone:  "UTC",
			UTCOffset: 0,
		}, t, nil
	}

	// Получаем геоданные: «город + регион» пробуем в нескольких вариантах,
	// чтобы локальный индекс находил пункт без сети. Ошибку отдаём последнюю —
	// по ней видно, что именно не нашлось.
	var gd *interactive.GeoData
	var err error
	for _, variant := range geoCityVariants(city) {
		gd, err = interactive.GetGeoData(&interactive.UserInput{
			City: variant,
			Date: dateStr,
			Time: timeStr,
		})
		if err == nil && gd != nil {
			break
		}
	}
	if err != nil || gd == nil {
		if err == nil {
			err = fmt.Errorf("населенный пункт %q не найден", city)
		}
		return nil, time.Time{}, err
	}

	// Парсим локальное время
	locTime, err := time.Parse("2006-01-02 15:04", dateStr+" "+timeStr)
	if err != nil {
		return nil, time.Time{}, err
	}

	// Переводим в UTC
	utcTime := locTime.Add(time.Duration(-gd.UTCOffset) * time.Hour)
	return gd, utcTime, nil
}

// --- Ответ без домов (космограмма, ?houses=none) ---------------------------
//
// Космограмма — карта с неизвестным временем рождения: дома, Asc и MC
// не рассчитываются и не отдаются вовсе (никаких "cusps": null и номеров
// домов у транзитов). Планеты и аспекты не меняются: система домов на них
// не влияет.

type natalDataNoHouses struct {
	Planets  []astro.PlanetPoint `json:"planets"`
	Aspects  []astro.Aspect      `json:"aspects,omitempty"`
	Balance  astro.Balance       `json:"balance"`
	Patterns astro.PatternSet    `json:"patterns"`
}

type synastryDataNoHouses struct {
	Chart1  natalDataNoHouses `json:"chart1"`
	Chart2  natalDataNoHouses `json:"chart2"`
	Aspects []astro.Aspect    `json:"aspects"`
}

type transitPointNoHouses struct {
	Longitude float64
	Speed     float64
}

// MarshalJSON — компактная форма [longitude, speed] без номера дома.
func (p transitPointNoHouses) MarshalJSON() ([]byte, error) {
	return json.Marshal([]float64{p.Longitude, p.Speed})
}

type transitSeriesNoHouses struct {
	Date    []string                          `json:"date"`
	Planets map[string][]transitPointNoHouses `json:"planets"`
}

type natalPeriodDataNoHouses struct {
	Natal    natalDataNoHouses          `json:"natal"`
	Transits transitSeriesNoHouses      `json:"transits"`
	Aspects  []astro.TransitAspectEvent `json:"aspects"`
}

// parseHousesMode — режим ответа по домам: пусто/full — обычный, none —
// космограмма. Неизвестное значение — ошибка (а не тихая подмена).
func parseHousesMode(q url.Values) (bool, error) {
	switch v := strings.TrimSpace(q.Get("houses")); v {
	case "", "full":
		return false, nil
	case "none":
		return true, nil
	default:
		return false, fmt.Errorf("parameter 'houses' accepts only 'none' (got %q)", v)
	}
}

// natalPayload — data натала: обычная карта либо без домов.
func natalPayload(res *astro.AstroResult, housesNone bool, patternOrbs map[float64]float64) any {
	d := astro.ToNatalData(res)
	if len(patternOrbs) > 0 {
		d.Patterns = astro.DetectPatternsWithOrbs(d.Planets, patternOrbs)
	}
	if housesNone {
		return natalDataNoHouses{Planets: d.Planets, Aspects: d.Aspects, Balance: d.Balance, Patterns: d.Patterns}
	}
	return d
}

// synastryPayload — data синастрии: обычные карты либо без домов.
func synastryPayload(res *astro.AstroResult, housesNone bool, patternOrbs map[float64]float64) any {
	d := astro.ToSynastryData(res)
	if len(patternOrbs) > 0 {
		d.Chart1.Patterns = astro.DetectPatternsWithOrbs(d.Chart1.Planets, patternOrbs)
		d.Chart2.Patterns = astro.DetectPatternsWithOrbs(d.Chart2.Planets, patternOrbs)
	}
	if !housesNone {
		return d
	}
	return synastryDataNoHouses{
		Chart1:  natalDataNoHouses{Planets: d.Chart1.Planets, Aspects: d.Chart1.Aspects, Balance: d.Chart1.Balance, Patterns: d.Chart1.Patterns},
		Chart2:  natalDataNoHouses{Planets: d.Chart2.Planets, Aspects: d.Chart2.Aspects, Balance: d.Chart2.Balance, Patterns: d.Chart2.Patterns},
		Aspects: d.Aspects,
	}
}

// natalPeriodWithoutHouses — тот же ответ natal-period, но без куспидов
// натала и без номера дома в рядах транзитов.
func natalPeriodWithoutHouses(res *astro.NatalPeriodData) natalPeriodDataNoHouses {
	out := natalPeriodDataNoHouses{
		Natal:   natalDataNoHouses{Planets: res.Natal.Planets, Aspects: res.Natal.Aspects, Balance: res.Natal.Balance, Patterns: res.Natal.Patterns},
		Aspects: res.Aspects,
	}
	out.Transits.Date = res.Transits.Date
	out.Transits.Planets = make(map[string][]transitPointNoHouses, len(res.Transits.Planets))
	for id, pts := range res.Transits.Planets {
		list := make([]transitPointNoHouses, 0, len(pts))
		for _, p := range pts {
			list = append(list, transitPointNoHouses{Longitude: p.Longitude, Speed: p.Speed})
		}
		out.Transits.Planets[id] = list
	}
	return out
}

// 1. Обработчик /api/v1/natal
func handleNatal(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	city := q.Get("city")
	date := q.Get("date")
	timeVal := q.Get("time")
	hsys := q.Get("hsys")

	// Фолбек на старый формат параметров, если новые не переданы
	if date == "" {
		date = q.Get("date") // Ожидает YYYY-MM-DD HH:MM
		if strings.Contains(date, " ") {
			parts := strings.Split(date, " ")
			date = parts[0]
			timeVal = parts[1]
		}
	}

	if date == "" {
		writeJSONError(w, http.StatusBadRequest, "Parameter 'date' (YYYY-MM-DD) is required")
		return
	}
	if timeVal == "" {
		timeVal = "12:00"
	}
	if hsys == "" {
		hsys = "P"
	}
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
	// Ручное смещение UTC вместо пояса города (необязательный параметр).
	utcOffset, offErr := optionalUTCOffset(q, "utc_offset")
	if offErr != nil {
		writeJSONError(w, http.StatusBadRequest, offErr.Error())
		return
	}

	// Кэширование
	cacheKey := generateCacheKey("natal", q)
	if cachedData, found := cache.Get(cacheKey); found {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("X-Cache", "HIT")
		w.WriteHeader(http.StatusOK)
		w.Write(cachedData)
		return
	}

	// Поиск геокоординат и расчет UTC времени
	latVal := q.Get("lat")
	lonVal := q.Get("lon")

	var gd *interactive.GeoData
	var utcTime time.Time
	var err error

	if latVal != "" && lonVal != "" {
		// Старый формат: переданы точные координаты напрямую
		latF, _ := strconv.ParseFloat(latVal, 64)
		lonF, _ := strconv.ParseFloat(lonVal, 64)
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
		// Новый формат: по названию города
		gd, utcTime, err = resolveGeoAndTimeAt(city, date, timeVal, utcOffset)
		if err != nil {
			writeJSONError(w, http.StatusBadRequest, fmt.Sprintf("Failed to resolve geo/time: %v", err))
			return
		}
	}

	// Расчет натальной карты
	ephePath := GetEphePath()
	calc := astro.NewCalculator(ephePath)
	defer calc.Close()

	res, err := calc.ComputeNatalWithOpts(r.Context(), utcTime, gd.Latitude, gd.Longitude, hsys, housePoints,
		astro.AspectOptions{Orbs: orbs, HouseOrbs: houseOrbs})
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, fmt.Sprintf("Calculation error: %v", err))
		return
	}

	// Применяем фильтрацию
	filter := parseFilterConfig(q)
	filter.HousePoints = housePointSet(housePoints)
	res.ApplyFilter(filter)

	// Формируем самоописываемый ответ
	geo := geoFrom(gd, utcOffset)
	envelope := astro.NewEnvelope(astro.NatalSchema, astro.NewNatalMeta(), geo, natalPayload(res, housesNone, patternOrbs))

	jsonBytes, _ := json.Marshal(envelope)
	cache.Set(cacheKey, jsonBytes, CacheDuration)

	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("X-Cache", "MISS")
	w.WriteHeader(http.StatusOK)
	w.Write(jsonBytes)
}

// 2. Обработчик /api/v1/synastry
func handleSynastry(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	city1 := q.Get("city1")
	date1 := q.Get("date1")
	time1 := q.Get("time1")

	city2 := q.Get("city2")
	date2 := q.Get("date2")
	time2 := q.Get("time2")

	hsys := q.Get("hsys")

	// Фолбек на старые параметры
	if date1 == "" {
		date1 = q.Get("date1")
		if strings.Contains(date1, " ") {
			parts := strings.Split(date1, " ")
			date1 = parts[0]
			time1 = parts[1]
		}
	}
	if date2 == "" {
		date2 = q.Get("date2")
		if strings.Contains(date2, " ") {
			parts := strings.Split(date2, " ")
			date2 = parts[0]
			time2 = parts[1]
		}
	}

	if date1 == "" || date2 == "" {
		writeJSONError(w, http.StatusBadRequest, "Parameters 'date1' and 'date2' are required")
		return
	}
	if time1 == "" {
		time1 = "12:00"
	}
	if time2 == "" {
		time2 = "12:00"
	}
	if hsys == "" {
		hsys = "P"
	}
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
	// Ручное смещение UTC: у каждой карты своё (для второй — utc_offset2,
	// иначе общее utc_offset).
	utcOffset, offErr := optionalUTCOffset(q, "utc_offset")
	if offErr != nil {
		writeJSONError(w, http.StatusBadRequest, offErr.Error())
		return
	}
	utcOffset2, off2Err := optionalUTCOffset(q, "utc_offset2")
	if off2Err != nil {
		writeJSONError(w, http.StatusBadRequest, off2Err.Error())
		return
	}
	if utcOffset2 == nil {
		utcOffset2 = utcOffset
	}

	cacheKey := generateCacheKey("synastry", q)
	if cachedData, found := cache.Get(cacheKey); found {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("X-Cache", "HIT")
		w.WriteHeader(http.StatusOK)
		w.Write(cachedData)
		return
	}

	latVal := q.Get("lat")
	lonVal := q.Get("lon")

	var gd1, gd2 *interactive.GeoData
	var utcTime1, utcTime2 time.Time
	var err error

	if latVal != "" && lonVal != "" {
		latF, _ := strconv.ParseFloat(latVal, 64)
		lonF, _ := strconv.ParseFloat(lonVal, 64)
		utcTime1, err = time.Parse("2006-01-02 15:04", date1+" "+time1)
		if err != nil {
			writeJSONError(w, http.StatusBadRequest, "Неверная дата/время первой карты (ожидается YYYY-MM-DD HH:MM): "+date1+" "+time1)
			return
		}
		utcTime2, err = time.Parse("2006-01-02 15:04", date2+" "+time2)
		if err != nil {
			writeJSONError(w, http.StatusBadRequest, "Неверная дата/время второй карты (ожидается YYYY-MM-DD HH:MM): "+date2+" "+time2)
			return
		}
		gd1 = &interactive.GeoData{
			City:      requestPlace(q, "Coordinates Mode"),
			Latitude:  latF,
			Longitude: lonF,
			Timezone:  "UTC",
			UTCOffset: 0,
		}
		gd2 = gd1
	} else {
		gd1, utcTime1, err = resolveGeoAndTimeAt(city1, date1, time1, utcOffset)
		if err != nil {
			writeJSONError(w, http.StatusBadRequest, fmt.Sprintf("Failed to resolve city1: %v", err))
			return
		}
		gd2, utcTime2, err = resolveGeoAndTimeAt(city2, date2, time2, utcOffset2)
		if err != nil {
			writeJSONError(w, http.StatusBadRequest, fmt.Sprintf("Failed to resolve city2: %v", err))
			return
		}
	}

	ephePath := GetEphePath()
	calc := astro.NewCalculator(ephePath)
	defer calc.Close()

	res, err := calc.ComputeSynastryWithOpts(r.Context(), utcTime1, utcTime2, gd1.Latitude, gd1.Longitude, hsys, housePoints,
		astro.AspectOptions{Orbs: orbs, HouseOrbs: houseOrbs})
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, fmt.Sprintf("Calculation error: %v", err))
		return
	}

	filter := parseFilterConfig(q)
	filter.HousePoints = housePointSet(housePoints)
	res.ApplyFilter(filter)

	// Формируем самоописываемый ответ
	geo := geoInfoPair{
		Chart1: geoFrom(gd1, utcOffset),
		Chart2: geoFrom(gd2, utcOffset2),
	}
	envelope := astro.NewEnvelope(astro.SynastrySchema, astro.NewSynastryMeta(), geo, synastryPayload(res, housesNone, patternOrbs))

	jsonBytes, _ := json.Marshal(envelope)
	cache.Set(cacheKey, jsonBytes, CacheDuration)

	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("X-Cache", "MISS")
	w.WriteHeader(http.StatusOK)
	w.Write(jsonBytes)
}

// Режимы периода в терминах фронтенда. Исторические значения 260/268 — это
// UI-токены, а не «сырые» флаги SE: 260 содержит бит MOSEPH, но сервер всегда
// считает по SWIEPH, иначе топо/гелио разойдутся с wasm.
const (
	periodFlagTopo    = 260 // SEFLG_SPEED | SEFLG_MOSEPH (историческое значение UI)
	periodFlagHelio   = 268 // + SEFLG_HELCTR
	periodFlagAllowed = astro.FlagSwissEph | astro.FlagMoshier | astro.FlagHeliocentric | astro.FlagSpeed
)

// parsePeriodFlag разбирает query-параметр flag и проверяет маску допустимых
// битов. Возвращает канонический режим 260/268, чтобы кэш не плодил записи
// для эквивалентных наборов битов.
func parsePeriodFlag(q url.Values) (int, error) {
	raw := strings.TrimSpace(q.Get("flag"))
	if raw == "" {
		return periodFlagTopo, nil
	}
	v, err := strconv.Atoi(raw)
	if err != nil {
		return 0, fmt.Errorf("Неверный параметр 'flag' (ожидается число): %q", raw)
	}
	if v < 0 || v&^periodFlagAllowed != 0 {
		return 0, fmt.Errorf("Параметр 'flag' содержит недопустимые биты: %d (допустимо 260 — топо, 268 — гелио)", v)
	}
	if v&astro.FlagHeliocentric != 0 {
		return periodFlagHelio, nil
	}
	return periodFlagTopo, nil
}

// periodCalcFlags переводит режим UI в эффективные флаги Swiss Ephemeris.
func periodCalcFlags(mode int) int {
	flags := astro.FlagSwissEph | astro.FlagSpeed
	if mode == periodFlagHelio {
		flags |= astro.FlagHeliocentric
	}
	return flags
}

// 3. Обработчик /api/v1/period
func handlePeriod(w http.ResponseWriter, r *http.Request) {
	handlePeriodData(w, r, "period", false)
}

// Обработчик /api/v1/period-series — те же срезы, но в форме графика:
// dates + series {id: [[longitude, speed], ...]}. Клиенту (period-series)
// не нужно склеивать planets/speed на своей стороне.
func handlePeriodSeries(w http.ResponseWriter, r *http.Request) {
	handlePeriodData(w, r, "period-series", true)
}

func handlePeriodData(w http.ResponseWriter, r *http.Request, kind string, asSeries bool) {
	q := r.URL.Query()
	start := q.Get("start")
	end := q.Get("end")
	step := q.Get("step")
	city := q.Get("city")

	if start == "" || end == "" {
		writeJSONError(w, http.StatusBadRequest, "Parameters 'start' and 'end' (YYYY-MM-DD HH:MM) are required")
		return
	}

	periodFlag, flagErr := parsePeriodFlag(q)
	if flagErr != nil {
		writeJSONError(w, http.StatusBadRequest, flagErr.Error())
		return
	}
	// Канонизируем до ключа кэша: flag=258 и flag=260 — один и тот же топо-режим.
	q.Set("flag", strconv.Itoa(periodFlag))

	// Ручное смещение UTC вместо пояса города: настенное время start/end
	// переводится по нему, координаты берутся из города (если он задан).
	utcOffset, offErr := optionalUTCOffset(q, "utc_offset")
	if offErr != nil {
		writeJSONError(w, http.StatusBadRequest, offErr.Error())
		return
	}

	cacheKey := generateCacheKey(kind, q)
	if cachedData, found := cache.Get(cacheKey); found {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("X-Cache", "HIT")
		w.WriteHeader(http.StatusOK)
		w.Write(cachedData)
		return
	}

	// Обработка локального времени, если указан город (или ручное смещение)
	var tStart, tEnd time.Time
	var gd *interactive.GeoData
	var err error

	if city != "" || utcOffset != nil {
		startDate, startTime := splitDateTime(start)
		if startTime == "" {
			startTime = "00:00"
		}
		gd, tStart, err = resolveGeoAndTimeAt(city, startDate, startTime, utcOffset)
		if err != nil {
			writeJSONError(w, http.StatusBadRequest, fmt.Sprintf("Failed to resolve city start time: %v", err))
			return
		}

		endDate, endTime := splitDateTime(end)
		if endTime == "" {
			endTime = "23:59"
		}
		_, tEnd, err = resolveGeoAndTimeAt(city, endDate, endTime, utcOffset)
		if err != nil {
			writeJSONError(w, http.StatusBadRequest, fmt.Sprintf("Failed to resolve city end time: %v", err))
			return
		}
	} else {
		tStart, err = time.Parse("2006-01-02 15:04", start)
		if err != nil {
			writeJSONError(w, http.StatusBadRequest, fmt.Sprintf("Неверный параметр 'start' (ожидается YYYY-MM-DD HH:MM): %q", start))
			return
		}
		tEnd, err = time.Parse("2006-01-02 15:04", end)
		if err != nil {
			writeJSONError(w, http.StatusBadRequest, fmt.Sprintf("Неверный параметр 'end' (ожидается YYYY-MM-DD HH:MM): %q", end))
			return
		}
		if !tStart.Before(tEnd) {
			writeJSONError(w, http.StatusBadRequest, "'start' должен быть раньше 'end'")
			return
		}
		gd = &interactive.GeoData{
			City:      "UTC Mode",
			Latitude:  55.7558,
			Longitude: 37.6173,
			Timezone:  "UTC",
			UTCOffset: 0,
		}
	}

	stepHours := 24
	if step != "" {
		if val, err := strconv.Atoi(step); err == nil && val > 0 {
			stepHours = val
		}
	}
	stepHours, err = clampPeriodStep(tStart, tEnd, stepHours)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	// Ключ кэша — по фактическому шагу: год с step=1 и step=2 после
	// увеличения шага должны попадать в одну запись.
	if q.Get("step") != strconv.Itoa(stepHours) {
		q.Set("step", strconv.Itoa(stepHours))
		cacheKey = generateCacheKey(kind, q)
		if cachedData, found := cache.Get(cacheKey); found {
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set("X-Cache", "HIT")
			w.WriteHeader(http.StatusOK)
			w.Write(cachedData)
			return
		}
	}
	release, ok := heavy.acquire(w)
	if !ok {
		return
	}
	defer release()

	ephePath := GetEphePath()
	calc := astro.NewCalculator(ephePath)
	defer calc.Close()

	res, err := calc.ComputePeriod(r.Context(), tStart, tEnd, stepHours, periodCalcFlags(periodFlag))
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, fmt.Sprintf("Calculation error: %v", err))
		return
	}

	// Поддержка вывода меток времени в часовом поясе пользователя:
	// ручное смещение → фиксированная зона, иначе пояс города.
	var outLoc *time.Location
	if utcOffset != nil {
		outLoc = fixedZone(*utcOffset)
	} else if city != "" && gd != nil {
		if loc, lerr := time.LoadLocation(gd.Timezone); lerr == nil {
			outLoc = loc
		}
	}
	if outLoc != nil {
		for idx := range res.Slices {
			res.Slices[idx].Timestamp = res.Slices[idx].Timestamp.In(outLoc)
		}
	}

	filter := parseFilterConfig(q)
	res.ApplyFilter(filter)
	// В гелио-режиме Солнце/узлы/Лилит не считаются. Если фильтр оставил
	// только их, пустой график выглядел бы как сбой — отвечаем понятной 400.
	if len(res.Slices) == 0 || len(res.Slices[0].Planets) == 0 {
		msg := "После фильтра 'planets' не осталось рассчитываемых тел"
		if periodFlag == periodFlagHelio {
			msg += ": в гелиоцентрической системе Солнце, узлы и Лилит не рассчитываются"
		}
		writeJSONError(w, http.StatusBadRequest, msg)
		return
	}

	// Формируем самоописываемый ответ
	geo := geoFrom(gd, utcOffset)
	period := astro.ToPeriodData(res)
	roundPeriodData(&period)
	schema := astro.PeriodSchema
	meta := astro.NewPeriodMeta()
	var payload any = period
	if asSeries {
		schema = periodSeriesSchema
		meta = periodSeriesMeta()
		payload = toPeriodSeriesData(period)
	}
	envelope := astro.NewEnvelope(schema, meta, geo, payload)

	jsonBytes, _ := json.Marshal(envelope)
	cache.Set(cacheKey, jsonBytes, CacheDuration)

	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("X-Cache", "MISS")
	w.WriteHeader(http.StatusOK)
	w.Write(jsonBytes)
}

// roundPeriodData округляет долготы и скорости до 4 знаков (0.0001°):
// для графиков/аспектов это заведомо точнее пикселя, а JSON периода
// становится вдвое компактнее (в т.ч. после gzip).
func roundPeriodData(p *astro.PeriodData) {
	if p == nil {
		return
	}
	const scale = 10000
	roundLon := func(v float64) float64 {
		r := math.Mod(math.Round(v*scale)/scale, 360)
		if r < 0 {
			r += 360
		}
		if r == 0 || r >= 360 {
			return 0
		}
		return r
	}
	roundSpeed := func(v float64) float64 {
		r := math.Round(v*scale) / scale
		if r == 0 {
			return 0
		}
		return r
	}
	for id, arr := range p.Planets {
		for i, v := range arr {
			arr[i] = roundLon(v)
		}
		p.Planets[id] = arr
	}
	for id, arr := range p.Speed {
		for i, v := range arr {
			arr[i] = roundSpeed(v)
		}
		p.Speed[id] = arr
	}
}

// periodSeriesSchema — огибающая /api/v1/period-series.
const periodSeriesSchema = "astro3d.period_series/v1"

// periodSeriesData — данные периода в форме графика: по каждому телу пары
// [долгота, суточная скорость] на те же срезы dates, что и в /api/v1/period.
type periodSeriesData struct {
	Dates  []string                `json:"dates"`
	Series map[string][][2]float64 `json:"series"`
}

func toPeriodSeriesData(p astro.PeriodData) periodSeriesData {
	out := periodSeriesData{
		Dates:  append([]string(nil), p.Date...),
		Series: make(map[string][][2]float64, len(p.Planets)),
	}
	for id, lons := range p.Planets {
		speeds := p.Speed[id]
		rows := make([][2]float64, len(lons))
		for i, lon := range lons {
			var speed float64
			if i < len(speeds) {
				speed = speeds[i]
			}
			rows[i] = [2]float64{lon, speed}
		}
		out.Series[id] = rows
	}
	return out
}

// periodSeriesMeta — meta для /api/v1/period-series: те же словари планет,
// но поля dates/series вместо date/planets/speed.
func periodSeriesMeta() astro.Meta {
	return astro.NewAstroMeta(map[string]astro.MetaField{
		"dates": {
			Type:        "array",
			Format:      "date-time",
			Title:       "Метки времени срезов",
			Description: "Массив строк ISO-8601, по одной на каждый срез периода (в часовом поясе city)",
		},
		"series": {
			Type:        "object",
			Title:       "Долготы и скорости по срезам",
			Description: "Объект {id: [[longitude, speed], ...]}, где ключ — код планеты, значение — пары [долгота, суточная скорость] по срезам dates",
			Ref:         "planets",
		},
	}, map[string]string{
		"start":   "Начало периода (YYYY-MM-DD HH:MM) в часовом поясе city",
		"end":     "Конец периода (YYYY-MM-DD HH:MM) в часовом поясе city",
		"step":    "Шаг срезов в часах (по умолчанию 24)",
		"city":    "Город: локальное время и координаты",
		"flag":    "Биты расчёта (260 — топо, 268 — гелио)",
		"planets": "Список кодов планет через запятую",
	})
}

// 3.5 Обработчик /api/v1/natal-period — натальная карта + транзиты за период
func handleNatalPeriod(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()

	// --- Натальная карта ---
	date := q.Get("date")
	timeVal := q.Get("time")
	hsys := q.Get("hsys")
	if timeVal == "" {
		timeVal = "12:00"
	}
	if hsys == "" {
		hsys = "P"
	}
	housesNone, hErr := parseHousesMode(q)
	if hErr != nil {
		writeJSONError(w, http.StatusBadRequest, hErr.Error())
		return
	}
	if date == "" {
		date = q.Get("date")
		if strings.Contains(date, " ") {
			parts := strings.Split(date, " ")
			date = parts[0]
			timeVal = parts[1]
		}
	}
	if date == "" {
		writeJSONError(w, http.StatusBadRequest, "Parameter 'date' (YYYY-MM-DD) is required")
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
	orbs, _, orbErr := parseOrbParams(q)
	if orbErr != nil {
		writeJSONError(w, http.StatusBadRequest, orbErr.Error())
		return
	}
	patternOrbs, patErr := parseOrbMap(q.Get("pattern_orbs"))
	if patErr != nil {
		writeJSONError(w, http.StatusBadRequest, "pattern_orbs: "+patErr.Error())
		return
	}
	// Ручное смещение UTC: utc_offset — момент рождения (пояс карты),
	// period_utc_offset — окно транзитов (если не задано, окно идёт по
	// utc_offset, а без обоих — по поясу города, как раньше).
	utcOffset, offErr := optionalUTCOffset(q, "utc_offset")
	if offErr != nil {
		writeJSONError(w, http.StatusBadRequest, offErr.Error())
		return
	}
	periodOffset, periodOffErr := optionalUTCOffset(q, "period_utc_offset")
	if periodOffErr != nil {
		writeJSONError(w, http.StatusBadRequest, periodOffErr.Error())
		return
	}
	if periodOffset == nil {
		periodOffset = utcOffset
	}

	cacheKey := generateCacheKey("natal-period", q)
	if cachedData, found := cache.Get(cacheKey); found {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("X-Cache", "HIT")
		w.WriteHeader(http.StatusOK)
		w.Write(cachedData)
		return
	}

	latVal := q.Get("lat")
	lonVal := q.Get("lon")
	var gd *interactive.GeoData
	var utcTime time.Time
	var err error

	if latVal != "" && lonVal != "" {
		latF, _ := strconv.ParseFloat(latVal, 64)
		lonF, _ := strconv.ParseFloat(lonVal, 64)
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
		gd, utcTime, err = resolveGeoAndTimeAt(q.Get("city"), date, timeVal, utcOffset)
		if err != nil {
			writeJSONError(w, http.StatusBadRequest, fmt.Sprintf("Failed to resolve geo/time: %v", err))
			return
		}
	}

	// --- Период ---
	city := q.Get("city")
	startStr := q.Get("start")
	endStr := q.Get("end")
	step := 24
	if s := q.Get("step"); s != "" {
		if sv, e := strconv.Atoi(s); e == nil && sv > 0 {
			step = sv
		}
	}

	// Зона подписей времени транзитов: ручное смещение окна важнее пояса
	// города; рождение при этом остаётся в поясе рождения (см. geo ниже).
	loc := time.UTC
	if periodOffset != nil {
		loc = fixedZone(*periodOffset)
	} else if gd.Timezone != "" {
		if l, e := time.LoadLocation(gd.Timezone); e == nil {
			loc = l
		}
	}

	startUTC := time.Now().UTC()
	endUTC := startUTC.AddDate(0, 1, 0)
	if startStr != "" {
		ts, te, e := parsePeriodRangeAt(startStr, endStr, city, periodOffset)
		if e != nil {
			writeJSONError(w, http.StatusBadRequest, fmt.Sprintf("Failed to parse period: %v", e))
			return
		}
		startUTC = ts
		endUTC = te
		if endStr == "" {
			endUTC = startUTC.AddDate(0, 1, 0)
		}
	}
	step, err = clampPeriodStep(startUTC, endUTC, step)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	// Ключ кэша — по фактическому шагу (см. handlePeriodData).
	if q.Get("step") != strconv.Itoa(step) {
		q.Set("step", strconv.Itoa(step))
		cacheKey = generateCacheKey("natal-period", q)
		if cachedData, found := cache.Get(cacheKey); found {
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set("X-Cache", "HIT")
			w.WriteHeader(http.StatusOK)
			w.Write(cachedData)
			return
		}
	}

	// --- Транзитные планеты ---
	transitIDs := astro.DefaultTransitPlanets
	if p := q.Get("planets"); p != "" {
		if parsed := parseIDList(p); len(parsed) > 0 {
			transitIDs = parsed
		}
	}

	// --- Орб и углы аспектов ---
	maxOrb := 1.0
	maxOrbSet := false
	if mo := q.Get("max_orb"); mo != "" {
		if v, e := strconv.ParseFloat(mo, 64); e == nil {
			maxOrb = v
			maxOrbSet = true
		}
	}
	// Явный max_orb — верхний потолок и для карты orbs (ручной «орб ≤»).
	if maxOrbSet {
		for a, v := range orbs {
			if v > maxOrb {
				orbs[a] = maxOrb
			}
		}
	}
	angles := astro.MajorAspectAngles
	if a := q.Get("aspects"); a != "" {
		if parsed := parseAngleList(a); len(parsed) > 0 {
			angles = parsed
		}
	}

	// --- Расчёт ---
	release, ok := heavy.acquire(w)
	if !ok {
		return
	}
	defer release()

	ephePath := GetEphePath()
	calc := astro.NewCalculator(ephePath)
	defer calc.Close()

	res, err := calc.ComputeNatalPeriodWithOrbs(r.Context(), utcTime, gd.Latitude, gd.Longitude, hsys,
		startUTC, endUTC, step, transitIDs, maxOrb, angles, orbs, housePoints, loc)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, fmt.Sprintf("Calculation error: %v", err))
		return
	}

	geo := natalPeriodGeoInfo{
		Natal:  geoFrom(gd, utcOffset),
		Period: geoFrom(gd, periodOffset),
	}

	if len(patternOrbs) > 0 {
		res.Natal.Patterns = astro.DetectPatternsWithOrbs(res.Natal.Planets, patternOrbs)
	}
	payload := any(res)
	if housesNone {
		payload = natalPeriodWithoutHouses(res)
	}
	envelope := astro.NewEnvelope(astro.NatalPeriodSchema, astro.NewNatalPeriodMeta(), geo, payload)

	jsonBytes, _ := json.Marshal(envelope)
	cache.Set(cacheKey, jsonBytes, CacheDuration)

	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("X-Cache", "MISS")
	w.WriteHeader(http.StatusOK)
	w.Write(jsonBytes)
}

// 3a. Обработчик /api/v1/returns — предыдущий/последующий соляры и лунары
// относительно опорной транзитной даты (моменты возврата Солнца/Луны
// на натальные долготы, ISO-8601 с секундами в зоне ref).
func handleReturns(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	city := q.Get("city")
	date := q.Get("date")
	timeVal := q.Get("time")
	hsys := q.Get("hsys")
	if timeVal == "" {
		timeVal = "12:00"
	}
	if hsys == "" {
		hsys = "P"
	}
	if date == "" {
		writeJSONError(w, http.StatusBadRequest, "Parameter 'date' (YYYY-MM-DD) is required")
		return
	}
	refDate := q.Get("ref_date")
	if refDate == "" {
		writeJSONError(w, http.StatusBadRequest, "Parameter 'ref_date' (YYYY-MM-DD) is required")
		return
	}
	refTime := q.Get("ref_time")
	if refTime == "" {
		refTime = "12:00"
	}
	// Ручное смещение UTC: utc_offset — момент натала, ref_utc_offset —
	// опорная транзитная дата (если не задано, наследует utc_offset).
	utcOffset, offErr := optionalUTCOffset(q, "utc_offset")
	if offErr != nil {
		writeJSONError(w, http.StatusBadRequest, offErr.Error())
		return
	}
	refOffset, refOffErr := optionalUTCOffset(q, "ref_utc_offset")
	if refOffErr != nil {
		writeJSONError(w, http.StatusBadRequest, refOffErr.Error())
		return
	}
	if refOffset == nil {
		refOffset = utcOffset
	}

	cacheKey := generateCacheKey("returns", q)
	if cachedData, found := cache.Get(cacheKey); found {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("X-Cache", "HIT")
		w.WriteHeader(http.StatusOK)
		w.Write(cachedData)
		return
	}

	release, ok := heavy.acquire(w)
	if !ok {
		return
	}
	defer release()

	// --- Натал ---
	latVal := q.Get("lat")
	lonVal := q.Get("lon")
	var gd *interactive.GeoData
	var natalUTC time.Time
	var err error
	if latVal != "" && lonVal != "" {
		latF, _ := strconv.ParseFloat(latVal, 64)
		lonF, _ := strconv.ParseFloat(lonVal, 64)
		natalUTC, err = time.Parse("2006-01-02 15:04", date+" "+timeVal)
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
		gd, natalUTC, err = resolveGeoAndTimeAt(city, date, timeVal, utcOffset)
		if err != nil {
			writeJSONError(w, http.StatusBadRequest, fmt.Sprintf("Failed to resolve geo/time: %v", err))
			return
		}
	}

	// --- Опорная транзитная дата (по умолчанию — в городе натала) ---
	refCity := q.Get("ref_city")
	if refCity == "" {
		refCity = city
	}
	refLatVal := q.Get("ref_lat")
	refLonVal := q.Get("ref_lon")
	var rgd *interactive.GeoData
	var refUTC time.Time
	if refLatVal != "" && refLonVal != "" {
		latF, _ := strconv.ParseFloat(refLatVal, 64)
		lonF, _ := strconv.ParseFloat(refLonVal, 64)
		refUTC, err = time.Parse("2006-01-02 15:04", refDate+" "+refTime)
		if err != nil {
			writeJSONError(w, http.StatusBadRequest, "Invalid ref_date/ref_time format. Expected YYYY-MM-DD HH:MM")
			return
		}
		rgd = &interactive.GeoData{
			City:      requestPlace(q, "Coordinates Mode"),
			Latitude:  latF,
			Longitude: lonF,
			Timezone:  "UTC",
			UTCOffset: 0,
		}
	} else {
		rgd, refUTC, err = resolveGeoAndTimeAt(refCity, refDate, refTime, refOffset)
		if err != nil {
			writeJSONError(w, http.StatusBadRequest, fmt.Sprintf("Failed to resolve ref geo/time: %v", err))
			return
		}
	}

	loc := time.UTC
	if refOffset != nil {
		loc = fixedZone(*refOffset)
	} else if rgd.Timezone != "" {
		if l, e := time.LoadLocation(rgd.Timezone); e == nil {
			loc = l
		}
	}

	ephePath := GetEphePath()
	calc := astro.NewCalculator(ephePath)
	defer calc.Close()

	res, err := calc.ComputeReturns(natalUTC, refUTC)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, fmt.Sprintf("Calculation error: %v", err))
		return
	}

	geo := returnsGeoInfo{
		Natal: geoFrom(gd, utcOffset),
		Ref:   geoFrom(rgd, refOffset),
	}
	envelope := astro.NewEnvelope(astro.ReturnsSchema, astro.NewReturnsMeta(), geo, res.ToReturnsData(loc))

	jsonBytes, _ := json.Marshal(envelope)
	cache.Set(cacheKey, jsonBytes, CacheDuration)

	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("X-Cache", "MISS")
	w.WriteHeader(http.StatusOK)
	w.Write(jsonBytes)
}

// parsePeriodRange разбирает начало/конец периода в UTC по поясу города.
// Обёртка оставлена для тестов и старых вызовов; в проде используется
// parsePeriodRangeAt (с ручным смещением или без него).
func parsePeriodRange(startStr, endStr, city string) (time.Time, time.Time, error) {
	return parsePeriodRangeAt(startStr, endStr, city, nil)
}

// parsePeriodRangeAt — parsePeriodRange с ручным смещением UTC: настенное
// время границ переводится по выбранному смещению вместо пояса города.
// offset == nil — прежнее поведение (пояс города, без города — UTC).
func parsePeriodRangeAt(startStr, endStr, city string, offset *float64) (time.Time, time.Time, error) {
	if offset != nil {
		loc := fixedZone(*offset)
		parse := func(s, defTime string) (time.Time, error) {
			date, tm := splitDateTime(s)
			if tm == "" {
				tm = defTime
			}
			return wallTimeAt(date, tm, loc)
		}
		ts, err := parse(startStr, "00:00")
		if err != nil {
			return time.Time{}, time.Time{}, err
		}
		endFrom := endStr
		if endFrom == "" {
			endFrom = startStr
		}
		te, err := parse(endFrom, "23:59")
		if err != nil {
			return time.Time{}, time.Time{}, err
		}
		return ts, te, nil
	}
	var ts, te time.Time
	var err error
	if city != "" {
		startDate, startTime := splitDateTime(startStr)
		if startTime == "" {
			startTime = "00:00"
		}
		_, ts, err = resolveGeoAndTime(city, startDate, startTime)
		if err != nil {
			return ts, te, err
		}
		endFrom := endStr
		if endFrom == "" {
			endFrom = startStr
		}
		endDate, endTime := splitDateTime(endFrom)
		if endTime == "" {
			endTime = "23:59"
		}
		_, te, err = resolveGeoAndTime(city, endDate, endTime)
		if err != nil {
			return ts, te, err
		}
		return ts, te, nil
	}
	ts, err = time.Parse("2006-01-02 15:04", startStr)
	if err != nil {
		ts, err = time.Parse("2006-01-02", startStr)
	}
	if err != nil {
		return ts, te, err
	}
	ts = ts.UTC()
	if endStr == "" {
		te = ts
	} else {
		te, err = time.Parse("2006-01-02 15:04", endStr)
		if err != nil {
			te, err = time.Parse("2006-01-02", endStr)
		}
		if err != nil {
			return ts, te, err
		}
		te = te.UTC()
	}
	return ts, te, nil
}

// Пределы одного периода: запрос не должен превращаться в минуты CPU.
// Клиент задаёт start/end/step сам, поэтому без границы ?start=1900&end=2100
// считается десятки секунд одним запросом (см. docs/agents/load-testing.md).
const (
	maxPeriodYears  = 10
	maxPeriodSlices = 5000
	// maxPeriodHours — с запасом больше самого длинного допустимого периода
	// (10 лет по 366 дней): шаг сверх этого всё равно даёт один срез, а
	// ограничение не даёт time.Duration(step)*time.Hour переполниться.
	maxPeriodHours = maxPeriodYears*366*24 + 1
)

// safePeriodStep приводит шаг к допустимому целому числу часов (по умолчанию
// 24 ч, не больше maxPeriodHours) — защита от переполнения Duration.
func safePeriodStep(stepHours int) int {
	if stepHours <= 0 {
		return 24
	}
	if stepHours > maxPeriodHours {
		return maxPeriodHours
	}
	return stepHours
}

// clampPeriodStep проверяет границы периода и при необходимости увеличивает
// шаг до целых часов, чтобы срезов было не больше maxPeriodSlices.
// Слишком мелкая сетка (например, год с шагом 1 ч) — не ошибка клиента:
// отдаём тот же период с более редкими срезами, а не 400 «увеличьте step»
// (иначе карточки ИИ в чате и редакторе оставались пустыми). Жёсткие границы
// start < end и не больше maxPeriodYears по-прежнему дают ошибку.
func clampPeriodStep(start, end time.Time, stepHours int) (int, error) {
	stepHours = safePeriodStep(stepHours)
	if !start.Before(end) {
		return stepHours, fmt.Errorf("'start' должен быть раньше 'end'")
	}
	if end.After(start.AddDate(maxPeriodYears, 0, 0)) {
		return stepHours, fmt.Errorf("период больше %d лет не поддерживается", maxPeriodYears)
	}
	if periodSlices(start, end, stepHours) > maxPeriodSlices {
		// Нужно step > duration / maxPeriodSlices — берём минимальный целый шаг.
		stepHours = int(end.Sub(start)/(time.Duration(maxPeriodSlices)*time.Hour)) + 1
	}
	return stepHours, nil
}

// periodSlices — число точек периода при шаге stepHours (как в ответе API).
func periodSlices(start, end time.Time, stepHours int) int {
	stepHours = safePeriodStep(stepHours)
	return int(end.Sub(start)/(time.Duration(stepHours)*time.Hour)) + 1
}

func parseIDList(s string) []int {
	var out []int
	for _, part := range strings.Split(s, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		if v, e := strconv.Atoi(part); e == nil {
			out = append(out, v)
		}
	}
	return out
}

func parseAngleList(s string) []float64 {
	var out []float64
	for _, part := range strings.Split(s, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		if v, e := strconv.ParseFloat(part, 64); e == nil {
			out = append(out, v)
			continue
		}
		// Имя аспекта (Conjunction, Sextile…) — ищем угол в словаре бэкенда.
		for raw, name := range astro.AspectDict {
			if strings.EqualFold(name, part) {
				if v, e := strconv.ParseFloat(raw, 64); e == nil {
					out = append(out, v)
				}
				break
			}
		}
	}
	return out
}

// parseOrbMap разбирает параметр orbs=0:6,60:4,90:5 — орбисы по углам
// аспектов (градусы). Пустая строка — nil (действуют обычные орбисы);
// мусор, неизвестный угол или орб вне 0..15 — ошибка 400.
func parseOrbMap(raw string) (map[float64]float64, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil, nil
	}
	out := make(map[float64]float64, 10)
	for _, part := range strings.Split(raw, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		kv := strings.SplitN(part, ":", 2)
		if len(kv) != 2 {
			return nil, fmt.Errorf("parameter 'orbs' expects angle:orb pairs (got %q)", part)
		}
		angle, err := strconv.ParseFloat(strings.TrimSpace(kv[0]), 64)
		if err != nil || !allowedOrbAngles[angle] {
			return nil, fmt.Errorf("parameter 'orbs' has unsupported aspect angle %q", kv[0])
		}
		orb, err := strconv.ParseFloat(strings.TrimSpace(kv[1]), 64)
		if err != nil || math.IsNaN(orb) || math.IsInf(orb, 0) || orb < 0 || orb > 15 {
			return nil, fmt.Errorf("parameter 'orbs' orb for angle %v must be 0..15 (got %q)", angle, kv[1])
		}
		out[angle] = orb
	}
	if len(out) == 0 {
		return nil, nil
	}
	return out, nil
}

// orbsAreCalendarDefault — можно ли брать готовое годовое хранилище календаря:
// событие exA в нём — точное пересечение угла, поэтому стандартные мажорные
// орбисы дают тот же набор; минорные/нестандартные орбисы считаем на месте.
func orbsAreCalendarDefault(orbs map[float64]float64) bool {
	if len(orbs) == 0 {
		return true
	}
	defaults := map[float64]float64{0: 6, 60: 4, 90: 5, 120: 6, 180: 4}
	if len(orbs) != len(defaults) {
		return false
	}
	for a, d := range defaults {
		if math.Abs(orbs[a]-d) > 1e-9 {
			return false
		}
	}
	return true
}

var allowedOrbAngles = map[float64]bool{
	0: true, 30: true, 45: true, 60: true, 72: true,
	90: true, 120: true, 135: true, 150: true, 180: true,
}

// parseOrbParams разбирает orbs и house_orbs из запроса.
func parseOrbParams(q url.Values) (orbs, houseOrbs map[float64]float64, err error) {
	if orbs, err = parseOrbMap(q.Get("orbs")); err != nil {
		return nil, nil, err
	}
	if houseOrbs, err = parseOrbMap(q.Get("house_orbs")); err != nil {
		return nil, nil, err
	}
	return orbs, houseOrbs, nil
}

// parseHousePoints разбирает параметр house_points=1,10 — номера начал домов,
// к куспидам которых считать аспекты. Пустая строка — пусто. Мусор и значения
// вне 1..12 — ошибка 400, чтобы опечатка не превращалась в тихое «без домов».
func parseHousePoints(q url.Values) ([]int, error) {
	raw := strings.TrimSpace(q.Get("house_points"))
	if raw == "" {
		return nil, nil
	}
	seen := make(map[int]bool, 12)
	out := make([]int, 0, 12)
	for _, part := range strings.Split(raw, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		n, err := strconv.Atoi(part)
		if err != nil || n < 1 || n > 12 {
			return nil, fmt.Errorf("parameter 'house_points' accepts numbers 1..12 (got %q)", part)
		}
		if seen[n] {
			continue
		}
		seen[n] = true
		out = append(out, n)
	}
	sort.Ints(out)
	return out, nil
}

// housePointSet — множество выбранных начал домов для FilterConfig.
func housePointSet(points []int) map[int]bool {
	if len(points) == 0 {
		return nil
	}
	out := make(map[int]bool, len(points))
	for _, h := range points {
		out[h] = true
	}
	return out
}

// 4. Обработчик /api/v1/calendar
func handleCalendar(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	yearStr := q.Get("year")
	monthStr := q.Get("month")
	city := q.Get("city")

	year := time.Now().Year()
	if yearStr != "" {
		y, err := strconv.Atoi(yearStr)
		if err != nil || y < 1 || y > 9999 {
			writeJSONError(w, http.StatusBadRequest, fmt.Sprintf("Неверный параметр 'year' (ожидается год числом, например 2026): %q", yearStr))
			return
		}
		year = y
	}

	month := 0
	if monthStr != "" {
		m, err := strconv.Atoi(monthStr)
		if err != nil || m < 0 || m > 12 {
			writeJSONError(w, http.StatusBadRequest, fmt.Sprintf("Неверный параметр 'month' (0 — весь год, 1–12 — месяц): %q", monthStr))
			return
		}
		month = m
	}

	signStr := q.Get("sign")
	ascSign := -1
	if signStr != "" {
		if s, err := strconv.Atoi(signStr); err == nil && s >= 0 && s <= 11 {
			ascSign = s
		}
	}

	// Ручное смещение UTC вместо пояса города: границы и подписи времени
	// событий считаются по нему, координаты — по городу (если задан).
	utcOffset, offErr := optionalUTCOffset(q, "utc_offset")
	if offErr != nil {
		writeJSONError(w, http.StatusBadRequest, offErr.Error())
		return
	}
	orbs, _, orbErr := parseOrbParams(q)
	if orbErr != nil {
		writeJSONError(w, http.StatusBadRequest, orbErr.Error())
		return
	}

	cacheKey := generateCacheKey("calendar", q)
	if cachedData, found := cache.Get(cacheKey); found {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("X-Cache", "HIT")
		w.WriteHeader(http.StatusOK)
		w.Write(cachedData)
		return
	}

	// Определение геоданных и временной зоны (нужно до разбора периода)
	var loc *time.Location = time.UTC
	var gd *interactive.GeoData
	var err error

	if city != "" {
		gd, err = interactive.GetGeoData(&interactive.UserInput{
			City: city,
			Date: time.Now().Format("2006-01-02"),
			Time: "00:00",
		})
		if err != nil {
			// Без геоданных ответ строить не из чего: раньше здесь была паника
			// (nil deref на gd.City), net/http рвал соединение и клиент получал EOF.
			// Отвечаем так же, как остальные расчётные хендлеры.
			writeJSONError(w, http.StatusBadRequest, fmt.Sprintf("Failed to resolve geo/time: %v", err))
			return
		}
		l, lerr := time.LoadLocation(gd.Timezone)
		if lerr == nil {
			loc = l
		} else {
			offsetSeconds := int(gd.UTCOffset * 3600)
			loc = time.FixedZone(gd.Timezone, offsetSeconds)
		}
	} else {
		gd = &interactive.GeoData{
			City:      "UTC Mode",
			Latitude:  55.7558,
			Longitude: 37.6173,
			Timezone:  "UTC",
			UTCOffset: 0,
		}
	}
	// Ручное смещение важнее пояса города: границы окна и подписи времени
	// событий — в фиксированной зоне, координаты остаются городскими.
	if utcOffset != nil {
		loc = fixedZone(*utcOffset)
	}

	// Произвольный период (start/end) либо год/месяц
	var tStart, tEnd time.Time
	startStr := q.Get("start")
	endStr := q.Get("end")
	if startStr != "" && endStr != "" {
		if ps, perr := parseLocalTime(startStr, loc); perr == nil {
			if pe, eerr := parseLocalTime(endStr, loc); eerr == nil {
				tStart, tEnd = ps, pe
			}
		}
	}
	if tStart.IsZero() {
		if month > 0 {
			tStart = time.Date(year, time.Month(month), 1, 0, 0, 0, 0, time.UTC)
			tEnd = tStart.AddDate(0, 1, 0)
		} else {
			tStart = time.Date(year, 1, 1, 0, 0, 0, 0, time.UTC)
			tEnd = time.Date(year, 12, 31, 23, 59, 0, 0, time.UTC)
		}
	}

	// Расширяем границы для компенсации сдвигов часовых поясов.
	// ComputeCalendar ожидает границы в UTC (dateToJulian читает настенные компоненты),
	// loc используется только для форматирования времени событий.
	calcStart := tStart.Add(-24 * time.Hour).UTC()
	calcEnd := tEnd.Add(24 * time.Hour).UTC()

	// 1. Годовое хранилище: сырые события в UTC. Для окна start/end берём
	// точный диапазон, для месяца/года — диапазон расчёта с ±24 ч.
	from, to := calcStart, calcEnd
	window := startStr != "" && endStr != ""
	years := []int{year}
	if window {
		from, to = tStart.UTC(), tEnd.UTC()
		years = yearsBetween(from, to)
	}
	if orbsAreCalendarDefault(orbs) {
		if events, err := calendarEventsForRange(years, from, to); err == nil {
			formatCalendarEvents(events, loc)
			res := &astro.AstroResult{Events: events}
			res.ApplyFilter(parseFilterConfig(q))
			writeCalendarResponse(w, cacheKey, res.Events, gd, tStart, ascSign, utcOffset)
			return
		}
	}

	// 2. Fallback: год ещё не в хранилище (или файл устарел) — считаем на месте.
	release, ok := heavy.acquire(w)
	if !ok {
		return
	}
	defer release()

	ephePath := GetEphePath()
	calc := astro.NewCalculator(ephePath)
	defer calc.Close()

	res, err := calc.ComputeCalendarWithOrbs(r.Context(), calcStart, calcEnd, loc, orbs)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, fmt.Sprintf("Calculation error: %v", err))
		return
	}

	filter := parseFilterConfig(q)
	res.ApplyFilter(filter)

	// Если задан произвольный период — отсекаем события вне [tStart, tEnd]
	if startStr != "" && endStr != "" {
		lo := tStart.Format("2006-01-02T15:04")
		hi := tEnd.Format("2006-01-02T15:04")
		var kept []astro.CalendarEvent
		for _, e := range res.Events {
			if e.Date >= lo && e.Date <= hi {
				kept = append(kept, e)
			}
		}
		res.Events = kept
	}

	writeCalendarResponse(w, cacheKey, res.Events, gd, tStart, ascSign, utcOffset)

	// Год не в хранилище: достраиваем его в фоне, чтобы следующие месяцы
	// отдавались из файла (11 мс вместо 130 мс). Ошибки не влияют на ответ.
	if !window {
		warmCalendarYearInBackground(year)
	}
}

// writeCalendarResponse собирает компактный ответ, кладёт его в кэш и отдаёт.
// Общий для чтения из хранилища и для расчёта на месте.
func writeCalendarResponse(w http.ResponseWriter, cacheKey string, events []astro.CalendarEvent,
	gd *interactive.GeoData, tStart time.Time, ascSign int, utcOffset *float64) {
	var cal astro.CalendarResponse
	if ascSign >= 0 {
		cal = astro.NewCalendarResponseForSign(events, ascSign)
	} else {
		cal = astro.NewCalendarResponse(events)
	}
	g := geoFrom(gd, utcOffset)
	response := CalendarAPIResponse{
		Schema: cal.Schema,
		Meta:   cal.Meta,
		Geo: ResponseMeta{
			City:               g.City,
			Latitude:           g.Latitude,
			Longitude:          g.Longitude,
			Timezone:           g.Timezone,
			UTCOffset:          g.UTCOffset,
			CityTimezone:       g.CityTimezone,
			TZOverride:         g.TZOverride,
			CalculationTimeUTC: tStart.Format(time.RFC3339),
		},
		AscSign: cal.AscSign,
		Data:    cal.Data,
	}

	jsonBytes, _ := json.Marshal(response)
	cache.Set(cacheKey, jsonBytes, CacheDuration)

	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("X-Cache", "MISS")
	w.WriteHeader(http.StatusOK)
	w.Write(jsonBytes)
}

// Структура ответа /api/translate
type TranslateResponse struct {
	TranslatedText   string `json:"translated_text"`
	DetectedLanguage string `json:"detected_language,omitempty"`
}

// 5. Обработчик /api/translate — бесплатный неофициальный эндпоинт Google Translate
func handleTranslate(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	text := q.Get("q")
	tl := q.Get("tl")
	sl := q.Get("sl")

	if text == "" {
		writeJSONError(w, http.StatusBadRequest, "Parameter 'q' (text) is required")
		return
	}
	if tl == "" {
		tl = "en"
	}
	if sl == "" {
		sl = "auto"
	}

	// Кэширование (ключ включает текст, языки и исходный язык)
	cacheKey := generateCacheKey("translate", q)
	if cachedData, found := cache.Get(cacheKey); found {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("X-Cache", "HIT")
		w.WriteHeader(http.StatusOK)
		w.Write(cachedData)
		return
	}

	googleURL := fmt.Sprintf("https://clients5.google.com/translate_a/t?client=dict-chrome-ex&sl=%s&tl=%s&q=%s",
		url.QueryEscape(sl), url.QueryEscape(tl), url.QueryEscape(text))

	client := &http.Client{Timeout: 15 * time.Second}
	resp, err := client.Get(googleURL)
	if err != nil {
		writeJSONError(w, http.StatusBadGateway, fmt.Sprintf("Translate service error: %v", err))
		return
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		writeJSONError(w, http.StatusBadGateway, fmt.Sprintf("Translate service returned status %d", resp.StatusCode))
		return
	}

	var raw []interface{}
	if err := json.NewDecoder(resp.Body).Decode(&raw); err != nil {
		writeJSONError(w, http.StatusBadGateway, "Invalid response from translate service")
		return
	}
	if len(raw) == 0 {
		writeJSONError(w, http.StatusBadGateway, "Empty response from translate service")
		return
	}

	// Формат ответа зависит от sl:
	//   sl=auto -> [["перевод","язык"]]; явный sl -> ["перевод"]
	translated := ""
	detected := ""
	switch v := raw[0].(type) {
	case string:
		translated = v
	case []interface{}:
		if len(v) > 0 {
			if s, ok := v[0].(string); ok {
				translated = s
			}
		}
		if len(v) > 1 {
			if s, ok := v[1].(string); ok {
				detected = s
			}
		}
	}

	response := TranslateResponse{
		TranslatedText:   translated,
		DetectedLanguage: detected,
	}

	jsonBytes, _ := json.Marshal(response)
	cache.Set(cacheKey, jsonBytes, CacheDuration)

	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("X-Cache", "MISS")
	w.WriteHeader(http.StatusOK)
	w.Write(jsonBytes)
}

// Проверка здоровья
func handleHealth(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	w.Write([]byte(`{"status": "healthy", "engine": "integrated"}`))
}

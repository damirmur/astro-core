// Тесты ручного смещения UTC (tz_override.go): разбор параметра, подписи,
// приоритет над поясом города и попадание в ключ кэша. Расчёт планет здесь
// не нужен — Swiss Ephemeris проверяется контрактными тестами astro3d-e2e.
package main

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/damirmur/swisseph_build/pkg/interactive"
)

func TestOptionalUTCOffset(t *testing.T) {
	cases := []struct {
		in      string
		want    float64
		wantSet bool
		wantErr bool
	}{
		{"", 0, false, false},
		{"0", 0, true, false},
		{"3", 3, true, false},
		{"-11", -11, true, false},
		{"14", 14, true, false},
		{"-12", -12, true, false},
		// Дробные смещения — реальные зоны: 5.5 = UTC+05:30, 5.75 = UTC+05:45.
		{"5.5", 5.5, true, false},
		{"5.75", 5.75, true, false},
		{"-3.5", -3.5, true, false},
		{"5.5001", 5.5, true, false},      // округление до минуты
		{"3.4", 3 + 24.0/60, true, false}, // 3.4 ч = 3:24
		{"-9.5", -9.5, true, false},
		{"15", 0, false, true},
		{"-13", 0, false, true},
		{"-12.6", 0, false, true},
		{"abc", 0, false, true},
		{"NaN", 0, false, true},
	}
	for _, c := range cases {
		q := url.Values{}
		if c.in != "" {
			q.Set("utc_offset", c.in)
		}
		got, err := optionalUTCOffset(q, "utc_offset")
		if (err != nil) != c.wantErr {
			t.Errorf("utc_offset=%q: ошибка %v, ожидалась %v", c.in, err, c.wantErr)
			continue
		}
		if c.wantErr {
			continue
		}
		if (got != nil) != c.wantSet {
			t.Errorf("utc_offset=%q: задано=%v, ожидалось %v", c.in, got != nil, c.wantSet)
			continue
		}
		if got != nil && *got != c.want {
			t.Errorf("utc_offset=%q: %v, ожидалось %v", c.in, *got, c.want)
		}
	}
}

func TestUTCOffsetLabel(t *testing.T) {
	cases := map[float64]string{
		0:     "UTC",
		3:     "UTC+03:00",
		-5:    "UTC-05:00",
		14:    "UTC+14:00",
		-12:   "UTC-12:00",
		5.5:   "UTC+05:30",
		5.75:  "UTC+05:45",
		-3.5:  "UTC-03:30",
		12.75: "UTC+12:45",
	}
	for in, want := range cases {
		if got := utcOffsetLabel(in); got != want {
			t.Errorf("utcOffsetLabel(%v)=%q, ожидалось %q", in, got, want)
		}
	}
}

// Ручное смещение важнее пояса города: 09:00 в UTC+3 — это 06:00 UTC,
// а Europe/Kyiv в январе — 07:00 UTC.
func TestParsePeriodRangeAtPrecedence(t *testing.T) {
	offset := 3.0
	start, end, err := parsePeriodRangeAt("2026-01-15 09:00", "2026-01-15 10:30", "Kyiv", &offset)
	if err != nil {
		t.Fatalf("parsePeriodRangeAt: %v", err)
	}
	if got := start.Format("2006-01-02 15:04"); got != "2026-01-15 06:00" {
		t.Errorf("start=%s, ожидалось 2026-01-15 06:00", got)
	}
	if got := end.Format("2006-01-02 15:04"); got != "2026-01-15 07:30" {
		t.Errorf("end=%s, ожидалось 2026-01-15 07:30", got)
	}

	// Без смещения — прежний путь по поясу города. Геокодер может быть
	// недоступен (нет индекса/сети) — тогда проверяем только приоритет.
	cityStart, _, err := parsePeriodRangeAt("2026-01-15 09:00", "", "Kyiv", nil)
	if err != nil {
		t.Skipf("геокодер недоступен, проверен только приоритет смещения: %v", err)
	}
	if got := cityStart.Format("2006-01-02 15:04"); got != "2026-01-15 07:00" {
		t.Errorf("по городу start=%s, ожидалось 2026-01-15 07:00", got)
	}
	if !cityStart.After(start) {
		t.Error("ручное смещение +3 должно давать более ранний UTC, чем Europe/Kyiv +2")
	}
}

// Историческая карта и DST: фиксированное смещение применяется только на
// выбранный момент, а не по нынешним правилам зоны. 1990-07-01 в Киеве жил
// по летнему времени (+3), но если клиент задал +2 — считаем +2.
func TestParsePeriodRangeAtHistorical(t *testing.T) {
	offset := 2.0
	start, _, err := parsePeriodRangeAt("1990-07-01 12:00", "", "Kyiv", &offset)
	if err != nil {
		t.Fatalf("parsePeriodRangeAt: %v", err)
	}
	if got := start.Format("2006-01-02 15:04"); got != "1990-07-01 10:00" {
		t.Errorf("start=%s, ожидалось 1990-07-01 10:00", got)
	}
	cityStart, _, err := parsePeriodRangeAt("1990-07-01 12:00", "", "Kyiv", nil)
	if err != nil {
		t.Skipf("геокодер недоступен, проверено только фиксированное смещение: %v", err)
	}
	if got := cityStart.Format("2006-01-02 15:04"); got != "1990-07-01 09:00" {
		t.Errorf("по городу start=%s, ожидалось 1990-07-01 09:00 (исторический DST +3)", got)
	}
}

// Отрицательное и нулевое смещение, а также дата без времени.
func TestParsePeriodRangeAtNegativeAndZero(t *testing.T) {
	minus5 := -5.0
	start, end, err := parsePeriodRangeAt("2026-03-10", "", "", &minus5)
	if err != nil {
		t.Fatalf("parsePeriodRangeAt: %v", err)
	}
	if got := start.Format("2006-01-02 15:04"); got != "2026-03-10 05:00" {
		t.Errorf("start=%s, ожидалось 2026-03-10 05:00", got)
	}
	// Конец без явного времени — 23:59 того же дня по выбранному смещению.
	if got := end.Format("2006-01-02 15:04"); got != "2026-03-11 04:59" {
		t.Errorf("end=%s, ожидалось 2026-03-11 04:59", got)
	}

	zero := 0.0
	start, _, err = parsePeriodRangeAt("2026-03-10 10:00", "", "", &zero)
	if err != nil {
		t.Fatalf("parsePeriodRangeAt 0: %v", err)
	}
	if got := start.Format("2006-01-02 15:04"); got != "2026-03-10 10:00" {
		t.Errorf("UTC start=%s, ожидалось 2026-03-10 10:00", got)
	}
}

// geoFrom: подпись пояса — UTC±N, фактический пояс города отдельным полем,
// координаты и дома не меняются.
func TestGeoFromOverride(t *testing.T) {
	gd := geoFrom(ptrGeo(geoTestData()), nil)
	if gd.TZOverride || gd.Timezone != "Europe/Kyiv" || gd.UTCOffset != 2 {
		t.Errorf("без смещения geo=%+v", gd)
	}
	offset := 5.0
	got := geoFrom(ptrGeo(geoTestData()), &offset)
	if !got.TZOverride {
		t.Error("ожидался признак переопределения")
	}
	if got.Timezone != "UTC+05:00" {
		t.Errorf("timezone=%q, ожидалось UTC+05:00", got.Timezone)
	}
	if got.CityTimezone != "Europe/Kyiv" {
		t.Errorf("city_timezone=%q, ожидалось Europe/Kyiv", got.CityTimezone)
	}
	if got.UTCOffset != 5 {
		t.Errorf("utc_offset=%v, ожидалось 5", got.UTCOffset)
	}
	if got.Latitude != 50.45 || got.Longitude != 30.52 {
		t.Errorf("координаты изменились: %+v", got)
	}
}

// Ключ кэша обязан различать разные смещения, иначе второй запрос получит
// ответ первого.
func TestCacheKeyIncludesUTCOffset(t *testing.T) {
	q1 := url.Values{"lat": {"55.75"}, "lon": {"37.61"}, "date": {"1990-05-15"}, "time": {"14:30"}}
	q2 := url.Values{"lat": {"55.75"}, "lon": {"37.61"}, "date": {"1990-05-15"}, "time": {"14:30"}, "utc_offset": {"5"}}
	if generateCacheKey("natal", q1) == generateCacheKey("natal", q2) {
		t.Fatal("utc_offset не попал в ключ кэша natal")
	}
	q3 := url.Values{"start": {"2026-01-01 00:00"}, "end": {"2026-01-02 00:00"}, "period_utc_offset": {"5"}}
	q4 := url.Values{"start": {"2026-01-01 00:00"}, "end": {"2026-01-02 00:00"}, "period_utc_offset": {"6"}}
	if generateCacheKey("natal-period", q3) == generateCacheKey("natal-period", q4) {
		t.Fatal("period_utc_offset не попал в ключ кэша natal-period")
	}
}

// Ошибочное смещение отбивается 400 до расчёта — эфемериды не нужны.
func TestUTCOffsetValidation(t *testing.T) {
	cases := []struct {
		name   string
		h      http.HandlerFunc
		target string
	}{
		{"natal", handleNatal, "/api/v1/natal?lat=55.75&lon=37.61&date=1990-05-15&time=14:30&utc_offset=99"},
		{"synastry", handleSynastry, "/api/v1/synastry?lat=55.75&lon=37.61&date1=1990-05-15&date2=1992-01-01&utc_offset2=abc"},
		{"period", handlePeriod, "/api/v1/period?lat=55.75&lon=37.61&start=2026-01-01%2000:00&end=2026-01-02%2000:00&utc_offset=-13"},
		{"natal-period", handleNatalPeriod, "/api/v1/natal-period?lat=55.75&lon=37.61&date=1990-05-15&period_utc_offset=15"},
		{"returns", handleReturns, "/api/v1/returns?lat=55.75&lon=37.61&date=1990-05-15&ref_date=2026-05-15&ref_utc_offset=99"},
		{"calendar", handleCalendar, "/api/v1/calendar?lat=55.75&lon=37.61&year=2026&utc_offset=99"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			w := httptest.NewRecorder()
			c.h(w, httptest.NewRequest(http.MethodGet, c.target, nil))
			if w.Code != http.StatusBadRequest {
				t.Fatalf("код %d, ожидался 400 (тело %q)", w.Code, w.Body.String())
			}
			if !strings.Contains(w.Body.String(), "utc_offset") {
				t.Errorf("в ошибке нет имени параметра: %q", w.Body.String())
			}
		})
	}
}

// geoTestData — данные геокодера для проверок geoFrom (без сети и индекса).
func geoTestData() interactive.GeoData {
	return interactive.GeoData{
		City:      "Kyiv",
		Latitude:  50.45,
		Longitude: 30.52,
		Timezone:  "Europe/Kyiv",
		UTCOffset: 2,
	}
}

// ptrGeo — указатель на копию геоданных для geoFrom.
func ptrGeo(g interactive.GeoData) *interactive.GeoData { return &g }

// Дробное смещение: 09:00 в UTC+05:30 — это 03:30 UTC, а +05:45 — 03:15.
func TestParsePeriodRangeFractional(t *testing.T) {
	india := 5.5
	start, _, err := parsePeriodRangeAt("2026-01-15 09:00", "", "", &india)
	if err != nil {
		t.Fatalf("parsePeriodRangeAt +05:30: %v", err)
	}
	if got := start.Format("2006-01-02 15:04"); got != "2026-01-15 03:30" {
		t.Errorf("start=%s, ожидалось 2026-01-15 03:30", got)
	}

	nepal := 5.75
	start, _, err = parsePeriodRangeAt("2026-01-15 09:00", "", "", &nepal)
	if err != nil {
		t.Fatalf("parsePeriodRangeAt +05:45: %v", err)
	}
	if got := start.Format("2006-01-02 15:04"); got != "2026-01-15 03:15" {
		t.Errorf("start=%s, ожидалось 2026-01-15 03:15", got)
	}

	// Полупояс с минутами в подписи и в фиксированной зоне.
	if got := utcOffsetLabel(5.5); got != "UTC+05:30" {
		t.Errorf("label=%q", got)
	}
	if off := fixedZone(5.5).String(); off != "UTC+05:30" {
		t.Errorf("fixedZone=%q", off)
	}
}

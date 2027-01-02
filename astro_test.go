// Юнит-тесты astro-core: разбор параметров, JSON ошибок и гейты валидации.
// Расчёты (Swiss Ephemeris) проверяются эталонами в контрактных тестах
// astro3d-e2e, здесь — только то, что не требует CGO.
package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/damirmur/swisseph_build/pkg/astro"
)

func TestWriteJSONError(t *testing.T) {
	cases := []struct {
		name   string
		status int
		msg    string
	}{
		{"обычный текст", http.StatusBadRequest, "Неверный параметр 'year'"},
		{"кавычки внутри", http.StatusBadRequest, `parsing time "1990-13-45 14:30": month out of range`},
		{"переводы строк", http.StatusInternalServerError, "строка 1\nстрока 2"},
		{"юникод и слэши", http.StatusBadGateway, `путь C:\temp\файл и "кавычки"`},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			w := httptest.NewRecorder()
			writeJSONError(w, c.status, c.msg)

			if w.Code != c.status {
				t.Errorf("код %d, ожидался %d", w.Code, c.status)
			}
			if ct := w.Header().Get("Content-Type"); !strings.Contains(ct, "application/json") {
				t.Errorf("Content-Type=%q", ct)
			}
			var out map[string]string
			if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
				t.Fatalf("тело не JSON (%q): %v", w.Body.String(), err)
			}
			if out["error"] != c.msg {
				t.Errorf("error=%q, ожидалось %q", out["error"], c.msg)
			}
		})
	}
}

func TestParseHousesMode(t *testing.T) {
	cases := []struct {
		in      string
		none    bool
		wantErr bool
	}{
		{"", false, false},
		{"full", false, false},
		{"none", true, false},
		{" none ", true, false},
		{"NONE", false, true},
		{"partial", false, true},
	}
	for _, c := range cases {
		q := url.Values{}
		if c.in != "" {
			q.Set("houses", c.in)
		}
		none, err := parseHousesMode(q)
		if (err != nil) != c.wantErr {
			t.Errorf("houses=%q: ошибка %v, ожидалась %v", c.in, err, c.wantErr)
		}
		if err == nil && none != c.none {
			t.Errorf("houses=%q: none=%v, ожидалось %v", c.in, none, c.none)
		}
	}
}

func TestParseHousePoints(t *testing.T) {
	cases := []struct {
		in      string
		want    []int
		wantErr bool
	}{
		{"", nil, false},
		{"1,10", []int{1, 10}, false},
		{" 10 , 1 ", []int{1, 10}, false},
		{"1,1,10", []int{1, 10}, false},
		{"0", nil, true},
		{"13", nil, true},
		{"Asc", nil, true},
		{"1,13", nil, true},
	}
	for _, c := range cases {
		q := url.Values{}
		if c.in != "" {
			q.Set("house_points", c.in)
		}
		got, err := parseHousePoints(q)
		if (err != nil) != c.wantErr {
			t.Errorf("house_points=%q: ошибка %v, ожидалась %v", c.in, err, c.wantErr)
			continue
		}
		if err != nil {
			continue
		}
		if len(got) != len(c.want) {
			t.Errorf("house_points=%q: %v, ожидалось %v", c.in, got, c.want)
			continue
		}
		for i := range got {
			if got[i] != c.want[i] {
				t.Errorf("house_points=%q: %v, ожидалось %v", c.in, got, c.want)
				break
			}
		}
	}
}

func TestParseIDList(t *testing.T) {
	cases := []struct {
		in   string
		want []int
	}{
		{"", nil},
		{"0,1,4", []int{0, 1, 4}},
		{" 0 , 1 ", []int{0, 1}},
		{"0,,1", []int{0, 1}},
		{"abc,2", []int{2}}, // нечисловые пропускаем, не падаем
	}
	for _, c := range cases {
		got := parseIDList(c.in)
		if len(got) != len(c.want) {
			t.Errorf("parseIDList(%q)=%v, ожидалось %v", c.in, got, c.want)
			continue
		}
		for i := range got {
			if got[i] != c.want[i] {
				t.Errorf("parseIDList(%q)=%v, ожидалось %v", c.in, got, c.want)
				break
			}
		}
	}
}

func TestParseAngleList(t *testing.T) {
	got := parseAngleList(" 0 , 90.5 ,, 180 ")
	want := []float64{0, 90.5, 180}
	if len(got) != len(want) {
		t.Fatalf("parseAngleList=%v, ожидалось %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("parseAngleList=%v, ожидалось %v", got, want)
			break
		}
	}
	if l := parseAngleList("abc"); len(l) != 0 {
		t.Errorf("мусор превратился в углы: %v", l)
	}
}

func TestParsePeriodRange(t *testing.T) {
	t.Run("без города: дата и время", func(t *testing.T) {
		start, end, err := parsePeriodRange("2026-01-01 00:00", "2026-01-05 12:30", "")
		if err != nil {
			t.Fatalf("parsePeriodRange: %v", err)
		}
		if want := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC); !start.Equal(want) {
			t.Errorf("start=%v, ожидалось %v", start, want)
		}
		if want := time.Date(2026, 1, 5, 12, 30, 0, 0, time.UTC); !end.Equal(want) {
			t.Errorf("end=%v, ожидалось %v", end, want)
		}
	})

	t.Run("без города: только дата", func(t *testing.T) {
		start, _, err := parsePeriodRange("2026-03-10", "2026-03-11", "")
		if err != nil {
			t.Fatalf("parsePeriodRange: %v", err)
		}
		if want := time.Date(2026, 3, 10, 0, 0, 0, 0, time.UTC); !start.Equal(want) {
			t.Errorf("start=%v, ожидалось %v", start, want)
		}
	})

	t.Run("пустой конец — та же дата", func(t *testing.T) {
		start, end, err := parsePeriodRange("2026-03-10", "", "")
		if err != nil {
			t.Fatalf("parsePeriodRange: %v", err)
		}
		if !start.Equal(end) {
			t.Errorf("start=%v, end=%v — ожидалось равенство", start, end)
		}
	})

	t.Run("мусор — ошибка", func(t *testing.T) {
		for _, in := range [][2]string{{"xxx", "yyy"}, {"2026-13-45", "2026-01-01"}, {"2026-01-01 25:99", "2026-01-02"}} {
			if _, _, err := parsePeriodRange(in[0], in[1], ""); err == nil {
				t.Errorf("%v: ошибки нет, дата принята молча", in)
			}
		}
	})
}

func TestHandleGeoErrors(t *testing.T) {
	get := func(target string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		handleGeo(w, httptest.NewRequest(http.MethodGet, target, nil))
		return w
	}

	t.Run("без города — 400 JSON", func(t *testing.T) {
		w := get("/api/v1/geo")
		if w.Code != http.StatusBadRequest {
			t.Fatalf("код %d", w.Code)
		}
		var out map[string]string
		if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
			t.Fatalf("тело не JSON: %q", w.Body.String())
		}
		if out["error"] == "" {
			t.Error("нет текста ошибки")
		}
	})

	t.Run("мусорный город — 404 JSON", func(t *testing.T) {
		w := get("/api/v1/geo?city=" + url.QueryEscape("Ззззъъъ"))
		if w.Code != http.StatusNotFound {
			t.Fatalf("код %d, тело %q", w.Code, w.Body.String())
		}
		if ct := w.Header().Get("Content-Type"); !strings.Contains(ct, "application/json") {
			t.Errorf("Content-Type=%q", ct)
		}
	})

	t.Run("POST — 405 JSON", func(t *testing.T) {
		w := httptest.NewRecorder()
		handleGeo(w, httptest.NewRequest(http.MethodPost, "/api/v1/geo", nil))
		if w.Code != http.StatusMethodNotAllowed {
			t.Fatalf("код %d", w.Code)
		}
		if !strings.Contains(w.Body.String(), "error") {
			t.Errorf("тело %q", w.Body.String())
		}
	})
}

func TestValidationHandlers(t *testing.T) {
	// Валидация отбивает запрос до расчёта, поэтому эфемериды не нужны.
	call := func(h http.HandlerFunc, target string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		h(w, httptest.NewRequest(http.MethodGet, target, nil))
		return w
	}
	cases := []struct {
		name   string
		h      http.HandlerFunc
		target string
	}{
		{"calendar: год не число", handleCalendar, "/api/v1/calendar?lat=55.75&lon=37.61&year=abc"},
		{"calendar: месяц не число", handleCalendar, "/api/v1/calendar?lat=55.75&lon=37.61&year=2026&month=2026-11"},
		{"calendar: год вне диапазона", handleCalendar, "/api/v1/calendar?lat=55.75&lon=37.61&year=99999"},
		{"period: мусорные даты", handlePeriod, "/api/v1/period?lat=55.75&lon=37.61&start=xxx&end=yyy"},
		{"period-series: мусорные даты", handlePeriodSeries, "/api/v1/period-series?lat=55.75&lon=37.61&start=xxx&end=yyy"},
		{"period: конец раньше начала", handlePeriod, "/api/v1/period?lat=55.75&lon=37.61&start=2026-01-05%2000:00&end=2026-01-01%2000:00"},
		{"period: начало равно концу", handlePeriod, "/api/v1/period?lat=55.75&lon=37.61&start=2026-01-01%2000:00&end=2026-01-01%2000:00"},
		{"period: больше 10 лет", handlePeriod, "/api/v1/period?lat=55.75&lon=37.61&start=2026-01-01%2000:00&end=2037-01-01%2000:00"},
		{"period: недопустимые биты flag", handlePeriod, "/api/v1/period?lat=55.75&lon=37.61&start=2026-01-01%2000:00&end=2026-01-02%2000:00&flag=512"},
		{"period: flag не число", handlePeriod, "/api/v1/period?lat=55.75&lon=37.61&start=2026-01-01%2000:00&end=2026-01-02%2000:00&flag=gelio"},
		{"natal-period: больше 10 лет", handleNatalPeriod, "/api/v1/natal-period?lat=55.75&lon=37.61&date=1990-05-15&time=10:30&start=2026-01-01&end=2037-01-01"},
		{"natal: дата мимо календаря", handleNatal, "/api/v1/natal?lat=55.75&lon=37.61&date=1990-13-45&time=14:30"},
		{"natal: нет даты", handleNatal, "/api/v1/natal?lat=55.75&lon=37.61"},
		{"natal: мусорные начала домов", handleNatal, "/api/v1/natal?lat=55.75&lon=37.61&date=1990-05-15&time=14:30&house_points=Asc"},
		{"natal: начало дома вне 1..12", handleNatal, "/api/v1/natal?lat=55.75&lon=37.61&date=1990-05-15&time=14:30&house_points=13"},
		{"synastry: нет дат", handleSynastry, "/api/v1/synastry?lat=55.75&lon=37.61"},
		{"synastry: дата2 мимо календаря", handleSynastry, "/api/v1/synastry?lat=55.75&lon=37.61&date1=1990-05-15&date2=1990-13-99"},
		{"synastry: мусорные начала домов", handleSynastry, "/api/v1/synastry?lat=55.75&lon=37.61&date1=1990-05-15&date2=1992-01-01&house_points=0"},
		{"natal-period: нет даты", handleNatalPeriod, "/api/v1/natal-period?lat=55.75&lon=37.61"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			w := call(c.h, c.target)
			if w.Code != http.StatusBadRequest {
				t.Fatalf("код %d, ожидался 400 (тело %q)", w.Code, w.Body.String())
			}
			var out map[string]string
			if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
				t.Fatalf("тело не JSON (%q): %v", w.Body.String(), err)
			}
			if out["error"] == "" {
				t.Error("пустой текст ошибки")
			}
		})
	}
}

func TestHealthz(t *testing.T) {
	w := httptest.NewRecorder()
	handleHealth(w, httptest.NewRequest(http.MethodGet, "/healthz", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("код %d", w.Code)
	}
	var out map[string]string
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
		t.Fatalf("тело не JSON: %v", err)
	}
	if out["status"] != "healthy" {
		t.Errorf("status=%q", out["status"])
	}
}

func TestParsePeriodFlag(t *testing.T) {
	cases := []struct {
		in      string
		want    int
		wantErr bool
	}{
		{"", periodFlagTopo, false},
		{"260", periodFlagTopo, false},
		{"268", periodFlagHelio, false},
		// Эквивалентные наборы битов канонизируются в два режима.
		{"258", periodFlagTopo, false},
		{"266", periodFlagHelio, false},
		{"0", periodFlagTopo, false},
		{"8", periodFlagHelio, false},
		{"512", 0, true}, // SEFLG_NOGDEFL не разрешён
		{"-1", 0, true},
		{"999", 0, true},
		{"abc", 0, true},
	}
	for _, c := range cases {
		q := url.Values{}
		if c.in != "" {
			q.Set("flag", c.in)
		}
		got, err := parsePeriodFlag(q)
		if (err != nil) != c.wantErr {
			t.Errorf("flag=%q: ошибка %v, ожидалась %v", c.in, err, c.wantErr)
			continue
		}
		if !c.wantErr && got != c.want {
			t.Errorf("flag=%q: режим %d, ожидался %d", c.in, got, c.want)
		}
	}
}

func TestPeriodFlagsByMode(t *testing.T) {
	topo := periodCalcFlags(periodFlagTopo)
	if topo&astro.FlagHeliocentric != 0 {
		t.Fatal("топо-режим не должен включать SEFLG_HELCTR")
	}
	if topo&astro.FlagSwissEph == 0 || topo&astro.FlagSpeed == 0 {
		t.Fatalf("топо-режим должен считать SWIEPH|SPEED, получено %d", topo)
	}
	helio := periodCalcFlags(periodFlagHelio)
	if helio&astro.FlagHeliocentric == 0 {
		t.Fatal("гелио-режим должен включать SEFLG_HELCTR")
	}
}

// 260/268 обязаны давать разные ключи кэша: иначе 24 часа отдаётся чужой режим.
func TestCacheKeyPeriodIncludesFlag(t *testing.T) {
	base := url.Values{
		"start": {"2026-01-01 00:00"}, "end": {"2026-01-05 00:00"},
		"step": {"24"}, "flag": {"260"},
	}
	helio := url.Values{
		"start": {"2026-01-01 00:00"}, "end": {"2026-01-05 00:00"},
		"step": {"24"}, "flag": {"268"},
	}
	if generateCacheKey("period", base) == generateCacheKey("period", helio) {
		t.Fatal("flag должен менять ключ кэша периода")
	}
}

func TestCacheKeyIgnoresJunkParams(t *testing.T) {
	a := url.Values{"city": {"Москва"}, "date": {"1990-05-15"}, "x": {"1"}}
	b := url.Values{"city": {"Москва"}, "date": {"1990-05-15"}, "x": {"2"}, "utm_source": {"tg"}}
	if generateCacheKey("natal", a) != generateCacheKey("natal", b) {
		t.Fatal("мусорные параметры не должны менять ключ кэша")
	}
	c := url.Values{"city": {"Москва"}, "date": {"1990-05-16"}}
	if generateCacheKey("natal", a) == generateCacheKey("natal", c) {
		t.Fatal("значимый параметр date должен менять ключ")
	}
}

func TestCacheKeyCalendarRange(t *testing.T) {
	month := url.Values{"year": {"2031"}, "month": {"3"}, "city": {"Москва"}}
	window := url.Values{"year": {"2031"}, "month": {"3"}, "city": {"Москва"},
		"start": {"2031-03-10"}, "end": {"2031-03-12"}}
	if generateCacheKey("calendar", month) == generateCacheKey("calendar", window) {
		t.Fatal("start/end должны менять ключ календаря: иначе окно отдаётся как месяц")
	}
	other := url.Values{"year": {"2031"}, "month": {"3"}, "city": {"Москва"},
		"start": {"2031-03-20"}, "end": {"2031-03-22"}}
	if generateCacheKey("calendar", window) == generateCacheKey("calendar", other) {
		t.Fatal("разные окна должны давать разные ключи")
	}
	filtered := url.Values{"year": {"2031"}, "month": {"3"}, "city": {"Москва"}, "event_types": {"noC,exA"}}
	if generateCacheKey("calendar", month) == generateCacheKey("calendar", filtered) {
		t.Fatal("event_types должен менять ключ календаря")
	}
}

func TestMemoryCacheLimits(t *testing.T) {
	c := newMemoryCache(3, 100)
	for i := 0; i < 10; i++ {
		c.Set(string(rune('a'+i)), []byte(strings.Repeat("x", 40)), time.Hour)
	}
	if len(c.items) > 3 {
		t.Fatalf("записей %d, лимит 3", len(c.items))
	}
	if c.bytes > 100 {
		t.Fatalf("байт %d, лимит 100", c.bytes)
	}
	total := 0
	for _, v := range c.items {
		total += len(v.Response)
	}
	if int64(total) != c.bytes {
		t.Fatalf("счётчик байт %d не совпадает с суммой %d", c.bytes, total)
	}
}

func TestPeriodBounds(t *testing.T) {
	start := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	cases := []struct {
		name     string
		start    time.Time
		end      time.Time
		step     int
		ok       bool
		wantStep int
	}{
		{"год посуточно", start, start.AddDate(1, 0, 0), 24, true, 24},
		{"десять лет посуточно", start, start.AddDate(10, 0, 0), 24, true, 24},
		{"больше десяти лет", start, start.AddDate(11, 0, 0), 24, false, 24},
		{"год почасово", start, start.AddDate(1, 0, 0), 1, true, 2},
		{"пять лет почасово", start, start.AddDate(5, 0, 0), 1, true, 9},
		{"ровно 5000 срезов", start, start.Add(4999 * time.Hour), 1, true, 1},
		{"5001 срез", start, start.Add(5000 * time.Hour), 1, true, 2},
		{"нулевой шаг → сутки", start, start.AddDate(0, 0, 2), 0, true, 24},
		{"огромный шаг не переполняет Duration", start, start.AddDate(5, 0, 0), 2562048, true, maxPeriodHours},
		{"шаг 2^51 не даёт деления на ноль", start, start.AddDate(5, 0, 0), 1 << 51, true, maxPeriodHours},
		{"конец раньше начала", start.AddDate(0, 0, 1), start, 24, false, 24},
		{"начало равно концу", start, start, 24, false, 24},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			step, err := clampPeriodStep(c.start, c.end, c.step)
			if c.ok && err != nil {
				t.Fatalf("ожидалось ok, получено %v", err)
			}
			if !c.ok {
				if err == nil {
					t.Fatal("ожидалась ошибка")
				}
				return
			}
			if step != c.wantStep {
				t.Fatalf("шаг=%d, ожидался %d", step, c.wantStep)
			}
			if n := periodSlices(c.start, c.end, step); n > maxPeriodSlices {
				t.Fatalf("срезов=%d больше максимума %d", n, maxPeriodSlices)
			}
		})
	}
}

// Слишком мелкий шаг периода не даёт 400: обработчик сам увеличивает его
// до минимального целого, чтобы срезов было ≤5000, и кэширует по фактическому
// шагу (повтор с уже увеличенным step попадает в тот же ключ).
func TestPeriodAutoClampStep(t *testing.T) {
	u := "/api/v1/period?lat=55.75&lon=37.61&start=2026-01-01%2000:00&end=2026-08-01%2000:00&step=1"
	w := httptest.NewRecorder()
	handlePeriod(w, httptest.NewRequest(http.MethodGet, u, nil))
	if w.Code != http.StatusOK {
		t.Fatalf("код %d: %s", w.Code, w.Body.String())
	}
	var out struct {
		Data struct {
			Date []time.Time `json:"date"`
		} `json:"data"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
		t.Fatalf("тело не JSON: %v", err)
	}
	if len(out.Data.Date) < 2 || len(out.Data.Date) > maxPeriodSlices {
		t.Fatalf("срезов %d, ожидалось 2..%d", len(out.Data.Date), maxPeriodSlices)
	}
	if gap := out.Data.Date[1].Sub(out.Data.Date[0]); gap != 2*time.Hour {
		t.Fatalf("шаг %v, ожидался 2h", gap)
	}
	w2 := httptest.NewRecorder()
	handlePeriod(w2, httptest.NewRequest(http.MethodGet,
		"/api/v1/period?lat=55.75&lon=37.61&start=2026-01-01%2000:00&end=2026-08-01%2000:00&step=2", nil))
	if w2.Code != http.StatusOK || w2.Header().Get("X-Cache") != "HIT" {
		t.Fatalf("повтор с фактическим step: код %d, X-Cache=%q", w2.Code, w2.Header().Get("X-Cache"))
	}
	// Обратный порядок: первым считается step=2, затем step=1 после подъёма
	// шага должен попасть в уже готовую запись (второй lookup после clamp).
	base := "/api/v1/period?lat=55.75&lon=37.61&start=2025-01-01%2000:00&end=2025-08-01%2000:00&step="
	w3 := httptest.NewRecorder()
	handlePeriod(w3, httptest.NewRequest(http.MethodGet, base+"2", nil))
	if w3.Code != http.StatusOK {
		t.Fatalf("step=2: код %d: %s", w3.Code, w3.Body.String())
	}
	w4 := httptest.NewRecorder()
	handlePeriod(w4, httptest.NewRequest(http.MethodGet, base+"1", nil))
	if w4.Code != http.StatusOK || w4.Header().Get("X-Cache") != "HIT" {
		t.Fatalf("step=1 после step=2: код %d, X-Cache=%q", w4.Code, w4.Header().Get("X-Cache"))
	}
}

// Огромный step из query (переполнение time.Duration или деление на ноль)
// не должен вешать/ронять расчёт: шаг ограничивается maxPeriodHours.
func TestPeriodHugeStep(t *testing.T) {
	call := func(h http.HandlerFunc, target string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		h(w, httptest.NewRequest(http.MethodGet, target, nil))
		return w
	}
	w := call(handlePeriod, "/api/v1/period?lat=55.75&lon=37.61&start=2026-01-01%2000:00&end=2026-01-02%2000:00&step=2251799813685248")
	if w.Code != http.StatusOK {
		t.Fatalf("period: код %d: %s", w.Code, w.Body.String())
	}
	wn := call(handleNatalPeriod, "/api/v1/natal-period?lat=55.75&lon=37.61&date=1990-05-15&time=10:30&start=2026-01-01&end=2026-01-02&step=2562048")
	if wn.Code != http.StatusOK {
		t.Fatalf("natal-period: код %d: %s", wn.Code, wn.Body.String())
	}
	var out struct {
		Data struct {
			Transits struct {
				Date []time.Time `json:"date"`
			} `json:"transits"`
		} `json:"data"`
	}
	if err := json.Unmarshal(wn.Body.Bytes(), &out); err != nil {
		t.Fatalf("тело не JSON: %v", err)
	}
	if len(out.Data.Transits.Date) != 1 {
		t.Fatalf("natal-period срезов %d, ожидался 1", len(out.Data.Transits.Date))
	}
}

// toPeriodSeriesData склеивает долготы и скорости в пары [lon, speed] и не
// теряет тела, у которых скорости короче (обрезанный ответ).
func TestToPeriodSeriesData(t *testing.T) {
	in := astro.PeriodData{
		Date:    []string{"2026-01-01T00:00:00Z", "2026-01-02T00:00:00Z"},
		Planets: map[string][]float64{"0": {10, 11}, "1": {20, 21}},
		Speed:   map[string][]float64{"0": {1}, "1": {2, 3}},
	}
	out := toPeriodSeriesData(in)
	if len(out.Dates) != 2 || out.Dates[1] != in.Date[1] {
		t.Fatalf("даты потерялись: %+v", out.Dates)
	}
	if got := out.Series["0"]; len(got) != 2 || got[0] != [2]float64{10, 1} || got[1] != [2]float64{11, 0} {
		t.Fatalf("серия Солнца: %+v", got)
	}
	if got := out.Series["1"]; got[1] != [2]float64{21, 3} {
		t.Fatalf("серия Луны: %+v", got)
	}
}

// Ключ кэша синастрии обязан учитывать координаты: иначе карты с одинаковыми
// датой/минутой, но разными городами, 24 часа получают дома первого запроса.
func TestCacheKeySynastryIncludesCoordinates(t *testing.T) {
	base := func(lat, lon string) url.Values {
		return url.Values{
			"date1": {"1990-05-15"}, "time1": {"11:30"},
			"date2": {"1988-03-02"}, "time2": {"07:45"},
			"hsys": {"P"}, "lat": {lat}, "lon": {lon},
		}
	}
	moscow := generateCacheKey("synastry", base("55.75", "37.61"))
	equator := generateCacheKey("synastry", base("0", "0"))
	if moscow == equator {
		t.Fatal("ключ синастрии не зависит от lat/lon — вернётся чужая карта домов")
	}
	// Мусорные параметры (utm, случайный &x=) на ключ влиять не должны.
	noisy := base("55.75", "37.61")
	noisy.Set("utm_source", "vk")
	noisy.Set("x", "12345")
	if got := generateCacheKey("synastry", noisy); got != moscow {
		t.Errorf("посторонние параметры меняют ключ: %s != %s", got, moscow)
	}
	// Повторный тот же набор — тот же ключ.
	if again := generateCacheKey("synastry", base("55.75", "37.61")); again != moscow {
		t.Error("ключ нестабилен для одинаковых параметров")
	}
	// Начала домов меняют тело ответа — обязаны менять и ключ.
	withHouses := base("55.75", "37.61")
	withHouses.Set("house_points", "1,10")
	if got := generateCacheKey("synastry", withHouses); got == moscow {
		t.Error("house_points не попал в ключ кэша — вернётся ответ без аспектов к домам")
	}
}

// Фоновое достраивание года не должно запускаться дважды для одного года.
func TestWarmCalendarYearDedup(t *testing.T) {
	calendarWarmMu.Lock()
	prev := calendarWarm
	calendarWarm = map[int]bool{}
	calendarWarmMu.Unlock()
	defer func() {
		calendarWarmMu.Lock()
		calendarWarm = prev
		calendarWarmMu.Unlock()
	}()

	// Эмулируем уже идущий расчёт, не поднимая горутину с задержкой.
	calendarWarmMu.Lock()
	calendarWarm[2031] = true
	calendarWarmMu.Unlock()

	warmCalendarYearInBackground(2031)
	calendarWarmMu.Lock()
	still := calendarWarm[2031]
	calendarWarmMu.Unlock()
	if !still {
		t.Fatal("повторный вызов сбросил отметку о фоновом расчёте")
	}
}

// place — только подпись места для координатного режима: ограничиваем длину,
// пустое значение даёт прежний «Coordinates Mode».
func TestRequestPlace(t *testing.T) {
	q := url.Values{}
	if got := requestPlace(q, "Coordinates Mode"); got != "Coordinates Mode" {
		t.Fatalf("пустой place: %q", got)
	}
	q.Set("place", "  Берлин  ")
	if got := requestPlace(q, "Coordinates Mode"); got != "Берлин" {
		t.Fatalf("place не обрезан: %q", got)
	}
	q.Set("place", strings.Repeat("я", 200))
	if got := []rune(requestPlace(q, "Coordinates Mode")); len(got) != 80 {
		t.Fatalf("длина place = %d, ожидалась 80", len(got))
	}
}

// Подпись места не должна менять ключ кэша: иначе одна и та же карта с
// разными названиями города занимает несколько записей.
func TestCacheKeyIgnoresPlace(t *testing.T) {
	base := url.Values{"date": {"1990-05-15"}, "time": {"11:30"}, "lat": {"52.52"}, "lon": {"13.4"}}
	berlin := generateCacheKey("natal", base)
	base.Set("place", "Берлин")
	if got := generateCacheKey("natal", base); got != berlin {
		t.Fatal("place попал в ключ кэша")
	}
}

// place — подпись города в geo для координатного режима (релокация).
func TestNatalPlaceLabel(t *testing.T) {
	u := "/api/v1/natal?lat=52.52&lon=13.4&date=1990-05-15&time=10:30&place=" + url.QueryEscape("Берлин")
	w := httptest.NewRecorder()
	handleNatal(w, httptest.NewRequest(http.MethodGet, u, nil))
	if w.Code != http.StatusOK {
		t.Fatalf("код %d: %s", w.Code, w.Body.String())
	}
	var out struct {
		Geo struct {
			City string `json:"city"`
		} `json:"geo"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
		t.Fatalf("тело не JSON: %v", err)
	}
	if out.Geo.City != "Берлин" {
		t.Fatalf("geo.city = %q, ожидался Берлин", out.Geo.City)
	}
}

// place — подпись места и для натально-транзитного периода (релокация).
func TestNatalPeriodPlaceLabel(t *testing.T) {
	u := "/api/v1/natal-period?lat=52.52&lon=13.4&date=1990-05-15&time=10:30&start=2026-01-01&end=2026-01-02&step=24&place=" + url.QueryEscape("Берлин")
	w := httptest.NewRecorder()
	handleNatalPeriod(w, httptest.NewRequest(http.MethodGet, u, nil))
	if w.Code != http.StatusOK {
		t.Fatalf("код %d: %s", w.Code, w.Body.String())
	}
	var out struct {
		Geo struct {
			Natal struct {
				City string `json:"city"`
			} `json:"natal"`
		} `json:"geo"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
		t.Fatalf("тело не JSON: %v", err)
	}
	if out.Geo.Natal.City != "Берлин" {
		t.Fatalf("geo.natal.city = %q, ожидался Берлин", out.Geo.Natal.City)
	}
}

// Фигуры (patterns) должны доезжать во всех вариантах data: натал, космограмма,
// синастрия (обе карты) и natal-period без домов.
func TestNatalPatternsPayloads(t *testing.T) {
	lons := []float64{15, 40, 22, 60, 310, 95, 130, 150, 170, 110} // bucket_bowl
	positions := make([]astro.Position, 0, len(lons))
	points := make([]astro.PlanetPoint, 0, len(lons))
	for i, lon := range lons {
		positions = append(positions, astro.Position{ID: i, Longitude: lon})
		points = append(points, astro.PlanetPoint{ID: i, Longitude: lon})
	}
	res := &astro.AstroResult{Planets: positions}

	full, ok := natalPayload(res, false, nil).(astro.NatalData)
	if !ok {
		t.Fatalf("natalPayload(full) вернул %T", natalPayload(res, false, nil))
	}
	if full.Patterns.Jones.Type != astro.JonesBucket || full.Patterns.Schema != astro.PatternsSchema {
		t.Fatalf("natal patterns = %+v", full.Patterns)
	}

	none, ok := natalPayload(res, true, nil).(natalDataNoHouses)
	if !ok {
		t.Fatalf("natalPayload(none) вернул %T", natalPayload(res, true, nil))
	}
	if none.Patterns.Jones.Type != astro.JonesBucket || none.Patterns.Jones.Handle != "Mars" {
		t.Fatalf("houses=none patterns = %+v", none.Patterns)
	}

	syn := &astro.AstroResult{Planets: positions, PlanetsB: positions}
	synNone, ok := synastryPayload(syn, true, nil).(synastryDataNoHouses)
	if !ok {
		t.Fatalf("synastryPayload(none) вернул %T", synastryPayload(syn, true, nil))
	}
	if synNone.Chart1.Patterns.Jones.Type != astro.JonesBucket || synNone.Chart2.Patterns.Jones.Type != astro.JonesBucket {
		t.Fatalf("synastry patterns chart1=%+v chart2=%+v", synNone.Chart1.Patterns, synNone.Chart2.Patterns)
	}

	period := &astro.NatalPeriodData{Natal: astro.NatalData{Planets: points, Patterns: astro.DetectPatterns(points)}}
	periodNone := natalPeriodWithoutHouses(period)
	if periodNone.Natal.Patterns.Jones.Type != astro.JonesBucket {
		t.Fatalf("natal-period patterns = %+v", periodNone.Natal.Patterns)
	}

	b, err := json.Marshal(none)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), `"patterns":{`) || !strings.Contains(string(b), `"type":"bucket"`) {
		t.Fatalf("в JSON нет patterns: %s", b)
	}
}

func TestParseOrbMap(t *testing.T) {
	got, err := parseOrbMap("0:6, 45:2.5,90:8")
	if err != nil {
		t.Fatalf("неожиданная ошибка: %v", err)
	}
	if len(got) != 3 || got[0] != 6 || got[45] != 2.5 || got[90] != 8 {
		t.Fatalf("разобрано неверно: %#v", got)
	}
	for _, bad := range []string{"0", "0:6,abc:1", "33:3", "90:20", "90:-1", "5:6"} {
		if _, err := parseOrbMap(bad); err == nil {
			t.Errorf("orbs=%q: ожидалась ошибка", bad)
		}
	}
	if got, err := parseOrbMap(""); err != nil || got != nil {
		t.Errorf("пустой orbs: %#v, %v", got, err)
	}
}

func TestParseFilterConfigAspectAngles(t *testing.T) {
	q := url.Values{}
	q.Set("aspects", "0,45,90")
	f := parseFilterConfig(q)
	for _, name := range []string{"Conjunction", "Semisquare", "Square", "0", "45", "90"} {
		if !f.AspectTypes[name] {
			t.Errorf("AspectTypes не содержит %q: %#v", name, f.AspectTypes)
		}
	}
	if f.AspectTypes["Trine"] {
		t.Errorf("Trine не должен попадать при aspects=0,45,90")
	}
}

func TestOrbsAreCalendarDefault(t *testing.T) {
	if !orbsAreCalendarDefault(nil) {
		t.Fatal("пустые orbs должны использовать хранилище")
	}
	if !orbsAreCalendarDefault(map[float64]float64{0: 6, 60: 4, 90: 5, 120: 6, 180: 4}) {
		t.Fatal("стандартные мажорные орбисы должны использовать хранилище")
	}
	if orbsAreCalendarDefault(map[float64]float64{0: 6, 90: 5}) {
		t.Fatal("подмножество орбисов должно считаться на месте (в хранилище все 5 аспектов)")
	}
	if orbsAreCalendarDefault(map[float64]float64{0: 6, 45: 2}) {
		t.Fatal("минорный аспект должен считаться на месте")
	}
	if orbsAreCalendarDefault(map[float64]float64{90: 8}) {
		t.Fatal("нестандартный орб должен считаться на месте")
	}
}

func TestPatternOrbsBridge(t *testing.T) {
	set := astro.DetectPatternsWithOrbs(nil, map[float64]float64{0: 6, 60: 4, 90: 5, 120: 6, 150: 3, 180: 4})
	if set.Schema != astro.PatternsSchema || set.Configurations == nil {
		t.Fatalf("DetectPatternsWithOrbs: %+v", set)
	}
	for _, bad := range []string{"150:3", "0:6,90:5,150:3"} {
		if _, err := parseOrbMap(bad); err != nil {
			t.Fatalf("parseOrbMap(%q): %v", bad, err)
		}
	}
}

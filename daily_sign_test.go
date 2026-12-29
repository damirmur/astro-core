package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/damirmur/swisseph_build/pkg/astro"
)

func TestParseDailySign(t *testing.T) {
	cases := map[string]struct {
		sign int
		ok   bool
	}{
		"7":         {7, true},
		"0":         {0, true},
		"11":        {11, true},
		"12":        {0, false},
		"-1":        {0, false},
		"Скорпион":  {7, true},
		"scorpio":   {7, true},
		" Scorpio ": {7, true},
		"":          {0, false},
		"мусор":     {0, false},
	}
	for in, want := range cases {
		got, ok := parseDailySign(in)
		if ok != want.ok || (ok && got != want.sign) {
			t.Errorf("parseDailySign(%q) = %d,%v; ожидалось %d,%v", in, got, ok, want.sign, want.ok)
		}
	}
}

func TestDailySignEventHousesScorpio(t *testing.T) {
	// у фикстуры Луна 162° (Дева), Солнце 221° (Скорпион): 11-й и 1-й солнечные дома Скорпиона
	e := testDailyEvents()[1]
	got := dailySignEventHouses(e, 7)
	if len(got) != 2 || got[0] != 11 || got[1] != 1 {
		t.Fatalf("дома события: %v, ожидалось [11 1]", got)
	}
	// Для Скорпиона Телец = 7-й, Водолей = 4-й.
	moonPluto := astro.CompactEvent{
		Type:    "exA",
		Planets: []string{"1", "9"},
		Aspect:  "90",
		Degrees: []int{34, 304}, // 4° Тельца, 4° Водолея
	}
	got = dailySignEventHouses(moonPluto, 7)
	if len(got) != 2 || got[0] != 7 || got[1] != 4 {
		t.Fatalf("дома Луна–Плутон: %v, ожидалось [7 4]", got)
	}
}

func TestDailySignVoidForDay(t *testing.T) {
	loc := testMSK(t)
	ev := testDailyEvents()
	ev[2].Date = "2026-11-03T22:22"
	ev[2].VoidEnd = "2026-11-04T14:18"
	got := dailySignVoidForDay("2026-11-04", ev, loc)
	if len(got) != 1 || !strings.Contains(got[0].Start, "2026-11-03T22:22") || !strings.Contains(got[0].End, "2026-11-04T14:18") {
		t.Fatalf("VOC дня: %+v", got)
	}
	if got := dailySignVoidForDay("2026-11-05", ev, loc); len(got) != 0 {
		t.Fatalf("VOC не должен попадать на 5 ноября: %+v", got)
	}
}

// TestHandleDailySignIntegration — реальный расчёт на 20.12.2026, UTC+5,
// Скорпион: Луна в Тельце — 7-й солнечный дом; утренний квадрат Луна–Плутон
// раскладывается в 7-й и 4-й дома.
func TestHandleDailySignIntegration(t *testing.T) {
	t.Setenv("EPHE_PATH", testEphePath(t))
	req := httptest.NewRequest(http.MethodGet, "/api/daily/sign?sign=7&date=2026-12-20&offset=5&days=1", nil)
	w := httptest.NewRecorder()
	handleDailySign(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("код %d: %s", w.Code, w.Body.String())
	}
	var out dailySignResponse
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
		t.Fatalf("JSON: %v\n%s", err, w.Body.String())
	}
	if !out.OK || out.Sign != 7 || out.SignName != "Скорпион" || len(out.Data) != 1 {
		t.Fatalf("ответ: %+v", out)
	}
	day := out.Data[0]
	if day.Moon.Sign != 1 || day.Moon.SignName != "Телец" || day.Moon.House != 7 {
		t.Fatalf("Луна: %+v, ожидался Телец в 7-м доме", day.Moon)
	}
	found := false
	for _, ev := range day.Exact {
		if ev.Type != "exA" || len(ev.Planets) != 2 || len(ev.Houses) != 2 {
			continue
		}
		pair := map[string]bool{ev.Planets[0]: true, ev.Planets[1]: true}
		houses := map[int]bool{ev.Houses[0]: true, ev.Houses[1]: true}
		if pair["1"] && pair["9"] && houses[7] && houses[4] {
			found = true
		}
	}
	if !found {
		t.Fatalf("нет точного события Луна–Плутон с домами 7 и 4: %+v", day.Exact)
	}
	for _, bg := range day.Background {
		if bg.P1 == "1" || bg.P2 == "1" {
			t.Fatalf("Луна не должна быть в фоновых аспектах: %+v", bg)
		}
		if len(bg.Houses) != 2 || bg.Phase == "" {
			t.Fatalf("фон без домов/фазы: %+v", bg)
		}
	}
	if len(day.Summary) == 0 || !strings.Contains(strings.Join(day.Summary, " "), "7-й солнечный дом") {
		t.Fatalf("в summary нет 7-го дома: %+v", day.Summary)
	}
}

// TestHandleDailyFileDelegatesSign — публичный путь /api/daily?sign=… работает
// без отдельного location в nginx.
func TestHandleDailyFileDelegatesSign(t *testing.T) {
	t.Setenv("EPHE_PATH", testEphePath(t))
	req := httptest.NewRequest(http.MethodGet, "/api/daily?sign=scorpio&date=2026-12-20&offset=5", nil)
	w := httptest.NewRecorder()
	handleDailyFile(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("код %d: %s", w.Code, w.Body.String())
	}
	if !strings.Contains(w.Body.String(), `"sign_name":"Скорпион"`) {
		t.Fatalf("ответ не похож на знаковый прогноз: %s", w.Body.String())
	}
}

func TestHandleDailySignFractionalOffset(t *testing.T) {
	t.Setenv("EPHE_PATH", testEphePath(t))
	req := httptest.NewRequest(http.MethodGet, "/api/daily/sign?sign=7&date=2026-12-20&offset=5.5&days=1", nil)
	w := httptest.NewRecorder()
	handleDailySign(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("код %d: %s", w.Code, w.Body.String())
	}
	var out dailySignResponse
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
		t.Fatalf("JSON: %v", err)
	}
	if out.TZ != "UTC+05:30" {
		t.Fatalf("TZ=%q, ожидался UTC+05:30", out.TZ)
	}
	if len(out.Data) != 1 || out.Data[0].UTCOffset != 5.5 {
		t.Fatalf("день: %+v", out.Data)
	}
	for _, off := range []string{"-12", "-12.5", "14", "14.5"} {
		u := "/api/daily/sign?sign=7&date=2026-12-20&offset=" + off + "&days=1"
		req := httptest.NewRequest(http.MethodGet, u, nil)
		w := httptest.NewRecorder()
		handleDailySign(w, req)
		want := http.StatusOK
		if off == "-12.5" || off == "14.5" {
			want = http.StatusBadRequest
		}
		if w.Code != want {
			t.Errorf("%s: код %d, ожидался %d", u, w.Code, want)
		}
	}
	// Публичный путь /api/daily?sign=… понимает дробный offset так же.
	rec := httptest.NewRecorder()
	handleDailyFile(rec, httptest.NewRequest(http.MethodGet, "/api/daily?sign=7&date=2026-12-20&offset=5.5", nil))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"tz":"UTC+05:30"`) {
		t.Fatalf("public path: код %d: %s", rec.Code, rec.Body.String())
	}
	// Повторный запрос берётся из кэша даже при занятом heavy-слоте.
	req = httptest.NewRequest(http.MethodGet, "/api/daily/sign?sign=7&date=2026-12-20&offset=5.5&days=1", nil)
	var releases []func()
	for {
		r, ok := heavy.tryAcquire()
		if !ok {
			break
		}
		releases = append(releases, r)
	}
	w = httptest.NewRecorder()
	handleDailySign(w, req)
	for _, r := range releases {
		r()
	}
	if w.Code != http.StatusOK {
		t.Fatalf("кэш при занятом heavy: код %d", w.Code)
	}
}

func TestHandleDailySignValidation(t *testing.T) {
	cases := []string{
		"/api/daily/sign?sign=99",
		"/api/daily/sign?sign=7&offset=99",
		"/api/daily/sign?sign=7&offset=nan",
		"/api/daily/sign?sign=7&date=2026-13-40",
		"/api/daily/sign?sign=7&days=0",
		"/api/daily/sign?sign=7&days=8",
	}
	for _, u := range cases {
		req := httptest.NewRequest(http.MethodGet, u, nil)
		w := httptest.NewRecorder()
		handleDailySign(w, req)
		if w.Code != http.StatusBadRequest {
			t.Errorf("%s: код %d, ожидался 400", u, w.Code)
		}
	}
}

func TestDailySignPhase(t *testing.T) {
	cases := []struct {
		name                  string
		lon1, lon2, s1, s2, a float64
		want                  string
	}{
		{"сходящийся квадрат", 0, 100, 1, 0, 90, "applying"},
		{"расходящийся квадрат", 0, 80, 1, 0, 90, "separating"},
		{"точное соединение", 0, 0, 1, 0, 0, "exact"},
		{"соединение через 360°", 355, 0, 1, 0, 0, "applying"},
		{"ретроградное расхождение", 0, 100, -1, 0, 90, "separating"},
	}
	for _, c := range cases {
		if got := dailySignPhase(c.lon1, c.lon2, c.s1, c.s2, c.a); got != c.want {
			t.Errorf("%s: dailySignPhase = %q, ожидалось %q", c.name, got, c.want)
		}
	}
}

func TestDailySignLunarDay(t *testing.T) {
	loc := testMSK(t)
	events := []astro.CompactEvent{
		{Date: "2026-11-03T23:00", Type: "lunD", Sign: intPtr(4)},
		{Date: "2026-11-04T19:45", Type: "lunD", Sign: intPtr(12)},
		{Date: "2026-11-05T00:30", Type: "lunD", Sign: intPtr(13)},
	}
	if day, q := dailySignLunarDay("2026-11-04", events, loc); day != 12 || q != "II четверть" {
		t.Fatalf("лунный день на 4 ноября: %d, %q; ожидались 12 и II четверть", day, q)
	}
	if day, q := dailySignLunarDay("2026-11-03", events, loc); day != 4 || q != "I четверть" {
		t.Fatalf("лунный день на 3 ноября: %d, %q; ожидались 4 и I четверть", day, q)
	}
}

func TestHandleDailySignMultiDayOffsets(t *testing.T) {
	t.Setenv("EPHE_PATH", testEphePath(t))
	for _, off := range []int{-11, 0, 5, 12} {
		u := "/api/daily/sign?sign=7&date=2026-12-20&offset=" + strconv.Itoa(off) + "&days=3"
		req := httptest.NewRequest(http.MethodGet, u, nil)
		w := httptest.NewRecorder()
		handleDailySign(w, req)
		if w.Code != http.StatusOK {
			t.Fatalf("%s: код %d: %s", u, w.Code, w.Body.String())
		}
		var out dailySignResponse
		if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
			t.Fatalf("%s: JSON: %v", u, err)
		}
		if out.TZ != dailySignLoc(off).String() {
			t.Errorf("%s: TZ %q, ожидалось %q", u, out.TZ, dailySignLoc(off).String())
		}
		if len(out.Data) != 3 {
			t.Fatalf("%s: дней %d, ожидалось 3", u, len(out.Data))
		}
		for i, want := range []string{"2026-12-20", "2026-12-21", "2026-12-22"} {
			if out.Data[i].Date != want {
				t.Errorf("%s: день %d = %q, ожидалось %q", u, i, out.Data[i].Date, want)
			}
			if out.Data[i].Moon.Sign < 0 || out.Data[i].Moon.Sign > 11 {
				t.Errorf("%s: день %q без знака Луны: %+v", u, want, out.Data[i].Moon)
			}
		}
	}
}

func TestHandleDailySignHeavyBusy(t *testing.T) {
	t.Setenv("EPHE_PATH", testEphePath(t))
	var releases []func()
	for {
		r, ok := heavy.tryAcquire()
		if !ok {
			break
		}
		releases = append(releases, r)
	}
	defer func() {
		for _, r := range releases {
			r()
		}
	}()
	req := httptest.NewRequest(http.MethodGet, "/api/daily/sign?sign=7&date=2026-12-26&offset=4", nil)
	w := httptest.NewRecorder()
	handleDailySign(w, req)
	if w.Code != http.StatusServiceUnavailable {
		t.Fatalf("при занятом heavy-слоте код %d, ожидался 503: %s", w.Code, w.Body.String())
	}
	if w.Header().Get("Retry-After") != "1" {
		t.Fatalf("Retry-After=%q", w.Header().Get("Retry-After"))
	}
}

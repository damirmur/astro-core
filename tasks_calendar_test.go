package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/damirmur/swisseph_build/pkg/astro"
)

func intPtr(v int) *int { return &v }

func testMSK(t *testing.T) *time.Location {
	t.Helper()
	loc, err := time.LoadLocation(dailyDefaultTZ)
	if err != nil {
		t.Fatalf("Europe/Moscow: %v", err)
	}
	return loc
}

func testDailyEvents() []astro.CompactEvent {
	return []astro.CompactEvent{
		{Date: "2026-11-04T08:33", Type: "lunD", Sign: intPtr(26)},
		{Date: "2026-11-04T10:33", Type: "exA", Planets: []string{"1", "0"}, Aspect: "60", Degrees: []int{162, 221}},
		{Date: "2026-11-04T11:57", Type: "noC", Planets: []string{"1"}, VoidEnd: "2026-11-05T23:17"},
		{Date: "2026-11-04T15:31", Type: "exA", Planets: []string{"3", "5"}, Aspect: "60", Degrees: []int{204, 144}},
		{Date: "2026-11-04T19:24", Type: "exA", Planets: []string{"0", "2"}, Aspect: "0", Degrees: []int{221, 222}},
		{Date: "2026-11-04T21:00", Type: "chS", Planets: []string{"2"}, Sign: intPtr(7)},
		{Date: "2026-11-04T22:00", Type: "r", Planets: []string{"2"}, Retro: intPtr(1)},
	}
}

func TestDailyText(t *testing.T) {
	loc := testMSK(t)
	text := dailyText("2026-11-04", testDailyEvents(), loc, false)
	for _, want := range []string{
		"4\nСреда\n26 л.д., IV четверть ☾",
		"08:33 → 26 л.д.",
		"10:33 ⬤☾(12♍\uFE0E) ⚹ ☉(11♏\uFE0E)",
		"11:57 -☾ 23:17 05.11",
		"15:31 ⬤♀(24♎\uFE0E) ⚹ ♃(24♌\uFE0E)",
		"19:24 ⬤☉(11♏\uFE0E) ☌ ☿(12♏\uFE0E)",
		"21:00 ☿ → ♏\uFE0E",
		"22:00 ☿ R",
		"Время (мск)",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("в тексте дня нет %q:\n%s", want, text)
		}
	}
}

func TestDailyTextEN(t *testing.T) {
	loc := testMSK(t)
	text := dailyText("2026-11-04", testDailyEvents(), loc, true)
	for _, want := range []string{"4\nWednesday", "26 l.d., fourth quarter ☾", "Time (MSK)"} {
		if !strings.Contains(text, want) {
			t.Errorf("в EN-тексте нет %q:\n%s", want, text)
		}
	}
}

func TestDailyTransits(t *testing.T) {
	loc := testMSK(t)
	got := dailyTransits(testDailyEvents(), loc)
	if len(got) != 3 {
		t.Fatalf("транзитов %d, ожидалось 3: %+v", len(got), got)
	}
	first := got[0]
	if first.At != "2026-11-04T10:33:00+03:00" || first.P1 != "1" || first.P2 != "0" || first.Aspect != 60 {
		t.Fatalf("первый транзит неверен: %+v", first)
	}
	if len(first.De) != 2 || first.De[0] != 162 || first.De[1] != 221 {
		t.Fatalf("долготы транзита неверны: %+v", first.De)
	}
}

func TestDailyWindowDefaults(t *testing.T) {
	loc := testMSK(t)
	now := time.Date(2026, 12, 20, 9, 0, 0, 0, time.UTC)
	want := dailyWindowDays(now, loc, dailyPastDays, dailyFutureDays)
	if dailyFutureDays != 7 || len(want) != 9 {
		t.Fatalf("окно по умолчанию: past=%d future=%d дней=%d (%v)", dailyPastDays, dailyFutureDays, len(want), want)
	}
	if want[0] != "2026-12-19" || want[len(want)-1] != "2026-12-27" {
		t.Fatalf("границы окна: %q…%q", want[0], want[len(want)-1])
	}
}

func TestDailyUTCOffset(t *testing.T) {
	loc := testMSK(t)
	if got := dailyUTCOffset("2026-11-04", loc); got != 3 {
		t.Fatalf("смещение Москвы = %v, ожидалось 3", got)
	}
}

func TestDailyTextEmptyEvents(t *testing.T) {
	loc := testMSK(t)
	text := dailyText("2026-11-04", nil, loc, false)
	if !strings.Contains(text, "4\nСреда") || !strings.Contains(text, "Время (мск)") {
		t.Fatalf("пустой день потерял шапку/подпись:\n%s", text)
	}
}

func TestDailyTextZoneLabel(t *testing.T) {
	loc := dailyZoneLoc(6)
	text := dailyText("2026-11-04", testDailyEvents(), loc, false)
	if !strings.Contains(text, "Время (UTC+6)") {
		t.Fatalf("в тексте зоны нет подписи UTC+6:\n%s", text)
	}
	if !strings.Contains(text, "08:33 → 26 л.д.") {
		t.Fatalf("события зоны не отрисованы:\n%s", text)
	}
}

func TestShiftCompactEvents(t *testing.T) {
	events := []astro.CompactEvent{
		{Date: "2026-11-04T10:33", Type: "exA", Planets: []string{"1", "0"}},
		{Date: "2026-11-04T11:57", Type: "noC", Planets: []string{"1"}, VoidEnd: "2026-11-05T23:17"},
	}
	got := shiftCompactEvents(events, time.UTC, dailyZoneLoc(6))
	if got[0].Date != "2026-11-04T16:33" {
		t.Fatalf("exA: %q", got[0].Date)
	}
	if got[1].VoidEnd != "2026-11-06T05:17" {
		t.Fatalf("noC end: %q", got[1].VoidEnd)
	}
	if events[0].Date != "2026-11-04T10:33" {
		t.Fatalf("исходный слайс изменён: %q", events[0].Date)
	}
}

func TestDailyContextForCarryover(t *testing.T) {
	loc := testMSK(t)
	events := []astro.CompactEvent{
		// Луна без курса началась вчера вечером и действует до сегодня 14:18.
		{Date: "2026-11-03T22:22", Type: "noC", Planets: []string{"1"}, VoidEnd: "2026-11-04T14:18"},
		// Станция и смена знака вчера вечером — фон утра.
		{Date: "2026-11-03T19:05", Type: "chS", Planets: []string{"1"}, Sign: intPtr(10)},
		{Date: "2026-11-03T21:00", Type: "r", Planets: []string{"2"}, Retro: intPtr(1)},
		// Дневная станция вчера — тоже входит: хвост предыдущих 24 часов.
		{Date: "2026-11-03T10:00", Type: "r", Planets: []string{"5"}, Retro: intPtr(0)},
		// Сегодняшнее событие — не контекст.
		{Date: "2026-11-04T09:00", Type: "chS", Planets: []string{"2"}, Sign: intPtr(7)},
	}
	got := dailyContextFor("2026-11-04", events, loc)
	if len(got) != 4 {
		t.Fatalf("контекст: %d событий, ожидалось 4: %+v", len(got), got)
	}
	if got[0].Type != "r" || got[0].Date != "2026-11-03T10:00" {
		t.Fatalf("порядок/состав контекста: %+v", got)
	}
	if got[3].Type != "noC" || got[3].VoidEnd != "2026-11-04T14:18" {
		t.Fatalf("noC не попала в контекст: %+v", got[3])
	}
}

func TestDailyZonePath(t *testing.T) {
	cases := map[int]string{
		-5: "utc_m05.json",
		0:  "utc_00.json",
		6:  "utc_p06.json",
		12: "utc_p12.json",
	}
	for off, want := range cases {
		if got := dailyZoneFileName(off); got != want {
			t.Errorf("dailyZoneFileName(%d) = %q, ожидалось %q", off, got, want)
		}
	}
	if got := dailyZonePath("html/data/daily.json", 6); got != "html/data/daily/utc_p06.json" {
		t.Errorf("dailyZonePath = %q", got)
	}
}

func TestDailyPromptCarryover(t *testing.T) {
	loc := testMSK(t)
	events := []astro.CompactEvent{{Date: "2026-11-04T09:00", Type: "lunD", Sign: intPtr(4)}}
	context := []astro.CompactEvent{{Date: "2026-11-03T22:22", Type: "noC", Planets: []string{"1"}, VoidEnd: "2026-11-04T14:18"}}
	prompt := dailyPrompt(map[string]any{}, "2026-11-04", events, context, loc)
	if !strings.Contains(prompt, "Контекст с прошлого дня") || !strings.Contains(prompt, "03.11 22:22") {
		t.Fatalf("в промпте нет контекста прошлого дня:\n%s", prompt)
	}
	if !strings.Contains(prompt, "до какого времени") {
		t.Fatalf("в промпте нет требования про окончание Луны без курса:\n%s", prompt)
	}
}

func TestDailyContextLunarDay(t *testing.T) {
	loc := testMSK(t)
	events := []astro.CompactEvent{
		{Date: "2026-11-03T11:36", Type: "lunD", Sign: intPtr(4)},
		{Date: "2026-11-04T09:00", Type: "chS", Planets: []string{"2"}, Sign: intPtr(7)},
	}
	ctx := dailyContextFor("2026-11-04", events, loc)
	found := false
	for _, e := range ctx {
		if e.Type == "lunD" && e.Sign != nil && *e.Sign == 4 {
			found = true
		}
	}
	if !found {
		t.Fatalf("лунный день прошлого дня не попал в контекст: %+v", ctx)
	}
	text := dailyTextWithContext("2026-11-04", events[1:], ctx, loc, false)
	if !strings.Contains(text, "4 л.д.") {
		t.Fatalf("в тексте нет лунного дня из контекста:\n%s", text)
	}
}

// TestProcessDailyZonesWritesFiles — мультизонный прогон на фейковом LLM:
// 23 файла (без Москвы +3), у каждого свой utc_offset и подпись пояса.
func TestProcessDailyZonesWritesFiles(t *testing.T) {
	ephe := os.Getenv("EPHE_PATH")
	if ephe == "" {
		for _, p := range []string{"/home/dmyr/app/data/ephe", "/home/dmyr/app2/data/ephe"} {
			if st, err := os.Stat(p); err == nil && st.IsDir() {
				ephe = p
				break
			}
		}
	}
	if ephe == "" {
		t.Skip("нет каталога эфемерид (EPHE_PATH)")
	}
	t.Setenv("EPHE_PATH", ephe)
	t.Setenv("DAILY_LLM_API_KEY", "test-key")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []any{map[string]any{
				"message":       map[string]any{"content": "краткий текст дня"},
				"finish_reason": "stop",
			}},
		})
	}))
	defer srv.Close()
	withSiteCloudSettings(t, srv.URL+"/api/v1", "test/model")

	outPath := filepath.Join(t.TempDir(), "daily.json")
	task := fileTask{ID: "test", Enabled: true, Type: "daily_calendar", Params: map[string]any{
		"city":            "Moscow",
		"past_days":       0,
		"future_days":     0,
		"out_file":        outPath,
		"timezones":       "whole",
		"llm_concurrency": 4,
		"max_tokens":      1000,
	}}
	now := time.Date(2026, 12, 13, 0, 5, 0, 0, time.UTC)
	processDailyZones(task, now)

	zonesDir := filepath.Join(filepath.Dir(outPath), "daily")
	if _, err := os.Stat(filepath.Join(zonesDir, "utc_p03.json")); !os.IsNotExist(err) {
		t.Fatalf("файл Москвы +3 не должен создаваться: %v", err)
	}
	check := func(off int, wantDate, wantLabel string) {
		t.Helper()
		path := filepath.Join(zonesDir, dailyZoneFileName(off))
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("нет файла зоны %d: %v", off, err)
		}
		var zf dailyFile
		if err := json.Unmarshal(data, &zf); err != nil {
			t.Fatalf("JSON зоны %d: %v", off, err)
		}
		if zf.UTCOffset != float64(off) || len(zf.Days) != 1 {
			t.Fatalf("зона %d: offset=%v days=%d", off, zf.UTCOffset, len(zf.Days))
		}
		d := zf.Days[0]
		if d.Date != wantDate || d.Interpretation != "краткий текст дня" || d.InterpretationEN != "краткий текст дня" {
			t.Fatalf("зона %d, день: %+v", off, d)
		}
		if !strings.Contains(d.Text, "Время ("+wantLabel+")") {
			t.Fatalf("зона %d: подпись пояса в тексте: %q", off, d.Text)
		}
	}
	check(6, "2026-12-13", "UTC+6")
	check(-11, "2026-12-12", "UTC-11")
	check(12, "2026-12-13", "UTC+12")

	files, _ := os.ReadDir(zonesDir)
	if len(files) != 23 {
		t.Fatalf("файлов зон %d, ожидалось 23", len(files))
	}
}

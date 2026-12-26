package main

// daily_zone_api_test.go — ленивая генерация и кэш /api/daily?offset=…

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func testEphePath(t *testing.T) string {
	t.Helper()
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
	return ephe
}

func testFakeDailyLLM(t *testing.T) {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []any{map[string]any{
				"message":       map[string]any{"content": "текст по требованию"},
				"finish_reason": "stop",
			}},
		})
	}))
	t.Cleanup(srv.Close)
	withSiteCloudSettings(t, srv.URL+"/api/v1", "test/model")
	t.Setenv("DAILY_LLM_API_KEY", "test-key")
}

func TestGenerateDailyZoneDayOnDemand(t *testing.T) {
	withClosedSiteCloud(t)
	t.Setenv("EPHE_PATH", testEphePath(t))
	testFakeDailyLLM(t)

	dir := t.TempDir()
	t.Chdir(dir)
	outPath := filepath.Join(dir, "daily.json")
	tasks := `{"tasks":[{"id":"daily","enabled":true,"type":"daily_calendar","params":{"city":"Moscow","out_file":` +
		strconvQuote(outPath) + `,"context_prev":true,"max_tokens":1000}}]}`
	if err := os.WriteFile("tasks.json", []byte(tasks), 0o644); err != nil {
		t.Fatal(err)
	}

	off := 6
	date := time.Now().In(dailyZoneLoc(off)).Format("2006-01-02")
	if err := generateDailyZoneDay(off, date, "ru"); err != nil {
		t.Fatalf("RU: %v", err)
	}
	path := dailyZonePath(outPath, off)
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("файл зоны: %v", err)
	}
	var df dailyFile
	if err := json.Unmarshal(data, &df); err != nil {
		t.Fatal(err)
	}
	day, ok := dailyZoneFindDay(&df, date)
	if !ok || day.Interpretation == "" || day.InterpretationEN != "" {
		t.Fatalf("после RU: %+v", day)
	}
	if !strings.Contains(day.Text, "UTC+6") {
		t.Fatalf("текст без пояса: %q", day.Text)
	}

	if err := generateDailyZoneDay(off, date, "en"); err != nil {
		t.Fatalf("EN: %v", err)
	}
	data, _ = os.ReadFile(path)
	_ = json.Unmarshal(data, &df)
	day, _ = dailyZoneFindDay(&df, date)
	if day.Interpretation == "" || day.InterpretationEN == "" {
		t.Fatalf("после EN: RU=%q EN=%q", day.Interpretation, day.InterpretationEN)
	}
}

func TestHandleDailyZoneCached(t *testing.T) {
	withClosedSiteCloud(t)
	dir := t.TempDir()
	t.Chdir(dir)
	outPath := filepath.Join(dir, "daily.json")
	tasks := `{"tasks":[{"id":"daily","enabled":true,"type":"daily_calendar","params":{"out_file":` +
		strconvQuote(outPath) + `}}]}`
	if err := os.WriteFile("tasks.json", []byte(tasks), 0o644); err != nil {
		t.Fatal(err)
	}
	off := 6
	date := time.Now().In(dailyZoneLoc(off)).Format("2006-01-02")
	zf := dailyFile{UpdatedAt: "2026-01-01T00:00:00Z", City: "Moscow", TZ: "UTC+06:00", UTCOffset: float64(off), Days: []dailyDay{{
		Date: date, TZ: "UTC+06:00", UTCOffset: float64(off),
		Interpretation: "из кэша", InterpretationEN: "from cache",
	}}}
	if err := os.MkdirAll(filepath.Dir(dailyZonePath(outPath, off)), 0o755); err != nil {
		t.Fatal(err)
	}
	saveDailyFile(dailyZonePath(outPath, off), &zf)

	req := httptest.NewRequest(http.MethodGet, "/api/daily?offset=6&date="+date+"&lang=ru", nil)
	w := httptest.NewRecorder()
	handleDailyFile(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("код %d: %s", w.Code, w.Body.String())
	}
	if !strings.Contains(w.Body.String(), "из кэша") {
		t.Fatalf("в ответе нет кэша: %s", w.Body.String())
	}
}

func TestHandleDailyZoneBadOffset(t *testing.T) {
	req := httptest.NewRequest(http.MethodGet, "/api/daily?offset=3", nil)
	w := httptest.NewRecorder()
	handleDailyFile(w, req)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("offset=3: код %d", w.Code)
	}
}

// strconvQuote — JSON-строка без лишних импортов в тесте.
func strconvQuote(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}

func TestDailyMergeDayKeepsNewerAndOtherLang(t *testing.T) {
	cur := dailyDay{
		Date: "2026-12-27", Interpretation: "свежий RU", Model: "m1",
		FetchedAt: "2026-12-27T10:00:00Z", Text: "текст",
	}
	gen := dailyDay{
		Date: "2026-12-27", InterpretationEN: "fresh EN", Interpretation: "старый RU",
		FetchedAt: "2026-12-27T09:00:00Z", TextEN: "text en",
	}
	got := dailyMergeDay(cur, gen)
	if got.Interpretation != "свежий RU" || got.InterpretationEN != "fresh EN" || got.TextEN != "text en" || got.Text != "текст" {
		t.Fatalf("слияние потеряло данные: %+v", got)
	}
	// Обратный порядок: свежее — gen, но RU из cur не должен теряться.
	got = dailyMergeDay(gen, cur)
	if got.Interpretation != "свежий RU" || got.InterpretationEN != "fresh EN" || got.Model != "m1" {
		t.Fatalf("слияние выбрало неверную базу: %+v", got)
	}
}

package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestBuildDailyTextsAllZones(t *testing.T) {
	t.Setenv("EPHE_PATH", testEphePath(t))

	zones, err := buildDailyTexts("2026-12-20", 2, time.Date(2026, 12, 20, 8, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatalf("buildDailyTexts: %v", err)
	}
	if len(zones) != 24 {
		t.Fatalf("зон %d, ожидалось 24", len(zones))
	}
	seen := map[int]bool{}
	var msk dailyTextZone
	for _, z := range zones {
		seen[z.Offset] = true
		if len(z.Days) != 2 {
			t.Fatalf("зона %+d: дней %d", z.Offset, len(z.Days))
		}
		if z.Days[0].Date != "2026-12-20" || z.Days[1].Date != "2026-12-21" {
			t.Fatalf("зона %+d: даты %q…%q", z.Offset, z.Days[0].Date, z.Days[1].Date)
		}
		if strings.TrimSpace(z.Days[0].Text) == "" || strings.TrimSpace(z.Days[0].TextEN) == "" {
			t.Fatalf("зона %+d: пустой текст дня", z.Offset)
		}
		if z.Offset == 3 {
			msk = z
		}
	}
	for off := -11; off <= 12; off++ {
		if !seen[off] {
			t.Fatalf("нет зоны %+d", off)
		}
	}
	if !strings.Contains(msk.Days[0].Text, "Время (мск)") {
		t.Fatalf("Москва без подписи «мск»:\n%s", msk.Days[0].Text)
	}
	if !strings.Contains(msk.Days[0].TextEN, "Time (MSK)") {
		t.Fatalf("Москва EN без подписи MSK:\n%s", msk.Days[0].TextEN)
	}
	if strings.Contains(msk.Days[0].Text, "Время (UTC+3)") {
		t.Fatalf("Москва получила UTC-подпись:\n%s", msk.Days[0].Text)
	}
	// Сдвиг пояса меняет подпись и, как правило, время событий.
	var utc dailyTextZone
	for _, z := range zones {
		if z.Offset == 0 {
			utc = z
		}
	}
	if !strings.Contains(utc.Days[0].Text, "Время (UTC+0)") {
		t.Fatalf("UTC без подписи UTC+0:\n%s", utc.Days[0].Text)
	}
	if utc.Days[0].Text == msk.Days[0].Text {
		t.Fatalf("текст UTC и Москвы совпал")
	}
}

func TestHandleDailyTextValidation(t *testing.T) {
	cases := []struct {
		name, query string
		code        int
	}{
		{"days не число", "?days=abc", http.StatusBadRequest},
		{"days вне диапазона", "?days=0", http.StatusBadRequest},
		{"days слишком много", "?days=99", http.StatusBadRequest},
		{"start не дата", "?start=2026-13-40", http.StatusBadRequest},
	}
	for _, c := range cases {
		req := httptest.NewRequest(http.MethodGet, "/api/daily/text"+c.query, nil)
		w := httptest.NewRecorder()
		handleDailyText(w, req)
		if w.Code != c.code {
			t.Errorf("%s: код %d, ожидался %d", c.name, w.Code, c.code)
		}
	}
	req := httptest.NewRequest(http.MethodPost, "/api/daily/text", nil)
	w := httptest.NewRecorder()
	handleDailyText(w, req)
	if w.Code != http.StatusMethodNotAllowed {
		t.Errorf("POST: код %d, ожидался 405", w.Code)
	}
}

func TestHandleDailyTextResponse(t *testing.T) {
	t.Setenv("EPHE_PATH", testEphePath(t))
	req := httptest.NewRequest(http.MethodGet, "/api/daily/text?start=2026-12-20&days=1", nil)
	w := httptest.NewRecorder()
	handleDailyText(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("код %d: %s", w.Code, w.Body.String())
	}
	var out struct {
		OK    bool            `json:"ok"`
		Days  int             `json:"days"`
		Start string          `json:"start"`
		Zones []dailyTextZone `json:"zones"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
		t.Fatalf("разбор ответа: %v", err)
	}
	if !out.OK || out.Days != 1 || out.Start != "2026-12-20" || len(out.Zones) != 24 {
		t.Fatalf("ответ неверен: ok=%v days=%d start=%q zones=%d", out.OK, out.Days, out.Start, len(out.Zones))
	}
}

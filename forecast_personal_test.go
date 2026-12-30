package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/damirmur/swisseph_build/pkg/astro"
)

func TestForecastPersonalSmoke(t *testing.T) {
	if GetEphePath() == "" {
		t.Skip("нет каталога эфемерид")
	}
	t.Setenv("FORECAST_STORE_DIR", t.TempDir())
	calc := astro.NewCalculator(GetEphePath())
	defer calc.Close()
	ctx := context.Background()
	if err := forecastEnsureFacts(ctx, calc, 2027, true); err != nil {
		t.Fatal(err)
	}
	natal := time.Date(1990, 6, 15, 11, 30, 0, 0, time.UTC)
	start := time.Now()
	pf, err := forecastComputePersonalFacts(ctx, calc, natal, 55.7558, 37.6173, "P", 2027)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("посчитано за %s", time.Since(start))
	b, _ := json.Marshal(pf)
	t.Logf("personal facts %d КБ; asc=%d sun=%d moon=%d points=%d clusters=%d", len(b)/1024, pf.AscSign, pf.SunSign, pf.MoonSign, len(pf.Points), len(pf.Clusters))
	t.Logf("year resonance score=%.2f band=%s total=%.2f windows=%d", pf.Annual.Resonance.Score, pf.Annual.Resonance.Band, pf.Annual.Resonance.Total, len(pf.Annual.Resonance.Windows))
	for i, w := range pf.Annual.Resonance.Windows {
		if i >= 5 {
			break
		}
		t.Logf("  окно %s..%s score=%.2f band=%s hits=%d config=%s", w.From, w.To, w.Score, w.Band, len(w.Hits), w.Config)
		for j, h := range w.Hits {
			if j >= 3 {
				break
			}
			t.Logf("     %s %s->%s asp=%.0f orb=%.2f score=%.2f", h.Exact, h.Planet, h.Target, h.Aspect, h.Orb, h.Score)
		}
	}
	for _, c := range pf.Clusters {
		t.Logf("кластер %s members=%v weight=%.1f configs=%v", c.ID, c.Members, c.Weight, c.Configs)
	}
	if len(pf.Points) == 0 || len(pf.Clusters) == 0 || len(pf.Months) != 12 {
		t.Fatal("неполные личные факты")
	}
	if pf.Annual.Resonance.Score <= 0 {
		t.Fatal("нет резонансных окон")
	}
	scores := []float64{}
	for m := 1; m <= 12; m++ {
		mu := pf.Months[strconv.Itoa(m)]
		scores = append(scores, mu.Resonance.Score)
		t.Logf("месяц %d: score=%.2f band=%s total=%.2f windows=%d events=%d", m, mu.Resonance.Score, mu.Resonance.Band, mu.Resonance.Total, len(mu.Resonance.Windows), len(mu.Events))
	}
	t.Logf("месячные score: %v", scores)
	b2, _ := json.Marshal(pf.Annual)
	t.Logf("annual facts %d КБ", len(b2)/1024)
}

func TestForecastPersonalHTTPRejectsUnknownEngine(t *testing.T) {
	req := httptest.NewRequest(http.MethodGet, "/api/v1/forecast/personal?date=1990-06-15&time=11:30&hsys=P&engine=bogus", nil)
	w := httptest.NewRecorder()
	handleForecastPersonal(w, req)
	if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "Неизвестный движок") {
		t.Fatalf("код %d, тело %s", w.Code, w.Body.String())
	}
}

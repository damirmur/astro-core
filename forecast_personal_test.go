package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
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
	if len(pf.Annual.Background) == 0 {
		t.Fatal("нет фонового слоя медленных транзитов за год")
	}
	if pf.Field == nil || pf.Field.Sign != pf.SunSign || pf.Field.Name == "" || len(pf.Field.Months) != 12 {
		t.Fatalf("поле знака Солнца: %+v (sun=%d)", pf.Field, pf.SunSign)
	}
	if len(pf.Field.Year.Emphasis) == 0 || len(pf.Field.Year.Rulers) == 0 {
		t.Fatalf("пустое поле года: %+v", pf.Field.Year)
	}
	if pf.Annual.FieldResonance == nil {
		t.Fatal("нет field_resonance за год")
	}
	for m := 1; m <= 12; m++ {
		mu := pf.Months[strconv.Itoa(m)]
		if mu.FieldResonance == nil {
			t.Fatalf("месяц %d: нет field_resonance", m)
		}
		if mu.FieldResonance.Band == "" || mu.FieldResonance.Score < 0 || mu.FieldResonance.Score > 100 {
			t.Fatalf("месяц %d: полоса/оценка резонанса: %+v", m, mu.FieldResonance)
		}
	}
	if sf, err := forecastLoadSign(2027, pf.SunSign); err == nil {
		if pf.Field.Sign != sf.Sign || pf.Field.Name != sf.Name {
			t.Fatalf("поле не совпало со знаком Солнца: %+v vs %+v", pf.Field, sf)
		}
	}
	if forecastPersonalAnchorSign(pf) != pf.SunSign {
		t.Fatalf("якорь не Солнце: %d != %d", forecastPersonalAnchorSign(pf), pf.SunSign)
	}
	if len(pf.Annual.SlowPlanets) != len(forecastBackgroundPlanetIDs) {
		t.Fatalf("годовых положений медленных планет %d, ожидалось %d", len(pf.Annual.SlowPlanets), len(forecastBackgroundPlanetIDs))
	}
	allowedBgPlanets := map[string]bool{"5": true, "6": true, "7": true, "8": true, "9": true}
	bgMonthTotal := 0
	for m := 1; m <= 12; m++ {
		key := strconv.Itoa(m)
		mu := pf.Months[key]
		if len(mu.SlowPlanets) != len(forecastBackgroundPlanetIDs) {
			t.Fatalf("месяц %d: положений медленных планет %d, ожидалось %d", m, len(mu.SlowPlanets), len(forecastBackgroundPlanetIDs))
		}
		bgMonthTotal += len(mu.Background)
		if len(mu.Background) > forecastBackgroundMonthLimit {
			t.Fatalf("месяц %d: фоновых транзитов %d больше лимита %d", m, len(mu.Background), forecastBackgroundMonthLimit)
		}
		for _, b := range mu.Background {
			if !allowedBgPlanets[b.Planet] {
				t.Fatalf("месяц %d: в фоне быстрая планета %q", m, b.Planet)
			}
			if b.Orb > 3.0 {
				t.Fatalf("месяц %d: орб фона %.2f больше 3°", m, b.Orb)
			}
			if b.Phase != "applying" && b.Phase != "exact" && b.Phase != "separating" {
				t.Fatalf("месяц %d: неизвестная фаза фона %q", m, b.Phase)
			}
		}
	}
	if bgMonthTotal == 0 {
		t.Fatal("ни в одном месяце нет фоновых транзитов")
	}
	prompt := forecastPersonalMonthPrompt(pf, 1)
	if !strings.Contains(prompt, `"background"`) || !strings.Contains(prompt, `"slow_transits"`) {
		t.Fatalf("в промпте месяца нет фонового слоя: %.300s", prompt)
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

func TestForecastPersonalOptionsFromQuery(t *testing.T) {
	opts, err := forecastPersonalOptionsFromQuery(url.Values{})
	if err != nil {
		t.Fatal(err)
	}
	if len(opts.AspectAngles) != 5 || opts.AspectAngles[0] != 0 || opts.AspectAngles[4] != 180 {
		t.Fatalf("дефолтные аспекты: %v", opts.AspectAngles)
	}
	for _, a := range opts.AspectAngles {
		if opts.TransitOrbs[a] != 1.0 {
			t.Fatalf("дефолтный орбис для %v = %v, ожидался 1", a, opts.TransitOrbs[a])
		}
	}

	q := url.Values{
		"orbs":          {"0:2.5,90:1,180:2.5"},
		"aspects":       {"0,90,180"},
		"pattern_orbs":  {"0:7,60:5"},
		"calendar_orbs": {"0:7,60:4,90:5,120:6,180:4"},
		"max_orb":       {"2"},
	}
	opts, err = forecastPersonalOptionsFromQuery(q)
	if err != nil {
		t.Fatal(err)
	}
	if len(opts.AspectAngles) != 3 || opts.AspectAngles[0] != 0 || opts.AspectAngles[1] != 90 || opts.AspectAngles[2] != 180 {
		t.Fatalf("аспекты из запроса: %v", opts.AspectAngles)
	}
	if opts.TransitOrbs[0] != 2.0 || opts.TransitOrbs[90] != 1.0 || opts.TransitOrbs[180] != 2.0 {
		t.Fatalf("орбисы с учётом max_orb: %v", opts.TransitOrbs)
	}
	if opts.PatternOrbs[0] != 7 || opts.PatternOrbs[60] != 5 {
		t.Fatalf("pattern_orbs: %v", opts.PatternOrbs)
	}
	if opts.CalendarOrbs[0] != 7 || opts.CalendarOrbs[60] != 4 {
		t.Fatalf("calendar_orbs: %v", opts.CalendarOrbs)
	}

	// orb без aspects: углы берутся из карты орбисов.
	opts, err = forecastPersonalOptionsFromQuery(url.Values{"orbs": {"0:0.5,90:0.5"}})
	if err != nil {
		t.Fatal(err)
	}
	if len(opts.AspectAngles) != 2 || opts.AspectAngles[0] != 0 || opts.AspectAngles[1] != 90 {
		t.Fatalf("углы из orbs: %v", opts.AspectAngles)
	}

	// Минорные аспекты, если выбраны.
	opts, err = forecastPersonalOptionsFromQuery(url.Values{"aspects": {"0,45,90,150"}, "orbs": {"0:2,45:1,90:1,150:1"}})
	if err != nil {
		t.Fatal(err)
	}
	if len(opts.AspectAngles) != 4 || opts.TransitOrbs[45] != 1 || opts.TransitOrbs[150] != 1 {
		t.Fatalf("минорные аспекты: %v %v", opts.AspectAngles, opts.TransitOrbs)
	}

	for _, bad := range []url.Values{
		{"orbs": {"0:99"}},
		{"orbs": {"33:1"}},
		{"aspects": {"0,33"}},
		{"calendar_orbs": {"0:x"}},
		{"max_orb": {"-1"}},
	} {
		if _, err := forecastPersonalOptionsFromQuery(bad); err == nil {
			t.Fatalf("ожидалась ошибка для %v", bad)
		}
	}
}

func TestForecastPersonalResonanceUsesOrbsNotTargetCap(t *testing.T) {
	points := []PersonalPoint{
		{Key: "sun", Weight: 3},
		{Key: "venus", Weight: 2},
	}
	events := []astro.TransitAspectEvent{
		{Date: "2027-01-10T00:00:00Z", Kind: "exact", TransitID: 6, NatalID: 0, Angle: 0, Orb: 2.2},
		{Date: "2027-01-11T00:00:00Z", Kind: "exact", TransitID: 6, NatalID: 3, Angle: 0, Orb: 2.2},
	}
	// Один и тот же орбис 3° — обе натальные точки проходят, хотя старая
	// скрытая таблица 2°/3° резала натальное Солнце.
	wide := forecastPersonalResonanceHits(events, points, nil, map[float64]float64{0: 3})
	if len(wide) != 2 {
		t.Fatalf("при орбисе 3° ожидались обе точки, получили %+v", wide)
	}
	// Орбис 2° — обе отсекаются (порог общий по углу аспекта).
	narrow := forecastPersonalResonanceHits(events, points, nil, map[float64]float64{0: 2})
	if len(narrow) != 0 {
		t.Fatalf("при орбисе 2° ожидалось 0 попаданий, получили %+v", narrow)
	}
}

func TestForecastPersonalHashIncludesOrbs(t *testing.T) {
	natal := time.Date(1990, 6, 15, 11, 30, 0, 0, time.UTC)
	h1 := forecastPersonalHash(natal, 55.7558, 37.6173, "P", "orbs=0:1,90:1")
	h2 := forecastPersonalHash(natal, 55.7558, 37.6173, "P", "orbs=0:2,90:2")
	if h1 == h2 {
		t.Fatal("хэш карты должен зависеть от орбисов")
	}
	if h1 != forecastPersonalHash(natal, 55.7558, 37.6173, "P", "orbs=0:1,90:1") {
		t.Fatal("хэш должен быть стабильным")
	}
}

func TestForecastCalendarFactsCustomOrbs(t *testing.T) {
	if GetEphePath() == "" {
		t.Skip("нет каталога эфемерид")
	}
	calc := astro.NewCalculator(GetEphePath())
	defer calc.Close()
	ctx := context.Background()
	facts, _, err := forecastComputeFactsWithOrbs(ctx, calc, 2027, map[float64]float64{90: 5})
	if err != nil {
		t.Fatal(err)
	}
	seenAspect := false
	for m := 1; m <= 12; m++ {
		for _, f := range facts.Months[strconv.Itoa(m)].Events {
			if f.Type != "aspect" {
				continue
			}
			seenAspect = true
			if f.Aspect != "90" {
				t.Fatalf("месяц %d: аспект %q при пользовательской карте только 90°", m, f.Aspect)
			}
		}
	}
	if !seenAspect {
		t.Fatal("не найдено ни одного точного аспекта в пользовательской карте")
	}
}

func TestForecastPersonalSmokeCustomOrbs(t *testing.T) {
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
	opts, err := forecastPersonalOptionsFromQuery(url.Values{
		"orbs":          {"0:0.5,90:0.5"},
		"aspects":       {"0,90"},
		"pattern_orbs":  {"0:7,90:6"},
		"calendar_orbs": {"0:6,60:4,90:5,120:6,180:4"},
	})
	if err != nil {
		t.Fatal(err)
	}
	natal := time.Date(1990, 6, 15, 11, 30, 0, 0, time.UTC)
	pf, err := forecastComputePersonalFacts(ctx, calc, natal, 55.7558, 37.6173, "P", 2027, opts)
	if err != nil {
		t.Fatal(err)
	}
	if pf.Orbs["0"] != 0.5 || len(pf.Aspects) != 2 || pf.Aspects[0] != 0 || pf.Aspects[1] != 90 {
		t.Fatalf("настройки не отражены в фактах: orbs=%v aspects=%v", pf.Orbs, pf.Aspects)
	}
	if pf.CalendarOrbs["0"] != 6 || pf.PatternOrbs["90"] != 6 {
		t.Fatalf("calendar/pattern orbs не отражены: %v %v", pf.CalendarOrbs, pf.PatternOrbs)
	}
	for _, w := range pf.Annual.Resonance.Windows {
		for _, h := range w.Hits {
			if h.Aspect != 0 && h.Aspect != 90 {
				t.Fatalf("в резонансе непрошеный аспект %v", h.Aspect)
			}
			if h.Orb > 0.5 {
				t.Fatalf("орб резонанса %.2f больше 0.5", h.Orb)
			}
		}
	}
	for _, bg := range pf.Annual.Background {
		if bg.Aspect != 0 && bg.Aspect != 90 {
			t.Fatalf("в фоне непрошеный аспект %v", bg.Aspect)
		}
	}
	if pf.Field == nil || pf.Field.Sign != pf.SunSign {
		t.Fatalf("при нестандартных calendar_orbs поле знака Солнца не построено: %+v", pf.Field)
	}
	if pf.Annual.FieldResonance == nil {
		t.Fatal("при нестандартных calendar_orbs нет field_resonance")
	}
}

func TestForecastPersonalHTTPRejectsBadOrbs(t *testing.T) {
	for _, q := range []string{
		"/api/v1/forecast/personal?date=1990-06-15&lat=55&lon=37&orbs=0:99",
		"/api/v1/forecast/personal?date=1990-06-15&lat=55&lon=37&aspects=0,33",
		"/api/v1/forecast/personal?date=1990-06-15&lat=55&lon=37&calendar_orbs=0:x",
		"/api/v1/forecast/personal?date=1990-06-15&lat=55&lon=37&max_orb=20",
	} {
		req := httptest.NewRequest(http.MethodGet, q, nil)
		w := httptest.NewRecorder()
		handleForecastPersonal(w, req)
		if w.Code != http.StatusBadRequest {
			t.Fatalf("%s: код %d, ожидался 400 (%s)", q, w.Code, w.Body.String())
		}
	}
}

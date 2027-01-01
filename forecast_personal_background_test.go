package main

import (
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/damirmur/swisseph_build/pkg/astro"
)

func testBackgroundOrbs() map[float64]float64 {
	return map[float64]float64{0: 3, 60: 3, 90: 3, 120: 3, 180: 3}
}

func forecastBackgroundTestDays(start time.Time, n int, orbAt func(int) float64) ([]time.Time, []float64) {
	dates := make([]time.Time, n)
	orbs := make([]float64, n)
	for i := 0; i < n; i++ {
		dates[i] = start.AddDate(0, 0, i)
		orbs[i] = orbAt(i)
	}
	return dates, orbs
}

func TestForecastBackgroundTransitActive(t *testing.T) {
	cases := []struct {
		name       string
		orb        float64
		maxOrb     float64
		applying   bool
		futurePeak bool
		want       bool
	}{
		{"вне орба", 3.2, 3, true, true, false},
		{"применяется в орбе", 2.5, 3, true, true, true},
		{"применяется у точки Солнце", 2.5, 2, true, true, false},
		{"между пиками, орб больше 1", 1.5, 3, false, true, true},
		{"после последнего пика хвост 0.8", 0.8, 3, false, false, true},
		{"после последнего пика 1.0", 1.0, 3, false, false, true},
		{"после последнего пика 1.2 — уже нет", 1.2, 3, false, false, false},
		{"расходится, но впереди новый пик", 2.0, 3, false, true, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := forecastBackgroundTransitActive(tc.orb, tc.maxOrb, tc.applying, tc.futurePeak)
			if got != tc.want {
				t.Fatalf("orb=%.1f max=%.1f applying=%v future=%v: получили %v, ожидали %v",
					tc.orb, tc.maxOrb, tc.applying, tc.futurePeak, got, tc.want)
			}
		})
	}
}

func TestForecastPersonalBackgroundPeaksFromSeries(t *testing.T) {
	start := time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)
	dates, _ := forecastBackgroundTestDays(start, 12, func(int) float64 { return 0 })
	vals := []float64{2.0, 1.0, 0.2, 0.05, 0.3, 1.2, 0.6, 0.2, 0.8, 2.7, 2.0, 1.0}
	key := forecastBackgroundKey{Planet: 6, Target: "venus", Angle: 90}
	orbs := map[forecastBackgroundKey][]float64{key: vals}
	// Уже известный точный пик на 4 января (рядом с локальным минимумом day3).
	exact := start.AddDate(0, 0, 3).Add(12 * time.Hour)
	peaks := map[forecastBackgroundKey][]time.Time{key: {exact}}
	pt := PersonalPoint{Key: "venus", Weight: 2}
	got := forecastPersonalBackgroundPeaksFromSeries(dates, orbs, []PersonalPoint{pt}, testBackgroundOrbs(), []float64{0, 60, 90, 120, 180}, peaks)[key]
	if len(got) != 2 {
		t.Fatalf("ожидались 2 пика (точный 4 января и локальный 8 января), получили %v", got)
	}
	if !got[0].Equal(exact) {
		t.Fatalf("точный пик из aspects должен сохраниться: %v", got)
	}
	if got[1].Day() != 8 {
		t.Fatalf("второй локальный пик должен быть 8 января, получили %v", got[1])
	}
}

func TestForecastPersonalBackgroundEntryTailAndLoop(t *testing.T) {
	start := time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)
	pt := PersonalPoint{Key: "venus", Longitude: 100, Weight: 2}

	// Применяется весь январь: орб 2.8 → 1.0, точный пик 20 февраля.
	dates, orbs := forecastBackgroundTestDays(start, 120, func(i int) float64 {
		if i <= 50 {
			return 2.8 - 2.6*float64(i)/50
		}
		return 0.2 + 0.05*float64(i-50)
	})
	peak := start.AddDate(0, 0, 50)
	entry, ok := forecastPersonalBackgroundEntry(5, pt, 0, dates, orbs, []time.Time{peak}, testBackgroundOrbs(), start, start.AddDate(0, 1, 0))
	if !ok {
		t.Fatal("применяющийся транзит должен попасть в фон января")
	}
	if entry.Phase != "applying" || entry.Planet != "5" || entry.Target != "venus" || entry.Aspect != 0 {
		t.Fatalf("неожиданная запись фона: %+v", entry)
	}
	if entry.Orb <= 0 || entry.Orb > 3 {
		t.Fatalf("орб вне ожидаемого диапазона: %+v", entry)
	}

	// Апрель: после последнего пика 20 февраля орб уже >1°, фона быть не должно.
	_, ok = forecastPersonalBackgroundEntry(5, pt, 0, dates, orbs, []time.Time{peak}, testBackgroundOrbs(), start.AddDate(0, 3, 0), start.AddDate(0, 4, 0))
	if ok {
		t.Fatal("после последнего пика с орбом >1° транзит не должен быть в фоне")
	}

	// Короткий хвост: после пика 20 февраля орб ≤1° первые ~10 дней марта — фон ещё есть.
	tailOrbs := make([]float64, len(dates))
	for i := range tailOrbs {
		if i <= 50 {
			tailOrbs[i] = 2.8 - 2.6*float64(i)/50
		} else {
			tailOrbs[i] = 0.05 * float64(i-50)
		}
	}
	tailEntry, ok := forecastPersonalBackgroundEntry(5, pt, 0, dates, tailOrbs, []time.Time{peak}, testBackgroundOrbs(), start.AddDate(0, 2, 0), start.AddDate(0, 3, 0))
	if !ok {
		t.Fatal("короткий хвост с орбом ≤1° после пика должен остаться в фоне")
	}
	if tailEntry.Phase != "separating" || tailEntry.Orb > 1.0 {
		t.Fatalf("хвост должен быть расходящимся с орбом ≤1°: %+v", tailEntry)
	}

	// Ретроградная петля: между пиками 20 февраля и 24 марта орб 1.5°, но
	// впереди есть точный пик — транзит остаётся фоном.
	loopOrbs := make([]float64, len(dates))
	for i := range loopOrbs {
		switch {
		case i <= 50:
			loopOrbs[i] = 2.8 - 2.6*float64(i)/50
		case i <= 60:
			loopOrbs[i] = 0.2 + 0.13*float64(i-50)
		case i <= 70:
			loopOrbs[i] = 1.5
		default:
			loopOrbs[i] = 1.5 - 0.15*float64(i-70)
		}
	}
	peaks := []time.Time{start.AddDate(0, 0, 50), start.AddDate(0, 0, 82)}
	loopEntry, ok := forecastPersonalBackgroundEntry(5, pt, 0, dates, loopOrbs, peaks, testBackgroundOrbs(), start.AddDate(0, 1, 28), start.AddDate(0, 2, 19))
	if !ok {
		t.Fatal("между ретроградными пиками транзит не должен выпадать из фона")
	}
	if loopEntry.Phase != "separating" {
		t.Fatalf("в промежутке между пиками фаза должна быть расходящейся: %+v", loopEntry)
	}
}

func TestForecastSlowTransitPositions(t *testing.T) {
	dates := []string{"2027-01-15T00:00:00Z", "2027-02-15T00:00:00Z"}
	series := astro.TransitSeriesData{Date: dates, Planets: map[string][]astro.TransitPoint{}}
	for _, id := range forecastBackgroundPlanetIDs {
		series.Planets[strconv.Itoa(id)] = []astro.TransitPoint{
			{Longitude: 10, Speed: 0.01, House: 1},
			{Longitude: 20, Speed: 0.02, House: 2},
		}
	}
	series.Planets["5"] = []astro.TransitPoint{
		{Longitude: 359.9, Speed: -0.01, House: 7},
		{Longitude: 1, Speed: 0, House: 8},
	}
	series.Planets["6"] = []astro.TransitPoint{
		{Longitude: -10, Speed: 0.1, House: 0},
		{Longitude: -9, Speed: 0.1, House: 0},
	}
	unitStart := time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)
	unitEnd := time.Date(2027, 2, 1, 0, 0, 0, 0, time.UTC)
	out := forecastSlowTransitPositions(series, unitStart, unitEnd)
	if len(out) != len(forecastBackgroundPlanetIDs) {
		t.Fatalf("положений медленных планет %d, ожидалось %d", len(out), len(forecastBackgroundPlanetIDs))
	}
	byPlanet := map[string]PersonalSlowTransit{}
	for _, s := range out {
		byPlanet[s.Planet] = s
	}
	jup := byPlanet["5"]
	if jup.Sign != 11 || jup.Degree != 29.9 || jup.House != 7 || !jup.Retro {
		t.Fatalf("Юпитер: %+v", jup)
	}
	sat := byPlanet["6"]
	if sat.Sign != 11 || sat.Degree != 20 || sat.House != 0 || sat.Retro {
		t.Fatalf("Сатурн (нормировка отрицательной долготы): %+v", sat)
	}
}

func TestForecastPersonalBackgroundForUnitSortAndLimit(t *testing.T) {
	start := time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)
	dates, _ := forecastBackgroundTestDays(start, 10, func(int) float64 { return 0 })
	unitEnd := start.AddDate(0, 0, 10)
	points := []PersonalPoint{{Key: "venus", Weight: 2}, {Key: "sun", Weight: 3}}
	keyA := forecastBackgroundKey{Planet: 6, Target: "venus", Angle: 90}
	keyB := forecastBackgroundKey{Planet: 9, Target: "venus", Angle: 0}
	keyC := forecastBackgroundKey{Planet: 5, Target: "sun", Angle: 60}
	orbs := map[forecastBackgroundKey][]float64{
		keyA: {0.5, 0.5, 0.5, 0.5, 0.5, 0.5, 0.5, 0.5, 0.5, 0.5},
		keyB: {2.5, 2.5, 2.5, 2.5, 2.5, 2.5, 2.5, 2.5, 2.5, 2.5},
		keyC: {1.0, 1.0, 1.0, 1.0, 1.0, 1.0, 1.0, 1.0, 1.0, 1.0},
	}
	peak := start.AddDate(0, 0, 9).Add(12 * time.Hour)
	peaks := map[forecastBackgroundKey][]time.Time{keyA: {peak}, keyB: {peak}, keyC: {peak}}
	all := forecastPersonalBackgroundForUnit(dates, orbs, peaks, points, testBackgroundOrbs(), []float64{0, 60, 90, 120, 180}, start, unitEnd, 0)
	if len(all) != 3 {
		t.Fatalf("записей фона %d, ожидалось 3", len(all))
	}
	if all[0].Planet != "6" || all[1].Planet != "5" || all[2].Planet != "9" {
		t.Fatalf("неверный порядок по силе: %+v", all)
	}
	if all[0].Score < all[1].Score || all[1].Score < all[2].Score {
		t.Fatalf("score не убывает: %+v", all)
	}
	limited := forecastPersonalBackgroundForUnit(dates, orbs, peaks, points, testBackgroundOrbs(), []float64{0, 60, 90, 120, 180}, start, unitEnd, 2)
	if len(limited) != 2 || limited[0].Planet != "6" || limited[1].Planet != "5" {
		t.Fatalf("лимит/порядок не применены: %+v", limited)
	}
}

func TestForecastPersonalBackgroundPromptMapping(t *testing.T) {
	bg := forecastPersonalBackgroundPrompt([]PersonalTransitBackground{
		{Planet: "6", Target: "venus", Aspect: 90, Orb: 0.4, Phase: "applying", Exact: "2027-03-10", Score: 3.2},
		{Planet: "5", Target: "sun", Aspect: 60, Orb: 1.5, Phase: "separating"},
		{Planet: "9", Target: "asc", Aspect: 0, Orb: 0, Phase: "exact"},
	})
	if len(bg) != 3 {
		t.Fatalf("записей в промпте %d, ожидалось 3", len(bg))
	}
	if bg[0]["planet"] != "Сатурн" || bg[0]["target"] != "Венера" || bg[0]["phase"] != "применяется" || bg[0]["exact"] != "2027-03-10" {
		t.Fatalf("маппинг фона: %+v", bg[0])
	}
	if bg[1]["phase"] != "расходится" {
		t.Fatalf("фаза расхождения: %+v", bg[1])
	}
	if _, ok := bg[1]["exact"]; ok {
		t.Fatalf("без пика не должно быть exact: %+v", bg[1])
	}
	if bg[2]["phase"] != "точный пик" {
		t.Fatalf("фаза точного пика: %+v", bg[2])
	}

	slow := forecastPersonalSlowPlanetsPrompt([]PersonalSlowTransit{
		{Planet: "5", Sign: 4, Degree: 25.21, House: 10, Retro: true},
		{Planet: "6", Sign: 0, Degree: 9.09, House: 0, Retro: false},
	})
	if len(slow) != 2 {
		t.Fatalf("записей slow_transits %d, ожидалось 2", len(slow))
	}
	if slow[0]["planet"] != "Юпитер" || slow[0]["sign"] != astro.GetSignRu(4) || slow[0]["house"] != 10 || slow[0]["retrograde"] != true {
		t.Fatalf("маппинг slow_transits: %+v", slow[0])
	}
	if _, ok := slow[1]["house"]; ok {
		t.Fatalf("house=0 не должен попадать в промпт: %+v", slow[1])
	}
	if _, ok := slow[1]["retrograde"]; ok {
		t.Fatalf("direct-планета не должна помечаться retrograde: %+v", slow[1])
	}
}

func TestForecastStructuredAppendixBackground(t *testing.T) {
	personal := forecastStructuredMainAppendix(true, true, "astro", 3)
	if !strings.Contains(personal, "background") || !strings.Contains(personal, "slow_transits") {
		t.Fatalf("в structured-appendix личного прогноза нет указания на фон: %s", personal)
	}
	public := forecastStructuredMainAppendix(true, false, "astro", 3)
	if strings.Contains(public, "background") {
		t.Fatalf("в публичном structured-appendix не должно быть фона: %s", public)
	}
	// Фон не может стать highlight: маппинг идёт только по events.
	_, errs := forecastMapHighlights([]ForecastHighlight{{Date: "2027-01-15", Fact: "bg-saturn-venus", Text: "Фоновый транзит как событие."}}, []ForecastFact{{ID: "ev-1"}}, false)
	if len(errs) == 0 {
		t.Fatal("highlight со ссылкой на фон должен отклоняться")
	}
}

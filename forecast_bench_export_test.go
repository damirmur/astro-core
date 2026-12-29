package main

// forecast_bench_export_test.go — dev-харнесс бенчмарка прогнозов (не прод):
// экспорт реальных юнитов (промпты legacy/structured, факты) в JSONL.
// Запуск: FORECAST_STORE_DIR=… FORECAST_BENCH_OUT=/tmp/units.jsonl \
//   go test -run TestForecastBenchExport -v .

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strconv"
	"testing"
	"time"

	"github.com/damirmur/swisseph_build/pkg/astro"
)

type benchUnit struct {
	ID     string      `json:"id"`
	Kind   string      `json:"kind"`
	Year   int         `json:"year"`
	Month  int         `json:"month,omitempty"`
	Sign   int         `json:"sign,omitempty"`
	Style  string      `json:"style"`
	School string      `json:"school"`
	Chart  string      `json:"chart,omitempty"`
	Prompt string      `json:"prompt"`
	Events []benchFact `json:"events"`
}

type benchFact struct {
	ID   string `json:"id"`
	Date string `json:"date"`
}

func benchFacts(fs []ForecastFact) []benchFact {
	out := make([]benchFact, 0, len(fs))
	for _, f := range fs {
		out = append(out, benchFact{ID: f.ID, Date: forecastDateYMD(f.Date)})
	}
	return out
}

func TestForecastBenchExport(t *testing.T) {
	outPath := os.Getenv("FORECAST_BENCH_OUT")
	if outPath == "" {
		t.Skip("FORECAST_BENCH_OUT не задан")
	}
	if os.Getenv("FORECAST_STORE_DIR") == "" {
		t.Fatal("FORECAST_STORE_DIR не задан (каталог html/data/forecast сайта)")
	}
	calc := astro.NewCalculator(GetEphePath())
	defer calc.Close()
	ctx := context.Background()
	factsByYear := map[int]*ForecastFacts{}
	signsByYear := map[int]map[int]*ForecastSignFacts{}
	for _, y := range []int{2026, 2027} {
		f, err := forecastLoadFacts(y)
		if err != nil {
			t.Fatal(err)
		}
		factsByYear[y] = f
		signsByYear[y] = map[int]*ForecastSignFacts{}
		for s := 0; s < 12; s++ {
			sf, err := forecastLoadSign(y, s)
			if err != nil {
				t.Fatal(err)
			}
			signsByYear[y][s] = sf
		}
	}
	type chartDef struct {
		name  string
		natal time.Time
		lat   float64
		lon   float64
		year  int
	}
	charts := []chartDef{
		{"A", time.Date(1990, 6, 15, 11, 30, 0, 0, time.UTC), 55.7558, 37.6173, 2027},
		{"B", time.Date(1985, 3, 2, 8, 15, 0, 0, time.UTC), 55.7558, 37.6173, 2027},
		{"C", time.Date(2001, 11, 20, 22, 40, 0, 0, time.UTC), 55.7558, 37.6173, 2027},
	}
	personal := map[string]*PersonalForecastFacts{}
	for _, c := range charts {
		pf, err := forecastComputePersonalFacts(ctx, calc, c.natal, c.lat, c.lon, "P", c.year)
		if err != nil {
			t.Fatal(err)
		}
		personal[c.name] = pf
		b, _ := json.Marshal(pf)
		t.Logf("chart %s personal facts %d KB", c.name, len(b)/1024)
	}
	var units []benchUnit
	opts := func(style string) ForecastPromptOptions {
		return ForecastPromptOptions{Variant: ForecastVariant{Style: style, School: "free"}}
	}
	// general months
	for _, cs := range []struct {
		year   int
		style  string
		months []int
	}{
		{2027, "astro", []int{1, 4, 7, 10}},
		{2027, "popular", []int{2, 5, 8, 11}},
		{2026, "astro", []int{3, 9}},
		{2026, "popular", []int{6, 12}},
	} {
		for _, m := range cs.months {
			f := factsByYear[cs.year]
			u := benchUnit{
				ID: fmt.Sprintf("%d-general-m%02d-%s", cs.year, m, cs.style), Kind: "general_month",
				Year: cs.year, Month: m, Style: cs.style, School: "free",
				Prompt: forecastMonthPromptEx(f, nil, m, opts(cs.style)),
				Events: benchFacts(f.Months[strconv.Itoa(m)].Events),
			}
			units = append(units, u)
		}
	}
	// sign months
	for s := 0; s < 12; s++ {
		for _, x := range []struct {
			style string
			month int
		}{
			{"astro", s%12 + 1},
			{"popular", (s+5)%12 + 1},
		} {
			f := factsByYear[2027]
			sf := signsByYear[2027][s]
			u := benchUnit{
				ID: fmt.Sprintf("2027-sign%02d-m%02d-%s", s, x.month, x.style), Kind: "sign_month",
				Year: 2027, Month: x.month, Sign: s, Style: x.style, School: "free",
				Prompt: forecastMonthPromptEx(f, sf, x.month, opts(x.style)),
				Events: benchFacts(sf.Months[strconv.Itoa(x.month)].Events),
			}
			units = append(units, u)
		}
	}
	for s := 0; s < 8; s++ {
		style, month := "astro", (s+3)%12+1
		if s >= 4 {
			style, month = "popular", (s+7)%12+1
		}
		f := factsByYear[2026]
		sf := signsByYear[2026][s]
		u := benchUnit{
			ID: fmt.Sprintf("2026-sign%02d-m%02d-%s", s, month, style), Kind: "sign_month",
			Year: 2026, Month: month, Sign: s, Style: style, School: "free",
			Prompt: forecastMonthPromptEx(f, sf, month, opts(style)),
			Events: benchFacts(sf.Months[strconv.Itoa(month)].Events),
		}
		units = append(units, u)
	}
	// personal months
	for m := 1; m <= 12; m++ {
		pf := personal["A"]
		u := benchUnit{
			ID: fmt.Sprintf("2027-personalA-m%02d-astro", m), Kind: "personal_month",
			Year: 2027, Month: m, Style: "astro", School: "free", Chart: "A",
			Prompt: forecastPersonalMonthPromptEx(pf, m, opts("astro")),
			Events: benchFacts(pf.Months[strconv.Itoa(m)].Events),
		}
		units = append(units, u)
	}
	for m := 1; m <= 12; m++ {
		pf := personal["B"]
		u := benchUnit{
			ID: fmt.Sprintf("2027-personalB-m%02d-popular", m), Kind: "personal_month",
			Year: 2027, Month: m, Style: "popular", School: "free", Chart: "B",
			Prompt: forecastPersonalMonthPromptEx(pf, m, opts("popular")),
			Events: benchFacts(pf.Months[strconv.Itoa(m)].Events),
		}
		units = append(units, u)
	}
	for _, m := range []int{1, 4, 7, 10} {
		pf := personal["A"]
		u := benchUnit{
			ID: fmt.Sprintf("2027-personalA-m%02d-popular", m), Kind: "personal_month",
			Year: 2027, Month: m, Style: "popular", School: "free", Chart: "A",
			Prompt: forecastPersonalMonthPromptEx(pf, m, opts("popular")),
			Events: benchFacts(pf.Months[strconv.Itoa(m)].Events),
		}
		units = append(units, u)
	}
	for _, m := range []int{2, 5, 8, 11} {
		pf := personal["B"]
		u := benchUnit{
			ID: fmt.Sprintf("2027-personalB-m%02d-astro", m), Kind: "personal_month",
			Year: 2027, Month: m, Style: "astro", School: "free", Chart: "B",
			Prompt: forecastPersonalMonthPromptEx(pf, m, opts("astro")),
			Events: benchFacts(pf.Months[strconv.Itoa(m)].Events),
		}
		units = append(units, u)
	}
	for _, m := range []int{3, 6, 9, 12} {
		pf := personal["C"]
		u := benchUnit{
			ID: fmt.Sprintf("2027-personalC-m%02d-astro", m), Kind: "personal_month",
			Year: 2027, Month: m, Style: "astro", School: "free", Chart: "C",
			Prompt: forecastPersonalMonthPromptEx(pf, m, opts("astro")),
			Events: benchFacts(pf.Months[strconv.Itoa(m)].Events),
		}
		units = append(units, u)
	}
	// years
	for _, y := range []int{2026, 2027} {
		for _, style := range []string{"astro", "popular"} {
			f := factsByYear[y]
			units = append(units, benchUnit{
				ID: fmt.Sprintf("%d-general-year-%s", y, style), Kind: "general_year",
				Year: y, Style: style, School: "free",
				Prompt: forecastYearPromptEx(f, nil, opts(style)),
				Events: benchFacts(f.General.Events),
			})
		}
	}
	for _, s := range []int{0, 5} {
		for _, style := range []string{"astro", "popular"} {
			f := factsByYear[2027]
			sf := signsByYear[2027][s]
			units = append(units, benchUnit{
				ID: fmt.Sprintf("2027-sign%02d-year-%s", s, style), Kind: "sign_year",
				Year: 2027, Sign: s, Style: style, School: "free",
				Prompt: forecastYearPromptEx(f, sf, opts(style)),
				Events: benchFacts(sf.Year.Events),
			})
		}
	}
	for _, c := range []struct {
		chart string
		style string
	}{{"A", "astro"}, {"A", "popular"}, {"B", "astro"}, {"B", "popular"}} {
		pf := personal[c.chart]
		units = append(units, benchUnit{
			ID: fmt.Sprintf("2027-personal%s-year-%s", c.chart, c.style), Kind: "personal_year",
			Year: 2027, Style: c.style, School: "free", Chart: c.chart,
			Prompt: forecastPersonalYearPromptEx(pf, opts(c.style)),
			Events: benchFacts(pf.Annual.Events),
		})
	}
	f, err := os.Create(outPath)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	enc := json.NewEncoder(f)
	enc.SetEscapeHTML(false)
	for _, u := range units {
		if err := enc.Encode(u); err != nil {
			t.Fatal(err)
		}
	}
	t.Logf("exported %d units to %s", len(units), outPath)
}

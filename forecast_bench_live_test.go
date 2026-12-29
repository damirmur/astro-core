package main

// forecast_bench_live_test.go — dev-харнесс A/B-прогона structured-пайплайна
// на живой локальной Gemma. Запуск: FORECAST_BENCH_LIVE=1 \
// FORECAST_BENCH_OUT=/tmp/out.jsonl FORECAST_BENCH_KEY_FILE=… \
// FORECAST_STORE_DIR=… FORECAST_LLM_MODE=structured \
// go test -run TestForecastBenchLive -v .
// Фильтры: FORECAST_BENCH_KIND, FORECAST_BENCH_ID, FORECAST_BENCH_LIMIT,
// FORECAST_BENCH_MODEL, FORECAST_BENCH_URL.

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/damirmur/swisseph_build/pkg/astro"
)

type benchUnit2 struct {
	ID       string
	Kind     string
	Year     int
	Month    int
	Sign     int
	Style    string
	Variant  ForecastVariant
	Prompt   string
	Facts    []ForecastFact
	Personal bool
}

func buildBenchUnits2(t *testing.T) []benchUnit2 {
	t.Helper()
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
	charts := []struct {
		name  string
		natal time.Time
	}{{"A", time.Date(1990, 6, 15, 11, 30, 0, 0, time.UTC)},
		{"B", time.Date(1985, 3, 2, 8, 15, 0, 0, time.UTC)},
		{"C", time.Date(2001, 11, 20, 22, 40, 0, 0, time.UTC)}}
	personal := map[string]*PersonalForecastFacts{}
	for _, c := range charts {
		pf, err := forecastComputePersonalFacts(ctx, calc, c.natal, 55.7558, 37.6173, "P", 2027)
		if err != nil {
			t.Fatal(err)
		}
		personal[c.name] = pf
	}
	var units []benchUnit2
	add := func(u benchUnit2) { units = append(units, u) }
	opts := func(style string) ForecastPromptOptions {
		return ForecastPromptOptions{Variant: ForecastVariant{Style: style, School: "free"}}
	}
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
			add(benchUnit2{
				ID:   fmt.Sprintf("%d-general-m%02d-%s", cs.year, m, cs.style),
				Kind: "general_month",
				Year: cs.year, Month: m, Style: cs.style, Variant: ForecastVariant{Style: cs.style, School: "free"},
				Prompt: forecastMonthPromptBaseEx(f, nil, m, opts(cs.style), true),
				Facts:  f.Months[strconv.Itoa(m)].Events,
			})
		}
	}
	for s := 0; s < 12; s++ {
		for _, x := range []struct {
			style string
			month int
		}{{"astro", s%12 + 1}, {"popular", (s+5)%12 + 1}} {
			f := factsByYear[2027]
			sf := signsByYear[2027][s]
			add(benchUnit2{
				ID: fmt.Sprintf("2027-sign%02d-m%02d-%s", s, x.month, x.style), Kind: "sign_month",
				Year: 2027, Month: x.month, Sign: s, Style: x.style, Variant: ForecastVariant{Style: x.style, School: "free"},
				Prompt: forecastMonthPromptBaseEx(f, sf, x.month, opts(x.style), true),
				Facts:  sf.Months[strconv.Itoa(x.month)].Events,
			})
		}
	}
	for s := 0; s < 8; s++ {
		style, month := "astro", (s+3)%12+1
		if s >= 4 {
			style, month = "popular", (s+7)%12+1
		}
		f := factsByYear[2026]
		sf := signsByYear[2026][s]
		add(benchUnit2{
			ID: fmt.Sprintf("2026-sign%02d-m%02d-%s", s, month, style), Kind: "sign_month",
			Year: 2026, Month: month, Sign: s, Style: style, Variant: ForecastVariant{Style: style, School: "free"},
			Prompt: forecastMonthPromptBaseEx(f, sf, month, opts(style), true),
			Facts:  sf.Months[strconv.Itoa(month)].Events,
		})
	}
	for m := 1; m <= 12; m++ {
		pf := personal["A"]
		add(benchUnit2{
			ID: fmt.Sprintf("2027-personalA-m%02d-astro", m), Kind: "personal_month",
			Year: 2027, Month: m, Style: "astro", Variant: ForecastVariant{Style: "astro", School: "free"},
			Prompt: forecastPersonalMonthPromptBaseEx(pf, m, opts("astro"), true),
			Facts:  pf.Months[strconv.Itoa(m)].Events, Personal: true,
		})
	}
	for m := 1; m <= 12; m++ {
		pf := personal["B"]
		add(benchUnit2{
			ID: fmt.Sprintf("2027-personalB-m%02d-popular", m), Kind: "personal_month",
			Year: 2027, Month: m, Style: "popular", Variant: ForecastVariant{Style: "popular", School: "free"},
			Prompt: forecastPersonalMonthPromptBaseEx(pf, m, opts("popular"), true),
			Facts:  pf.Months[strconv.Itoa(m)].Events, Personal: true,
		})
	}
	for _, m := range []int{1, 4, 7, 10} {
		pf := personal["A"]
		add(benchUnit2{
			ID: fmt.Sprintf("2027-personalA-m%02d-popular", m), Kind: "personal_month",
			Year: 2027, Month: m, Style: "popular", Variant: ForecastVariant{Style: "popular", School: "free"},
			Prompt: forecastPersonalMonthPromptBaseEx(pf, m, opts("popular"), true),
			Facts:  pf.Months[strconv.Itoa(m)].Events, Personal: true,
		})
	}
	for _, m := range []int{2, 5, 8, 11} {
		pf := personal["B"]
		add(benchUnit2{
			ID: fmt.Sprintf("2027-personalB-m%02d-astro", m), Kind: "personal_month",
			Year: 2027, Month: m, Style: "astro", Variant: ForecastVariant{Style: "astro", School: "free"},
			Prompt: forecastPersonalMonthPromptBaseEx(pf, m, opts("astro"), true),
			Facts:  pf.Months[strconv.Itoa(m)].Events, Personal: true,
		})
	}
	for _, m := range []int{3, 6, 9, 12} {
		pf := personal["C"]
		add(benchUnit2{
			ID: fmt.Sprintf("2027-personalC-m%02d-astro", m), Kind: "personal_month",
			Year: 2027, Month: m, Style: "astro", Variant: ForecastVariant{Style: "astro", School: "free"},
			Prompt: forecastPersonalMonthPromptBaseEx(pf, m, opts("astro"), true),
			Facts:  pf.Months[strconv.Itoa(m)].Events, Personal: true,
		})
	}
	for _, y := range []int{2026, 2027} {
		for _, style := range []string{"astro", "popular"} {
			f := factsByYear[y]
			add(benchUnit2{
				ID:   fmt.Sprintf("%d-general-year-%s", y, style),
				Kind: "general_year",
				Year: y, Style: style, Variant: ForecastVariant{Style: style, School: "free"},
				Prompt: forecastYearPromptBaseEx(f, nil, opts(style), true),
				Facts:  f.General.Events,
			})
		}
	}
	for _, s := range []int{0, 5} {
		for _, style := range []string{"astro", "popular"} {
			f := factsByYear[2027]
			sf := signsByYear[2027][s]
			add(benchUnit2{
				ID: fmt.Sprintf("2027-sign%02d-year-%s", s, style), Kind: "sign_year",
				Year: 2027, Sign: s, Style: style, Variant: ForecastVariant{Style: style, School: "free"},
				Prompt: forecastYearPromptBaseEx(f, sf, opts(style), true),
				Facts:  sf.Year.Events,
			})
		}
	}
	for _, c := range []struct{ chart, style string }{{"A", "astro"}, {"A", "popular"}, {"B", "astro"}, {"B", "popular"}} {
		pf := personal[c.chart]
		add(benchUnit2{
			ID: fmt.Sprintf("2027-personal%s-year-%s", c.chart, c.style), Kind: "personal_year",
			Year: 2027, Style: c.style, Variant: ForecastVariant{Style: c.style, School: "free"},
			Prompt: forecastPersonalYearPromptBaseEx(pf, opts(c.style), true),
			Facts:  pf.Annual.Events, Personal: true,
		})
	}
	return units
}

func TestForecastBenchLive(t *testing.T) {
	if os.Getenv("FORECAST_BENCH_LIVE") != "1" {
		t.Skip("FORECAST_BENCH_LIVE не задан")
	}
	outPath := os.Getenv("FORECAST_BENCH_OUT")
	if outPath == "" {
		t.Fatal("FORECAST_BENCH_OUT не задан")
	}
	url := os.Getenv("FORECAST_BENCH_URL")
	if url == "" {
		url = "http://10.66.66.5:8080/v1"
	}
	model := os.Getenv("FORECAST_BENCH_MODEL")
	if model == "" {
		model = "gemma-4-26b-a4b"
	}
	keyBytes, err := os.ReadFile(os.Getenv("FORECAST_BENCH_KEY_FILE"))
	if err != nil {
		t.Fatal(err)
	}
	key := strings.TrimSpace(string(keyBytes))
	t.Setenv("FORECAST_LLM_MODE", "structured")
	oldCfg, oldKey, oldHTTP := forecastLLMConfigFn, forecastLLMKeyFn, forecastStructuredHTTP
	t.Cleanup(func() {
		forecastLLMConfigFn, forecastLLMKeyFn, forecastStructuredHTTP = oldCfg, oldKey, oldHTTP
	})
	forecastLLMConfigFn = func() (string, []string) { return url, []string{model} }
	forecastLLMKeyFn = func() string { return key }

	var mu sync.Mutex
	callCount := 0
	forecastStructuredHTTP = func(ctx context.Context, mdl, prompt string, maxTokens int, temp float64, schema map[string]any) (llmReply, error) {
		mu.Lock()
		callCount++
		mu.Unlock()
		var rf any
		if schema != nil {
			rf = map[string]any{"type": "json_schema", "json_schema": map[string]any{"name": "forecast_unit", "strict": true, "schema": schema}}
		}
		return chatCompleteLLMOpts(ctx, url, key, mdl, prompt, maxTokens, temp, rf)
	}
	units := buildBenchUnits2(t)
	if kindf := os.Getenv("FORECAST_BENCH_KIND"); kindf != "" {
		allow := map[string]bool{}
		for _, k := range strings.Split(kindf, ",") {
			allow[k] = true
		}
		var filtered []benchUnit2
		for _, u := range units {
			if allow[u.Kind] {
				filtered = append(filtered, u)
			}
		}
		units = filtered
	}
	if onlyID := os.Getenv("FORECAST_BENCH_ID"); onlyID != "" {
		var filtered []benchUnit2
		for _, u := range units {
			if u.ID == onlyID {
				filtered = append(filtered, u)
			}
		}
		units = filtered
	}
	if lim, _ := strconv.Atoi(os.Getenv("FORECAST_BENCH_LIMIT")); lim > 0 && lim < len(units) {
		units = units[:lim]
	}
	done := map[string]bool{}
	if data, err := os.ReadFile(outPath); err == nil {
		for _, l := range strings.Split(string(data), "\n") {
			var rec map[string]any
			if json.Unmarshal([]byte(l), &rec) == nil {
				if id, ok := rec["id"].(string); ok {
					done[id] = true
				}
			}
		}
	}
	f, err := os.OpenFile(outPath, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	// Если файл оборван без завершающего перевода строки — добавим, чтобы
	// не склеить следующую JSONL-запись с последней.
	if fi, err := f.Stat(); err == nil && fi.Size() > 0 {
		if rf, err := os.Open(outPath); err == nil {
			buf := make([]byte, 1)
			_, _ = rf.ReadAt(buf, fi.Size()-1)
			_ = rf.Close()
			if buf[0] != '\n' {
				_, _ = f.WriteString("\n")
			}
		}
	}
	enc := json.NewEncoder(f)
	enc.SetEscapeHTML(false)
	for i, u := range units {
		if done[u.ID] {
			continue
		}
		mu.Lock()
		before := callCount
		mu.Unlock()
		usage := &forecastUsage{}
		start := time.Now()
		req := forecastStructuredRequest{
			Prompt: u.Prompt, Facts: u.Facts, Monthly: u.Kind != "general_year" && u.Kind != "sign_year" && u.Kind != "personal_year",
			Style: u.Style, Personal: u.Personal,
		}
		var unit any
		var modelUsed string
		var callErr error
		if u.Personal {
			pu, m, err := forecastCallPersonalUnitStructured(context.Background(), req, usage)
			unit, modelUsed, callErr = pu, m, err
		} else {
			tu, m, err := forecastCallUnitStructured(context.Background(), req, usage)
			unit, modelUsed, callErr = tu, m, err
		}
		elapsed := time.Since(start)
		mu.Lock()
		calls := callCount - before
		mu.Unlock()
		events := make([]benchFact, 0, len(u.Facts))
		for _, ff := range u.Facts {
			events = append(events, benchFact{ID: ff.ID, Date: forecastDateYMD(ff.Date)})
		}
		rec := map[string]any{
			"id": u.ID, "kind": u.Kind, "style": u.Style, "year": u.Year,
			"month": u.Month, "sign": u.Sign, "events": events,
			"unit": unit, "model": modelUsed, "calls": calls,
			"elapsed": elapsed.Seconds(), "error": "",
			"usage": usage.Map(),
		}
		if callErr != nil {
			rec["error"] = callErr.Error()
		}
		mu.Lock()
		_ = enc.Encode(rec)
		mu.Unlock()
		fmt.Printf("[%d/%d] %s calls=%d elapsed=%.1fs err=%s\n", i+1, len(units), u.ID, calls, elapsed.Seconds(), shortErr(callErr))
	}
}

func shortErr(err error) string {
	if err == nil {
		return ""
	}
	s := err.Error()
	if len(s) > 120 {
		s = s[:120]
	}
	return s
}

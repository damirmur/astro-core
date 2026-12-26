package main

import (
	"context"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/damirmur/swisseph_build/pkg/astro"
)

func TestForecastGenerateTextsWithStubs(t *testing.T) {
	t.Setenv("FORECAST_STORE_DIR", t.TempDir())
	calc := astro.NewCalculator(GetEphePath())
	defer calc.Close()
	ctx := context.Background()
	if err := forecastEnsureFacts(ctx, calc, 2027, true); err != nil {
		t.Fatal(err)
	}
	oldLLM, oldTr := forecastLLMCall, forecastTranslateFn
	defer func() { forecastLLMCall, forecastTranslateFn = oldLLM, oldTr }()
	var calls atomic.Int32
	forecastLLMCall = func(prompt string, facts []ForecastFact, monthly bool) (ForecastTextUnit, string, error) {
		calls.Add(1)
		if !strings.Contains(prompt, "2027") {
			t.Errorf("в промпте нет года")
		}
		if len(facts) == 0 {
			t.Errorf("в промпте нет фактов")
		}
		u := ForecastTextUnit{
			Summary: "Связный текст прогноза на русском языке без markdown и без выдуманных событий. " + strings.Repeat("Спокойное описание темы периода. ", 8),
			Highlights: []ForecastHighlight{
				{Date: "2027-01-01", Text: "Ключевое событие периода с опорой на факт."},
			},
			Advice: "Совет на период без лишних обещаний.",
		}
		if !monthly {
			u.Spheres = map[string]string{
				"career": "Карьера и дело в этом периоде опираются на факты.",
				"money":  "Деньги и ресурсы в этом периоде опираются на факты.",
				"bogus":  "Эту сферу валидатор должен выбросить.",
			}
		}
		if len(facts) > 0 {
			f := facts[0]
			u.Highlights = []ForecastHighlight{{Date: forecastDateYMD(f.Date), Fact: f.ID, Text: "Ключевое событие с опорой на факт."}}
		}
		return u, "stub-model", nil
	}
	forecastTranslateFn = func(u ForecastTextUnit, from, to string) (ForecastTextUnit, error) {
		out := u
		out.Summary = "EN: " + u.Summary
		out.Advice = "EN: " + u.Advice
		if u.Spheres != nil {
			out.Spheres = map[string]string{}
			for k, v := range u.Spheres {
				out.Spheres[k] = "EN: " + v
			}
		}
		out.Highlights = nil
		for _, h := range u.Highlights {
			out.Highlights = append(out.Highlights, ForecastHighlight{Date: h.Date, Fact: h.Fact, Text: "EN: " + h.Text})
		}
		return out, nil
	}
	forceForecastTexts = true
	defer func() { forceForecastTexts = false }()
	start := time.Now()
	n, err := forecastGenerateTexts(ctx, 2027)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("сгенерировано/переведено %d за %s, вызовов LLM %d", n, time.Since(start), calls.Load())
	if calls.Load() != 169 {
		t.Fatalf("вызовов LLM %d, ожидалось 169", calls.Load())
	}
	ru := forecastLoadTexts(2027, "ru")
	en := forecastLoadTexts(2027, "en")
	if !forecastUnitComplete(ru.General.Year) || len(ru.General.Months) != 12 || len(ru.Signs) != 12 {
		t.Fatalf("ru неполный: months=%d signs=%d", len(ru.General.Months), len(ru.Signs))
	}
	if len(ru.Signs["0"].Months) != 12 || !forecastUnitComplete(en.Signs["11"].Months["12"]) {
		t.Fatal("знаковые месяцы не сгенерированы")
	}
	if _, ok := ru.General.Year.Spheres["bogus"]; ok {
		t.Fatal("неизвестная сфера не выброшена")
	}
	if ru.General.Year.Highlights[0].Fact == "" {
		t.Fatal("ссылка на факт не сохранилась")
	}
}

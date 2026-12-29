package main

import (
	"context"
	"strings"
	"sync"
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
	forecastLLMCall = func(ctx context.Context, prompt string, facts []ForecastFact, monthly bool, usage *forecastUsage) (ForecastTextUnit, string, error) {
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
			Spheres: map[string]string{
				"career": "Карьера и дело в этом периоде опираются на факты.",
				"money":  "Деньги и ресурсы в этом периоде опираются на факты.",
				"bogus":  "Эту сферу валидатор должен выбросить.",
			},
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
	if ru.General.Months["1"].Spheres["career"] == "" || ru.General.Months["1"].Spheres["bogus"] != "" {
		t.Fatalf("сферы месяца не сохранены/не очищены: %+v", ru.General.Months["1"].Spheres)
	}
	if ru.General.Months["1"].Advice != "" {
		t.Fatal("совет месяца должен очищаться")
	}
	if en.General.Months["1"].Spheres["career"] == "" {
		t.Fatalf("сферы месяца не переведены: %+v", en.General.Months["1"].Spheres)
	}
	if ru.General.Year.Highlights[0].Fact == "" {
		t.Fatal("ссылка на факт не сохранилась")
	}
}

func TestForecastVariantPopularAndSchool(t *testing.T) {
	t.Setenv("FORECAST_STORE_DIR", t.TempDir())
	calc := astro.NewCalculator(GetEphePath())
	defer calc.Close()
	ctx := context.Background()
	if err := forecastEnsureFacts(ctx, calc, 2027, true); err != nil {
		t.Fatal(err)
	}
	oldLLM, oldTr := forecastLLMCall, forecastTranslateFn
	defer func() { forecastLLMCall, forecastTranslateFn = oldLLM, oldTr }()
	var seenPromptMu sync.Mutex
	var seenPrompt string
	forecastLLMCall = func(ctx context.Context, prompt string, facts []ForecastFact, monthly bool, usage *forecastUsage) (ForecastTextUnit, string, error) {
		seenPromptMu.Lock()
		if seenPrompt == "" {
			seenPrompt = prompt
		}
		seenPromptMu.Unlock()
		usage.addReply("stub-model", llmReply{PromptTokens: 100, CompletionTokens: 50, CachedTokens: 10})
		u := ForecastTextUnit{Summary: "Простой популярный текст без астрологических терминов на весь период."}
		if len(facts) > 0 {
			u.Highlights = []ForecastHighlight{{Date: forecastDateYMD(facts[0].Date), Fact: facts[0].ID, Text: "Событие периода."}}
		}
		if !monthly {
			u.Spheres = map[string]string{"career": "Работа и дела."}
			u.Advice = "Совет."
		}
		return u, "stub-model", nil
	}
	forecastTranslateFn = func(u ForecastTextUnit, from, to string) (ForecastTextUnit, error) {
		out := u
		out.Summary = "EN: " + u.Summary
		return out, nil
	}
	v := ForecastVariant{Style: "popular", School: "liz_greene"}
	forceForecastTexts = true
	defer func() { forceForecastTexts = false }()
	n, usage, err := forecastGenerateTextsEx(ctx, 2027, v, ForecastPromptOptions{
		Variant: v, PersonaPrompt: "Используй гуманистический подход Лиз Грин.",
	})
	if err != nil {
		t.Fatal(err)
	}
	if n != 338 {
		t.Fatalf("юнитов %d, ожидалось 338 (169 ru + 169 en)", n)
	}
	seenPromptMu.Lock()
	gotPrompt := seenPrompt
	seenPromptMu.Unlock()
	if !strings.Contains(gotPrompt, "СТИЛЬ ПОПУЛЯРНЫЙ") || !strings.Contains(gotPrompt, "Лиз Грин") {
		t.Fatalf("в промпте нет стиля/школы: %.300s", gotPrompt)
	}
	if usage.In == 0 || usage.Out == 0 {
		t.Fatalf("расход не учтён: %+v", usage)
	}
	if !forecastFileHasCompleteVariant(2027, "ru", v) || !forecastFileHasCompleteVariant(2027, "en", v) {
		t.Fatal("файлы варианта неполные")
	}
	path := forecastTextsPathVariant(2027, "en", v)
	if !strings.Contains(path, "texts.popular.liz_greene.en.json") {
		t.Fatalf("путь варианта: %s", path)
	}
	// Дефолтные пути не ломаются.
	if !strings.Contains(forecastTextsPathVariant(2027, "ru", ForecastVariant{Style: "astro", School: "free"}), "texts.ru.json") {
		t.Fatal("дефолтный путь текстов изменился")
	}
}

func TestForecastMonthSpheresPromptAndParse(t *testing.T) {
	facts := &ForecastFacts{Year: 2027}
	facts.Months = map[string]ForecastUnitFacts{"1": {Events: []ForecastFact{{ID: "e1", Date: "2027-01-10", Type: "aspect"}}}}
	p := forecastMonthPrompt(facts, nil, 1)
	if !strings.Contains(p, `"spheres"`) || !strings.Contains(p, "career") || !strings.Contains(p, "growth") {
		t.Fatalf("в месячном промпте нет сфер: %.400s", p)
	}
	if strings.Contains(p, `"advice"`) {
		t.Fatal("в месячном промпте не должно быть advice")
	}
	unit, ok := forecastParseMonthDraft(`{"summary":"Тема месяца.","highlights":[{"date":"2027-01-10","fact":"e1","text":"Событие месяца."}],"spheres":{"career":"Карьера опирается на событие января.","bogus":"лишнее"},"advice":"Совет."}`, facts.Months["1"].Events)
	if !ok {
		t.Fatal("месячный JSON не разобрался")
	}
	if unit.Spheres["career"] == "" || unit.Spheres["bogus"] != "" {
		t.Fatalf("сферы месяца не очищены: %+v", unit.Spheres)
	}
	if unit.Advice != "" {
		t.Fatalf("совет месяца не вычищен: %q", unit.Advice)
	}
}

func TestForecastDefaultMonthPromptMentionsSpheres(t *testing.T) {
	for _, tmpl := range []string{forecastDefaultMonthPrompt, forecastDefaultPersonalMonthPrompt} {
		if !strings.Contains(tmpl, `"spheres"`) || !strings.Contains(tmpl, "career") || !strings.Contains(tmpl, "growth") {
			t.Fatal("запасной месячный промпт не требует сфер")
		}
	}
}

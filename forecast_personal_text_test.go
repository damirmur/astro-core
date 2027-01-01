package main

import (
	"context"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/damirmur/swisseph_build/pkg/astro"
)

func TestForecastPersonalTextsWithStubs(t *testing.T) {
	if GetEphePath() == "" {
		t.Skip("нет каталога эфемерид")
	}
	t.Setenv("FORECAST_STORE_DIR", t.TempDir())
	t.Setenv("FORECAST_LLM_MODE", "legacy")
	calc := astro.NewCalculator(GetEphePath())
	defer calc.Close()
	ctx := context.Background()
	if err := forecastEnsureFacts(ctx, calc, 2027, true); err != nil {
		t.Fatal(err)
	}
	natal := time.Date(1990, 6, 15, 11, 30, 0, 0, time.UTC)
	f, err := forecastComputePersonalFacts(ctx, calc, natal, 55.7558, 37.6173, "P", 2027)
	if err != nil {
		t.Fatal(err)
	}
	oldLLM, oldTr := forecastPersonalLLMCall, forecastPersonalTrFn
	defer func() { forecastPersonalLLMCall, forecastPersonalTrFn = oldLLM, oldTr }()
	var calls atomic.Int32
	var muEngine atomic.Value
	forecastPersonalLLMCall = func(ctx context.Context, prompt string, facts []ForecastFact, monthly bool, usage *forecastUsage, engine string) (PersonalTextUnit, string, error) {
		calls.Add(1)
		muEngine.Store(engine)
		u := PersonalTextUnit{
			ForecastTextUnit: ForecastTextUnit{
				Summary: "Персональный текст прогноза на русском языке без markdown и без выдуманных событий.",
				Advice:  "Спокойный совет на период.",
			},
			ResonanceNote: "Внешние транзиты поддерживают внутренние тенденции.",
		}
		u.Spheres = map[string]string{"career": "Карьера и дело опираются на факты."}
		if len(facts) > 0 {
			u.Highlights = []ForecastHighlight{{Date: forecastDateYMD(facts[0].Date), Fact: facts[0].ID, Text: "Событие с опорой на факт."}}
		}
		return u, "stub", nil
	}
	forecastPersonalTrFn = func(u PersonalTextUnit, from, to string) (PersonalTextUnit, error) {
		u.Summary = "EN: " + u.Summary
		return u, nil
	}
	ru, err := forecastGeneratePersonalTexts(ctx, f, "ru")
	if err != nil {
		t.Fatal(err)
	}
	if calls.Load() != 13 {
		t.Fatalf("вызовов LLM %d, ожидалось 13", calls.Load())
	}
	if !forecastUnitComplete(ru.Year.ForecastTextUnit) || len(ru.Months) != 12 || ru.Year.ResonanceNote == "" {
		t.Fatalf("неполные личные тексты")
	}
	if got := muEngine.Load(); got != llmEngineRouterAI {
		t.Fatalf("по умолчанию движок должен быть routerai, получили %v", got)
	}
	// Явный local доходит до вызова LLM.
	if _, _, err := forecastGeneratePersonalTextsEx(ctx, f, "ru", ForecastPromptOptions{Engine: llmEngineLocal}); err != nil {
		t.Fatal(err)
	}
	if got := muEngine.Load(); got != llmEngineLocal {
		t.Fatalf("engine=local должен дойти до LLM, получили %v", got)
	}
	if calls.Load() != 26 {
		t.Fatalf("вызовов LLM %d, ожидалось 26", calls.Load())
	}
	if ru.Months["1"].Spheres["career"] == "" {
		t.Fatalf("сферы личного месяца не сохранены: %+v", ru.Months["1"].Spheres)
	}
	if ru.Months["1"].Advice != "" {
		t.Fatal("совет личного месяца должен очищаться")
	}
	en, err := forecastGeneratePersonalTexts(ctx, f, "en")
	if err != nil {
		t.Fatal(err)
	}
	if en.Lang != "en" || en.Year.Summary[:4] != "EN: " {
		t.Fatalf("перевод не сработал: %+v", en.Year)
	}
}

func TestForecastPersonalSemanticParse(t *testing.T) {
	reply := `{"summary":"Текст","highlights":[],"resonance_note":"Заметно","semantic":{"score":83,"support":["Карьера","Обучение"],"conflict":["Дом"],"note":"Прогноз знака поддерживает тему роста."}}`
	u, ok := forecastParsePersonalUnitDraft(reply, nil)
	if !ok {
		t.Fatal("не разобрался JSON")
	}
	if u.Semantic == nil || u.Semantic.Score != 83 || u.Semantic.Band != "support" || len(u.Semantic.Support) != 2 || u.Semantic.Note == "" {
		t.Fatalf("semantic: %+v", u.Semantic)
	}
	reply2 := `{"summary":"Текст","semantic":{"score":-5,"support":[],"conflict":[],"note":"нет"}}`
	u2, ok := forecastParsePersonalUnitDraft(reply2, nil)
	if !ok || u2.Semantic == nil || u2.Semantic.Score != 0 || u2.Semantic.Band != "conflict" {
		t.Fatalf("кламп: %+v", u2.Semantic)
	}
}

func TestForecastPersonalPromptHasSignForecast(t *testing.T) {
	t.Setenv("FORECAST_STORE_DIR", t.TempDir())
	t.Setenv("FORECAST_LLM_MODE", "legacy")
	// Без файлов знака sign_forecast = null, промпт всё равно строится.
	f := &PersonalForecastFacts{Year: 2027, AscSign: 5, SunSign: 2, Months: map[string]PersonalUnitFacts{"1": {}}}
	p := forecastPersonalYearPrompt(f)
	if !strings.Contains(p, `"sign_forecast":null`) {
		t.Fatalf("в промпте нет sign_forecast: %.200s", p)
	}
	if !strings.Contains(p, "semantic") {
		t.Fatal("в промпте нет требования semantic")
	}
}

func TestForecastPersonalPromptTerminology(t *testing.T) {
	f := &PersonalForecastFacts{Year: 2027, Months: map[string]PersonalUnitFacts{"1": {}}}
	for _, p := range []string{forecastPersonalYearPrompt(f), forecastPersonalMonthPrompt(f, 1)} {
		if !strings.Contains(p, "по транзитам к натальной карте") {
			t.Fatalf("промпт не говорит, что прогноз строится по транзитам к натальной карте: %.300s", p)
		}
		if !strings.Contains(p, "натальная карта сама показывает события") {
			t.Fatalf("в промпте нет запрета путать натальную карту с событиями периода: %.300s", p)
		}
		if !strings.Contains(p, "без перечисления дат") {
			t.Fatalf("в промпте нет запрета дат/конфигураций в summary: %.300s", p)
		}
		if !strings.Contains(p, `"background"`) || !strings.Contains(p, `"slow_transits"`) {
			t.Fatalf("в промпте нет фонового слоя background/slow_transits: %.300s", p)
		}
		if !strings.Contains(p, "в highlights не включай") {
			t.Fatalf("в промпте не запрещено включать фон в highlights: %.300s", p)
		}
	}
}

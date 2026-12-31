package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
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

func TestRunGenJobsPartialFailureContinues(t *testing.T) {
	oldLLM := forecastLLMCall
	defer func() { forecastLLMCall = oldLLM }()
	forecastLLMCall = func(ctx context.Context, prompt string, facts []ForecastFact, monthly bool, usage *forecastUsage) (ForecastTextUnit, string, error) {
		if strings.Contains(prompt, "FAIL") {
			return ForecastTextUnit{}, "", errors.New("модель вернула брак")
		}
		return ForecastTextUnit{Summary: "ok"}, "m", nil
	}
	var mu sync.Mutex
	got := map[string]string{}
	makeJob := func(label, prompt string) forecastGenJob {
		return forecastGenJob{label: label, prompt: prompt, apply: func(u ForecastTextUnit, model string) error {
			mu.Lock()
			got[label] = u.Summary
			mu.Unlock()
			return nil
		}}
	}
	jobs := []forecastGenJob{
		makeJob("юнит A", "OK A"),
		makeJob("юнит B", "FAIL B"),
		makeJob("юнит C", "OK C"),
	}
	progress := &forecastProgress{}
	n, err := runGenJobs(context.Background(), jobs, &forecastUsage{}, progress)
	if err == nil || !strings.Contains(err.Error(), "юнит B") || !strings.Contains(err.Error(), "не сгенерированы") {
		t.Fatalf("ошибка должна перечислять упавшие юниты: n=%d err=%v", n, err)
	}
	if n != 2 || len(got) != 2 || got["юнит A"] != "ok" || got["юнит C"] != "ok" {
		t.Fatalf("готовые юниты должны сохраняться, упавший пропускаться: n=%d got=%v", n, got)
	}
	if _, ok := got["юнит B"]; ok {
		t.Fatal("упавший юнит не должен применяться")
	}
}

func TestForecastPartialRUNoENAndRetryMissing(t *testing.T) {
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
	oldLLM, oldTr := forecastLLMCall, forecastTranslateFn
	defer func() { forecastLLMCall, forecastTranslateFn = oldLLM, oldTr }()
	var failNext atomic.Bool
	failNext.Store(true)
	var ruCalls, trCalls atomic.Int32
	forecastLLMCall = func(ctx context.Context, prompt string, facts []ForecastFact, monthly bool, usage *forecastUsage) (ForecastTextUnit, string, error) {
		ruCalls.Add(1)
		if failNext.CompareAndSwap(true, false) {
			return ForecastTextUnit{}, "", errors.New("брак валидатора")
		}
		return ForecastTextUnit{
			Summary: "Связный текст прогноза для проверки частичной генерации.",
			Advice:  "Совет на период.",
			Spheres: map[string]string{"career": "Карьера опирается на факты периода."},
		}, "stub", nil
	}
	forecastTranslateFn = func(u ForecastTextUnit, from, to string) (ForecastTextUnit, error) {
		trCalls.Add(1)
		out := u
		out.Summary = "EN: " + u.Summary
		return out, nil
	}
	variant := forecastNormalizeVariant("astro", "free")
	n, _, err := forecastGenerateTextsEx(ctx, 2027, variant, ForecastPromptOptions{Variant: variant})
	if err == nil || !strings.Contains(err.Error(), "не сгенерированы юниты (1 из 169)") {
		t.Fatalf("ожидали ошибку со списком упавших юнитов: n=%d err=%v", n, err)
	}
	if n != 168 {
		t.Fatalf("готовые юниты должны сохраняться: n=%d, ожидали 168", n)
	}
	if trCalls.Load() != 0 {
		t.Fatalf("EN-перевод не должен запускаться при неполном RU: вызовов %d", trCalls.Load())
	}
	if _, statErr := os.Stat(forecastTextsPathVariant(2027, "en", variant)); statErr == nil {
		t.Fatal("файл EN не должен появиться при неполном RU")
	}

	// handler публичной генерации при частичном результате: 502 + partial JSON,
	// понятная ошибка со списком упавших, прогресс/стадия, RU-файл частичный.
	failNext.Store(true)
	w := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodPost, "/api/v1/forecast/public/generate", strings.NewReader(`{"year":2027}`))
	handleForecastPublicGenerate(w, r)
	if w.Code != http.StatusBadGateway {
		t.Fatalf("частичный результат: HTTP %d %s", w.Code, w.Body.String())
	}
	var out map[string]any
	if jerr := json.Unmarshal(w.Body.Bytes(), &out); jerr != nil {
		t.Fatalf("ответ не JSON: %v %s", jerr, w.Body.String())
	}
	if out["ok"] != false || out["partial"] != true || out["complete"] != false {
		t.Fatalf("флаги частичного ответа: %v", out)
	}
	if msg, _ := out["error"].(string); !strings.Contains(msg, "не сгенерированы юниты") {
		t.Fatalf("ошибка без списка упавших юнитов: %v", out["error"])
	}

	// После исправления модели повторный запуск догенерирует только
	// недостающий RU-юнит и затем EN-перевод.
	ruCalls.Store(0)
	trCalls.Store(0)
	w2 := httptest.NewRecorder()
	r2 := httptest.NewRequest(http.MethodPost, "/api/v1/forecast/public/generate", strings.NewReader(`{"year":2027}`))
	handleForecastPublicGenerate(w2, r2)
	if w2.Code != http.StatusOK {
		t.Fatalf("повторная генерация: HTTP %d %s", w2.Code, w2.Body.String())
	}
	if got := ruCalls.Load(); got != 1 {
		t.Fatalf("повторный запуск должен догенерировать только 1 недостающий RU-юнит, было %d", got)
	}
	if got := trCalls.Load(); got != 169 {
		t.Fatalf("EN-перевод должен пройти 169 юнитов, было %d", got)
	}
	if !forecastFileHasCompleteVariant(2027, "ru", variant) || !forecastFileHasCompleteVariant(2027, "en", variant) {
		t.Fatal("после повтора оба файла должны быть полными")
	}
}

package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

func testFacts() []ForecastFact {
	return []ForecastFact{
		{ID: "aspect-335-20270103175500Z-2", Date: "2027-01-03T00:00:00Z", Type: "aspect", Planet: "Mars", Aspect: "square", Strength: 0.9},
		{ID: "station-12-20270115093000Z-1", Date: "2027-01-15T00:00:00Z", Type: "station", Planet: "Mercury", Kind: "R"},
		{ID: "eclS-20270204", Date: "2027-02-04T00:00:00Z", Type: "eclipse_solar", Kind: "total"},
	}
}

func validSphereText(seed string) string {
	sentence := seed + " опирается на ключевые периоды и спокойные шаги."
	s := sentence
	for utf8.RuneCountInString(s+" "+sentence) <= 200 {
		s += " " + sentence
	}
	return s
}

func TestForecastShortIDsPromptAndMapping(t *testing.T) {
	facts := testFacts()
	pe := forecastPromptEventsEx(facts, true)
	if len(pe) != 3 || pe[0].N != 1 || pe[2].N != 3 {
		t.Fatalf("нет коротких номеров: %+v", pe)
	}
	if pe[0].ID != "" {
		t.Fatalf("в short-режиме длинный id остался в промпте: %+v", pe[0])
	}
	raw, _ := json.Marshal(map[string]any{"events": pe})
	if strings.Contains(string(raw), facts[0].ID) {
		t.Fatalf("длинный id просочился в JSON промпта: %s", raw)
	}
	hs, errs := forecastMapHighlights([]ForecastHighlight{
		{Date: "2027-01-01", Fact: "2", Text: "Период перемен и новых договорённостей."},
	}, facts, true)
	if len(errs) > 0 {
		t.Fatalf("ошибки маппинга: %v", errs)
	}
	if len(hs) != 1 || hs[0].Fact != facts[1].ID || hs[0].Date != "2027-01-15" {
		t.Fatalf("не смаппилось: %+v", hs)
	}
	// неверный номер — конкретная ошибка со списком
	_, errs = forecastMapHighlights([]ForecastHighlight{{Fact: "99", Text: "Текст события периода."}}, facts, true)
	if len(errs) != 1 || !strings.Contains(errs[0], "99") || !strings.Contains(errs[0], "1..3") {
		t.Fatalf("ошибка про номер факта неконкретная: %v", errs)
	}
}

func TestForecastShortIDsPersonalPrompt(t *testing.T) {
	facts := testFacts()
	pe := forecastPersonalPromptEventsEx(facts, true)
	if len(pe) != 3 || pe[0]["n"] != 1 {
		t.Fatalf("нет n в личном промпте: %+v", pe)
	}
	if _, ok := pe[0]["id"]; ok {
		t.Fatalf("id не убран в short-режиме: %+v", pe[0])
	}
}

func TestForecastSchemas(t *testing.T) {
	s := forecastSchemaMain(true, false, 5)
	props := s["properties"].(map[string]any)
	hs := props["highlights"].(map[string]any)
	if hs["minItems"].(int) != 2 || hs["maxItems"].(int) != 4 {
		t.Fatalf("лимиты highlights месяца: %+v", hs)
	}
	item := hs["items"].(map[string]any)
	fact := item["properties"].(map[string]any)["fact"].(map[string]any)
	enum := fact["enum"].([]string)
	if len(enum) != 5 || enum[0] != "1" || enum[4] != "5" {
		t.Fatalf("enum фактов: %v", enum)
	}
	years := forecastSchemaMain(false, false, 3)
	yprops := years["properties"].(map[string]any)
	yhs := yprops["highlights"].(map[string]any)
	if yhs["minItems"].(int) != 3 || yhs["maxItems"].(int) != 6 {
		t.Fatalf("лимиты highlights года: %+v", yhs)
	}
	sp := forecastSchemaSpheres(true)
	spp := sp["properties"].(map[string]any)["spheres"].(map[string]any)
	spProps := spp["properties"].(map[string]any)
	for _, k := range forecastSphereKeys {
		v, ok := spProps[k].(map[string]any)
		if !ok {
			t.Fatalf("в схеме сфер нет %s", k)
		}
		if v["maxLength"] != forecastSphereMaxLen+forecastSchemaPad {
			t.Fatalf("у сферы %s нет maxLength=%d: %+v", k, forecastSphereMaxLen+forecastSchemaPad, v)
		}
	}
	reqSph, _ := spp["required"].([]string)
	if len(reqSph) != len(forecastSphereKeys) {
		t.Fatalf("в схеме сфер required должен перечислять все сферы: %v", spp["required"])
	}
	// summary ограничен maxLength по типу юнита, текст highlight — 250
	if got := props["summary"].(map[string]any)["maxLength"]; got != 500+forecastSchemaPad {
		t.Fatalf("maxLength summary месяца = %v, ждём %d", got, 500+forecastSchemaPad)
	}
	if got := item["properties"].(map[string]any)["text"].(map[string]any)["maxLength"]; got != 250+forecastSchemaPad {
		t.Fatalf("maxLength highlight text = %v, ждём %d", got, 250+forecastSchemaPad)
	}
	if got := forecastSchemaMain(false, true, 3)["properties"].(map[string]any)["summary"].(map[string]any)["maxLength"]; got != 900+forecastSchemaPad {
		t.Fatalf("maxLength summary личного года = %v, ждём %d", got, 900+forecastSchemaPad)
	}
	if got := forecastSchemaMain(true, true, 3)["properties"].(map[string]any)["summary"].(map[string]any)["maxLength"]; got != 700+forecastSchemaPad {
		t.Fatalf("maxLength summary личного месяца = %v, ждём %d", got, 700+forecastSchemaPad)
	}
	if spp["additionalProperties"] != false {
		t.Fatal("схема сфер должна запрещать лишние поля")
	}
	if adv, ok := sp["properties"].(map[string]any)["advice"].(map[string]any); !ok || adv["maxLength"] != 400+forecastSchemaPad {
		t.Fatalf("схема года должна требовать advice с maxLength %d: %v", 400+forecastSchemaPad, sp["properties"])
	}
	spMonth := forecastSchemaSpheres(false)
	mp := spMonth["properties"].(map[string]any)
	if _, ok := mp["advice"]; ok {
		t.Fatal("у месячной части spheres не должно быть advice")
	}
	msph := mp["spheres"].(map[string]any)
	if req, _ := msph["required"].([]string); len(req) != len(forecastSphereKeys) {
		t.Fatalf("месячная схема spheres без required всех сфер: %v", msph["required"])
	}
	for k, raw := range msph["properties"].(map[string]any) {
		v := raw.(map[string]any)
		if v["maxLength"] != forecastSphereMaxLen+forecastSchemaPad {
			t.Fatalf("месячная сфера %s без maxLength=%d", k, forecastSphereMaxLen+forecastSchemaPad)
		}
	}
	if got := forecastSchemaMain(false, false, 3)["properties"].(map[string]any)["summary"].(map[string]any)["maxLength"]; got != 1000+forecastSchemaPad {
		t.Fatalf("maxLength summary общего года = %v, ждём %d", got, 1000+forecastSchemaPad)
	}
	semP := forecastSchemaSemantic()["properties"].(map[string]any)
	if got := semP["resonance_note"].(map[string]any)["maxLength"]; got != 250+forecastSchemaPad {
		t.Fatalf("maxLength resonance_note = %v, ждём %d", got, 250+forecastSchemaPad)
	}
	semInner := semP["semantic"].(map[string]any)["properties"].(map[string]any)
	if got := semInner["note"].(map[string]any)["maxLength"]; got != 200+forecastSchemaPad {
		t.Fatalf("maxLength semantic.note = %v, ждём %d", got, 200+forecastSchemaPad)
	}
	if !strings.Contains(forecastStructuredSpheresAppendix("s", false), "пустую строку") {
		t.Fatal("в appendix нет инструкции про пустую строку для сферы без оснований")
	}
	sem := forecastSchemaSemantic()
	semProps := sem["properties"].(map[string]any)
	score := semProps["semantic"].(map[string]any)["properties"].(map[string]any)["score"].(map[string]any)
	if score["minimum"].(int) != 0 || score["maximum"].(int) != 100 {
		t.Fatalf("диапазон score: %+v", score)
	}
}

func TestForecastValidators(t *testing.T) {
	if probs := forecastSummaryProblems("Год задаёт тему внутреннего роста и спокойных решений."); len(probs) != 0 {
		t.Fatalf("нормальный summary отклонён: %v", probs)
	}
	for _, ok := range []string{
		"Свет маяка и 1-2 спокойных шага помогут найти опору в делах.",
		"Главная тема — внутренний рост и бережные перемены к лучшему.",
		// Регрессия: «период станет…»/«период сместится…» — обычная речь,
		// а не «период с 3 по 15» (раньше regex ловил «период с» без границы слова).
		"Этот период станет временем интенсивной внутренней работы и спокойных решений.",
		"В этот период сместятся акценты в делах и отношениях.",
		"В период перемен важно сохранять спокойствие и опору в делах.",
	} {
		if probs := forecastSummaryProblems(ok); len(probs) != 0 {
			t.Fatalf("ложное срабатывание на нормальном тексте %q: %v", ok, probs)
		}
	}
	for _, bad := range []string{
		"В 2027 году главная тема — устойчивое развитие и спокойные решения.",
		"Главная тема января — внутренний рост и бережные перемены к лучшему.",
		"Главная тема периода с 3 по 15 число — выбор и движение вперёд.",
		"В период с повышенной активностью важно беречь силы.",
		"Влияние большого тригона задаёт спокойный фон для важных решений.",
	} {
		if probs := forecastSummaryProblems(bad); len(probs) == 0 {
			t.Fatalf("плохой summary принят: %s", bad)
		}
	}
	okText := validSphereText("Карьера")
	clean, errs := forecastValidateSpheres(map[string]string{"career": okText})
	if len(errs) != 0 || len(clean) != 1 {
		t.Fatalf("валидная сфера отклонена: %v %v", clean, errs)
	}
	if n := utf8.RuneCountInString(okText); n < forecastSphereMinLen || n > forecastSphereMaxLen {
		t.Fatalf("тестовый текст вне %d–%d: %d", forecastSphereMinLen, forecastSphereMaxLen, n)
	}
	_, errs = forecastValidateSpheres(map[string]string{
		"career": "Коротко.",
		"bogus":  okText,
		"love":   strings.Repeat("Очень длинная сфера про отношения и чувства ", 12) + "без точки",
	})
	if len(errs) < 3 {
		t.Fatalf("ожидали 3 конкретные ошибки, получили: %v", errs)
	}
	joined := strings.Join(errs, " ")
	if !strings.Contains(joined, "career") || !strings.Contains(joined, "90–260") || !strings.Contains(joined, "bogus") {
		t.Fatalf("ошибки неконкретные: %v", errs)
	}
	_, errs = forecastValidateSpheres(map[string]string{"money": validSphereText("Деньги") + `","health":"x`})
	if len(errs) == 0 || !strings.Contains(errs[0], "JSON-ключи") {
		t.Fatalf("склеенные ключи сфер через экранированные кавычки не отклонены: %v", errs)
	}
	// обычные кавычки для выделения — не ошибка
	quoteText := strings.Replace(validSphereText("Карьера"), "спокойные шаги", "спокойные «шаги»", 1)
	if _, errs := forecastValidateSpheres(map[string]string{"career": quoteText}); len(errs) != 0 {
		t.Fatalf("нормальные кавычки в тексте сферы отклонены: %v", errs)
	}
	// обрезка без конца предложения и иероглифы отклоняются
	cut := fmt.Sprintf("%s С двадцать пятого по триつ", strings.TrimSuffix(validSphereText("Карьера"), "."))
	if _, errs := forecastValidateSpheres(map[string]string{"growth": cut}); len(errs) == 0 {
		t.Fatal("обрезанная сфера с иероглифом не отклонена")
	} else if joined := strings.Join(errs, " "); !strings.Contains(joined, "иероглифы") {
		t.Fatalf("ошибка про иероглифы неконкретная: %v", errs)
	}
	if args := forecastValidateSpheres; args == nil {
		t.Fatal("недостижимо")
	}
	noEnd := strings.TrimSuffix(validSphereText("Карьера"), ".")
	if _, errs := forecastValidateSpheres(map[string]string{"career": noEnd}); len(errs) == 0 || !strings.Contains(strings.Join(errs, " "), "обрывается") {
		t.Fatalf("сфера без конца предложения не отклонена: %v", errs)
	}
	// пустая сфера допустима (required в схеме, но валидатор её отбрасывает)
	clean, errs = forecastValidateSpheres(map[string]string{"career": okText, "love": ""})
	if len(errs) != 0 || len(clean) != 1 || clean["career"] == "" {
		t.Fatalf("пустая сфера должна отбрасываться без ошибки: clean=%v errs=%v", clean, errs)
	}
}

func TestForecastArtifactValidators(t *testing.T) {
	facts := testFacts()
	longText := strings.Repeat("Длинный текст события. ", 15)
	if _, errs := forecastMapHighlights([]ForecastHighlight{{Date: "2027-01-03", Fact: "1", Text: longText}}, facts, true); len(errs) == 0 || !strings.Contains(strings.Join(errs, " "), "максимум 250") {
		t.Fatalf("длинный highlight не отклонён: %v", errs)
	}
	if _, errs := forecastMapHighlights([]ForecastHighlight{{Date: "2027-01-03", Fact: "1", Text: "Текст с つ."}}, facts, true); len(errs) == 0 || !strings.Contains(strings.Join(errs, " "), "иероглифы") {
		t.Fatalf("highlight с иероглифом не отклонён: %v", errs)
	}
	if _, errs := forecastMapHighlights([]ForecastHighlight{{Date: "2027-01-03", Fact: "1", Text: "Текст без конца"}}, facts, true); len(errs) == 0 || !strings.Contains(strings.Join(errs, " "), "обрывается") {
		t.Fatalf("highlight без конца предложения не отклонён: %v", errs)
	}

	sp := validSphereText("Карьера")
	advice := func(a string) []string {
		b, _ := json.Marshal(map[string]any{"spheres": map[string]string{"career": sp}, "advice": a})
		_, _, errs := forecastParseSpheresPart(string(b), true, 2027, 0)
		return errs
	}
	if errs := advice(strings.Repeat("Совет на год. ", 40)); len(errs) == 0 || !strings.Contains(strings.Join(errs, " "), "максимум 400") {
		t.Fatalf("длинный advice не отклонён: %v", errs)
	}
	if errs := advice("Совет с つ."); len(errs) == 0 || !strings.Contains(strings.Join(errs, " "), "иероглифы") {
		t.Fatalf("advice с иероглифом не отклонён: %v", errs)
	}
	if errs := advice("Совет без конца"); len(errs) == 0 || !strings.Contains(strings.Join(errs, " "), "обрывается") {
		t.Fatalf("advice без конца не отклонён: %v", errs)
	}

	semantic := func(note string) []string {
		b, _ := json.Marshal(map[string]any{
			"resonance_note": "Внешние транзиты поддерживают внутренние тенденции.",
			"semantic": map[string]any{
				"score": 50, "support": []string{"карьера"}, "conflict": []string{}, "note": note,
			},
		})
		_, _, errs := forecastParseSemanticPart(string(b))
		return errs
	}
	if errs := semantic(strings.Repeat("Заметка о знаке. ", 20)); len(errs) == 0 || !strings.Contains(strings.Join(errs, " "), "максимум 200") {
		t.Fatalf("длинный semantic.note не отклонён: %v", errs)
	}
	if errs := semantic("Заметка с つ."); len(errs) == 0 || !strings.Contains(strings.Join(errs, " "), "иероглифы") {
		t.Fatalf("semantic.note с иероглифом не отклонён: %v", errs)
	}
	if errs := semantic("Заметка без конца"); len(errs) == 0 || !strings.Contains(strings.Join(errs, " "), "обрывается") {
		t.Fatalf("semantic.note без конца не отклонён: %v", errs)
	}

	if probs := forecastSummaryProblems("Главная тема года — рост и спокойные решения"); len(probs) == 0 || !strings.Contains(strings.Join(probs, " "), "обрывается") {
		t.Fatalf("summary без конца предложения не отклонён: %v", probs)
	}
	// Слишком длинный summary отклоняется в parseMainPart (максимум зависит от юнита).
	hs := []map[string]any{
		{"date": "2027-01-03", "fact": "1", "text": "Период важных договорённостей и перемен."},
		{"date": "2027-01-15", "fact": "2", "text": "Спокойное время для выводов и честных разговоров."},
		{"date": "2027-02-04", "fact": "3", "text": "Яркое событие месяца, которое задаёт новый вектор."},
	}
	mainJSON, _ := json.Marshal(map[string]any{"summary": strings.Repeat("Тема года. ", 130), "highlights": hs})
	if _, errs := forecastParseMainPart(string(mainJSON), facts, false, false); len(errs) == 0 || !strings.Contains(strings.Join(errs, " "), "максимум 1000") {
		t.Fatalf("длинный summary не отклонён: %v", errs)
	}
	// Точка в конце, но с закрывающей кавычкой/скобкой — валидно; CJK-пунктуация — нет.
	if !forecastEndsSentence("Текст в кавычках «вот так».") || forecastEndsSentence("Текст без точки") {
		t.Fatal("forecastEndsSentence работает неверно")
	}
	if !forecastHasCJK("текст。") || !forecastHasCJK("текст𠀀") {
		t.Fatal("forecastHasCJK не ловит CJK-пунктуацию/расширение B")
	}
}

func withStructuredConfig(t *testing.T) {
	t.Helper()
	t.Setenv("FORECAST_LLM_MODE", "structured")
	oldCfg, oldKey, oldHTTP, oldDelay := forecastLLMConfigFn, forecastLLMKeyFn, forecastStructuredHTTP, forecastRetryDelay
	forecastLLMConfigFn = func() (string, []string) { return "http://10.66.66.5:8080/v1", []string{"gemma-4-26b-a4b"} }
	forecastLLMKeyFn = func() string { return "test-key" }
	forecastRetryDelay = func(int) time.Duration { return 0 }
	t.Cleanup(func() {
		forecastLLMConfigFn, forecastLLMKeyFn, forecastStructuredHTTP, forecastRetryDelay = oldCfg, oldKey, oldHTTP, oldDelay
	})
}

func TestForecastStructuredRetryWithValidatorError(t *testing.T) {
	withStructuredConfig(t)
	facts := testFacts()
	var prompts []string
	spheresJSON := `{"spheres":{"career":"` + validSphereText("Карьера") + `"},"advice":"Совет на год."}`
	forecastStructuredHTTP = func(ctx context.Context, model, prompt string, maxTokens int, temp float64, schema map[string]any) (llmReply, error) {
		prompts = append(prompts, prompt)
		if strings.Contains(prompt, "часть 2: сферы") {
			return llmReply{Text: spheresJSON, FinishReason: "stop"}, nil
		}
		if len(prompts) == 1 {
			// битый fact + дата в summary -> должен быть ретрай с текстом ошибки
			return llmReply{Text: `{"summary":"Главная тема месяца — рост в 2027 году и спокойные решения.","highlights":[{"date":"2027-01-03","fact":"99","text":"Период важных договорённостей и перемен."}]}`, FinishReason: "stop"}, nil
		}
		return llmReply{Text: `{"summary":"Главная тема месяца — внутренний рост и бережные перемены к лучшему.","highlights":[{"date":"2027-01-03","fact":"1","text":"Период важных договорённостей и перемен."},{"date":"2027-01-15","fact":"2","text":"Спокойное время для выводов и честных разговоров."}]}`, FinishReason: "stop", PromptTokens: 500, CompletionTokens: 120}, nil
	}
	usage := &forecastUsage{}
	req := forecastStructuredRequest{
		Prompt: "Базовый промпт фактов", Facts: facts, Monthly: true, Style: "astro",
	}
	u, model, err := forecastCallUnitStructured(context.Background(), req, usage)
	if err != nil {
		t.Fatalf("structured вызов не прошёл после ретрая: %v", err)
	}
	if len(prompts) != 3 {
		t.Fatalf("ожидали 3 вызова (main с ретраем + spheres), было %d", len(prompts))
	}
	if !strings.Contains(prompts[1], "Ошибки предыдущего ответа") || !strings.Contains(prompts[1], "1..3") || !strings.Contains(prompts[1], "summary") {
		t.Fatalf("в ретрай-промпт не попал конкретный текст ошибки: %.500s", prompts[1])
	}
	if len(u.Highlights) != 2 || u.Highlights[0].Fact != facts[0].ID || u.Highlights[1].Fact != facts[1].ID {
		t.Fatalf("факты не смаппились на канонические id: %+v", u.Highlights)
	}
	if model != "gemma-4-26b-a4b" {
		t.Fatalf("модель: %s", model)
	}
	if usage.In == 0 && usage.Out == 0 {
		t.Fatal("расход токенов не учтён")
	}
}

func TestForecastStructuredSplitYearRetriesOnlySpheres(t *testing.T) {
	withStructuredConfig(t)
	facts := testFacts()
	var calls int
	var prompts []string
	var temps []float64
	goodSpheres := map[string]any{
		"career": validSphereText("Карьера и работа"),
		"love":   validSphereText("Любовь и отношения"),
	}
	forecastStructuredHTTP = func(ctx context.Context, model, prompt string, maxTokens int, temp float64, schema map[string]any) (llmReply, error) {
		calls++
		prompts = append(prompts, prompt)
		temps = append(temps, temp)
		switch calls {
		case 1: // summary+highlights
			return llmReply{Text: `{"summary":"Главная тема года — устойчивое развитие и спокойная внутренняя опора.","highlights":[{"date":"2027-01-03","fact":"1","text":"Период важных договорённостей и перемен."},{"date":"2027-01-15","fact":"2","text":"Спокойное время для выводов и честных разговоров."},{"date":"2027-02-04","fact":"3","text":"Яркое событие месяца, которое задаёт новый вектор."}]}`, FinishReason: "stop"}, nil
		case 2: // сферы: короткая career -> валидатор должен вернуть ошибку и ретрай только этой части
			b, _ := json.Marshal(map[string]any{"spheres": map[string]string{"career": "Слишком коротко.", "love": validSphereText("Любовь")}, "advice": "Совет на год."})
			return llmReply{Text: string(b), FinishReason: "stop"}, nil
		default:
			b, _ := json.Marshal(map[string]any{"spheres": goodSpheres, "advice": "Совет на год с опорой на длительные периоды."})
			return llmReply{Text: string(b), FinishReason: "stop"}, nil
		}
	}
	usage := &forecastUsage{}
	req := forecastStructuredRequest{
		Prompt: "Базовый годовой промпт", Facts: facts, Monthly: false, Style: "astro",
	}
	u, _, err := forecastCallUnitStructured(context.Background(), req, usage)
	if err != nil {
		t.Fatalf("годовой structured вызов: %v", err)
	}
	if calls != 3 {
		t.Fatalf("ожидали 3 вызова (main + spheres + ретрай сфер), было %d", calls)
	}
	if !strings.Contains(prompts[1], "Summary уже готов") || !strings.Contains(prompts[1], "верни ТОЛЬКО JSON-объект {\"spheres\"") {
		t.Fatalf("второй вызов не spheres-only: %.300s", prompts[1])
	}
	if !strings.Contains(prompts[2], "Ошибки предыдущего ответа") || !strings.Contains(prompts[2], "career") || !strings.Contains(prompts[2], "90–260") {
		t.Fatalf("ретрай сфер без конкретной ошибки: %.500s", prompts[2])
	}
	if len(u.Spheres) != 2 || len(u.Highlights) != 3 || u.Advice == "" {
		t.Fatalf("неполный годовой юнит: %+v", u)
	}
	if temps[0] < 0.2 || temps[0] > 0.3 {
		t.Fatalf("температура структурной части %.2f вне 0.2–0.3", temps[0])
	}
	if temps[1] < 0.5 || temps[1] > 0.6 {
		t.Fatalf("температура прозы %.2f вне 0.5–0.6", temps[1])
	}
}

func TestForecastPersonalStructuredMonthSplit(t *testing.T) {
	withStructuredConfig(t)
	facts := testFacts()
	var calls int
	forecastStructuredHTTP = func(ctx context.Context, model, prompt string, maxTokens int, temp float64, schema map[string]any) (llmReply, error) {
		calls++
		switch calls {
		case 1:
			return llmReply{Text: `{"summary":"Главная тема месяца — внутренняя опора и бережные перемены в делах.","highlights":[{"date":"2027-01-03","fact":"1","text":"Период важных договорённостей и перемен."},{"date":"2027-01-15","fact":"2","text":"Спокойное время для выводов и честных разговоров."}]}`, FinishReason: "stop"}, nil
		case 2:
			if !strings.Contains(prompt, "часть 2: сферы") || strings.Contains(prompt, "часть 2: сферы и совет") {
				t.Fatalf("второй вызов не месячные spheres без advice: %.300s", prompt)
			}
			return llmReply{Text: `{"spheres":{"career":"` + validSphereText("Карьера") + `"}}`, FinishReason: "stop"}, nil
		default:
			if !strings.Contains(prompt, "верни ТОЛЬКО JSON-объект с полями resonance_note и semantic") {
				t.Fatalf("третий вызов не semantic-only: %.300s", prompt)
			}
			return llmReply{Text: `{"resonance_note":"Внешние транзиты поддерживают внутренние тенденции месяца.","semantic":{"score":72,"support":["карьера"],"conflict":["дом"],"note":"Публичный прогноз знака поддерживает тему роста."}}`, FinishReason: "stop"}, nil
		}
	}
	usage := &forecastUsage{}
	req := forecastStructuredRequest{
		Prompt: "Базовый личный промпт", Facts: facts, Monthly: true, Style: "astro", Personal: true,
	}
	u, _, err := forecastCallPersonalUnitStructured(context.Background(), req, usage)
	if err != nil {
		t.Fatalf("личный structured вызов: %v", err)
	}
	if calls != 3 {
		t.Fatalf("ожидали 3 вызова (main + spheres + semantic), было %d", calls)
	}
	if u.ResonanceNote == "" || u.Semantic == nil || u.Semantic.Score != 72 || u.Semantic.Band != "support" {
		t.Fatalf("semantic не разобран: %+v", u)
	}
	if len(u.Spheres) == 0 || u.Advice != "" {
		t.Fatalf("у личного месяца должны быть сферы и не должно быть advice: %+v", u)
	}
}

func TestForecastOldTextsWithoutSpheresBackwardCompat(t *testing.T) {
	// Старый формат: месяцы без spheres/advice, год без новых полей —
	// читается и считается полным, ничего не перегенерируется.
	t.Setenv("FORECAST_STORE_DIR", t.TempDir())
	old := `{"schema":1,"version":"` + forecastFactsVersion + `","year":2027,"lang":"ru","general":{"year":{"summary":"Старый год"},"months":{"1":{"summary":"Старый месяц","highlights":[{"date":"2027-01-03","fact":"aspect-1","text":"Текст"}]}}},"signs":{"0":{"year":{},"months":{}}}}`
	path := forecastTextsPathVariant(2027, "ru", ForecastVariant{Style: "astro", School: "free"})
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(old), 0o644); err != nil {
		t.Fatal(err)
	}
	f := forecastLoadTextsVariant(2027, "ru", ForecastVariant{Style: "astro", School: "free"})
	if !forecastUnitComplete(f.General.Months["1"]) || !forecastUnitComplete(f.General.Year) {
		t.Fatalf("старые тексты не читаются: %+v", f.General)
	}
	if f.General.Months["1"].Spheres != nil {
		t.Fatal("у старого месяца появились spheres")
	}
}

func TestForecastStructuredModeFlagAndLocalURL(t *testing.T) {
	oldCfg := forecastLLMConfigFn
	defer func() { forecastLLMConfigFn = oldCfg }()
	forecastLLMConfigFn = func() (string, []string) {
		return "https://routerai.ru/api/v1", []string{"deepseek"}
	}
	t.Setenv("FORECAST_LLM_MODE", "")
	if forecastStructuredEnabled() {
		t.Fatal("внешний routerai не должен включать structured автоматически")
	}
	forecastLLMConfigFn = func() (string, []string) {
		return "http://10.66.66.5:8080/v1", []string{"gemma-4-26b-a4b"}
	}
	if !forecastStructuredEnabled() {
		t.Fatal("локальная Gemma должна включать structured автоматически")
	}
	t.Setenv("FORECAST_LLM_MODE", "legacy")
	if forecastStructuredEnabled() {
		t.Fatal("FORECAST_LLM_MODE=legacy должен отключать structured")
	}
	t.Setenv("FORECAST_LLM_MODE", "structured")
	forecastLLMConfigFn = func() (string, []string) {
		return "https://routerai.ru/api/v1", []string{"deepseek"}
	}
	if !forecastStructuredEnabled() {
		t.Fatal("FORECAST_LLM_MODE=structured должен явно включать structured")
	}
}

func TestForecastLLMOverrideContext(t *testing.T) {
	oldCfg, oldKey := forecastLLMConfigFn, forecastLLMKeyFn
	defer func() { forecastLLMConfigFn, forecastLLMKeyFn = oldCfg, oldKey }()
	forecastLLMConfigFn = func() (string, []string) {
		return "https://routerai.ru/api/v1", []string{"deepseek"}
	}
	forecastLLMKeyFn = func() string { return "cloud-key" }
	t.Setenv("FORECAST_LLM_MODE", "legacy")
	ctx := withForecastLLMOverride(context.Background(), &forecastLLMOverride{
		BaseURL: "http://10.66.66.5:8080/v1",
		Models:  []string{"gemma-4-26b-a4b", "gemma-4-12b"},
		Key:     "local-key",
	})
	if !forecastStructuredEnabledCtx(ctx) {
		t.Fatal("явный локальный override должен включать structured даже при FORECAST_LLM_MODE=legacy")
	}
	if forecastStructuredEnabledCtx(context.Background()) {
		t.Fatal("без override legacy-режим не должен включать structured")
	}
	base, models := forecastLLMConfigCtx(ctx)
	if base != "http://10.66.66.5:8080/v1" || len(models) != 2 || models[0] != "gemma-4-26b-a4b" || models[1] != "gemma-4-12b" {
		t.Fatalf("override конфиг: %q %v", base, models)
	}
	if forecastLLMKeyCtx(ctx) != "local-key" {
		t.Fatalf("override ключ: %q", forecastLLMKeyCtx(ctx))
	}
	base2, models2 := forecastLLMConfigCtx(context.Background())
	if base2 != "https://routerai.ru/api/v1" || len(models2) != 1 || models2[0] != "deepseek" {
		t.Fatalf("штатный конфиг изменён: %q %v", base2, models2)
	}
	if forecastLLMKeyCtx(context.Background()) != "cloud-key" {
		t.Fatal("штатный ключ изменён")
	}
	// Явный override остаётся structured и для доменного имени (не IP).
	ctxHost := withForecastLLMOverride(context.Background(), &forecastLLMOverride{
		BaseURL: "http://gemma.local:8080/v1", Models: []string{"gemma-4-26b-a4b"},
	})
	if !forecastStructuredEnabledCtx(ctxHost) {
		t.Fatal("явный override с доменом должен включать structured")
	}
}

func TestForecastPersonalStructuredYearSplit(t *testing.T) {
	withStructuredConfig(t)
	facts := testFacts()
	var calls int
	var prompts []string
	forecastStructuredHTTP = func(ctx context.Context, model, prompt string, maxTokens int, temp float64, schema map[string]any) (llmReply, error) {
		calls++
		prompts = append(prompts, prompt)
		switch calls {
		case 1:
			return llmReply{Text: `{"summary":"Главная тема года — внутренняя опора и бережные перемены в делах.","highlights":[{"date":"2027-01-03","fact":"1","text":"Период важных договорённостей и перемен."},{"date":"2027-01-15","fact":"2","text":"Спокойное время для выводов и честных разговоров."},{"date":"2027-02-04","fact":"3","text":"Яркое событие месяца, которое задаёт новый вектор."}]}`, FinishReason: "stop"}, nil
		case 2:
			return llmReply{Text: `{"spheres":{"career":"` + strings.ReplaceAll(validSphereText("Карьера"), `"`, "") + `"},"advice":"Совет на год с опорой на длительные периоды."}`, FinishReason: "stop"}, nil
		default:
			return llmReply{Text: `{"resonance_note":"Внешние транзиты поддерживают внутренние тенденции года.","semantic":{"score":65,"support":["карьера"],"conflict":[],"note":"Публичный прогноз знака в целом поддерживает личные темы."}}`, FinishReason: "stop"}, nil
		}
	}
	usage := &forecastUsage{}
	req := forecastStructuredRequest{
		Prompt: "Базовый личный годовой промпт", Facts: facts, Monthly: false, Style: "astro", Personal: true,
	}
	u, _, err := forecastCallPersonalUnitStructured(context.Background(), req, usage)
	if err != nil {
		t.Fatalf("личный годовой structured вызов: %v", err)
	}
	if calls != 3 {
		t.Fatalf("ожидали 3 вызова (main + spheres + semantic), было %d", calls)
	}
	if len(prompts) != 3 || !strings.Contains(prompts[1], "сферы и совет") || !strings.Contains(prompts[2], "резонанс и сравнение") {
		t.Fatalf("части личного года перемешаны: %v", len(prompts))
	}
	if len(u.Spheres) == 0 || u.Advice == "" || u.ResonanceNote == "" || u.Semantic == nil || u.Semantic.Score != 65 {
		t.Fatalf("неполный личный год: %+v", u)
	}
}

func TestForecastStructuredYearFailsIfSpheresInvalid(t *testing.T) {
	withStructuredConfig(t)
	facts := testFacts()
	var calls int
	forecastStructuredHTTP = func(ctx context.Context, model, prompt string, maxTokens int, temp float64, schema map[string]any) (llmReply, error) {
		calls++
		if calls == 1 {
			return llmReply{Text: `{"summary":"Главная тема года — спокойное развитие и внутренняя опора.","highlights":[{"date":"2027-01-03","fact":"1","text":"Период важных договорённостей и перемен."},{"date":"2027-01-15","fact":"2","text":"Спокойное время для выводов и честных разговоров."},{"date":"2027-02-04","fact":"3","text":"Яркое событие месяца, которое задаёт новый вектор."}]}`, FinishReason: "stop"}, nil
		}
		return llmReply{Text: `{"spheres":{"career":"Коротко."},"advice":"Совет на год."}`, FinishReason: "stop"}, nil
	}
	req := forecastStructuredRequest{
		Prompt: "Базовый годовой промпт", Facts: facts, Monthly: false, Style: "astro",
	}
	_, _, err := forecastCallUnitStructured(context.Background(), req, &forecastUsage{})
	if err == nil || !strings.Contains(err.Error(), "сферы/совет") {
		t.Fatalf("неполный годовой юнит не должен считаться готовым: %v", err)
	}
}

func TestForecastIsLocalURL(t *testing.T) {
	cases := map[string]bool{
		"http://10.66.66.5:8080/v1":  true,
		"http://127.0.0.1:8080/v1":   true,
		"http://localhost:8080/v1":   true,
		"http://172.16.0.1:8080/v1":  true,
		"http://192.168.1.10/v1":     true,
		"https://routerai.ru/api/v1": false,
		"http://127.example.com/v1":  false,
		"":                           false,
	}
	for raw, want := range cases {
		if got := forecastIsLocalURL(raw); got != want {
			t.Fatalf("forecastIsLocalURL(%q)=%v, хотим %v", raw, got, want)
		}
	}
}

func TestForecastEnvFloatRejectsNaN(t *testing.T) {
	t.Setenv("FORECAST_LLM_TEMP_STRUCT", "NaN")
	if got := forecastTempStruct(); got != 0.25 {
		t.Fatalf("NaN должен заменяться дефолтом, получили %v", got)
	}
	t.Setenv("FORECAST_LLM_SCHEMA", "0")
	if forecastSchemaEnabled() {
		t.Fatal("FORECAST_LLM_SCHEMA=0 должен отключать схему")
	}
}

func TestForecastStructuredFinishLengthStopsAtMax(t *testing.T) {
	withStructuredConfig(t)
	var calls int
	var prompts []string
	forecastStructuredHTTP = func(ctx context.Context, model, prompt string, maxTokens int, temp float64, schema map[string]any) (llmReply, error) {
		calls++
		prompts = append(prompts, prompt)
		if strings.Contains(prompt, "часть 2: сферы") {
			return llmReply{Text: `{"spheres":{"career":"` + validSphereText("Карьера") + `"}}`, FinishReason: "stop"}, nil
		}
		if calls < 3 {
			return llmReply{Text: "{}", FinishReason: "length"}, nil
		}
		return llmReply{Text: `{"summary":"Главная тема месяца — спокойный рост и бережные перемены в делах.","highlights":[{"date":"2027-01-03","fact":"1","text":"Период важных договорённостей и перемен."},{"date":"2027-01-15","fact":"2","text":"Спокойное время для выводов и честных разговоров."}]}`, FinishReason: "stop"}, nil
	}
	req := forecastStructuredRequest{Prompt: "prompt", Facts: testFacts(), Monthly: true, Style: "astro"}
	if _, _, err := forecastCallUnitStructured(context.Background(), req, &forecastUsage{}); err != nil {
		t.Fatalf("корректирующий повтор после обрезки не сработал: %v", err)
	}
	if calls != 4 || len(prompts) < 3 || !strings.Contains(prompts[2], "Предыдущий ответ обрезан") {
		t.Fatalf("вызовов=%d, третий промпт без просьбы сократить: %v", calls, prompts)
	}
	// Если модель упорно обрезается — после одного корректирующего повтора ошибка.
	withStructuredConfig(t)
	calls = 0
	forecastStructuredHTTP = func(ctx context.Context, model, prompt string, maxTokens int, temp float64, schema map[string]any) (llmReply, error) {
		calls++
		return llmReply{Text: "{}", FinishReason: "length"}, nil
	}
	_, _, err := forecastCallUnitStructured(context.Background(), req, &forecastUsage{})
	if err == nil || !strings.Contains(err.Error(), "обрезан") {
		t.Fatalf("ожидали ошибку обрезки, получили %v", err)
	}
	if calls != 3 {
		t.Fatalf("ожидали 3 вызова (8000 -> 16000 -> корректирующий), было %d", calls)
	}
}

func TestForecastStructuredModelFallback(t *testing.T) {
	withStructuredConfig(t)
	forecastLLMConfigFn = func() (string, []string) { return "http://10.66.66.5:8080/v1", []string{"m1", "m2"} }
	var calls int
	forecastStructuredHTTP = func(ctx context.Context, model, prompt string, maxTokens int, temp float64, schema map[string]any) (llmReply, error) {
		calls++
		if model == "m1" {
			return llmReply{}, errors.New("HTTP 503")
		}
		if strings.Contains(prompt, "часть 2: сферы") {
			return llmReply{Text: `{"spheres":{"career":"` + validSphereText("Карьера") + `"}}`, FinishReason: "stop"}, nil
		}
		return llmReply{Text: `{"summary":"Главная тема месяца — спокойный рост и бережные перемены в делах.","highlights":[{"date":"2027-01-03","fact":"1","text":"Период важных договорённостей и перемен."},{"date":"2027-01-15","fact":"2","text":"Спокойное время для выводов и честных разговоров."}]}`, FinishReason: "stop"}, nil
	}
	req := forecastStructuredRequest{Prompt: "prompt", Facts: testFacts(), Monthly: true, Style: "astro"}
	u, model, err := forecastCallUnitStructured(context.Background(), req, &forecastUsage{})
	if err != nil {
		t.Fatalf("fallback не сработал: %v", err)
	}
	if model != "m2" || calls != 6 {
		t.Fatalf("модель=%s вызовов=%d, ожидали m2 и 6 вызовов (4 ошибки m1 + main и spheres m2)", model, calls)
	}
	if len(u.Highlights) != 2 {
		t.Fatalf("highlights: %+v", u.Highlights)
	}
}

func TestForecastStructuredNoFactsEmptyHighlights(t *testing.T) {
	withStructuredConfig(t)
	forecastStructuredHTTP = func(ctx context.Context, model, prompt string, maxTokens int, temp float64, schema map[string]any) (llmReply, error) {
		if strings.Contains(prompt, "часть 2: сферы") {
			return llmReply{Text: `{"spheres":{"love":"` + validSphereText("Отношения") + `"}}`, FinishReason: "stop"}, nil
		}
		return llmReply{Text: `{"summary":"Главная тема месяца — спокойный рост и бережные перемены в делах.","highlights":[]}`, FinishReason: "stop"}, nil
	}
	req := forecastStructuredRequest{Prompt: "prompt", Facts: nil, Monthly: true, Style: "astro"}
	u, _, err := forecastCallUnitStructured(context.Background(), req, &forecastUsage{})
	if err != nil {
		t.Fatalf("пустые факты должны давать валидный юнит без highlights: %v", err)
	}
	if len(u.Highlights) != 0 {
		t.Fatalf("highlights: %+v", u.Highlights)
	}
}

func TestForecastPublicGenerateLocalRequiresArticlesConfig(t *testing.T) {
	resetDailySettingsCache()
	defer resetDailySettingsCache()
	dailySettingsCache.Lock()
	dailySettingsCache.hit = true
	dailySettingsCache.at = time.Now()
	dailySettingsCache.val = dailySettings{}
	dailySettingsCache.Unlock()

	r := httptest.NewRequest(http.MethodPost, "/api/v1/forecast/public/generate?local=1", nil)
	if req := forecastReadPublicGenReq(r); !req.Local {
		t.Fatal("local=1 из query не прочитан")
	}
	r2 := httptest.NewRequest(http.MethodPost, "/api/v1/forecast/public/generate", strings.NewReader(`{"year":2027,"local":true}`))
	if req := forecastReadPublicGenReq(r2); !req.Local {
		t.Fatal("local=true из JSON не прочитан")
	}

	// Без articles.llm.* — 503 с понятным сообщением, без вызова облака.
	r3 := httptest.NewRequest(http.MethodPost, "/api/v1/forecast/public/generate", strings.NewReader(`{"year":2027,"local":true}`))
	w := httptest.NewRecorder()
	handleForecastPublicGenerate(w, r3)
	if w.Code != http.StatusServiceUnavailable || !strings.Contains(w.Body.String(), "Локальная модель не настроена") {
		t.Fatalf("без articles-конфига: %d %s", w.Code, w.Body.String())
	}

	// Облачный URL в local-режиме отклоняется (без молчаливого фолбэка на облако).
	dailySettingsCache.Lock()
	dailySettingsCache.val.ArticlesBaseURL = "https://routerai.ru/api/v1"
	dailySettingsCache.val.ArticlesModels = []string{"gemma-4-26b-a4b"}
	dailySettingsCache.Unlock()
	if _, _, err := forecastLocalModelConfig(); err == nil || !strings.Contains(err.Error(), "локальном адресе") {
		t.Fatalf("облачный articles URL должен отклоняться: %v", err)
	}
	rCloud := httptest.NewRequest(http.MethodPost, "/api/v1/forecast/public/generate", strings.NewReader(`{"year":2027,"local":true}`))
	wCloud := httptest.NewRecorder()
	handleForecastPublicGenerate(wCloud, rCloud)
	if wCloud.Code != http.StatusServiceUnavailable || !strings.Contains(wCloud.Body.String(), "локальном адресе") {
		t.Fatalf("public local с облачным URL: %d %s", wCloud.Code, wCloud.Body.String())
	}
	rPersCloud := httptest.NewRequest(http.MethodGet, "/api/v1/forecast/personal?local=1", nil)
	wPersCloud := httptest.NewRecorder()
	handleForecastPersonal(wPersCloud, rPersCloud)
	if wPersCloud.Code != http.StatusServiceUnavailable || !strings.Contains(wPersCloud.Body.String(), "локальном адресе") {
		t.Fatalf("personal local с облачным URL: %d %s", wPersCloud.Code, wPersCloud.Body.String())
	}

	// С articles.llm.* конфиг берётся из той же секции, что у статей.
	dailySettingsCache.Lock()
	dailySettingsCache.val.ArticlesBaseURL = "http://10.66.66.5:8080/v1"
	dailySettingsCache.val.ArticlesModels = []string{"gemma-4-26b-a4b", "gemma-4-12b"}
	dailySettingsCache.Unlock()
	base, models := localLLMConfig()
	if base != "http://10.66.66.5:8080/v1" || len(models) != 2 || models[0] != "gemma-4-26b-a4b" {
		t.Fatalf("localLLMConfig: %q %v", base, models)
	}
	if b, m, err := forecastLocalModelConfig(); err != nil || b != base || len(m) != 2 {
		t.Fatalf("forecastLocalModelConfig: %q %v %v", b, m, err)
	}

	// Локальная и облачная публичные генерации не присоединяются друг к другу.
	baseKey := forecastPublicKey(2027, forecastNormalizeVariant("astro", "free"))
	forecastPublicGenMu.Store(baseKey, struct{}{})
	defer forecastPublicGenMu.Delete(baseKey)
	rConflict := httptest.NewRequest(http.MethodPost, "/api/v1/forecast/public/generate", strings.NewReader(`{"year":2027,"local":true}`))
	wConflict := httptest.NewRecorder()
	handleForecastPublicGenerate(wConflict, rConflict)
	if wConflict.Code != http.StatusConflict {
		t.Fatalf("local при облачной генерации: %d %s", wConflict.Code, wConflict.Body.String())
	}
	forecastPublicGenMu.Delete(baseKey)
	forecastPublicGenMu.Store(baseKey+"|local", struct{}{})
	defer forecastPublicGenMu.Delete(baseKey + "|local")
	rBusy := httptest.NewRequest(http.MethodPost, "/api/v1/forecast/public/generate", strings.NewReader(`{"year":2027}`))
	wBusy := httptest.NewRecorder()
	handleForecastPublicGenerate(wBusy, rBusy)
	if wBusy.Code != http.StatusConflict || !strings.Contains(wBusy.Body.String(), "локальная генерация") {
		t.Fatalf("облачная при локальной генерации: %d %s", wBusy.Code, wBusy.Body.String())
	}
}

func TestForecastSphereMaxLenAndPromptLimits(t *testing.T) {
	if forecastSphereMaxLen != 260 || forecastSphereMinLen != 90 {
		t.Fatalf("лимиты сфер: %d–%d, ожидали 90–260", forecastSphereMinLen, forecastSphereMaxLen)
	}
	sp := forecastStructuredSpheresAppendix("s", false)
	if !strings.Contains(sp, "90–260") || !strings.Contains(sp, "110–200") {
		t.Fatalf("appendix сфер без новых лимитов/цели: %.300s", sp)
	}
	for _, style := range []string{"astro", "popular"} {
		m := forecastStructuredMainAppendix(false, false, style, 3)
		for _, want := range []string{"без дат", "месяцев", "годов", "периодов", "пиков"} {
			if !strings.Contains(m, want) {
				t.Fatalf("appendix %s без запрета %q: %.300s", style, want, m)
			}
		}
	}
}

func TestForecastSphereTooLongRetriesWithoutTrim(t *testing.T) {
	long := strings.Repeat("Карьера растёт благодаря точным решениям и опоре на факты. ", 7)
	if utf8.RuneCountInString(long) <= forecastSphereMaxLen {
		t.Fatal("тестовая сфера должна быть длиннее лимита")
	}
	clean, errs := forecastValidateSpheres(map[string]string{"career": long})
	if len(errs) == 0 {
		t.Fatalf("длинная сфера >260 не должна молча обрезаться: clean=%v", clean)
	}
	joined := strings.Join(errs, " ")
	if !strings.Contains(joined, "90–260") || !strings.Contains(joined, "сократи") || !strings.Contains(joined, "сохрани все даты") {
		t.Fatalf("ошибка длинной сферы без просьбы сократить и сохранить даты: %v", errs)
	}
	if _, ok := clean["career"]; ok {
		t.Fatal("длинная сфера не должна попадать в clean")
	}
	// Оборванный хвост длинной сферы — тоже ошибка без обрезки.
	truncated := strings.Repeat("Карьера растёт благодаря точным решениям и опоре на факты. ", 6) + "оборванный хвост без точки"
	if _, errs := forecastValidateSpheres(map[string]string{"career": truncated}); len(errs) == 0 || !strings.Contains(strings.Join(errs, " "), "обрывается") {
		t.Fatalf("оборванная сфера не отклонена: %v", errs)
	}
	// Сфера без точек в допустимом диапазоне — ошибка длины/обрыва.
	noPunct := strings.Repeat("Слово ", 80) + "."
	if _, errs := forecastValidateSpheres(map[string]string{"career": noPunct}); len(errs) == 0 || !strings.Contains(strings.Join(errs, " "), "90–260") {
		t.Fatalf("сфера без точки в диапазоне не отклонена: %v", errs)
	}
}

func TestForecastSphereTooLongRetriesSameModelAndSucceeds(t *testing.T) {
	withStructuredConfig(t)
	facts := testFacts()
	longSphere := strings.Repeat("Карьера растёт благодаря точным решениям и опоре на факты. ", 7)
	var calls int
	var prompts []string
	forecastStructuredHTTP = func(ctx context.Context, model, prompt string, maxTokens int, temp float64, schema map[string]any) (llmReply, error) {
		calls++
		prompts = append(prompts, prompt)
		if calls == 1 {
			return llmReply{Text: `{"summary":"Главная тема месяца — спокойный рост и бережные перемены в делах.","highlights":[{"date":"2027-01-03","fact":"1","text":"Период важных договорённостей и перемен."},{"date":"2027-01-15","fact":"2","text":"Спокойное время для выводов и честных разговоров."}]}`, FinishReason: "stop"}, nil
		}
		if calls == 2 {
			b, _ := json.Marshal(map[string]any{"spheres": map[string]string{"career": longSphere}})
			return llmReply{Text: string(b), FinishReason: "stop"}, nil
		}
		b, _ := json.Marshal(map[string]any{"spheres": map[string]string{"career": validSphereText("Карьера")}})
		return llmReply{Text: string(b), FinishReason: "stop"}, nil
	}
	req := forecastStructuredRequest{Prompt: "prompt", Facts: facts, Monthly: true, Style: "astro"}
	u, model, err := forecastCallUnitStructured(context.Background(), req, &forecastUsage{})
	if err != nil {
		t.Fatalf("после ретрая сокращённая сфера должна приняться: %v", err)
	}
	if model != "gemma-4-26b-a4b" || calls != 3 {
		t.Fatalf("ожидали 3 вызова на той же модели (main + 2 сферы), было calls=%d model=%s", calls, model)
	}
	if !strings.Contains(prompts[2], "Ошибки предыдущего ответа") || !strings.Contains(prompts[2], "сократи") || !strings.Contains(prompts[2], "90–260") {
		t.Fatalf("ретрай сфер без просьбы сократить: %.400s", prompts[2])
	}
	if n := utf8.RuneCountInString(u.Spheres["career"]); n < forecastSphereMinLen || n > forecastSphereMaxLen {
		t.Fatalf("итоговая длина сферы %d вне 90–260", n)
	}
}

func TestForecastValidationErrorDoesNotFallback(t *testing.T) {
	withStructuredConfig(t)
	var modelsCalled []string
	forecastStructuredHTTP = func(ctx context.Context, model, prompt string, maxTokens int, temp float64, schema map[string]any) (llmReply, error) {
		modelsCalled = append(modelsCalled, model)
		return llmReply{Text: `{"bad":"json"}`, FinishReason: "stop"}, nil
	}
	validate := func(text string) []string {
		return []string{"сфера career: 8 символов, нужно 90–260"}
	}
	_, model, err := forecastStructuredPartEx(context.Background(), []string{"m1", "m2"}, "prompt", nil, 0.2, &forecastUsage{}, "юнит", "spheres", validate)
	if err == nil {
		t.Fatal("ожидали ошибку валидации")
	}
	if model != "m1" || !strings.Contains(err.Error(), "m1") || !strings.Contains(err.Error(), "валидации") {
		t.Fatalf("ошибка должна указывать модель/этап/проверку: model=%q err=%v", model, err)
	}
	if len(modelsCalled) != forecastStructuredAttempts {
		t.Fatalf("ожидали %d попыток на той же модели, было %d: %v", forecastStructuredAttempts, len(modelsCalled), modelsCalled)
	}
	for _, m := range modelsCalled {
		if m != "m1" {
			t.Fatalf("ошибка валидации не должна переключать на запасную модель: %v", modelsCalled)
		}
	}
	if !strings.Contains(err.Error(), "юнит/spheres") {
		t.Fatalf("в ошибке нет юнита/этапа: %v", err)
	}
}

func TestForecastGenConcurrencyLocalDefault(t *testing.T) {
	resetDailySettingsCache()
	defer resetDailySettingsCache()
	t.Setenv("FORECAST_LLM_CONCURRENCY", "")
	if got := forecastGenConcurrency(); got != 1 {
		t.Fatalf("по умолчанию concurrency=1, получили %d", got)
	}
	resetDailySettingsCache()
	dailySettingsCache.Lock()
	dailySettingsCache.hit = true
	dailySettingsCache.at = time.Now()
	dailySettingsCache.val = dailySettings{ArticlesBaseURL: "http://10.66.66.5:8080/v1", ArticlesModels: []string{"gemma-4-26b-a4b"}}
	dailySettingsCache.Unlock()
	if got := forecastGenConcurrency(); got != 1 {
		t.Fatalf("для локальной модели по умолчанию concurrency=1, получили %d", got)
	}
	localCtx := withForecastLLMOverride(context.Background(), &forecastLLMOverride{BaseURL: "http://10.66.66.5:8080/v1", Models: []string{"gemma-4-26b-a4b"}, Key: "k"})
	if got := forecastGenConcurrencyFor(localCtx, ForecastPromptOptions{}); got != 1 {
		t.Fatalf("локальный override: concurrency=%d", got)
	}
	if got := forecastGenConcurrencyFor(context.Background(), ForecastPromptOptions{}); got != 3 {
		t.Fatalf("облачная генерация без override: concurrency=%d, ожидали 3", got)
	}
	t.Setenv("FORECAST_LLM_CONCURRENCY", "4")
	if got := forecastGenConcurrency(); got != 4 {
		t.Fatalf("FORECAST_LLM_CONCURRENCY=4 не применён: %d", got)
	}
}

func TestForecastDetailVariantLimitsAndPrompt(t *testing.T) {
	v := forecastNormalizeVariantDetail("popular", "vronskiy", "detailed")
	if v.Detail != "detailed" || !v.IsDetailed() {
		t.Fatalf("detail не нормализован: %+v", v)
	}
	if !strings.Contains(forecastTextsPathVariant(2027, "ru", v), "texts.popular.vronskiy.detailed.ru.json") {
		t.Fatalf("путь detailed-варианта: %s", forecastTextsPathVariant(2027, "ru", v))
	}
	if got := forecastTextsPathVariant(2027, "ru", forecastNormalizeVariant("astro", "free")); !strings.Contains(got, "texts.ru.json") {
		t.Fatalf("дефолтный путь изменился: %s", got)
	}
	sp := forecastStructuredSpheresAppendixDetail("s", false, "detailed")
	if !strings.Contains(sp, "90–2000") || !strings.Contains(sp, "240–450") || !strings.Contains(sp, "подробно") {
		t.Fatalf("appendix detailed без подробных лимитов: %.400s", sp)
	}
	schema := forecastSchemaSpheresDetail(false, "detailed")
	props := schema["properties"].(map[string]any)["spheres"].(map[string]any)["properties"].(map[string]any)
	for _, k := range forecastSphereKeys {
		if got := props[k].(map[string]any)["maxLength"]; got != forecastSphereDetailedMaxLen+forecastSchemaPad {
			t.Fatalf("maxLength detailed сферы %s = %v", k, got)
		}
	}
	longText := "Карьера растёт благодаря точным решениям и опоре на факты."
	for utf8.RuneCountInString(longText) < 300 {
		longText += " Это предложение раскрывает важный период и его детали."
	}
	if n := utf8.RuneCountInString(longText); n <= forecastSphereMaxLen || n > forecastSphereDetailedMaxLen {
		t.Fatalf("тестовый текст длины %d не в (260, 2000]", n)
	}
	if _, errs := forecastValidateSpheresDetail(map[string]string{"career": longText}, "detailed"); len(errs) != 0 {
		t.Fatalf("detailed-режим должен принимать длинную сферу: %v", errs)
	}
	if _, errs := forecastValidateSpheres(map[string]string{"career": longText}); len(errs) == 0 {
		t.Fatal("короткий режим должен отклонять сферу >260")
	}
	tooLong := strings.Repeat("Очень длинная сфера про события и периоды. ", 60)
	if _, errs := forecastValidateSpheresDetail(map[string]string{"career": tooLong}, "detailed"); len(errs) == 0 || !strings.Contains(strings.Join(errs, " "), "90–2000") {
		t.Fatalf("detailed-режим должен отклонять >2000: %v", errs)
	}
	opts := ForecastPromptOptions{
		Variant:       v,
		PersonaPrompt: "Подход астролога-практика",
	}
	extra := opts.extraPrompt()
	if !strings.Contains(extra, "Не упоминай название школы интерпретации, автора или книги") || !strings.Contains(extra, "согласно") {
		t.Fatalf("в промпте нет запрета упоминать школу/автора: %s", extra)
	}
	if !strings.Contains(extra, "Пиши подробно") {
		t.Fatalf("в detailed-промпте нет указания подробности: %s", extra)
	}
	if strings.Contains(opts.extraPrompt(), "Подход школы/автора:") {
		t.Fatalf("промпт всё ещё подписывает школу/автора: %s", extra)
	}
	for _, tc := range []struct{ name, style, school, detail, lang string }{
		{"texts.popular.vronskiy.detailed.ru.json", "popular", "vronskiy", "detailed", "ru"},
		{"texts.popular.vronskiy.en.json", "popular", "vronskiy", "", "en"},
		{"texts.ru.json", "", "", "", "ru"},
	} {
		m := forecastPublicTextsRe.FindStringSubmatch(tc.name)
		if m == nil || m[1] != tc.style || m[2] != tc.school || m[3] != tc.detail || m[4] != tc.lang {
			t.Fatalf("разбор файла %q: %v", tc.name, m)
		}
	}
}

func TestForecastPersonalStructuredPromptsChildAudience(t *testing.T) {
	withStructuredConfig(t)
	facts := testFacts()
	profile := forecastBuildProfile("2018-10-06", 2027, "W", "")
	pf := &PersonalForecastFacts{
		Year: 2027, AscSign: 5, SunSign: 2, Profile: profile,
		Months: map[string]PersonalUnitFacts{"1": {}},
	}
	basePrompt := forecastPersonalYearPromptBaseEx(pf, ForecastPromptOptions{Variant: ForecastVariant{Style: "astro", School: "free"}}, true)
	var prompts []string
	forecastStructuredHTTP = func(ctx context.Context, model, prompt string, maxTokens int, temp float64, schema map[string]any) (llmReply, error) {
		prompts = append(prompts, prompt)
		switch len(prompts) {
		case 1:
			return llmReply{Text: `{"summary":"Год новых друзей и интересных увлечений.","highlights":[{"date":"2027-01-03","fact":"1","text":"Время для учёбы и творческих занятий."},{"date":"2027-01-15","fact":"2","text":"Спокойный период для дружбы и разговоров."},{"date":"2027-02-04","fact":"3","text":"Яркое событие, которое вдохновляет на новое."}]}`, FinishReason: "stop"}, nil
		case 2:
			// Первая попытка сфер невалидна — проверяем ретрай с правилом в конце.
			return llmReply{Text: `{"spheres":{"unknown":"Текст"}, "advice":"Совет."}`, FinishReason: "stop"}, nil
		case 3:
			return llmReply{Text: `{"spheres":{"career":"` + strings.ReplaceAll(validSphereText("Учёба"), `"`, "") + `"},"advice":"Родителям важно поддерживать увлечения ребёнка."}`, FinishReason: "stop"}, nil
		default:
			return llmReply{Text: `{"resonance_note":"Внешние события поддерживают детские увлечения и дружбу.","semantic":{"score":65,"support":["учёба"],"conflict":[],"note":"Темы года совпадают с интересами ребёнка."}}`, FinishReason: "stop"}, nil
		}
	}
	req := forecastStructuredRequest{
		Prompt: basePrompt, Facts: facts, Monthly: false, Style: "astro", Personal: true,
		Profile: profile,
	}
	if _, _, err := forecastCallPersonalUnitStructured(context.Background(), req, &forecastUsage{}); err != nil {
		t.Fatalf("личный structured вызов: %v", err)
	}
	if len(prompts) != 4 {
		t.Fatalf("ожидали 4 вызова (main, spheres, ретрай сфер, semantic), было %d", len(prompts))
	}
	for i, p := range prompts {
		if got := strings.Count(p, "=== АУДИТОРИЯ:"); got != 1 {
			t.Errorf("часть %d: правило аудитории должно быть один раз, встретилось %d", i+1, got)
		}
		if !strings.Contains(p, "=== АУДИТОРИЯ: РЕБЁНОК (ДЕТСКИЙ ПРОГНОЗ) ===") || !strings.Contains(p, "девочки 8 лет") {
			t.Errorf("часть %d без правила детской аудитории", i+1)
		}
		if !strings.HasSuffix(strings.TrimSpace(p), "summary, highlights, spheres, advice, resonance_note, semantic.") {
			t.Errorf("часть %d: правило аудитории не последнее в промпте", i+1)
		}
	}
	if !strings.Contains(prompts[2], "Ошибки предыдущего ответа") {
		t.Errorf("третий вызов не ретрай сфер с ошибкой")
	}
	// Взрослый профиль не добавляет детское правило.
	prompts = nil
	adult := forecastBuildProfile("1990-06-15", 2027, "M", "")
	req.Profile = adult
	req.Prompt = forecastPersonalYearPromptBaseEx(&PersonalForecastFacts{Year: 2027, AscSign: 5, SunSign: 2, Profile: adult, Months: map[string]PersonalUnitFacts{"1": {}}}, ForecastPromptOptions{Variant: ForecastVariant{Style: "astro", School: "free"}}, true)
	forecastStructuredHTTP = func(ctx context.Context, model, prompt string, maxTokens int, temp float64, schema map[string]any) (llmReply, error) {
		prompts = append(prompts, prompt)
		switch len(prompts) {
		case 1:
			return llmReply{Text: `{"summary":"Главная тема года — внутренняя опора и перемены.","highlights":[{"date":"2027-01-03","fact":"1","text":"Период важных договорённостей и перемен."},{"date":"2027-01-15","fact":"2","text":"Спокойное время для выводов и честных разговоров."},{"date":"2027-02-04","fact":"3","text":"Яркое событие, которое задаёт новый вектор."}]}`, FinishReason: "stop"}, nil
		case 2:
			return llmReply{Text: `{"spheres":{"career":"` + strings.ReplaceAll(validSphereText("Работа"), `"`, "") + `"},"advice":"Совет на год с опорой на длительные периоды."}`, FinishReason: "stop"}, nil
		default:
			return llmReply{Text: `{"resonance_note":"Внешние транзиты поддерживают внутренние тенденции года.","semantic":{"score":65,"support":["карьера"],"conflict":[],"note":"Публичный прогноз знака в целом поддерживает личные темы."}}`, FinishReason: "stop"}, nil
		}
	}
	if _, _, err := forecastCallPersonalUnitStructured(context.Background(), req, &forecastUsage{}); err != nil {
		t.Fatalf("взрослый structured вызов: %v", err)
	}
	for i, p := range prompts {
		if strings.Contains(p, "АУДИТОРИЯ:") {
			t.Errorf("часть %d взрослого промпта получила правило аудитории", i+1)
		}
	}
}

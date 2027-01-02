package main

// forecast_structured.go — надёжная генерация прогнозов локальной Gemma:
// короткие номера фактов (n=1..N) + маппинг на канонические id, JSON Schema
// (constrained decoding llama-server), раздельные вызовы (summary+highlights,
// сферы/совет, смысловой блок), валидация с конкретной ошибкой и ретраем,
// температуры: структурные части 0.2–0.3, проза 0.5–0.6.
//
// Включается автоматически для локального/приватного URL модели (или явно
// FORECAST_LLM_MODE=structured); для внешних API (routerai) остаётся прежний
// путь без JSON Schema и с длинными id — обратная совместимость.

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"math"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

// Переменные для подмены в тестах/бенчмарке (на продакшене — обычные функции).
var (
	forecastLLMConfigFn = dailyLLMConfig
	forecastLLMKeyFn    = dailyKey
	// forecastStructuredHTTP — один HTTP-вызов с response_format; тесты и
	// бенчмарк могут подменить транспорт.
	forecastStructuredHTTP = func(ctx context.Context, model, prompt string, maxTokens int, temp float64, schema map[string]any) (llmReply, error) {
		baseURL, _ := forecastLLMConfigCtx(ctx)
		var rf any
		if schema != nil && forecastSchemaEnabled() {
			rf = map[string]any{
				"type": "json_schema",
				"json_schema": map[string]any{
					"name":   "forecast_unit",
					"strict": true,
					"schema": schema,
				},
			}
		}
		return chatCompleteLLMOpts(ctx, baseURL, forecastLLMKeyCtx(ctx), model, prompt, maxTokens, temp, rf)
	}
)

// forecastLLMOverride — явная конфигурация LLM на один запрос: локальная
// модель админской генерации (articles.llm.*), без фолбэка на облачную.
type forecastLLMOverride struct {
	BaseURL string
	Models  []string
	Key     string
}

type forecastLLMOverrideKey struct{}

func withForecastLLMOverride(ctx context.Context, o *forecastLLMOverride) context.Context {
	if o == nil {
		return ctx
	}
	return context.WithValue(ctx, forecastLLMOverrideKey{}, o)
}

func forecastLLMOverrideOf(ctx context.Context) *forecastLLMOverride {
	if ctx == nil {
		return nil
	}
	if o, ok := ctx.Value(forecastLLMOverrideKey{}).(*forecastLLMOverride); ok {
		return o
	}
	return nil
}

// forecastLLMConfigCtx — URL и модели: override из контекста (local=1) или
// штатная конфигурация из bl_site_defaults.
func forecastLLMConfigCtx(ctx context.Context) (string, []string) {
	if o := forecastLLMOverrideOf(ctx); o != nil {
		return o.BaseURL, o.Models
	}
	return forecastLLMConfigFn()
}

// forecastLLMKeyCtx — ключ: override из контекста или штатный dailyKey.
func forecastLLMKeyCtx(ctx context.Context) string {
	if o := forecastLLMOverrideOf(ctx); o != nil {
		if strings.TrimSpace(o.Key) != "" {
			return o.Key
		}
		return localKey()
	}
	return forecastLLMKeyFn()
}

const (
	forecastSphereMinLen       = 90
	forecastSphereMaxLen       = 260
	forecastSphereTargetMinLen = 110
	forecastSphereTargetMaxLen = 200
	// Подробный режим (forecastDetail=detailed): запас длины без автoобрезки.
	forecastSphereDetailedMinLen       = 90
	forecastSphereDetailedMaxLen       = 2000
	forecastSphereDetailedTargetMinLen = 240
	forecastSphereDetailedTargetMaxLen = 450
	forecastHighlightMaxLen            = 250
	forecastAdviceMaxLen               = 400
	forecastResonanceNoteMax           = 250
	forecastSemanticNoteMax            = 200
	forecastSemanticItemMax            = 150
	// Лимиты summary по типу юнита (мягкий предел валидатора и промпта).
	forecastSummaryMaxYear          = 1000
	forecastSummaryMaxMonth         = 500
	forecastSummaryMaxPersonalYear  = 900
	forecastSummaryMaxPersonalMonth = 700
	// Запас схемы поверх мягких лимитов: JSON Schema maxLength в llama-server
	// обрывает строку молча (вплоть до середины слова/иероглифа), поэтому
	// грамматика должна пропускать полный текст, а длину проверяет валидатор
	// и просит модель сократить/дописать.
	forecastSchemaPad = 200
)

// forecastSummaryMaxLen — мягкий лимит summary для типа юнита.
func forecastSummaryMaxLen(monthly, personal bool) int {
	switch {
	case personal && monthly:
		return forecastSummaryMaxPersonalMonth
	case personal:
		return forecastSummaryMaxPersonalYear
	case monthly:
		return forecastSummaryMaxMonth
	default:
		return forecastSummaryMaxYear
	}
}

// forecastSphereBounds — лимиты сфер для режима детализации (short/detailed).
func forecastSphereBounds(detail string) (minLen, maxLen, targetMin, targetMax int) {
	if forecastNormalizeDetail(detail) == "detailed" {
		return forecastSphereDetailedMinLen, forecastSphereDetailedMaxLen,
			forecastSphereDetailedTargetMinLen, forecastSphereDetailedTargetMaxLen
	}
	return forecastSphereMinLen, forecastSphereMaxLen, forecastSphereTargetMinLen, forecastSphereTargetMaxLen
}

func forecastSchemaEnabled() bool {
	v := strings.ToLower(strings.TrimSpace(os.Getenv("FORECAST_LLM_SCHEMA")))
	return !(v == "0" || v == "off" || v == "false" || v == "no")
}

// forecastIsLocalURL — URL модели локальный/приватный (не внешний платный
// API): loopback/приватные IP, localhost/.local и DAILY_LLM_LOCAL_HOSTS
// (единая классификация с dailyLocalLLMBase).
func forecastIsLocalURL(raw string) bool {
	return dailyLocalLLMBase(raw)
}

// forecastStructuredEnabled — фича-флаг: FORECAST_LLM_MODE=structured|legacy
// (иначе авто по локальному URL из bl_site_defaults).
func forecastStructuredEnabled() bool {
	return forecastStructuredEnabledCtx(context.Background())
}

// forecastStructuredEnabledCtx — как forecastStructuredEnabled, но учитывает
// override контекста: явный локальный режим всегда structured (локальная
// Gemma работает через JSON Schema; legacy-путь для неё не используем).
func forecastStructuredEnabledCtx(ctx context.Context) bool {
	// Явный override (local=1) — всегда structured: локальная Gemma работает
	// через JSON Schema независимо от формы host в articles.llm.base_url.
	if forecastLLMOverrideOf(ctx) != nil {
		return true
	}
	mode := strings.ToLower(strings.TrimSpace(os.Getenv("FORECAST_LLM_MODE")))
	switch mode {
	case "structured", "new", "on", "1", "true":
		return true
	case "legacy", "old", "off", "0", "false":
		return false
	}
	baseURL, _ := forecastLLMConfigCtx(ctx)
	return forecastIsLocalURL(baseURL)
}

// forecastStructuredEnabledFor — structured-пайплайн (JSON Schema, короткие
// номера фактов, split) применяется только к локальной Gemma (engine=local).
// Для RouterAI остаётся legacy-путь без JSON Schema и с длинными id.
func forecastStructuredEnabledFor(engine string) bool {
	return forecastStructuredEnabledForCtx(context.Background(), engine)
}

// forecastStructuredEnabledForCtx — как forecastStructuredEnabledFor, но с
// контекстом: явный локальный override (local=1) всегда structured, а для
// engine=local проверяется локальный профиль (articles.llm.* / daily.llm.*).
func forecastStructuredEnabledForCtx(ctx context.Context, engine string) bool {
	if forecastLLMOverrideOf(ctx) != nil {
		return true
	}
	e, ok := llmEngineOf(engine)
	if !ok || e != llmEngineLocal {
		return false
	}
	mode := strings.ToLower(strings.TrimSpace(os.Getenv("FORECAST_LLM_MODE")))
	switch mode {
	case "structured", "new", "on", "1", "true":
		return true
	case "legacy", "old", "off", "0", "false":
		return false
	}
	baseURL, _ := localLLMConfig()
	return forecastIsLocalURL(baseURL)
}

func forecastEnvFloat(name string, def float64) float64 {
	raw := strings.TrimSpace(os.Getenv(name))
	if raw == "" {
		return def
	}
	v, err := strconv.ParseFloat(raw, 64)
	if err != nil || math.IsNaN(v) || math.IsInf(v, 0) || v < 0 || v > 2 {
		return def
	}
	return v
}

func forecastTempStruct() float64 { return forecastEnvFloat("FORECAST_LLM_TEMP_STRUCT", 0.25) }
func forecastTempProse() float64  { return forecastEnvFloat("FORECAST_LLM_TEMP_PROSE", 0.55) }

func forecastCompact(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	if utf8.RuneCountInString(s) > 180 {
		r := []rune(s)
		s = string(r[:180]) + "…"
	}
	return s
}

// ─── Промпт-приложения и JSON Schema ───────────────────────────────────────

func forecastStructuredMainAppendix(monthly, personal bool, style string, n int) string {
	count := "3–6"
	if monthly {
		count = "2–4"
	}
	// Часть 1 — summary+highlights; часть 2 — сферы (у года ещё advice);
	// у личного дополнительно часть semantic (у месяца тоже).
	totalParts := 2
	if personal {
		totalParts++
	}
	var b strings.Builder
	b.WriteString("\n\n=== СТРУКТУРИРОВАННЫЙ ОТВЕТ (часть 1 из " + strconv.Itoa(totalParts) + ") ===\n")
	b.WriteString("В поле events каждое событие пронумеровано полем n (1.." + strconv.Itoa(n) + "). ")
	b.WriteString("В highlights.fact укажи НОМЕР события строкой (например \"3\"), а не длинный id; дата должна совпадать с датой этого события.\n")
	if personal {
		b.WriteString("Поля background и slow_transits — длительный фон периода, а не события: в highlights его не включай (там только события из events по номеру n), используй фон для summary и сфер.\n")
	}
	if totalParts > 1 {
		b.WriteString("В этом ответе верни ТОЛЬКО JSON-объект с полями summary и highlights (остальные поля вернёт отдельный вызов): ")
	} else {
		b.WriteString("Верни JSON-объект с полями summary и highlights: ")
	}
	b.WriteString(fmt.Sprintf("{\"summary\":\"...\",\"highlights\":[{\"date\":\"YYYY-MM-DD\",\"fact\":\"номер\",\"text\":\"80–%d символов\"}]}.\n", forecastHighlightMaxLen))
	b.WriteString("highlights — " + count + " ключевых событий; fact — число из поля n; даты/периоды пиши в highlights, а не в summary. ")
	b.WriteString("Список highlights расположи строго по возрастанию даты (от раннего события к позднему).\n")
	b.WriteString("summary — только главная тема и общий смысл: строго без дат, месяцев, годов, периодов и пиков (не пиши «с …», «до …», «пик», названия месяцев, годы и даты), без названий конфигураций, фигур и аспектов")
	if style == "popular" {
		b.WriteString("; простой язык без астрологических терминов")
	}
	b.WriteString(". Это правило действует для всех стилей, включая популярный. Без markdown и пояснений.\n")
	return b.String()
}

func forecastStructuredSpheresAppendix(summary string, needAdvice bool) string {
	return forecastStructuredSpheresAppendixDetail(summary, needAdvice, "")
}

func forecastStructuredSpheresAppendixDetail(summary string, needAdvice bool, detail string) string {
	minLen, maxLen, tMin, tMax := forecastSphereBounds(detail)
	var b strings.Builder
	if needAdvice {
		b.WriteString("\n\n=== СТРУКТУРИРОВАННЫЙ ОТВЕТ (часть 2: сферы и совет) ===\n")
	} else {
		b.WriteString("\n\n=== СТРУКТУРИРОВАННЫЙ ОТВЕТ (часть 2: сферы) ===\n")
	}
	b.WriteString("Summary уже готов: " + forecastCompact(summary) + "\n")
	if needAdvice {
		b.WriteString("В этом ответе верни ТОЛЬКО JSON-объект {\"spheres\":{...},\"advice\":\"...\"}. ")
	} else {
		b.WriteString("В этом ответе верни ТОЛЬКО JSON-объект {\"spheres\":{...}}. ")
	}
	b.WriteString("В spheres — только сферы (career, love, money, health, home, growth) с реальными основаниями в фактах; ")
	b.WriteString("если для сферы оснований в фактах нет — верни для неё пустую строку (например \"love\":\"\"). ")
	if forecastNormalizeDetail(detail) == "detailed" {
		b.WriteString(fmt.Sprintf("длина текста каждой непустой сферы строго %d–%d символов, цель %d–%d символов: пиши подробно, 4–6 законченных предложений, раскрывай все важные периоды и события; автoобрезки нет — не сокращай содержание ради длины. ",
			minLen, maxLen, tMin, tMax))
	} else {
		b.WriteString(fmt.Sprintf("длина текста каждой непустой сферы строго %d–%d символов, цель %d–%d символов: пиши 2–3 законченных предложения и не приближайся к верхней границе %d (это только крайний предел; требование важнее общих формулировок выше). Если событий много — сокращай формулировки, но сохраняй все даты и периоды, не отбрасывай события. ",
			minLen, maxLen, tMin, tMax, maxLen))
	}
	b.WriteString("В каждой сфере перечисляй даты и периоды строго хронологически — от раннего к позднему; каждый период — отдельным предложением, не смешивай периоды в одном предложении. ")
	if needAdvice {
		b.WriteString(fmt.Sprintf("advice — короткий совет на год (без markdown, 150–%d символов). ", forecastAdviceMaxLen))
	}
	b.WriteString("Не повторяй summary и не включай другие поля. Без markdown и пояснений.\n")
	return b.String()
}

func forecastStructuredSemanticAppendix(summary string, monthly bool) string {
	var b strings.Builder
	// У личного юнита всегда 3 части: summary+highlights, сферы/совет, semantic.
	_ = monthly
	b.WriteString("\n\n=== СТРУКТУРИРОВАННЫЙ ОТВЕТ (часть 3: резонанс и сравнение) ===\n")
	b.WriteString("Summary уже готов: " + forecastCompact(summary) + "\n")
	b.WriteString("В этом ответе верни ТОЛЬКО JSON-объект с полями resonance_note и semantic: ")
	resLo := 80
	if monthly {
		resLo = 60
	}
	b.WriteString(fmt.Sprintf("{\"resonance_note\":\"%d–%d символов\",\"semantic\":{\"score\":0,\"support\":[\"...\"],\"conflict\":[\"...\"],\"note\":\"60–%d символов\"}}. ",
		resLo, forecastResonanceNoteMax, forecastSemanticNoteMax))
	b.WriteString("Сравнивай с полем знака натального Солнца (sign_field и sign_forecast) и field_resonance: score/band уже вычислены сервером и будут заменены значениями field_resonance; support/conflict — до 3 коротких пунктов со ссылкой на дома/темы поля и натала, note — пояснение; если sign_field или sign_forecast null — note «Поле знака ещё не готово». ")
	b.WriteString("Не включай summary, highlights, spheres и advice. Без markdown и пояснений.\n")
	return b.String()
}

func forecastSchemaObject(props map[string]any, required []string) map[string]any {
	if required == nil {
		required = []string{}
	}
	return map[string]any{
		"type":                 "object",
		"properties":           props,
		"required":             required,
		"additionalProperties": false,
	}
}

// forecastSchemaMain — схема summary+highlights с enum номеров фактов и
// maxLength (грамматика llama-server обрывает зацикленные/раздутые строки).
func forecastSchemaMain(monthly, personal bool, n int) map[string]any {
	lo, hi := 3, 6
	if monthly {
		lo, hi = 2, 4
	}
	summaryMax := forecastSummaryMaxLen(monthly, personal)
	if n == 0 {
		lo, hi = 0, 0
	}
	factProp := map[string]any{"type": "string"}
	if n > 0 {
		enum := make([]string, 0, n)
		for i := 1; i <= n; i++ {
			enum = append(enum, strconv.Itoa(i))
		}
		factProp["enum"] = enum
	}
	item := forecastSchemaObject(map[string]any{
		"date": map[string]any{"type": "string", "pattern": "^[0-9]{4}-[0-9]{2}-[0-9]{2}$"},
		"fact": factProp,
		"text": map[string]any{"type": "string", "maxLength": forecastHighlightMaxLen + forecastSchemaPad},
	}, []string{"date", "fact", "text"})
	return forecastSchemaObject(map[string]any{
		"summary": map[string]any{"type": "string", "maxLength": summaryMax + forecastSchemaPad},
		"highlights": map[string]any{
			"type":     "array",
			"minItems": lo,
			"maxItems": hi,
			"items":    item,
		},
	}, []string{"summary", "highlights"})
}

func forecastSchemaSpheres(needAdvice bool) map[string]any {
	return forecastSchemaSpheresDetail(needAdvice, "")
}

func forecastSchemaSpheresDetail(needAdvice bool, detail string) map[string]any {
	_, maxLen, _, _ := forecastSphereBounds(detail)
	props := map[string]any{}
	for _, k := range forecastSphereKeys {
		// maxLength обязателен: без него 26B склеивает остальные ключи внутрь
		// money экранированными кавычками и уходит в зацикливание до 16k токенов.
		// Пустая строка допустима для сферы без оснований (валидатор её отбросит).
		props[k] = map[string]any{"type": "string", "maxLength": maxLen + forecastSchemaPad}
	}
	spheres := map[string]any{
		"type":                 "object",
		"properties":           props,
		"required":             append([]string(nil), forecastSphereKeys...),
		"additionalProperties": false,
	}
	top := map[string]any{"spheres": spheres}
	required := []string{"spheres"}
	if needAdvice {
		top["advice"] = map[string]any{"type": "string", "maxLength": forecastAdviceMaxLen + forecastSchemaPad}
		required = append(required, "advice")
	}
	return forecastSchemaObject(top, required)
}

func forecastSchemaSemantic() map[string]any {
	sem := forecastSchemaObject(map[string]any{
		"score":    map[string]any{"type": "integer", "minimum": 0, "maximum": 100},
		"support":  map[string]any{"type": "array", "items": map[string]any{"type": "string", "maxLength": forecastSemanticItemMax + forecastSchemaPad}, "maxItems": 3},
		"conflict": map[string]any{"type": "array", "items": map[string]any{"type": "string", "maxLength": forecastSemanticItemMax + forecastSchemaPad}, "maxItems": 3},
		"note":     map[string]any{"type": "string", "maxLength": forecastSemanticNoteMax + forecastSchemaPad},
	}, []string{"score", "support", "conflict", "note"})
	return forecastSchemaObject(map[string]any{
		"resonance_note": map[string]any{"type": "string", "maxLength": forecastResonanceNoteMax + forecastSchemaPad},
		"semantic":       sem,
	}, []string{"resonance_note", "semantic"})
}

// ─── Валидаторы с конкретными ошибками ─────────────────────────────────────

var (
	forecastSummaryDateRe = regexp.MustCompile(`(?i)(^|[^0-9])(19|20)[0-9]{2}([^0-9]|$)|(^|[^0-9])[0-9]{1,2}[./][0-9]{1,2}([./][0-9]{2,4})?([^0-9]|$)|(^|[^0-9])[0-9]{1,2}-[0-9]{1,2}-[0-9]{2,4}([^0-9]|$)|(^|[^а-яё])(январ[а-яё]*|феврал[а-яё]*|март[а-яё]*|апрел[а-яё]*|ма[йяею]|июн[а-яё]*|июл[а-яё]*|август[а-яё]*|сентябр[а-яё]*|октябр[а-яё]*|ноябр[а-яё]*|декабр[а-яё]*)([^а-яё]|$)`)
	forecastSummaryConfRe = regexp.MustCompile(`(?i)стеллиум|тау[- ]?квадрат|больш[а-яё]+ тригон|больш[а-яё]+ крест|кайт|йод|мал[а-яё]+ тригон|колыбел|звезд[аы] давида|больш[а-яё]+ секстиль|секир|бумеранг|мистическ[а-яё]+ прямоугольник|дротик|аспект[а-яё]*\s+(королей|миллионеров)|названн[а-яё]+ аспект`)
	forecastSummaryPerRe  = regexp.MustCompile(`(?i)(^|[^а-яёa-z])(с|до)\s+[0-9]|период\s+с([^а-яёa-z]|$)|в\s+период\s+с([^а-яёa-z]|$)|начиная\s+с([^а-яёa-z]|$)|до\s+конца([^а-яёa-z]|$)|(^|[^а-яёa-z])пик([^а-яёa-z]|$)|from\s*[-–—]\s*to`)
)

// forecastHasCJK — иероглифы/восточные письменности, которых не должно быть
// в русском/европейских текстах (артефакт обрезки грамматики по maxLength).
func forecastHasCJK(s string) bool {
	for _, r := range s {
		if (r >= 0x3000 && r <= 0x30ff) || // CJK пунктуация, хирагана/катакана
			(r >= 0x3400 && r <= 0x9fff) || // CJK идеограммы
			(r >= 0xf900 && r <= 0xfaff) || // CJK совместимость
			(r >= 0xff00 && r <= 0xffef) || // полноширинные формы
			(r >= 0x20000 && r <= 0x2fa1f) || // CJK Extension B+
			(r >= 0xac00 && r <= 0xd7af) { // хангыль
			return true
		}
	}
	return false
}

// forecastEndsSentence — текст заканчивается знаком конца предложения
// (допускаем закрывающие кавычки/скобки после него).
func forecastEndsSentence(s string) bool {
	s = strings.TrimRight(strings.TrimSpace(s), " \t\r\n»”“\"')]")
	if s == "" {
		return false
	}
	r, _ := utf8.DecodeLastRuneInString(s)
	return r == '.' || r == '!' || r == '?' || r == '…'
}

// forecastSummaryProblems — нарушения правил summary (без дат/периодов/
// названий конфигураций). Возвращает короткие причины.
func forecastSummaryProblems(summary string) []string {
	var probs []string
	s := strings.TrimSpace(summary)
	if s == "" {
		return []string{"пустой summary"}
	}
	if forecastHasCJK(s) {
		probs = append(probs, "summary содержит иероглифы/посторонние символы")
	}
	if !forecastEndsSentence(s) {
		probs = append(probs, "summary обрывается без конца предложения")
	}
	if m := forecastSummaryDateRe.FindString(s); m != "" {
		probs = append(probs, fmt.Sprintf("summary содержит дату/месяц/год %q (нужно без дат)", strings.TrimSpace(m)))
	}
	if m := forecastSummaryConfRe.FindString(s); m != "" {
		probs = append(probs, fmt.Sprintf("summary содержит название конфигурации/аспекта %q", m))
	}
	if m := forecastSummaryPerRe.FindString(s); m != "" {
		probs = append(probs, fmt.Sprintf("summary содержит период/пик %q (нужно без периодов)", strings.TrimSpace(m)))
	}
	return probs
}

// forecastMapHighlights проверяет и маппит highlights на канонические id.
// short=true: fact — номер 1..N (structured-режим), но канонический id тоже
// принимается для совместимости старых ответов.
func forecastMapHighlights(hs []ForecastHighlight, facts []ForecastFact, short bool) ([]ForecastHighlight, []string) {
	byID := make(map[string]ForecastFact, len(facts))
	byIdx := make(map[int]ForecastFact, len(facts))
	for i, f := range facts {
		byID[f.ID] = f
		byIdx[i+1] = f
	}
	out := make([]ForecastHighlight, 0, len(hs))
	var errs []string
	for i, h := range hs {
		h.Text = strings.TrimSpace(h.Text)
		h.Fact = strings.TrimSpace(h.Fact)
		h.Date = strings.TrimSpace(h.Date)
		if h.Text == "" {
			errs = append(errs, fmt.Sprintf("highlight[%d]: пустой text", i+1))
			continue
		}
		if forecastHasCJK(h.Text) {
			errs = append(errs, fmt.Sprintf("highlight[%d]: иероглифы/посторонние символы", i+1))
			continue
		}
		if !forecastEndsSentence(h.Text) {
			errs = append(errs, fmt.Sprintf("highlight[%d]: текст обрывается без конца предложения", i+1))
			continue
		}
		if n := utf8.RuneCountInString(h.Text); n > forecastHighlightMaxLen {
			errs = append(errs, fmt.Sprintf("highlight[%d]: %d символов, максимум %d", i+1, n, forecastHighlightMaxLen))
			continue
		}
		var f ForecastFact
		var ok bool
		if short {
			if n, err := strconv.Atoi(h.Fact); err == nil {
				f, ok = byIdx[n]
			}
			if !ok {
				f, ok = byID[h.Fact]
			}
			if !ok {
				errs = append(errs, fmt.Sprintf("highlight[%d]: fact %q не найден, выбери номер n из списка 1..%d", i+1, h.Fact, len(facts)))
				continue
			}
		} else {
			f, ok = byID[h.Fact]
			if !ok {
				errs = append(errs, fmt.Sprintf("highlight[%d]: fact %q не найден, выбери id из списка events", i+1, h.Fact))
				continue
			}
		}
		h.Fact = f.ID
		h.Date = forecastDateYMD(f.Date)
		out = append(out, h)
	}
	out = forecastSortHighlights(out)
	return out, errs
}

func forecastHighlightsCountProblems(n int, monthly bool, factCount int) []string {
	if factCount == 0 {
		if n != 0 {
			return []string{"highlights: 0 событий в фактах, список highlights должен быть пустым"}
		}
		return nil
	}
	lo, hi := 3, 6
	if monthly {
		lo, hi = 2, 4
	}
	if n < lo || n > hi {
		return []string{fmt.Sprintf("highlights: %d шт., нужно %d–%d", n, lo, hi)}
	}
	return nil
}

// forecastValidateSpheres проверяет только известные сферы и длину 90–260.
// Длинную сферу (>260) не обрезаем (можно потерять важные даты/события):
// возвращаем ошибку с просьбой сократить формулировки — модель получит ретрай
// на той же модели, сохранив все периоды. Для подробного режима лимит 90–2000.
func forecastValidateSpheres(in map[string]string) (map[string]string, []string) {
	return forecastValidateSpheresDetail(in, "")
}

func forecastValidateSpheresDetail(in map[string]string, detail string) (map[string]string, []string) {
	minLen, maxLen, _, _ := forecastSphereBounds(detail)
	clean := map[string]string{}
	allowed := map[string]bool{}
	for _, k := range forecastSphereKeys {
		allowed[k] = true
	}
	var errs []string
	for k, v := range in {
		if !allowed[k] {
			errs = append(errs, fmt.Sprintf("неизвестная сфера %q (допустимы: %s)", k, forecastSpheres))
			continue
		}
		s := strings.TrimSpace(v)
		if s == "" {
			continue
		}
		if strings.Contains(s, `","`) || strings.Contains(s, `":"`) || strings.ContainsAny(s, "\n\r\t") {
			errs = append(errs, fmt.Sprintf("сфера %s: похоже на склеенные JSON-ключи или переносы — пиши обычный текст", k))
			continue
		}
		if forecastHasCJK(s) {
			errs = append(errs, fmt.Sprintf("сфера %s: иероглифы/посторонние символы", k))
			continue
		}
		n := utf8.RuneCountInString(s)
		if n > maxLen {
			if !forecastEndsSentence(s) {
				errs = append(errs, fmt.Sprintf("сфера %s: %d символов, нужно %d–%d — текст обрывается без конца предложения; сократи формулировки, сохрани все даты и периоды (не отбрасывай события)", k, n, minLen, maxLen))
			} else {
				errs = append(errs, fmt.Sprintf("сфера %s: %d символов, нужно %d–%d — сократи формулировки, сохрани все даты и периоды (не отбрасывай события)", k, n, minLen, maxLen))
			}
			continue
		}
		if !forecastEndsSentence(s) {
			errs = append(errs, fmt.Sprintf("сфера %s: текст обрывается без конца предложения", k))
			continue
		}
		if n < minLen {
			errs = append(errs, fmt.Sprintf("сфера %s: %d символов, нужно %d–%d", k, n, minLen, maxLen))
			continue
		}
		clean[k] = s
	}
	if len(clean) == 0 && len(errs) == 0 {
		errs = append(errs, "нет ни одной непустой сферы")
	}
	return clean, errs
}

// ─── Вызов части с ретраями ─────────────────────────────────────────────────

const forecastStructuredAttempts = 4

// forecastPreferModel — приоритет уже сработавшей модели на следующие части
// юнита (если основная недоступна, fallback не перебирает её заново).
func forecastPreferModel(models []string, first string) []string {
	if first == "" || len(models) <= 1 {
		return models
	}
	out := []string{first}
	for _, m := range models {
		if m != first {
			out = append(out, m)
		}
	}
	return out
}

// forecastRetryDelay — пауза перед повтором после транспортной/пустой ошибки
// (в тестах можно подменить нулём).
var forecastRetryDelay = func(attempt int) time.Duration {
	return time.Duration(500*(attempt+1)) * time.Millisecond
}

func forecastStructuredSleep(ctx context.Context, attempt int) bool {
	d := forecastRetryDelay(attempt)
	if d <= 0 {
		return ctx.Err() == nil
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
		return true
	}
}

// forecastStageName — «юнит/этап» для логов и ошибок.
func forecastStageName(label, stage string) string {
	label = strings.TrimSpace(label)
	stage = strings.TrimSpace(stage)
	switch {
	case label == "":
		return stage
	case stage == "":
		return label
	default:
		return label + "/" + stage
	}
}

// forecastValidationKinds — типы ошибок валидации для метрик ретраев.
func forecastValidationKinds(errs []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, e := range errs {
		low := strings.ToLower(e)
		k := "other"
		switch {
		case strings.Contains(low, "сфера") || strings.Contains(low, "advice"):
			k = "spheres"
		case strings.Contains(low, "highlight"):
			k = "highlights"
		case strings.Contains(low, "summary"):
			k = "summary"
		case strings.Contains(low, "semantic") || strings.Contains(low, "resonance_note"):
			k = "semantic"
		case strings.Contains(low, "json"):
			k = "json"
		}
		if !seen[k] {
			seen[k] = true
			out = append(out, k)
		}
	}
	if len(out) == 0 {
		out = []string{"other"}
	}
	return out
}

// forecastStructuredPart — вызов одной части по цепочке моделей с ретраями.
// validate получает сырой текст и возвращает список конкретных ошибок.
//
// Политика: ошибка валидации (контент) ретраится на той же модели и после
// исчерпания попыток возвращается ошибка юнита — на следующую модель не
// переключаемся (смена модели на локальном сервере с --models-max 1 выгружает
// 26B, а 12B слабее и чаще бракуется). Fallback на следующую модель — только
// при ошибке вызова (сеть/таймаут/HTTP/OOM, пустой или обрезанный ответ).
// forecastPromptWithCorrection — добавляет корректирующий текст ретрая, но
// сохраняет правило аудитории (=== АУДИТОРИЯ: ...) последним в промпте.
func forecastPromptWithCorrection(prompt, correction string) string {
	correction = strings.TrimSpace(correction)
	if correction == "" {
		return prompt
	}
	const marker = "\n\n=== АУДИТОРИЯ:"
	if idx := strings.LastIndex(prompt, marker); idx >= 0 {
		return prompt[:idx] + "\n\n" + correction + prompt[idx:]
	}
	return prompt + "\n\n" + correction
}

// forecastStructuredPart — совместимая обёртка без метки юнита/этапа.
func forecastStructuredPart(ctx context.Context, models []string, prompt string, schema map[string]any, temp float64, usage *forecastUsage, validate func(text string) []string) (string, string, error) {
	return forecastStructuredPartEx(ctx, models, prompt, schema, temp, usage, "", "", validate)
}

func forecastStructuredPartEx(ctx context.Context, models []string, prompt string, schema map[string]any, temp float64, usage *forecastUsage, label, stage string, validate func(text string) []string) (string, string, error) {
	if len(models) == 0 {
		return "", "", fmt.Errorf("нет доступных моделей: задайте ai.default.model или daily.llm.models в bl_site_defaults")
	}
	where := forecastStageName(label, stage)
	var lastErr error
	lastModel := ""
	for mi, model := range models {
		if mi > 0 {
			log.Printf("Прогноз LLM метрика: fallback stage=%s from=%s to=%s reason=%q", where, models[mi-1], model, fmt.Sprint(lastErr))
		}
		limit := forecastLLMInitialTokens
		q := prompt
		truncRetried := false
		for tries := 0; tries < forecastStructuredAttempts; tries++ {
			if err := ctx.Err(); err != nil {
				return "", lastModel, err
			}
			started := time.Now()
			reply, err := forecastStructuredHTTP(ctx, model, q, limit, temp, schema)
			elapsed := time.Since(started)
			if err != nil {
				lastModel = model
				lastErr = fmt.Errorf("%s [%s]: ошибка вызова: %w", model, where, err)
				log.Printf("Прогноз LLM: %s: %s, попытка %d/%d, ошибка вызова за %.1f с: %v",
					where, model, tries+1, forecastStructuredAttempts, elapsed.Seconds(), err)
				if tries < forecastStructuredAttempts-1 {
					if !forecastStructuredSleep(ctx, tries) {
						return "", lastModel, ctx.Err()
					}
					continue
				}
				break
			}
			usage.addReply(model, reply)
			text := strings.TrimSpace(reply.Text)
			log.Printf("Прогноз LLM: %s: %s, попытка %d/%d, finish=%s, %.1f с, токены in=%d out=%d (reasoning=%d), симв.=%d",
				where, model, tries+1, forecastStructuredAttempts, reply.FinishReason, elapsed.Seconds(),
				reply.PromptTokens, reply.CompletionTokens, reply.ReasoningTokens, utf8.RuneCountInString(text))
			if reply.FinishReason == "length" {
				lastModel = model
				if truncRetried {
					lastErr = fmt.Errorf("%s [%s]: ответ обрезан после корректирующего повтора (max_tokens=%d)", model, where, limit)
					break
				}
				if limit < forecastLLMMaxTokens {
					lastErr = fmt.Errorf("%s [%s]: ответ обрезан (finish=length, reasoning=%d), поднимаем max_tokens", model, where, reply.ReasoningTokens)
					next := limit * 2
					if next > forecastLLMMaxTokens {
						next = forecastLLMMaxTokens
					}
					limit = next
					q = prompt
					continue
				}
				lastErr = fmt.Errorf("%s [%s]: ответ обрезан на max_tokens=%d", model, where, limit)
				// Один корректирующий повтор: просим короче и возвращаем лимит
				// к стартовому, чтобы не крутить 4 раза один и тот же обрезанный
				// ответ (редкие зацикливания модели на лимите).
				truncRetried = true
				limit = forecastLLMInitialTokens
				q = forecastPromptWithCorrection(prompt, "Предыдущий ответ обрезан по лимиту токенов. Сократи тексты полей, не повторяй фразы и уложись в требования схемы. Верни снова ТОЛЬКО корректный JSON по схеме, без markdown и пояснений.")
				continue
			}
			if text == "" {
				lastModel = model
				lastErr = fmt.Errorf("%s [%s]: пустой ответ (finish=%s, reasoning=%d)", model, where, reply.FinishReason, reply.ReasoningTokens)
				if tries < forecastStructuredAttempts-1 {
					if !forecastStructuredSleep(ctx, tries) {
						return "", lastModel, ctx.Err()
					}
					continue
				}
				break
			}
			errs := validate(text)
			if len(errs) == 0 {
				return text, model, nil
			}
			lastModel = model
			lastErr = fmt.Errorf("%s [%s]: ошибка валидации (попытка %d/%d): %s",
				model, where, tries+1, forecastStructuredAttempts, strings.Join(errs, "; "))
			log.Printf("Прогноз LLM: %s: %s, попытка %d/%d, ошибки валидации: %s",
				where, model, tries+1, forecastStructuredAttempts, strings.Join(errs, "; "))
			for _, kind := range forecastValidationKinds(errs) {
				log.Printf("Прогноз LLM метрика: validation_retry kind=%s model=%s stage=%s attempt=%d",
					kind, model, where, tries+1)
			}
			if tries == forecastStructuredAttempts-1 {
				// Ошибка контента: не переключаемся на запасную модель.
				return "", model, lastErr
			}
			q = forecastPromptWithCorrection(prompt, "Ошибки предыдущего ответа: "+strings.Join(errs, "; ")+
				". Исправь их и верни снова ТОЛЬКО корректный JSON по схеме, без markdown и пояснений.")
			if limit < forecastLLMMaxTokens {
				limit = forecastLLMMaxTokens
			}
		}
	}
	if lastErr == nil {
		lastErr = fmt.Errorf("все модели недоступны")
	}
	log.Printf("Прогноз LLM метрика: failed stage=%s model=%s reason=%q", where, lastModel, fmt.Sprint(lastErr))
	return "", lastModel, lastErr
}

// ─── Публичные юниты (общий/знаковый год и месяц) ───────────────────────────

// forecastStructuredRequest — параметры structured-вызова публичного юнита.
type forecastStructuredRequest struct {
	Prompt  string // базовый промпт с короткими номерами фактов (n)
	Facts   []ForecastFact
	Monthly bool
	Style   string
	// Label — метка юнита для логов («общий месяц 2027.8», «личный год 2027»).
	Label  string
	Detail string // short | detailed
	// Personal=true — личный прогноз (дополнительная часть semantic и
	// нумерация частей ответа).
	Personal bool
	// Profile — профиль пола/возраста личного прогноза: правило аудитории
	// добавляется в конец промпта каждой части (main/spheres/semantic).
	Profile *ForecastPersonProfile
}

func forecastParseMainPart(text string, facts []ForecastFact, monthly, personal bool) (ForecastTextUnit, []string) {
	raw, ok := forecastJSONObject(text)
	if !ok {
		return ForecastTextUnit{}, []string{"в ответе нет JSON-объекта"}
	}
	var u ForecastTextUnit
	if err := json.Unmarshal([]byte(raw), &u); err != nil {
		return ForecastTextUnit{}, []string{"невалидный JSON: " + forecastExtractError(err.Error())}
	}
	var errs []string
	u.Summary = strings.TrimSpace(u.Summary)
	errs = append(errs, forecastSummaryProblems(u.Summary)...)
	summaryMax := forecastSummaryMaxLen(monthly, personal)
	if n := utf8.RuneCountInString(u.Summary); n > summaryMax {
		errs = append(errs, fmt.Sprintf("summary: %d символов, максимум %d", n, summaryMax))
	}
	hs, herrs := forecastMapHighlights(u.Highlights, facts, true)
	errs = append(errs, herrs...)
	if len(herrs) == 0 {
		errs = append(errs, forecastHighlightsCountProblems(len(hs), monthly, len(facts))...)
	} else {
		// количество проверяем по исходному числу, даже если часть не смапилась
		errs = append(errs, forecastHighlightsCountProblems(len(u.Highlights), monthly, len(facts))...)
	}
	u.Highlights = hs
	// summary+highlights приходят из части 1; сферы/совет — только из
	// проверенной части 2.
	u.Spheres = nil
	if monthly {
		u.Advice = ""
	}
	if len(errs) > 0 {
		return ForecastTextUnit{}, errs
	}
	return u, nil
}

type forecastSpheresPart struct {
	Spheres map[string]string `json:"spheres"`
	Advice  string            `json:"advice"`
}

func forecastParseSpheresPart(text string, needAdvice bool, year, month int) (map[string]string, string, []string) {
	return forecastParseSpheresPartDetail(text, needAdvice, year, month, "")
}

func forecastParseSpheresPartDetail(text string, needAdvice bool, year, month int, detail string) (map[string]string, string, []string) {
	raw, ok := forecastJSONObject(text)
	if !ok {
		return nil, "", []string{"в ответе нет JSON-объекта"}
	}
	var p forecastSpheresPart
	if err := json.Unmarshal([]byte(raw), &p); err != nil {
		return nil, "", []string{"невалидный JSON: " + forecastExtractError(err.Error())}
	}
	clean, errs := forecastValidateSpheresDetail(p.Spheres, detail)
	_ = year
	_ = month
	adv := ""
	if needAdvice {
		adv = strings.TrimSpace(p.Advice)
		if adv == "" {
			errs = append(errs, "пустой advice")
		} else if forecastHasCJK(adv) {
			errs = append(errs, "advice содержит иероглифы/посторонние символы")
		} else if !forecastEndsSentence(adv) {
			errs = append(errs, "advice обрывается без конца предложения")
		} else if n := utf8.RuneCountInString(adv); n > forecastAdviceMaxLen {
			errs = append(errs, fmt.Sprintf("advice: %d символов, максимум %d", n, forecastAdviceMaxLen))
		}
	}
	if len(errs) > 0 {
		return nil, "", errs
	}
	return clean, adv, nil
}

// forecastCallUnitStructured — структурированный пайплайн публичного юнита.
func forecastCallUnitStructured(ctx context.Context, req forecastStructuredRequest, usage *forecastUsage) (ForecastTextUnit, string, error) {
	_, models := forecastLLMConfigCtx(ctx)
	if len(models) == 0 {
		return ForecastTextUnit{}, "", fmt.Errorf("нет доступных моделей: задайте ai.default.model или daily.llm.models в bl_site_defaults")
	}
	n := len(req.Facts)
	mainPrompt := req.Prompt + forecastStructuredMainAppendix(req.Monthly, req.Personal, req.Style, n)
	mainSchema := forecastSchemaMain(req.Monthly, req.Personal, n)
	validateMain := func(text string) []string {
		_, errs := forecastParseMainPart(text, req.Facts, req.Monthly, req.Personal)
		return errs
	}
	rawMain, model, err := forecastStructuredPartEx(ctx, models, mainPrompt, mainSchema, forecastTempStruct(), usage, req.Label, "main", validateMain)
	if err != nil {
		return ForecastTextUnit{}, model, err
	}
	models = forecastPreferModel(models, model)
	unit, errs := forecastParseMainPart(rawMain, req.Facts, req.Monthly, req.Personal)
	if len(errs) > 0 {
		return ForecastTextUnit{}, model, fmt.Errorf("%s", strings.Join(errs, "; "))
	}

	// Часть 2: сферы (у года ещё совет) по готовому summary.
	needAdvice := !req.Monthly
	spPrompt := req.Prompt + forecastStructuredSpheresAppendixDetail(unit.Summary, needAdvice, req.Detail)
	spSchema := forecastSchemaSpheresDetail(needAdvice, req.Detail)
	unitYear, unitMonth := forecastFactsYearMonth(req.Facts)
	validateSpheres := func(text string) []string {
		_, _, errs := forecastParseSpheresPartDetail(text, needAdvice, unitYear, unitMonth, req.Detail)
		return errs
	}
	rawSp, model2, err := forecastStructuredPartEx(ctx, models, spPrompt, spSchema, forecastTempProse(), usage, req.Label, "spheres", validateSpheres)
	if model2 != "" {
		model = model2
		models = forecastPreferModel(models, model)
	}
	if err != nil {
		// Без сфер юнит неполный: не сохраняем его как готовый, чтобы
		// следующий прогон повторил генерацию юнита.
		return ForecastTextUnit{}, model, fmt.Errorf("сферы/совет: %w", err)
	}
	sp, adv, errs := forecastParseSpheresPartDetail(rawSp, needAdvice, unitYear, unitMonth, req.Detail)
	if len(errs) > 0 {
		return ForecastTextUnit{}, model, fmt.Errorf("сферы/совет: %s", strings.Join(errs, "; "))
	}
	unit.Spheres = forecastSortSpheresChronology(sp, unitYear, unitMonth)
	if needAdvice {
		unit.Advice = adv
	}
	return unit, model, nil
}

// ─── Личные юниты ───────────────────────────────────────────────────────────

func forecastParseSemanticPart(text string) (string, *ForecastSemanticResonance, []string) {
	raw, ok := forecastJSONObject(text)
	if !ok {
		return "", nil, []string{"в ответе нет JSON-объекта"}
	}
	var p struct {
		ResonanceNote string `json:"resonance_note"`
		Semantic      *struct {
			Score    int      `json:"score"`
			Support  []string `json:"support"`
			Conflict []string `json:"conflict"`
			Note     string   `json:"note"`
		} `json:"semantic"`
	}
	if err := json.Unmarshal([]byte(raw), &p); err != nil {
		return "", nil, []string{"невалидный JSON: " + forecastExtractError(err.Error())}
	}
	var errs []string
	note := strings.TrimSpace(p.ResonanceNote)
	if note == "" {
		errs = append(errs, "пустой resonance_note")
	} else if forecastHasCJK(note) {
		errs = append(errs, "resonance_note содержит иероглифы/посторонние символы")
	} else if !forecastEndsSentence(note) {
		errs = append(errs, "resonance_note обрывается без конца предложения")
	} else if n := utf8.RuneCountInString(note); n > forecastResonanceNoteMax {
		errs = append(errs, fmt.Sprintf("resonance_note: %d символов, максимум %d", n, forecastResonanceNoteMax))
	}
	if p.Semantic == nil {
		errs = append(errs, "нет объекта semantic")
		return "", nil, errs
	}
	semNote := strings.TrimSpace(p.Semantic.Note)
	if semNote == "" {
		errs = append(errs, "пустой semantic.note")
	} else if forecastHasCJK(semNote) {
		errs = append(errs, "semantic.note содержит иероглифы/посторонние символы")
	} else if !forecastEndsSentence(semNote) {
		errs = append(errs, "semantic.note обрывается без конца предложения")
	} else if n := utf8.RuneCountInString(semNote); n > forecastSemanticNoteMax {
		errs = append(errs, fmt.Sprintf("semantic.note: %d символов, максимум %d", n, forecastSemanticNoteMax))
	}
	for _, list := range [][]string{p.Semantic.Support, p.Semantic.Conflict} {
		for _, item := range list {
			it := strings.TrimSpace(item)
			if it == "" {
				continue
			}
			if forecastHasCJK(it) {
				errs = append(errs, "semantic: иероглифы/посторонние символы в пунктах support/conflict")
				break
			}
			if n := utf8.RuneCountInString(it); n > forecastSemanticItemMax {
				errs = append(errs, fmt.Sprintf("semantic: пункт %d символов, максимум %d", n, forecastSemanticItemMax))
				break
			}
		}
	}
	if len(errs) > 0 {
		return "", nil, errs
	}
	score := forecastClampScore(p.Semantic.Score)
	sem := &ForecastSemanticResonance{
		Score: score, Band: forecastSemanticBand(score),
		Support:  forecastTrimStrings(p.Semantic.Support, 3),
		Conflict: forecastTrimStrings(p.Semantic.Conflict, 3),
		Note:     semNote,
	}
	return note, sem, nil
}

// forecastCallPersonalUnitStructured — структурированный пайплайн личного юнита:
// часть 1 summary+highlights; часть 2 сферы+совет (для года); затем
// resonance_note+semantic отдельным вызовом с ретраем только этой части.
func forecastCallPersonalUnitStructured(ctx context.Context, req forecastStructuredRequest, usage *forecastUsage) (PersonalTextUnit, string, error) {
	_, models := forecastLLMConfigCtx(ctx)
	if len(models) == 0 {
		return PersonalTextUnit{}, "", fmt.Errorf("нет доступных моделей: задайте ai.default.model или daily.llm.models в bl_site_defaults")
	}
	n := len(req.Facts)
	audRule := forecastAudiencePromptRule(req.Profile)
	mainPrompt := req.Prompt + forecastStructuredMainAppendix(req.Monthly, req.Personal, req.Style, n) + audRule
	mainSchema := forecastSchemaMain(req.Monthly, req.Personal, n)
	validateMain := func(text string) []string {
		_, errs := forecastParseMainPart(text, req.Facts, req.Monthly, req.Personal)
		return errs
	}
	rawMain, model, err := forecastStructuredPartEx(ctx, models, mainPrompt, mainSchema, forecastTempStruct(), usage, req.Label, "main", validateMain)
	if err != nil {
		return PersonalTextUnit{}, model, err
	}
	models = forecastPreferModel(models, model)
	baseUnit, errs := forecastParseMainPart(rawMain, req.Facts, req.Monthly, req.Personal)
	if len(errs) > 0 {
		return PersonalTextUnit{}, model, fmt.Errorf("%s", strings.Join(errs, "; "))
	}
	out := PersonalTextUnit{ForecastTextUnit: baseUnit}

	// Часть 2: сферы (у года ещё совет) по готовому summary.
	needAdvice := !req.Monthly
	spPrompt := req.Prompt + forecastStructuredSpheresAppendixDetail(out.Summary, needAdvice, req.Detail) + audRule
	spSchema := forecastSchemaSpheresDetail(needAdvice, req.Detail)
	unitYear, unitMonth := forecastFactsYearMonth(req.Facts)
	validateSpheres := func(text string) []string {
		_, _, errs := forecastParseSpheresPartDetail(text, needAdvice, unitYear, unitMonth, req.Detail)
		return errs
	}
	rawSp, model2, err := forecastStructuredPartEx(ctx, models, spPrompt, spSchema, forecastTempProse(), usage, req.Label, "spheres", validateSpheres)
	if model2 != "" {
		model = model2
		models = forecastPreferModel(models, model)
	}
	if err != nil {
		return PersonalTextUnit{}, model, fmt.Errorf("личные сферы/совет: %w", err)
	}
	sp, adv, errs := forecastParseSpheresPartDetail(rawSp, needAdvice, unitYear, unitMonth, req.Detail)
	if len(errs) > 0 {
		return PersonalTextUnit{}, model, fmt.Errorf("личные сферы/совет: %s", strings.Join(errs, "; "))
	}
	out.Spheres = forecastSortSpheresChronology(sp, unitYear, unitMonth)
	if needAdvice {
		out.Advice = adv
	}

	// Смысловой блок: resonance_note + semantic.
	semPrompt := req.Prompt + forecastStructuredSemanticAppendix(out.Summary, req.Monthly) + audRule
	semSchema := forecastSchemaSemantic()
	validateSem := func(text string) []string {
		_, _, errs := forecastParseSemanticPart(text)
		return errs
	}
	rawSem, model3, err := forecastStructuredPartEx(ctx, models, semPrompt, semSchema, forecastTempProse(), usage, req.Label, "semantic", validateSem)
	if model3 != "" {
		model = model3
	}
	if err != nil {
		return PersonalTextUnit{}, model, fmt.Errorf("личный semantic: %w", err)
	}
	note, sem, errs := forecastParseSemanticPart(rawSem)
	if len(errs) > 0 {
		return PersonalTextUnit{}, model, fmt.Errorf("личный semantic: %s", strings.Join(errs, "; "))
	}
	out.ResonanceNote = note
	out.Semantic = sem
	return out, model, nil
}

// forecastStructuredBasePrompt строит short-id промпт только когда включён
// structured-режим (для legacy/tests лишняя работа не нужна).
func forecastStructuredBasePrompt(enabled bool, fn func() string) string {
	if !enabled {
		return ""
	}
	return fn()
}

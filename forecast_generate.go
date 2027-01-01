package main

// forecast_generate.go — генерация текстов годового прогноза и фоновый раннер.
//
// Порядок: факты года (facts.json + signs/<s>.json) → русские тексты по всем
// юнитам (общий год, 12 общих месяцев, 12 знаковых годов, 144 знаковых месяца)
// → английские переводом. Тексты пишутся после каждого юнита, поэтому обрыв
// процесса не теряет готовое.

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"os"
	"reflect"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/damirmur/swisseph_build/pkg/astro"
)

var (
	forecastLLMCall     = forecastCallUnitLLM
	forecastTranslateFn = forecastTranslateUnitBatched
	forceForecastTexts  = false
)

// forecastSubjectGeneral — субъект общего прогноза.
const forecastSubjectGeneral = "общий прогноз для всех знаков Зодиака (без привязки к знаку и натальной карте)"

func forecastSignSubject(sf *ForecastSignFacts) string {
	r := forecastPlanetRuByCode(sf.Ruler)
	if sf.ModernRuler != "" {
		r += ", современный управитель — " + forecastPlanetRuByCode(sf.ModernRuler)
	}
	return fmt.Sprintf("знак %s (whole-sign дома от знака %s, управитель — %s)", sf.Name, sf.Name, r)
}

func forecastYearPrompt(facts *ForecastFacts, sf *ForecastSignFacts) string {
	return forecastYearPromptEx(facts, sf, ForecastPromptOptions{Variant: ForecastVariant{Style: "astro", School: "free"}})
}

func forecastMonthPrompt(facts *ForecastFacts, sf *ForecastSignFacts, month int) string {
	return forecastMonthPromptEx(facts, sf, month, ForecastPromptOptions{Variant: ForecastVariant{Style: "astro", School: "free"}})
}

func forecastYearPromptEx(facts *ForecastFacts, sf *ForecastSignFacts, opts ForecastPromptOptions) string {
	return forecastYearPromptBaseEx(facts, sf, opts, false)
}

// forecastYearPromptBaseEx — базовый промпт года; shortIDs=true заменяет id
// событий на короткие номера n=1..N (structured-режим локальной Gemma).
func forecastYearPromptBaseEx(facts *ForecastFacts, sf *ForecastSignFacts, opts ForecastPromptOptions, shortIDs bool) string {
	tmpl := forecastReadPrompt("prompts/forecast_year.txt", forecastDefaultYearPrompt)
	period := fmt.Sprintf("%d год", facts.Year)
	subject := forecastSubjectGeneral
	var unit ForecastUnitFacts
	var configs []ForecastConfigInterval
	var jones *astro.JonesFigure
	if sf == nil {
		unit = facts.General
		configs = facts.General.Configurations
		j := facts.Sky.Jones
		jones = &j
	} else {
		unit = sf.Year
		configs = facts.General.Configurations
		j := sf.Jones
		jones = &j
		subject = forecastSignSubject(sf)
	}
	data := forecastPromptDataEx(unit, forecastPromptKeyConfigs(configs), forecastPromptKeyNamedAspects(facts.General.NamedAspects), facts.Sky.Retrogrades, jones, shortIDs)
	return forecastFillPrompt(tmpl, period, subject, data) + forecastChronologyPromptRule + opts.extraPrompt()
}

func forecastMonthPromptEx(facts *ForecastFacts, sf *ForecastSignFacts, month int, opts ForecastPromptOptions) string {
	return forecastMonthPromptBaseEx(facts, sf, month, opts, false)
}

func forecastMonthPromptBaseEx(facts *ForecastFacts, sf *ForecastSignFacts, month int, opts ForecastPromptOptions, shortIDs bool) string {
	tmpl := forecastReadPrompt("prompts/forecast_month.txt", forecastDefaultMonthPrompt)
	key := strconv.Itoa(month)
	period := fmt.Sprintf("%s %d", forecastMonthNames[month-1], facts.Year)
	subject := forecastSubjectGeneral
	var unit ForecastUnitFacts
	var configs []ForecastConfigInterval
	if sf == nil {
		unit = facts.Months[key]
		configs = unit.Configurations
	} else {
		unit = sf.Months[key]
		configs = facts.Months[key].Configurations
		subject = forecastSignSubject(sf)
	}
	monthStart := time.Date(facts.Year, time.Month(month), 1, 0, 0, 0, 0, time.UTC)
	monthEnd := monthStart.AddDate(0, 1, 0)
	configs = forecastClipConfigsToWindow(configs, monthStart, monthEnd)
	named := forecastClipNamedAspectsToWindow(facts.Months[key].NamedAspects, monthStart, monthEnd)
	data := forecastPromptDataEx(unit, configs, named, nil, nil, shortIDs)
	return forecastFillPrompt(tmpl, period, subject, data) + forecastChronologyPromptRule + opts.extraPrompt()
}

// forecastRunUnit — вызов модели (через подменяемую переменную) и нормализация
// ответа: только известные сферы, ссылки highlights на реальные факты.
func forecastRunUnit(ctx context.Context, prompt string, facts []ForecastFact, monthly bool, usage *forecastUsage) (ForecastTextUnit, string, error) {
	unit, model, err := forecastLLMCall(ctx, prompt, facts, monthly, usage)
	if err != nil {
		return unit, model, err
	}
	unit.Summary = strings.TrimSpace(unit.Summary)
	unit.Advice = strings.TrimSpace(unit.Advice)
	unit.Highlights = forecastNormalizeHighlights(unit.Highlights, facts)
	uy, um := forecastFactsYearMonth(facts)
	unit.Spheres = forecastSortSpheresChronology(forecastCleanSpheres(unit.Spheres), uy, um)
	if monthly {
		unit.Advice = ""
	}
	return unit, model, nil
}

// forecastRunUnitJob — выбор пути: тестовый/явный хук forecastLLMCall,
// structured-режим для локальной Gemma или прежний legacy-вызов (routerai).
func forecastRunUnitJob(ctx context.Context, j forecastGenJob, usage *forecastUsage) (ForecastTextUnit, string, error) {
	if forecastLLMCallIsStub() {
		return forecastRunUnit(ctx, j.prompt, j.facts, j.monthly, usage)
	}
	if forecastStructuredEnabledForCtx(ctx, llmEngineRouterAI) && j.basePrompt != "" {
		req := forecastStructuredRequest{
			Prompt: j.basePrompt, Facts: j.facts, Monthly: j.monthly,
			Style: j.style, Label: j.label, Detail: j.detail,
		}
		unit, model, err := forecastCallUnitStructured(ctx, req, usage)
		if err != nil {
			return unit, model, err
		}
		unit.Summary = strings.TrimSpace(unit.Summary)
		unit.Advice = strings.TrimSpace(unit.Advice)
		unit.Highlights = forecastNormalizeHighlights(unit.Highlights, j.facts)
		uy, um := forecastFactsYearMonth(j.facts)
		unit.Spheres = forecastSortSpheresChronology(forecastCleanSpheres(unit.Spheres), uy, um)
		if j.monthly {
			unit.Advice = ""
		}
		return unit, model, nil
	}
	return forecastRunUnit(ctx, j.prompt, j.facts, j.monthly, usage)
}

func forecastLLMCallIsStub() bool {
	return reflect.ValueOf(forecastLLMCall).Pointer() != reflect.ValueOf(forecastCallUnitLLM).Pointer()
}

func forecastUnitComplete(u ForecastTextUnit) bool {
	return strings.TrimSpace(u.Summary) != ""
}

// forecastSaveTexts атомарно пишет файл текстов дефолтного варианта.
func forecastSaveTexts(year int, f *ForecastTextsFile) error {
	return forecastSaveTextsVariant(year, f, ForecastVariant{Style: "astro", School: "free"})
}

// forecastSignsAll — загружает все 12 знаковых файлов (для генерации текстов).
func forecastSignsAll(year int) (map[string]*ForecastSignFacts, error) {
	out := make(map[string]*ForecastSignFacts, 12)
	for s := 0; s < 12; s++ {
		sf, err := forecastLoadSign(year, s)
		if err != nil {
			return nil, err
		}
		out[strconv.Itoa(s)] = sf
	}
	return out, nil
}

// forecastGenerateTexts — догенерирует отсутствующие тексты года (ru, затем en).
// Возвращает число сгенерированных/переведённых юнитов.
type forecastGenJob struct {
	label      string
	prompt     string
	basePrompt string // structured-промпт с короткими номерами n (если включён)
	facts      []ForecastFact
	monthly    bool
	kind       string
	year       int
	month      int
	style      string
	detail     string
	apply      func(unit ForecastTextUnit, model string) error
}

// forecastLocalGenKey — признак локальной генерации в контексте (для
// concurrency и общего слота локальной модели).
type forecastLocalGenKey struct{}

func forecastWithLocalGen(ctx context.Context, local bool) context.Context {
	return context.WithValue(ctx, forecastLocalGenKey{}, local)
}

func forecastLocalGenCtx(ctx context.Context) bool {
	if ctx != nil {
		if v, ok := ctx.Value(forecastLocalGenKey{}).(bool); ok {
			return v
		}
		if forecastLLMOverrideOf(ctx) != nil {
			return true
		}
	}
	return false
}

// forecastGenConcurrencyFor — лимит параллельных юнитов для конкретного
// запуска. FORECAST_LLM_CONCURRENCY — ручной override (бенчмарки); по
// умолчанию локальная однопоточная модель идёт по одному юниту, облачная —
// по три.
func forecastGenConcurrencyFor(ctx context.Context, opts ForecastPromptOptions) int {
	if v := strings.TrimSpace(os.Getenv("FORECAST_LLM_CONCURRENCY")); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n >= 1 && n <= 16 {
			return n
		}
	}
	local := forecastLocalGenCtx(ctx)
	if e, _ := llmEngineOf(opts.Engine); e == llmEngineLocal {
		local = true
	}
	if local {
		return 1
	}
	return 3
}

// forecastGenConcurrency — значение по умолчанию для локальной однопоточной
// модели (1); FORECAST_LLM_CONCURRENCY — ручной override для бенчмарков.
// Запуск генерации передаёт контекст и уточняет значение через
// forecastGenConcurrencyFor (облачная генерация без override — 3).
func forecastGenConcurrency() int {
	if v := strings.TrimSpace(os.Getenv("FORECAST_LLM_CONCURRENCY")); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n >= 1 && n <= 16 {
			return n
		}
	}
	return 1
}

// runGenJobs — параллельная генерация RU-юнитов (лимит прогноза контекста).
// Упавшие юниты не обрывают остальные: готовые сохраняются, а в конце
// возвращается ошибка со списком упавших (label/модель/причина).
func runGenJobs(ctx context.Context, jobs []forecastGenJob, usage *forecastUsage, progress *forecastProgress) (int, error) {
	if len(jobs) == 0 {
		return 0, nil
	}
	workers := 1
	if v, ok := ctx.Value(forecastConcurrencyKey{}).(int); ok && v >= 1 {
		workers = v
	} else {
		workers = forecastGenConcurrencyFor(ctx, ForecastPromptOptions{})
	}
	sem := make(chan struct{}, workers)
	local := forecastLocalGenCtx(ctx)
	var mu sync.Mutex
	var wg sync.WaitGroup
	var failed []string
	done := 0
	for _, j := range jobs {
		wg.Add(1)
		go func(j forecastGenJob) {
			defer wg.Done()
			select {
			case sem <- struct{}{}:
			case <-ctx.Done():
				mu.Lock()
				failed = append(failed, fmt.Sprintf("%s: %v", j.label, ctx.Err()))
				mu.Unlock()
				return
			}
			defer func() { <-sem }()
			var unit ForecastTextUnit
			var model string
			var err error
			if local && !forecastLLMCallIsStub() {
				release, serr := forecastAcquireSharedSlot(ctx)
				if serr != nil {
					mu.Lock()
					failed = append(failed, fmt.Sprintf("%s: ожидание слота локальной модели: %v", j.label, serr))
					mu.Unlock()
					return
				}
				unit, model, err = forecastRunUnitJob(ctx, j, usage)
				release()
			} else {
				unit, model, err = forecastRunUnitJob(ctx, j, usage)
			}
			mu.Lock()
			if err != nil {
				failed = append(failed, fmt.Sprintf("%s: %v", j.label, err))
				mu.Unlock()
				return
			}
			if err := j.apply(unit, model); err != nil {
				failed = append(failed, fmt.Sprintf("%s: %v", j.label, err))
				mu.Unlock()
				return
			}
			done++
			progress.inc("ru")
			mu.Unlock()
		}(j)
	}
	wg.Wait()
	if len(failed) > 0 {
		sort.Strings(failed)
		return done, fmt.Errorf("не сгенерированы юниты (%d из %d): %s", len(failed), len(jobs), strings.Join(failed, "; "))
	}
	return done, nil
}

// runEnJobs — параллельный перевод готовых русских юнитов в английские.
// Ошибки отдельных юнитов не обрывают остальные; в конце — список упавших.
func runEnJobs(ctx context.Context, jobs []forecastGenJob, progress *forecastProgress) (int, error) {
	if len(jobs) == 0 {
		return 0, nil
	}
	workers := 1
	if v, ok := ctx.Value(forecastConcurrencyKey{}).(int); ok && v >= 1 {
		workers = v
	} else {
		workers = forecastGenConcurrencyFor(ctx, ForecastPromptOptions{})
	}
	sem := make(chan struct{}, workers)
	var mu sync.Mutex
	var wg sync.WaitGroup
	var failed []string
	done := 0
	for _, j := range jobs {
		wg.Add(1)
		go func(j forecastGenJob) {
			defer wg.Done()
			select {
			case sem <- struct{}{}:
			case <-ctx.Done():
				mu.Lock()
				failed = append(failed, fmt.Sprintf("%s: %v", j.label, ctx.Err()))
				mu.Unlock()
				return
			}
			defer func() { <-sem }()
			// Для EN в prompt лежит исходный RU-юнит (JSON), факты не нужны.
			var src ForecastTextUnit
			if err := json.Unmarshal([]byte(j.prompt), &src); err != nil {
				mu.Lock()
				failed = append(failed, fmt.Sprintf("%s: %v", j.label, err))
				mu.Unlock()
				return
			}
			unit, err := forecastTranslateFn(src, "ru", "en")
			mu.Lock()
			if err != nil {
				failed = append(failed, fmt.Sprintf("%s: %v", j.label, err))
				mu.Unlock()
				return
			}
			if err := j.apply(unit, ""); err != nil {
				failed = append(failed, fmt.Sprintf("%s: %v", j.label, err))
				mu.Unlock()
				return
			}
			done++
			progress.inc("en")
			mu.Unlock()
		}(j)
	}
	wg.Wait()
	if len(failed) > 0 {
		sort.Strings(failed)
		return done, fmt.Errorf("не переведены юниты (%d из %d): %s", len(failed), len(jobs), strings.Join(failed, "; "))
	}
	return done, nil
}

// forecastConcurrencyKey — контекстный override лимита параллельности запуска.
type forecastConcurrencyKey struct{}

func forecastWithConcurrency(ctx context.Context, n int) context.Context {
	return context.WithValue(ctx, forecastConcurrencyKey{}, n)
}

// forecastGenerateTexts — догенерирует недостающие тексты дефолтного варианта.
func forecastGenerateTexts(ctx context.Context, year int) (int, error) {
	n, _, err := forecastGenerateTextsEx(ctx, year, ForecastVariant{Style: "astro", School: "free"}, ForecastPromptOptions{})
	return n, err
}

// forecastGenerateTextsEx — догенерирует недостающие RU-юниты варианта и EN-перевод.
// Возвращает число сгенерированных/переведённых юнитов и расход токенов LLM.
func forecastGenerateTextsEx(ctx context.Context, year int, variant ForecastVariant, opts ForecastPromptOptions) (int, *forecastUsage, error) {
	variant = forecastNormalizeVariantDetail(variant.Style, variant.School, variant.Detail)
	unlockVariant := forecastLockVariant(year, variant)
	defer unlockVariant()
	opts.Variant = variant
	// Локальная модель (override из контекста или engine=local) — один юнит
	// за раз и общий кросс-процессный слот с daily/статьями/Вики.
	localGen := forecastLLMOverrideOf(ctx) != nil
	if e, _ := llmEngineOf(opts.Engine); e == llmEngineLocal {
		localGen = true
	}
	if localGen && forecastLLMOverrideOf(ctx) == nil {
		if base, models := localLLMConfig(); strings.TrimSpace(base) != "" && len(models) > 0 {
			ctx = withForecastLLMOverride(ctx, &forecastLLMOverride{BaseURL: base, Models: models, Key: localKey()})
		}
	}
	localCtx := forecastWithLocalGen(ctx, localGen)
	ctx = forecastWithConcurrency(localCtx, forecastGenConcurrencyFor(localCtx, opts))
	usage := &forecastUsage{}
	facts, err := forecastLoadFacts(year)
	if err != nil {
		return 0, usage, err
	}
	signs, err := forecastSignsAll(year)
	if err != nil {
		return 0, usage, err
	}
	changed := 0
	progress := forecastProgressFromContext(ctx)
	// Публичные годовые прогнозы по умолчанию идут через RouterAI (legacy);
	// structured-режим остаётся для локальной Gemma в личном прогнозе.
	structured := !forecastLLMCallIsStub() && forecastStructuredEnabledForCtx(ctx, llmEngineRouterAI)

	// --- Русские тексты ---
	ru := forecastLoadTextsVariant(year, "ru", variant)
	var ruJobs []forecastGenJob
	if forceForecastTexts || !forecastUnitComplete(ru.General.Year) {
		ruJobs = append(ruJobs, forecastGenJob{
			label: fmt.Sprintf("общий год %d %s", year, variant.Key()), prompt: forecastYearPromptEx(facts, nil, opts),
			basePrompt: forecastStructuredBasePrompt(structured, func() string { return forecastYearPromptBaseEx(facts, nil, opts, true) }),
			kind:       "general_year", year: year, style: variant.Style, detail: variant.Detail,
			facts: facts.General.Events, apply: func(u ForecastTextUnit, model string) error {
				ru.General.Year = u
				ru.Model = model
				return forecastSaveTextsVariant(year, ru, variant)
			},
		})
	}
	for m := 1; m <= 12; m++ {
		key := strconv.Itoa(m)
		if !forceForecastTexts && forecastUnitComplete(ru.General.Months[key]) {
			continue
		}
		ruJobs = append(ruJobs, forecastGenJob{
			label: fmt.Sprintf("общий месяц %d.%d %s", year, m, variant.Key()), prompt: forecastMonthPromptEx(facts, nil, m, opts),
			basePrompt: forecastStructuredBasePrompt(structured, func() string { return forecastMonthPromptBaseEx(facts, nil, m, opts, true) }),
			kind:       "general_month", year: year, month: m, style: variant.Style, detail: variant.Detail,
			facts: facts.Months[key].Events, monthly: true, apply: func(u ForecastTextUnit, model string) error {
				if ru.General.Months == nil {
					ru.General.Months = map[string]ForecastTextUnit{}
				}
				ru.General.Months[key] = u
				ru.Model = model
				return forecastSaveTextsVariant(year, ru, variant)
			},
		})
	}
	for s := 0; s < 12; s++ {
		skey := strconv.Itoa(s)
		sf := signs[skey]
		block := ru.Signs[skey]
		if block.Months == nil {
			block.Months = map[string]ForecastTextUnit{}
		}
		if forceForecastTexts || !forecastUnitComplete(block.Year) {
			ruJobs = append(ruJobs, forecastGenJob{
				label: fmt.Sprintf("знак %d год %d %s", s, year, variant.Key()), prompt: forecastYearPromptEx(facts, sf, opts),
				basePrompt: forecastStructuredBasePrompt(structured, func() string { return forecastYearPromptBaseEx(facts, sf, opts, true) }),
				kind:       "sign_year", year: year, style: variant.Style, detail: variant.Detail,
				facts: sf.Year.Events, apply: func(u ForecastTextUnit, model string) error {
					b := ru.Signs[skey]
					if b.Months == nil {
						b.Months = map[string]ForecastTextUnit{}
					}
					b.Year = u
					ru.Signs[skey] = b
					ru.Model = model
					return forecastSaveTextsVariant(year, ru, variant)
				},
			})
		}
		for m := 1; m <= 12; m++ {
			mkey := strconv.Itoa(m)
			if !forceForecastTexts && forecastUnitComplete(block.Months[mkey]) {
				continue
			}
			ruJobs = append(ruJobs, forecastGenJob{
				label: fmt.Sprintf("знак %d месяц %d.%d %s", s, year, m, variant.Key()), prompt: forecastMonthPromptEx(facts, sf, m, opts),
				basePrompt: forecastStructuredBasePrompt(structured, func() string { return forecastMonthPromptBaseEx(facts, sf, m, opts, true) }),
				kind:       "sign_month", year: year, month: m, style: variant.Style, detail: variant.Detail,
				facts: sf.Months[mkey].Events, monthly: true, apply: func(u ForecastTextUnit, model string) error {
					b := ru.Signs[skey]
					if b.Months == nil {
						b.Months = map[string]ForecastTextUnit{}
					}
					b.Months[mkey] = u
					ru.Signs[skey] = b
					ru.Model = model
					return forecastSaveTextsVariant(year, ru, variant)
				},
			})
		}
	}
	progress.set("ru", progressDone(progress), len(ruJobs))
	n, err := runGenJobs(ctx, ruJobs, usage, progress)
	changed += n
	if err != nil {
		return changed, usage, err
	}
	if err := ctx.Err(); err != nil {
		return changed, usage, err
	}

	// EN-перевод запускаем только когда RU-файл полный: неполный RU не должен
	// фиксироваться в EN (повторный запуск догенерирует недостающие RU-юниты).
	if !forecastVariantComplete(ru) {
		return changed, usage, fmt.Errorf("русские тексты неполные: английский перевод не запущен")
	}

	// new_moon — отдельное поле описаний новолуний по месяцам: догенерируем
	// только недостающие месяцы, не трогая summary/highlights/spheres.
	if !forecastLLMCallIsStub() {
		if nNM, nmErr := forecastEnsureNewMoonRU(ctx, facts, ru, variant, opts, usage, progress); nmErr != nil {
			return changed, usage, nmErr
		} else {
			changed += nNM
		}
	}

	// --- Английские тексты переводом ---
	en := forecastLoadTextsVariant(year, "en", variant)
	var enJobs []forecastGenJob
	addEn := func(label string, src ForecastTextUnit, set func(u ForecastTextUnit)) {
		b, _ := json.Marshal(src)
		enJobs = append(enJobs, forecastGenJob{
			label: label, prompt: string(b),
			apply: func(u ForecastTextUnit, _ string) error {
				set(u)
				return forecastSaveTextsVariant(year, en, variant)
			},
		})
	}
	if forceForecastTexts || !forecastUnitComplete(en.General.Year) {
		addEn(fmt.Sprintf("перевод общего года %d %s", year, variant.Key()), ru.General.Year, func(u ForecastTextUnit) {
			en.General.Year = u
		})
	}
	for m := 1; m <= 12; m++ {
		key := strconv.Itoa(m)
		if !forceForecastTexts && forecastUnitComplete(en.General.Months[key]) {
			continue
		}
		addEn(fmt.Sprintf("перевод общего месяца %d.%d %s", year, m, variant.Key()), ru.General.Months[key], func(u ForecastTextUnit) {
			if en.General.Months == nil {
				en.General.Months = map[string]ForecastTextUnit{}
			}
			en.General.Months[key] = u
		})
	}
	for s := 0; s < 12; s++ {
		skey := strconv.Itoa(s)
		rblock := ru.Signs[skey]
		eblock := en.Signs[skey]
		if eblock.Months == nil {
			eblock.Months = map[string]ForecastTextUnit{}
		}
		if forceForecastTexts || !forecastUnitComplete(eblock.Year) {
			addEn(fmt.Sprintf("перевод знака %d год %d %s", s, year, variant.Key()), rblock.Year, func(u ForecastTextUnit) {
				b := en.Signs[skey]
				if b.Months == nil {
					b.Months = map[string]ForecastTextUnit{}
				}
				b.Year = u
				en.Signs[skey] = b
			})
		}
		for m := 1; m <= 12; m++ {
			mkey := strconv.Itoa(m)
			if !forceForecastTexts && forecastUnitComplete(eblock.Months[mkey]) {
				continue
			}
			addEn(fmt.Sprintf("перевод знака %d месяца %d.%d %s", s, year, m, variant.Key()), rblock.Months[mkey], func(u ForecastTextUnit) {
				b := en.Signs[skey]
				if b.Months == nil {
					b.Months = map[string]ForecastTextUnit{}
				}
				b.Months[mkey] = u
				en.Signs[skey] = b
			})
		}
	}
	progress.set("en", progressDone(progress), progressDone(progress)+len(enJobs))
	n, err = runEnJobs(ctx, enJobs, progress)
	changed += n
	if err != nil {
		return changed, usage, err
	}
	if err := ctx.Err(); err != nil {
		return changed, usage, err
	}
	if nNM, nmErr := forecastEnsureNewMoonEN(en, ru.NewMoon, variant); nmErr != nil {
		return changed, usage, nmErr
	} else {
		changed += nNM
	}
	// Уже существующие переводы варианта (fr/de/es/pt-br/it): только поле new_moon.
	forecastBackfillNewMoonLangs(year, variant, ru.NewMoon)
	return changed, usage, nil
}

// progressDone — сколько юнитов уже сделано (для знаменателя прогресса).
func progressDone(p *forecastProgress) int {
	if p == nil {
		return 0
	}
	_, done, _ := p.snapshot()
	return done
}

var forecastRunMu sync.Mutex

// startForecastRunner — фоновый прогрев годового прогноза: текущий год сразу
// после старта, следующий — в декабре; раз в час проверка недостающих юнитов.
func startForecastRunner() {
	if os.Getenv("FORECAST_DISABLED") == "1" {
		return
	}
	go func() {
		if os.Getenv("RUN_FORECAST_ONCE") == "1" {
			runForecastOnce()
			return
		}
		time.Sleep(20 * time.Second)
		runForecastOnce()
		ticker := time.NewTicker(time.Hour)
		defer ticker.Stop()
		for range ticker.C {
			runForecastOnce()
		}
	}()
}

func forecastRunYears(now time.Time) []int {
	if now.Month() == time.December {
		// В декабре сначала готовим наступающий год, затем догоняем текущий.
		return []int{now.Year() + 1, now.Year()}
	}
	return []int{now.Year()}
}

func runForecastOnce() {
	if !forecastRunMu.TryLock() {
		return
	}
	defer forecastRunMu.Unlock()
	now := time.Now()
	for _, year := range forecastRunYears(now) {
		calc := astro.NewCalculator(GetEphePath())
		err := forecastEnsureFacts(context.Background(), calc, year, false)
		calc.Close()
		if err != nil {
			log.Printf("Прогноз %d: расчёт фактов не удался: %v", year, err)
			continue
		}
		n, err := forecastGenerateTexts(context.Background(), year)
		if err != nil {
			log.Printf("Прогноз %d: генерация текстов прервана (готово %d): %v", year, n, err)
			continue
		}
		if n > 0 {
			log.Printf("Прогноз %d: готово юнитов текста: %d", year, n)
		}
		// Популярный стиль для свободной школы готовим заранее (текущий и
		// следующий год): файлы texts.popular.free.<lang>.json.
		if os.Getenv("FORECAST_POPULAR_DISABLED") != "1" {
			pv := ForecastVariant{Style: "popular", School: "free"}
			if !forecastFileHasCompleteVariant(year, "ru", pv) || !forecastFileHasCompleteVariant(year, "en", pv) ||
				forecastNewMoonNeedsWork(year, "ru", pv) || forecastNewMoonNeedsWork(year, "en", pv) {
				n, _, perr := forecastGenerateTextsEx(context.Background(), year, pv, ForecastPromptOptions{Variant: pv})
				if perr != nil {
					log.Printf("Прогноз %d: популярный стиль прерван (готово %d): %v", year, n, perr)
				} else if n > 0 {
					log.Printf("Прогноз %d: популярный стиль — готово юнитов: %d", year, n)
				}
			}
		}
	}
}

// forecastSortMonths — ключи месяцев по порядку (для детерминированных тестов/логов).
func forecastSortMonths(m map[string]ForecastTextUnit) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool {
		a, _ := strconv.Atoi(keys[i])
		b, _ := strconv.Atoi(keys[j])
		return a < b
	})
	return keys
}

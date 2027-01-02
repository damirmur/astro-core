package main

// forecast_personal_text.go — тексты личного годового прогноза (7 языков).
//
// Годовой юнит и 12 помесячных генерируются отдельными вызовами LLM по
// фактам личной карты (транзиты, дома, окна резонанса) на русском; остальные
// языки (en/fr/de/es/pt-br/it) — переводом готовых RU-юнитов.

import (
	"context"
	"encoding/json"
	"fmt"
	"reflect"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/damirmur/swisseph_build/pkg/astro"
)

const (
	personalTextsSchema = 1
)

// PersonalTextUnit — текст юнита личного прогноза.
type PersonalTextUnit struct {
	ForecastTextUnit
	ResonanceNote string                     `json:"resonance_note,omitempty"`
	Semantic      *ForecastSemanticResonance `json:"semantic,omitempty"`
}

// PersonalTextFile — тексты личного прогноза одного языка.
type PersonalTextFile struct {
	Schema      int                         `json:"schema"`
	Version     string                      `json:"version"`
	TargetYear  int                         `json:"target_year"`
	Lang        string                      `json:"lang"`
	ChartHash   string                      `json:"chart_hash"`
	GeneratedAt string                      `json:"generated_at"`
	Model       string                      `json:"model,omitempty"`
	Year        PersonalTextUnit            `json:"year"`
	Months      map[string]PersonalTextUnit `json:"months"`
	NewMoon     map[string]string           `json:"new_moon,omitempty"`
}

func forecastPersonalUnitComplete(u PersonalTextUnit) bool {
	return strings.TrimSpace(u.Summary) != ""
}

func forecastPointRuName(key string) string {
	switch key {
	case "sun":
		return "Солнце"
	case "moon":
		return "Луна"
	case "mercury":
		return "Меркурий"
	case "venus":
		return "Венера"
	case "mars":
		return "Марс"
	case "jupiter":
		return "Юпитер"
	case "saturn":
		return "Сатурн"
	case "uranus":
		return "Уран"
	case "neptune":
		return "Нептун"
	case "pluto":
		return "Плутон"
	case "node":
		return "Узел"
	case "lilith":
		return "Лилит"
	case "asc":
		return "Асцендент"
	case "dsc":
		return "Десцендент"
	case "mc":
		return "MC (середина неба)"
	case "ic":
		return "IC (основа неба)"
	}
	return key
}

func forecastHouseThemeRu(h int) string {
	switch h {
	case 1:
		return "я, тело, инициатива"
	case 2:
		return "деньги, ресурсы, ценности"
	case 3:
		return "общение, обучение, ближние связи"
	case 4:
		return "дом, семья, корни"
	case 5:
		return "творчество, любовь, дети"
	case 6:
		return "работа, здоровье, рутина"
	case 7:
		return "партнёрство, брак, договоры"
	case 8:
		return "общие ресурсы, кризисы, трансформация"
	case 9:
		return "мировоззрение, дальние поездки, обучение"
	case 10:
		return "карьера, статус, цель"
	case 11:
		return "друзья, сообщества, планы"
	case 12:
		return "уединение, подсознание, завершение"
	}
	return ""
}

func forecastPersonalPromptEvents(events []ForecastFact) []map[string]any {
	return forecastPersonalPromptEventsEx(events, false)
}

func forecastPersonalPromptEventsEx(events []ForecastFact, short bool) []map[string]any {
	out := make([]map[string]any, 0, len(events))
	for i, f := range events {
		pe := forecastFactToPrompt(f)
		m := map[string]any{
			"date": pe.Date,
			"type": pe.Type,
		}
		if short {
			m["n"] = i + 1
		} else {
			m["id"] = pe.ID
		}
		if pe.Planet != "" {
			m["planet"] = pe.Planet
		}
		if pe.Sign != "" {
			m["sign"] = pe.Sign
		}
		if pe.House > 0 {
			m["house"] = pe.House
			m["house_theme"] = forecastHouseThemeRu(pe.House)
		}
		if pe.Aspect != "" {
			m["aspect"] = pe.Aspect
		}
		if pe.Kind != "" {
			m["kind"] = pe.Kind
		}
		if pe.Degree > 0 {
			m["degree"] = pe.Degree
		}
		out = append(out, m)
	}
	return out
}

func forecastAspectRuAngle(angle float64) string {
	switch int(angle) {
	case 0:
		return "соединение (0°)"
	case 60:
		return "секстиль (60°)"
	case 90:
		return "квадрат (90°)"
	case 120:
		return "трин (120°)"
	case 180:
		return "оппозиция (180°)"
	}
	return fmt.Sprintf("%.0f°", angle)
}

func forecastResonancePrompt(res ForecastResonance) map[string]any {
	ordered := append([]ForecastResonanceWindow(nil), res.Windows...)
	sort.SliceStable(ordered, func(i, j int) bool {
		if ordered[i].From != ordered[j].From {
			return ordered[i].From < ordered[j].From
		}
		return ordered[i].To < ordered[j].To
	})
	wins := make([]map[string]any, 0, len(ordered))
	for _, w := range ordered {
		hits := make([]map[string]any, 0, len(w.Hits))
		hs := append([]ForecastResonanceHit(nil), w.Hits...)
		// Для промпта — не больше 8 самых сильных попаданий окна.
		if len(hs) > 8 {
			sortHits := func(i, j int) bool { return hs[i].Score > hs[j].Score }
			for a := 1; a < len(hs); a++ {
				for b := a; b > 0 && sortHits(b, b-1); b-- {
					hs[b], hs[b-1] = hs[b-1], hs[b]
				}
			}
			hs = hs[:8]
		}
		sort.SliceStable(hs, func(i, j int) bool { return hs[i].Exact < hs[j].Exact })
		for _, h := range hs {
			hm := map[string]any{
				"date":   forecastDateYMD(h.Exact),
				"planet": forecastPlanetRuByCode(h.Planet),
				"target": forecastPointRuName(h.Target),
				"aspect": forecastAspectRuAngle(h.Aspect),
				"orb":    h.Orb,
				"score":  h.Score,
			}
			if h.Moon {
				hm["moon"] = true
			}
			hits = append(hits, hm)
		}
		m := map[string]any{
			"from":  w.From,
			"to":    w.To,
			"score": w.Score,
			"band":  w.Band,
			"hits":  hits,
		}
		if w.Config != "" {
			m["config"] = forecastConfigTypeRu(w.Config)
		}
		wins = append(wins, m)
	}
	return map[string]any{
		"score":   res.Score,
		"band":    res.Band,
		"windows": wins,
	}
}

func forecastPersonalBackgroundPhaseRu(phase string) string {
	switch phase {
	case "applying":
		return "применяется"
	case "exact":
		return "точный пик"
	default:
		return "расходится"
	}
}

func forecastPersonalBackgroundPrompt(items []PersonalTransitBackground) []map[string]any {
	out := make([]map[string]any, 0, len(items))
	for _, b := range items {
		m := map[string]any{
			"planet": forecastPlanetRuByCode(b.Planet),
			"target": forecastPointRuName(b.Target),
			"aspect": forecastAspectRuAngle(b.Aspect),
			"orb":    b.Orb,
			"phase":  forecastPersonalBackgroundPhaseRu(b.Phase),
			"score":  b.Score,
		}
		if b.Exact != "" {
			m["exact"] = b.Exact
		}
		out = append(out, m)
	}
	return out
}

func forecastPersonalSlowPlanetsPrompt(items []PersonalSlowTransit) []map[string]any {
	out := make([]map[string]any, 0, len(items))
	for _, s := range items {
		m := map[string]any{
			"planet": forecastPlanetRuByCode(s.Planet),
			"sign":   astro.GetSignRu(s.Sign),
			"degree": s.Degree,
		}
		if s.House > 0 {
			m["house"] = s.House
		}
		if s.Retro {
			m["retrograde"] = true
		}
		out = append(out, m)
	}
	return out
}

func forecastPersonalNatalPrompt(f *PersonalForecastFacts) map[string]any {
	pts := make([]map[string]any, 0, len(f.Points))
	for _, p := range f.Points {
		pts = append(pts, map[string]any{
			"point":   forecastPointRuName(p.Key),
			"sign":    astro.GetSignRu(p.Sign),
			"degree":  round2(p.Degree),
			"house":   p.House,
			"cluster": p.Cluster,
		})
	}
	cls := make([]map[string]any, 0, len(f.Clusters))
	for _, c := range f.Clusters {
		members := make([]string, 0, len(c.Members))
		for _, key := range c.Members {
			members = append(members, forecastPointRuName(key))
		}
		m := map[string]any{"members": members, "weight": c.Weight}
		if len(c.Configs) > 0 {
			cfgs := make([]string, 0, len(c.Configs))
			for _, ct := range c.Configs {
				cfgs = append(cfgs, forecastConfigTypeRu(ct))
			}
			m["configs"] = cfgs
		}
		cls = append(cls, m)
	}
	natalCfg := make([]map[string]any, 0, len(f.Patterns.Natal.Configurations))
	for _, c := range f.Patterns.Natal.Configurations {
		names := make([]string, 0, len(c.Planets))
		for _, p := range c.Planets {
			names = append(names, forecastPlanetRuByCode(p))
		}
		m := map[string]any{"type": forecastConfigTypeRu(c.Type), "planets": names, "strength": c.Strength}
		if c.Apex != "" {
			m["apex"] = forecastPlanetRuByCode(c.Apex)
		}
		natalCfg = append(natalCfg, m)
	}
	return map[string]any{
		"asc_sign":  astro.GetSignRu(f.AscSign),
		"sun_sign":  astro.GetSignRu(f.SunSign),
		"moon_sign": astro.GetSignRu(f.MoonSign),
		"points":    pts,
		"clusters":  cls,
		"jones":     forecastPromptJones(f.Patterns.Natal.Jones),
		"patterns":  natalCfg,
	}
}

// forecastPersonalAnchorSign — знак-якорь: Солнце императивно, поэтому поле и
// публичный прогноз знака всегда берутся по знаку натального Солнца.
func forecastPersonalAnchorSign(f *PersonalForecastFacts) int {
	if f.SunSign >= 0 && f.SunSign < 12 {
		return f.SunSign
	}
	return -1
}

// forecastPersonalFieldPrompt — поле знака Солнца (река) для юнита промпта.
func forecastPersonalFieldPrompt(f *PersonalForecastFacts, month int) map[string]any {
	if f == nil || f.Field == nil {
		return nil
	}
	unit := forecastFieldUnitForMonth(f.Field, month)
	if unit == nil {
		return nil
	}
	return map[string]any{
		"sign":       f.Field.Name,
		"sign_index": f.Field.Sign,
		"unit":       unit,
	}
}

// forecastSignForecastPrompt — публичный прогноз знака натального Солнца (RU)
// как текст поля; nil, если тексты знака ещё не готовы.
func forecastSignForecastPrompt(f *PersonalForecastFacts, month int) map[string]any {
	sign := forecastPersonalAnchorSign(f)
	if sign < 0 {
		return nil
	}
	t := forecastLoadTexts(f.Year, "ru")
	block, ok := t.Signs[strconv.Itoa(sign)]
	if !ok {
		return nil
	}
	var unit ForecastTextUnit
	if month <= 0 {
		unit = block.Year
	} else {
		unit = block.Months[strconv.Itoa(month)]
	}
	if strings.TrimSpace(unit.Summary) == "" {
		return nil
	}
	m := map[string]any{
		"sign":    astro.GetSignRu(sign),
		"summary": unit.Summary,
	}
	if len(unit.Spheres) > 0 {
		m["spheres"] = unit.Spheres
	}
	if len(unit.Highlights) > 0 {
		hs := make([]map[string]string, 0, len(unit.Highlights))
		for _, h := range unit.Highlights {
			hs = append(hs, map[string]string{"date": h.Date, "text": h.Text})
		}
		m["highlights"] = hs
	}
	return m
}

func forecastPersonalYearPrompt(f *PersonalForecastFacts) string {
	return forecastPersonalYearPromptEx(f, ForecastPromptOptions{Variant: ForecastVariant{Style: "astro", School: "free"}})
}

func forecastPersonalMonthPrompt(f *PersonalForecastFacts, m int) string {
	return forecastPersonalMonthPromptEx(f, m, ForecastPromptOptions{Variant: ForecastVariant{Style: "astro", School: "free"}})
}

func forecastPersonalYearPromptEx(f *PersonalForecastFacts, opts ForecastPromptOptions) string {
	return forecastPersonalYearPromptBaseEx(f, opts, false)
}

func forecastPersonalYearPromptBaseEx(f *PersonalForecastFacts, opts ForecastPromptOptions, shortIDs bool) string {
	tmpl := forecastReadPrompt("prompts/forecast_personal_year.txt", forecastDefaultPersonalYearPrompt)
	payload := map[string]any{
		"year":            f.Year,
		"profile":         f.Profile,
		"natal":           forecastPersonalNatalPrompt(f),
		"events":          forecastPersonalPromptEventsEx(f.Annual.Events, shortIDs),
		"resonance":       forecastResonancePrompt(f.Annual.Resonance),
		"background":      forecastPersonalBackgroundPrompt(f.Annual.Background),
		"slow_transits":   forecastPersonalSlowPlanetsPrompt(f.Annual.SlowPlanets),
		"sign_forecast":   forecastSignForecastPrompt(f, 0),
		"sign_field":      forecastPersonalFieldPrompt(f, 0),
		"field_resonance": f.Annual.FieldResonance,
	}
	b, _ := json.Marshal(payload)
	out := forecastFillPrompt(tmpl, fmt.Sprintf("%d год", f.Year), "персональный прогноз в поле знака Солнца по транзитам к натальной карте", string(b)) + forecastChronologyPromptRule + opts.extraPrompt()
	// В structured-режиме (shortIDs) правило аудитории дописывает
	// forecastCallPersonalUnitStructured уже после своего appendix, чтобы оно
	// было последним в каждом вызове и не дублировалось.
	if !shortIDs {
		out += forecastAudiencePromptRule(f.Profile)
	}
	return out
}

func forecastPersonalMonthPromptEx(f *PersonalForecastFacts, m int, opts ForecastPromptOptions) string {
	return forecastPersonalMonthPromptBaseEx(f, m, opts, false)
}

func forecastPersonalMonthPromptBaseEx(f *PersonalForecastFacts, m int, opts ForecastPromptOptions, shortIDs bool) string {
	tmpl := forecastReadPrompt("prompts/forecast_personal_month.txt", forecastDefaultPersonalMonthPrompt)
	key := strconv.Itoa(m)
	mu := f.Months[key]
	payload := map[string]any{
		"year":             f.Year,
		"month":            m,
		"profile":          f.Profile,
		"natal":            forecastPersonalNatalPrompt(f),
		"events":           forecastPersonalPromptEventsEx(mu.Events, shortIDs),
		"resonance":        forecastResonancePrompt(mu.Resonance),
		"transit_patterns": forecastPersonalPromptConfigs(mu.TransitPatterns),
		"background":       forecastPersonalBackgroundPrompt(mu.Background),
		"slow_transits":    forecastPersonalSlowPlanetsPrompt(mu.SlowPlanets),
		"sign_forecast":    forecastSignForecastPrompt(f, m),
		"sign_field":       forecastPersonalFieldPrompt(f, m),
		"field_resonance":  mu.FieldResonance,
	}
	b, _ := json.Marshal(payload)
	out := forecastFillPrompt(tmpl, fmt.Sprintf("%s %d", forecastMonthNames[m-1], f.Year), "персональный прогноз в поле знака Солнца по транзитам к натальной карте", string(b)) + forecastChronologyPromptRule + opts.extraPrompt()
	if !shortIDs {
		out += forecastAudiencePromptRule(f.Profile)
	}
	return out
}

func forecastPersonalPromptConfigs(cs []astro.Configuration) []map[string]any {
	out := make([]map[string]any, 0, len(cs))
	for _, c := range cs {
		names := make([]string, 0, len(c.Planets))
		for _, p := range c.Planets {
			names = append(names, forecastPlanetRuByCode(p))
		}
		m := map[string]any{"type": forecastConfigTypeRu(c.Type), "planets": names, "strength": c.Strength}
		if c.Apex != "" {
			m["apex"] = forecastPlanetRuByCode(c.Apex)
		}
		out = append(out, m)
	}
	return out
}

const forecastDefaultPersonalYearPrompt = `Ты — опытный астролог. Составь персональный прогноз на {{PERIOD}} в поле знака натального Солнца по транзитам к натальной карте.
Профиль человека (profile в JSON): sex (M — мужской, W — женский, - — не указан), age/age_end (полных лет на начало и конец года), stage (preschool 0–6, junior 7–11, teen 12–17, adult 18+), audience (child/teen/adult), address (boy/girl/neutral), parent_advice (совет адресован родителю), child_edition (детское издание). Пол влияет только на род и формулировки: не меняй астрологические факты по полу и не используй стереотипы; при sex "-" пиши нейтрально. Если audience=child: пиши для ребёнка и его родителя, без тем работы, карьеры, брака, беременности, кредитов, юридических и медицинских рекомендаций; в сферах career — учёба и увлечения, love — дружба и симпатии, money — карманные деньги и обязанности; advice — рекомендация родителям (что делать и на что обратить внимание). Если audience=teen: пиши для подростка, без взрослых тем и пугающих формулировок, в сферах career — учёба и будущее, love — дружба и симпатии; если parent_advice=true — advice родителям. Если audience=adult — обычный взрослый тон.
Поле знака Солнца (sign_field и sign_forecast, «река») — основа темы периода: солнечные дома, акценты, управители и события знака. Натальная карта («лодка») — арена и личная проекция; события периода показывают точные транзиты к ней. Тема — из поля знака, дома и точки — из натала, дата/пик — из точных контактов. Не пиши, что натальная карта сама показывает события дня, месяца или года; фон поля без натального контакта не называй личным событием.
Факты (JSON): поле знака Солнца (sign_field: акценты солнечных домов, управители, события; sign_forecast — публичный текст знака), field_resonance (числовой резонанс поля и натала 0–100, полоса, общие/только полевые/только личные дома), натал (точки, кластеры, фигуры, конфигурации), события года, окна резонанса (транзитные планеты к натальным точкам с оценкой силы), фон долгих транзитов (background: планета, точка, аспект, орб, фаза, сила, exact — дата точного пика внутри периода, если есть; это фон, а не событие для highlights) и положения медленных планет в знаках и натальных домах (slow_transits: планета, знак, градус, дом, retrograde).
{{DATA}}

Требования к формату: верни ТОЛЬКО корректный JSON без markdown и пояснений:
{"summary":"1–2 абзаца, 400–900 символов — главная тема года для этого человека","highlights":[{"date":"YYYY-MM-DD","fact":"id события из списка","text":"80–250 символов"}],"spheres":{"career":"...","love":"...","money":"...","health":"...","home":"...","growth":"..."},"advice":"150–400 символов","resonance_note":"80–250 символов — как внутренние тенденции поддерживаются внешними транзитами, со ссылкой на самые сильные окна резонанса","semantic":{"score":0,"support":["..."],"conflict":["..."],"note":"60–200 символов — пояснение к резонансу поля знака Солнца и натала (score/band уже вычислены сервером в field_resonance)"}}
Правила: summary — 1–2 абзаца о главной теме года для этого человека без перечисления дат, месяцев, годов, периодов и названий конфигураций, не дублируй список событий; тему веди из sign_field/sign_forecast (поле знака Солнца), а личную конкретику — из натала, окон резонанса, background и slow_transits; используй background и slow_transits как длительный фон года — главную тему и сферы можно строить на них, но не привязывай фон к точной дате и не выдавай за событие; highlights — 3–6 событий, fact — id из events, дата совпадает; точная дата — пик или начало влияния, в тексте описывай его как период и не пиши, что событие только в этот день; фон из background и slow_transits в highlights не включай; spheres — только те сферы из career, love, money, health, home, growth, для которых есть основания (90–260 символов, цель 110–200; если событий много — сокращай формулировки, сохраняй все даты и периоды), опирайся на поле знака, события, окна резонанса, background и slow_transits; semantic — пояснение к резонансу поля знака и натала: score/band уже вычислены сервером в field_resonance, не меняй их и опирайся на field_resonance (support/conflict — 1–3 коротких пункта со ссылкой на дома/темы поля и натала, note — короткий разбор); если sign_field или sign_forecast null — note «Поле знака ещё не готово»; опирайся только на факты JSON, не выдумывай; по-русски, простым текстом без markdown; спокойный тон, без медицинских и финансовых рекомендаций.`

const forecastDefaultPersonalMonthPrompt = `Ты — опытный астролог. Составь персональный прогноз на {{PERIOD}} в поле знака натального Солнца по транзитам к натальной карте.
Профиль человека (profile в JSON): sex (M — мужской, W — женский, - — не указан), age/age_end (полных лет на начало и конец года), stage (preschool 0–6, junior 7–11, teen 12–17, adult 18+), audience (child/teen/adult), address (boy/girl/neutral), parent_advice (совет адресован родителю), child_edition (детское издание). Пол влияет только на род и формулировки: не меняй астрологические факты по полу и не используй стереотипы; при sex "-" пиши нейтрально. Если audience=child: пиши для ребёнка и его родителя, без тем работы, карьеры, брака, беременности, кредитов, юридических и медицинских рекомендаций; в сферах career — учёба и увлечения, love — дружба и симпатии, money — карманные деньги и обязанности; Если audience=teen: пиши для подростка, без взрослых тем и пугающих формулировок, в сферах career — учёба и будущее, love — дружба и симпатии; parent_advice=true означает, что рекомендацию родителям даём в годовом совете. Если audience=adult — обычный взрослый тон.
Поле знака Солнца (sign_field и sign_forecast, «река») — основа темы месяца: солнечные дома, акценты и события знака. Натальная карта («лодка») — арена и личная проекция; события месяца показывают точные транзиты к ней. Тема — из поля знака, дома и точки — из натала, дата/пик — из точных контактов. Не пиши, что натальная карта сама показывает события дня, месяца или года; фон поля без натального контакта не называй личным событием.
Факты месяца (JSON): поле знака Солнца (sign_field, sign_forecast), field_resonance (числовой резонанс поля и натала), натал, события месяца, окна резонанса, транзитные конфигурации, фон долгих транзитов (background: планета, точка, аспект, орб, фаза, сила, exact — дата точного пика внутри периода, если есть; это фон, а не событие для highlights) и положения медленных планет в знаках и натальных домах (slow_transits: планета, знак, градус, дом, retrograde).
{{DATA}}

Требования к формату: верни ТОЛЬКО корректный JSON без markdown и без пояснений:
{"summary":"250–700 символов — главная тема месяца для этого человека","highlights":[{"date":"YYYY-MM-DD","fact":"id события из списка","text":"80–250 символов"}],"spheres":{"career":"...","love":"...","money":"...","health":"...","home":"...","growth":"..."},"resonance_note":"60–200 символов — насколько внешние транзиты поддерживают внутренние тенденции в этом месяце","semantic":{"score":0,"support":["..."],"conflict":["..."],"note":"60–200 символов — пояснение к резонансу поля знака Солнца и натала (score/band уже вычислены сервером в field_resonance)"}}
Правила: summary — 1–2 абзаца о главной теме месяца без перечисления дат, месяцев, годов, периодов и названий конфигураций, не дублируй список событий; тему веди из sign_field/sign_forecast (поле знака Солнца), а личную конкретику — из натала, окон резонанса, background и slow_transits; используй background и slow_transits как длительный фон месяца — главную тему и сферы можно строить на них, даже если в месяце нет точных аспектов, но не привязывай фон к конкретной дате и не выдавай его за событие; highlights — 2–4 события, fact — id из events, дата совпадает; точная дата — пик или начало влияния, в тексте описывай его как период и не пиши, что событие только в этот день; фон из background и slow_transits в highlights не включай; spheres — только сферы (career, love, money, health, home, growth) с реальными основаниями в фактах месяца (транзиты к натальной карте, дома, окна резонанса, background, slow_transits), по 90–260 символов (цель 110–200; если событий много — сокращай формулировки, сохраняй все даты и периоды), в каждой свяжи тему с конкретными транзитами/окнами резонанса/транзитными конфигурациями/фоновыми долгими транзитами и при необходимости назови период; semantic — пояснение к резонансу поля знака и натала: score/band уже вычислены сервером в field_resonance, не меняй их и опирайся на field_resonance; support/conflict — 1–3 коротких пункта, note — короткий разбор; если sign_field или sign_forecast null — note «Поле знака ещё не готово»; опирайся только на факты JSON; по-русски, простым текстом без markdown; спокойный тон, без медицинских и финансовых рекомендаций.`

// forecastParsePersonalUnitDraft разбирает ответ модели в PersonalTextUnit.
func forecastParsePersonalUnitDraft(reply string, facts []ForecastFact) (PersonalTextUnit, bool) {
	raw, ok := forecastJSONObject(reply)
	if !ok {
		return PersonalTextUnit{}, false
	}
	var rawMap map[string]json.RawMessage
	if err := json.Unmarshal([]byte(raw), &rawMap); err != nil {
		return PersonalTextUnit{}, false
	}
	var u ForecastTextUnit
	if err := json.Unmarshal([]byte(raw), &u); err != nil {
		return PersonalTextUnit{}, false
	}
	u.Summary = strings.TrimSpace(u.Summary)
	u.Advice = strings.TrimSpace(u.Advice)
	uy, um := forecastFactsYearMonth(facts)
	u.Spheres = forecastSortSpheresChronology(forecastCleanSpheres(u.Spheres), uy, um)
	u.Highlights = forecastNormalizeHighlights(u.Highlights, facts)
	if u.Summary == "" {
		return PersonalTextUnit{}, false
	}
	pt := PersonalTextUnit{ForecastTextUnit: u}
	if v, ok := rawMap["resonance_note"]; ok {
		_ = json.Unmarshal(v, &pt.ResonanceNote)
		pt.ResonanceNote = strings.TrimSpace(pt.ResonanceNote)
	}
	if v, ok := rawMap["semantic"]; ok && len(v) > 0 && string(v) != "null" {
		var sem struct {
			Score    int      `json:"score"`
			Support  []string `json:"support"`
			Conflict []string `json:"conflict"`
			Note     string   `json:"note"`
		}
		if json.Unmarshal(v, &sem) == nil {
			sem.Score = forecastClampScore(sem.Score)
			sem.Note = strings.TrimSpace(sem.Note)
			sem.Support = forecastTrimStrings(sem.Support, 4)
			sem.Conflict = forecastTrimStrings(sem.Conflict, 4)
			pt.Semantic = &ForecastSemanticResonance{
				Score: sem.Score, Band: forecastSemanticBand(sem.Score),
				Support: sem.Support, Conflict: sem.Conflict, Note: sem.Note,
			}
		}
	}
	return pt, true
}

func forecastClampScore(v int) int {
	if v < 0 {
		return 0
	}
	if v > 100 {
		return 100
	}
	return v
}

func forecastTrimStrings(in []string, max int) []string {
	out := make([]string, 0, len(in))
	for _, s := range in {
		s = strings.TrimSpace(s)
		if s == "" {
			continue
		}
		out = append(out, s)
		if len(out) >= max {
			break
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// forecastSemanticBand — полоса смыслового резонанса по score 0–100.
func forecastSemanticBand(score int) string {
	switch {
	case score >= 70:
		return "support"
	case score >= 45:
		return "neutral"
	default:
		return "conflict"
	}
}

// forecastCallPersonalUnitLLM — вызов модели для личного юнита.
func forecastCallPersonalUnitLLM(ctx context.Context, prompt string, facts []ForecastFact, monthly bool, usage *forecastUsage, engine string) (PersonalTextUnit, string, error) {
	engine, _ = llmEngineOf(engine)
	models := resolveForecastModelsCtx(ctx, engine)
	if len(models) == 0 {
		if engine == llmEngineLocal {
			return PersonalTextUnit{}, "", fmt.Errorf("нет доступных моделей локальной Gemma: задайте daily.llm.models в bl_site_defaults")
		}
		return PersonalTextUnit{}, "", fmt.Errorf("нет доступных моделей RouterAI: задайте ai.default.model в bl_site_defaults")
	}
	var lastErr error
	for _, model := range models {
		limit := forecastLLMInitialTokens
		q := prompt
		for tries := 0; tries < 4; tries++ {
			if err := ctx.Err(); err != nil {
				return PersonalTextUnit{}, "", err
			}
			reply, err := chatCompleteLLMEngineCtx(ctx, engine, model, q, limit, 0.6)
			if err != nil {
				lastErr = err
				break
			}
			usage.addReply(model, reply)
			text := strings.TrimSpace(reply.Text)
			if reply.FinishReason == "length" && limit < forecastLLMMaxTokens {
				lastErr = fmt.Errorf("%s: ответ обрезан (finish=length, reasoning=%d), поднимаем max_tokens", model, reply.ReasoningTokens)
				next := limit * 2
				if next > forecastLLMMaxTokens {
					next = forecastLLMMaxTokens
				}
				limit = next
				q = prompt
				continue
			}
			if text == "" {
				lastErr = fmt.Errorf("%s: пустой ответ (finish=%s, reasoning=%d)", model, reply.FinishReason, reply.ReasoningTokens)
				break
			}
			u, ok := forecastParsePersonalUnitDraft(text, facts)
			if ok {
				if monthly {
					u.Advice = ""
				}
				return u, model, nil
			}
			lastErr = fmt.Errorf("%s: невалидный JSON персонального прогноза: %s", model, forecastExtractError(text))
			q = forecastPromptWithCorrection(prompt, "Верни строго корректный JSON по схеме из задания, без markdown и пояснений. Предыдущий ответ не разобрался.")
			if limit < forecastLLMMaxTokens {
				limit = forecastLLMMaxTokens
			}
		}
	}
	if lastErr == nil {
		lastErr = fmt.Errorf("все модели недоступны")
	}
	return PersonalTextUnit{}, "", lastErr
}

func forecastTranslatePersonalUnit(u PersonalTextUnit, from, to string) (PersonalTextUnit, error) {
	base, err := forecastTranslateUnitBatched(u.ForecastTextUnit, from, to)
	if err != nil {
		return PersonalTextUnit{}, err
	}
	out := PersonalTextUnit{ForecastTextUnit: base}
	// Дополнительные поля (resonance_note и semantic) переводим одной-двумя
	// пачками, чтобы не делать отдельный HTTP-запрос на каждую строку.
	var texts []string
	add := func(s string) int {
		texts = append(texts, s)
		return len(texts) - 1
	}
	resIdx := -1
	if strings.TrimSpace(u.ResonanceNote) != "" {
		resIdx = add(u.ResonanceNote)
	}
	semNoteIdx := -1
	var supportIdx, conflictIdx []int
	if u.Semantic != nil {
		if strings.TrimSpace(u.Semantic.Note) != "" {
			semNoteIdx = add(u.Semantic.Note)
		}
		for _, s := range u.Semantic.Support {
			supportIdx = append(supportIdx, add(s))
		}
		for _, s := range u.Semantic.Conflict {
			conflictIdx = append(conflictIdx, add(s))
		}
	}
	tr := make([]string, len(texts))
	if len(texts) > 0 {
		tr, err = forecastTranslateTextsBatch(texts, from, to)
		if err != nil {
			tr = make([]string, len(texts))
			for i, s := range texts {
				tr[i], err = forecastTranslateText(s, from, to)
				if err != nil {
					return out, err
				}
			}
		}
	}
	if resIdx >= 0 {
		out.ResonanceNote = tr[resIdx]
	}
	if u.Semantic != nil {
		sem := &ForecastSemanticResonance{Score: u.Semantic.Score, Band: u.Semantic.Band}
		if semNoteIdx >= 0 {
			sem.Note = tr[semNoteIdx]
		}
		for _, idx := range supportIdx {
			sem.Support = append(sem.Support, tr[idx])
		}
		for _, idx := range conflictIdx {
			sem.Conflict = append(sem.Conflict, tr[idx])
		}
		out.Semantic = sem
	}
	return out, nil
}

// Переменные для подмены в тестах.
var (
	forecastPersonalLLMCall = forecastCallPersonalUnitLLM
	forecastPersonalTrFn    = forecastTranslatePersonalUnit
)

func forecastPersonalLLMCallIsStub() bool {
	return reflect.ValueOf(forecastPersonalLLMCall).Pointer() != reflect.ValueOf(forecastCallPersonalUnitLLM).Pointer()
}

// forecastRunPersonalUnit — structured-пайплайн для локальной Gemma, прежний
// одиночный вызов — для тестовой подмены и внешних API (routerai).
func forecastRunPersonalUnit(ctx context.Context, f *PersonalForecastFacts, month int, opts ForecastPromptOptions, usage *forecastUsage) (PersonalTextUnit, string, error) {
	monthly := month != 0
	var legacyPrompt string
	var facts []ForecastFact
	if month == 0 {
		legacyPrompt = forecastPersonalYearPromptEx(f, opts)
		facts = f.Annual.Events
	} else {
		legacyPrompt = forecastPersonalMonthPromptEx(f, month, opts)
		facts = f.Months[strconv.Itoa(month)].Events
	}
	engine, _ := llmEngineOf(opts.Engine)
	if forecastPersonalLLMCallIsStub() || !forecastStructuredEnabledForCtx(ctx, engine) {
		return forecastPersonalLLMCall(ctx, legacyPrompt, facts, monthly, usage, engine)
	}
	var basePrompt string
	if month == 0 {
		basePrompt = forecastPersonalYearPromptBaseEx(f, opts, true)
	} else {
		basePrompt = forecastPersonalMonthPromptBaseEx(f, month, opts, true)
	}
	label := fmt.Sprintf("личный год %d", f.Year)
	if month != 0 {
		label = fmt.Sprintf("личный месяц %d.%d", f.Year, month)
	}
	req := forecastStructuredRequest{
		Prompt: basePrompt, Facts: facts, Monthly: monthly,
		Style: opts.Variant.Style, Label: label, Detail: opts.Variant.Detail, Personal: true,
		Profile: f.Profile,
	}
	return forecastCallPersonalUnitStructured(ctx, req, usage)
}

// forecastGeneratePersonalTexts — генерирует личные тексты года (дефолтный вариант).
func forecastGeneratePersonalTexts(ctx context.Context, f *PersonalForecastFacts, lang string) (*PersonalTextFile, error) {
	t, _, err := forecastGeneratePersonalTextsEx(ctx, f, lang, ForecastPromptOptions{Variant: ForecastVariant{Style: "astro", School: "free"}})
	return t, err
}

// forecastGeneratePersonalTextsEx — генерирует личные тексты года с учётом
// стиля/школы. Сначала русские (год + 12 месяцев), затем для не-RU языков перевод.
// Возвращает расход токенов LLM для списания с баланса ИИ.
func forecastGeneratePersonalTextsEx(ctx context.Context, f *PersonalForecastFacts, lang string, opts ForecastPromptOptions) (*PersonalTextFile, *forecastUsage, error) {
	lang = forecastPublicLang(lang)
	opts.Variant = forecastNormalizeVariantDetail(opts.Variant.Style, opts.Variant.School, opts.Variant.Detail)
	usage := &forecastUsage{}
	ru := &PersonalTextFile{
		Schema:     personalTextsSchema,
		Version:    personalFactsVersion,
		TargetYear: f.Year,
		Lang:       "ru",
		ChartHash:  f.ChartHash,
		Months:     map[string]PersonalTextUnit{},
	}
	// Год и 12 месяцев — параллельно; для локальной однопоточной модели
	// по умолчанию 1 юнит за раз (FORECAST_LLM_CONCURRENCY — override).
	localGen := forecastLLMOverrideOf(ctx) != nil
	if e, _ := llmEngineOf(opts.Engine); e == llmEngineLocal {
		localGen = true
	}
	if localGen && forecastLLMOverrideOf(ctx) == nil {
		if base, models := localLLMConfig(); strings.TrimSpace(base) != "" && len(models) > 0 {
			ctx = withForecastLLMOverride(ctx, &forecastLLMOverride{BaseURL: base, Models: models, Key: localKey()})
		}
	}
	workers := forecastGenConcurrencyFor(forecastWithLocalGen(ctx, localGen), opts)
	if workers > 13 {
		workers = 13
	}
	if workers < 1 {
		workers = 1
	}
	type job struct {
		month int // 0 — год
	}
	jobs := make(chan job, 13)
	for m := 1; m <= 12; m++ {
		jobs <- job{month: m}
	}
	jobs <- job{month: 0}
	close(jobs)
	var wg sync.WaitGroup
	var mu sync.Mutex
	var failed []string
	yearModel := ""
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := range jobs {
				label := fmt.Sprintf("личный месяц %d", j.month)
				if j.month == 0 {
					label = fmt.Sprintf("личный год %d", f.Year)
				}
				if ctx.Err() != nil {
					mu.Lock()
					failed = append(failed, label+": "+ctx.Err().Error())
					mu.Unlock()
					continue
				}
				var u PersonalTextUnit
				var model string
				var err error
				if localGen && !forecastPersonalLLMCallIsStub() {
					release, serr := forecastAcquireSharedSlot(ctx)
					if serr != nil {
						err = fmt.Errorf("ожидание слота локальной модели: %w", serr)
					} else {
						u, model, err = forecastRunPersonalUnit(ctx, f, j.month, opts, usage)
						release()
					}
				} else {
					u, model, err = forecastRunPersonalUnit(ctx, f, j.month, opts, usage)
				}
				mu.Lock()
				if err != nil {
					failed = append(failed, fmt.Sprintf("%s: %v", label, err))
					mu.Unlock()
					continue
				}
				if j.month == 0 {
					forecastApplyFieldResonance(&u, f.Annual.FieldResonance)
					ru.Year = u
					yearModel = model
				} else {
					// У месяца есть сферы, но нет совета.
					u.Advice = ""
					u.Spheres = forecastSortSpheresChronology(forecastCleanSpheres(u.Spheres), f.Year, j.month)
					forecastApplyFieldResonance(&u, f.Months[strconv.Itoa(j.month)].FieldResonance)
					ru.Months[strconv.Itoa(j.month)] = u
				}
				mu.Unlock()
			}
		}()
	}
	wg.Wait()
	if len(failed) > 0 {
		sort.Strings(failed)
		return nil, usage, fmt.Errorf("не сгенерированы личные юниты (%d из 13): %s", len(failed), strings.Join(failed, "; "))
	}
	if ctx.Err() != nil {
		return nil, usage, ctx.Err()
	}
	if strings.TrimSpace(ru.Year.Summary) == "" {
		return nil, usage, fmt.Errorf("личный год %d не сгенерирован", f.Year)
	}
	for m := 1; m <= 12; m++ {
		if !forecastPersonalUnitComplete(ru.Months[strconv.Itoa(m)]) {
			return nil, usage, fmt.Errorf("личный месяц %d не сгенерирован", m)
		}
	}
	if nm, nmModel, nmErr := forecastGeneratePersonalNewMoon(ctx, f, opts, usage); nmErr != nil {
		return nil, usage, nmErr
	} else if len(nm) > 0 {
		ru.NewMoon = nm
		if yearModel == "" {
			yearModel = nmModel
		}
	}
	ru.Model = yearModel
	ru.GeneratedAt = time.Now().UTC().Format(time.RFC3339)
	if lang == "ru" {
		return ru, usage, nil
	}
	out := &PersonalTextFile{
		Schema:     personalTextsSchema,
		Version:    personalFactsVersion,
		TargetYear: f.Year,
		Lang:       lang,
		ChartHash:  f.ChartHash,
		Months:     map[string]PersonalTextUnit{},
		Model:      "translate",
	}
	var err error
	if out.Year, err = forecastPersonalTrFn(ru.Year, "ru", lang); err != nil {
		return nil, usage, err
	}
	forecastApplyFieldResonance(&out.Year, f.Annual.FieldResonance)
	for m := 1; m <= 12; m++ {
		key := strconv.Itoa(m)
		u, err := forecastPersonalTrFn(ru.Months[key], "ru", lang)
		if err != nil {
			return nil, usage, err
		}
		forecastApplyFieldResonance(&u, f.Months[key].FieldResonance)
		out.Months[key] = u
	}
	if len(ru.NewMoon) > 0 {
		if nm, _, nmErr := forecastTranslateNewMoon(ru.NewMoon, nil, "ru", lang); nmErr != nil {
			return nil, usage, nmErr
		} else {
			out.NewMoon = nm
		}
	}
	out.GeneratedAt = time.Now().UTC().Format(time.RFC3339)
	return out, usage, nil
}

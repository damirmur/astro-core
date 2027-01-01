package main

// forecast_text.go — слой ИИ-текстов годового прогноза.
//
// Тексты хранятся отдельно от фактов: texts.ru.json и texts.en.json рядом с
// facts.json. Каждый юнит — годовой (summary, highlights, spheres, advice)
// или месячный (summary, highlights, spheres). Английский получается переводом
// русского через тот же сервис, что и /api/translate.

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"sort"
	"strings"
	"time"
	"unicode"

	"github.com/damirmur/swisseph_build/pkg/astro"
)

const (
	forecastTextsSchema = 1
	forecastSpheres     = "career,love,money,health,home,growth"
)

var forecastSphereKeys = []string{"career", "love", "money", "health", "home", "growth"}

// ForecastHighlight — ключевой момент со ссылкой на факт.
type ForecastHighlight struct {
	Date string `json:"date"`
	Fact string `json:"fact,omitempty"`
	Text string `json:"text"`
}

// ForecastTextUnit — текст одного юнита.
type ForecastTextUnit struct {
	Summary    string              `json:"summary,omitempty"`
	Highlights []ForecastHighlight `json:"highlights,omitempty"`
	Spheres    map[string]string   `json:"spheres,omitempty"`
	Advice     string              `json:"advice,omitempty"`
}

// ForecastTextBlock — годовой юнит и 12 месячных.
type ForecastTextBlock struct {
	Year   ForecastTextUnit            `json:"year"`
	Months map[string]ForecastTextUnit `json:"months"`
}

// ForecastTextsFile — файл текстов одного языка.
type ForecastTextsFile struct {
	Schema      int                          `json:"schema"`
	Version     string                       `json:"version"`
	Year        int                          `json:"year"`
	Lang        string                       `json:"lang"`
	Style       string                       `json:"style,omitempty"`
	School      string                       `json:"school,omitempty"`
	Detail      string                       `json:"detail,omitempty"`
	GeneratedAt string                       `json:"generated_at"`
	Model       string                       `json:"model,omitempty"`
	General     ForecastTextBlock            `json:"general"`
	Signs       map[string]ForecastTextBlock `json:"signs,omitempty"`
	NewMoon     map[string]string            `json:"new_moon,omitempty"`
}

func forecastNewTextsFile(year int, lang string) *ForecastTextsFile {
	return &ForecastTextsFile{
		Schema:  forecastTextsSchema,
		Version: forecastFactsVersion,
		Year:    year,
		Lang:    lang,
		Style:   "astro",
		School:  "free",
		General: ForecastTextBlock{Months: map[string]ForecastTextUnit{}},
		Signs:   map[string]ForecastTextBlock{},
	}
}

// forecastLoadTexts — тексты дефолтного варианта (стиль astro, школа free).
func forecastLoadTexts(year int, lang string) *ForecastTextsFile {
	return forecastLoadTextsVariant(year, lang, ForecastVariant{Style: "astro", School: "free"})
}

// forecastPromptEvent — компактное событие для промпта (человекочитаемо).
// В structured-режиме вместо длинного ID в промпт идёт короткий номер N
// (1..len(events)); обратное сопоставление делает код.
type forecastPromptEvent struct {
	ID     string  `json:"id,omitempty"`
	N      int     `json:"n,omitempty"`
	Date   string  `json:"date"`
	Type   string  `json:"type"`
	Planet string  `json:"planet,omitempty"`
	Sign   string  `json:"sign,omitempty"`
	House  int     `json:"house,omitempty"`
	Houses []int   `json:"houses,omitempty"`
	Aspect string  `json:"aspect,omitempty"`
	Kind   string  `json:"kind,omitempty"`
	Degree int     `json:"degree,omitempty"`
	Apex   string  `json:"apex,omitempty"`
	Force  float64 `json:"force,omitempty"`
}

func forecastPlanetRuByCode(p string) string {
	if p == "" {
		return ""
	}
	if ru := astro.GetPlanetRu(p); ru != p {
		return ru
	}
	// Имена из patterns.go (Sun, Moon, ...) -> код -> русское имя.
	for code, en := range astro.PlanetDict {
		if strings.EqualFold(en, p) {
			return astro.GetPlanetRu(code)
		}
	}
	return p
}

func forecastEventTypeRu(t string) string {
	switch t {
	case "eclipse_solar":
		return "солнечное затмение"
	case "eclipse_lunar":
		return "лунное затмение"
	case "station":
		return "станция"
	case "ingress":
		return "ингрессия"
	case "lunation_new":
		return "новолуние"
	case "lunation_full":
		return "полнолуние"
	case "lunation_quarter":
		return "четверть Луны"
	case "aspect":
		return "точный аспект"
	case "config":
		return "конфигурация"
	case "house_ingress":
		return "вход в дом"
	}
	return t
}

func forecastConfigTypeRu(t string) string {
	switch t {
	case "stellium":
		return "стеллиум"
	case "t_square":
		return "тау-квадрат"
	case "grand_trine":
		return "большой тригон"
	case "grand_cross":
		return "большой крест"
	case "kite":
		return "кайт"
	case "yod":
		return "йод"
	case "minor_trine":
		return "малый тригон"
	case "cradle":
		return "колыбель"
	case "grand_sextile":
		return "звезда Давида (большой секстиль)"
	case "thor_hammer":
		return "секира"
	case "boomerang":
		return "бумеранг"
	case "mystic_rectangle":
		return "мистический прямоугольник"
	case "dart":
		return "дротик"
	}
	return t
}

func forecastFactToPrompt(f ForecastFact) forecastPromptEvent {
	pe := forecastPromptEvent{
		ID:     f.ID,
		Date:   forecastDateYMD(f.Date),
		Type:   forecastEventTypeRu(f.Type),
		Planet: forecastPlanetRuByCode(f.Planet),
		Aspect: f.Aspect,
		Kind:   f.Kind,
		House:  f.House,
		Houses: f.Houses,
		Force:  f.Strength,
	}
	if f.Sign != nil && *f.Sign >= 0 && *f.Sign < 12 {
		pe.Sign = astro.GetSignRu(*f.Sign)
	}
	if len(f.Degrees) > 0 {
		pe.Degree = ((f.Degrees[0] % 360) + 360) % 360 % 30
	}
	if f.Type == "aspect" && f.Aspect != "" {
		pe.Aspect = dailyAspectRu(f.Aspect)
	}
	if f.Type == "station" && f.Kind != "" {
		if f.Kind == "R" {
			pe.Kind = "переход в ретроградность"
		} else if f.Kind == "D" {
			pe.Kind = "переход в директность"
		}
	}
	if f.Type == "eclipse_solar" || f.Type == "eclipse_lunar" {
		pe.Kind = dailyEclipseKindRu(f.Kind, false) + " " + forecastEventTypeRu(f.Type)
	}
	if strings.HasPrefix(f.Type, "lunation") {
		pe.Kind = forecastEventTypeRu(f.Type)
	}
	if f.Type == "config" {
		pe.Type = forecastConfigTypeRu(f.Kind)
		pe.Planet = ""
		pe.Apex = forecastPlanetRuByCode(f.Apex)
	}
	return pe
}

func forecastPromptEvents(facts []ForecastFact) []forecastPromptEvent {
	return forecastPromptEventsEx(facts, false)
}

// forecastPromptEventsEx: short=true заменяет длинные id на номера n=1..N.
func forecastPromptEventsEx(facts []ForecastFact, short bool) []forecastPromptEvent {
	out := make([]forecastPromptEvent, 0, len(facts))
	for i, f := range facts {
		pe := forecastFactToPrompt(f)
		if short {
			pe.ID = ""
			pe.N = i + 1
		}
		out = append(out, pe)
	}
	return out
}

// forecastConfigSlowPlanet — внешние/медленные планеты: конфигурации только
// из них считаются ключевыми (малый тригон, йод, тау-квадрат и т.п.).
func forecastConfigSlowPlanet(name string) bool {
	switch name {
	case "Jupiter", "Saturn", "Uranus", "Neptune", "Pluto":
		return true
	}
	return false
}

func forecastConfigIsMajor(iv ForecastConfigInterval) bool {
	if len(iv.Planets) < 3 {
		return false
	}
	for _, p := range iv.Planets {
		if !forecastConfigSlowPlanet(p) {
			return false
		}
	}
	return true
}

func forecastConfigSlowCount(iv ForecastConfigInterval) int {
	n := 0
	for _, p := range iv.Planets {
		if forecastConfigSlowPlanet(p) {
			n++
		}
	}
	return n
}

// forecastConfigPriority: 0 — ключевая (только медленные), 1 — редкая
// конфигурация из справочника с медленными планетами, 2 — остальные.
func forecastConfigPriority(iv ForecastConfigInterval) int {
	if forecastConfigIsMajor(iv) {
		return 0
	}
	switch iv.Type {
	case forecastConfigTypeCradle, forecastConfigTypeGrandSextile, forecastConfigTypeThorHammer,
		forecastConfigTypeBoomerang, forecastConfigTypeMysticRectangle:
		if forecastConfigSlowCount(iv) >= 1 {
			return 1
		}
	}
	return 2
}

func forecastPromptConfigs(ivs []ForecastConfigInterval) []map[string]any {
	// Ключевые конфигурации оставляем отдельными интервалами (у них бывают
	// разрывы и разные пики). Остальные схлопываем по ключу до сильнейшего
	// интервала: склеивать разрывные периоды нельзя.
	type agg struct {
		iv       ForecastConfigInterval
		priority int
	}
	uniq := map[string]*agg{}
	list := make([]*agg, 0, len(ivs))
	for _, iv := range ivs {
		p := forecastConfigPriority(iv)
		if p <= 1 {
			// Ключевые конфигурации (major/key) не схлопываем: у одной
			// фигуры бывают разные периоды, и в интерпретации нужны все.
			list = append(list, &agg{iv: iv, priority: p})
			continue
		}
		key := forecastConfigIntervalKey(iv)
		a, ok := uniq[key]
		if !ok {
			uniq[key] = &agg{iv: iv, priority: p}
			continue
		}
		if iv.Strength > a.iv.Strength {
			a.iv = iv
		}
	}
	for _, a := range uniq {
		list = append(list, a)
	}
	sort.SliceStable(list, func(i, j int) bool {
		if list[i].priority != list[j].priority {
			return list[i].priority < list[j].priority
		}
		if list[i].iv.Strength != list[j].iv.Strength {
			return list[i].iv.Strength > list[j].iv.Strength
		}
		if list[i].iv.From != list[j].iv.From {
			return list[i].iv.From < list[j].iv.From
		}
		return forecastConfigIntervalKey(list[i].iv) < forecastConfigIntervalKey(list[j].iv)
	})
	// Лимит 28 — только для второстепенных конфигураций: все major/key
	// (priority 0/1) попадают в промпт целиком, даже если их больше 28.
	if len(list) > 28 {
		kept := make([]*agg, 0, len(list))
		for _, a := range list {
			if a.priority <= 1 {
				kept = append(kept, a)
			}
		}
		restCap := 28 - len(kept)
		if restCap < 0 {
			restCap = 0
		}
		for _, a := range list {
			if a.priority > 1 && restCap > 0 {
				kept = append(kept, a)
				restCap--
			}
		}
		list = kept
	}
	// После отбора (приоритет/сила) отдаём модели строго хронологически.
	sort.SliceStable(list, func(i, j int) bool {
		if list[i].iv.From != list[j].iv.From {
			return list[i].iv.From < list[j].iv.From
		}
		if list[i].iv.To != list[j].iv.To {
			return list[i].iv.To < list[j].iv.To
		}
		return forecastConfigIntervalKey(list[i].iv) < forecastConfigIntervalKey(list[j].iv)
	})
	out := make([]map[string]any, 0, len(list))
	for _, a := range list {
		iv := a.iv
		names := make([]string, 0, len(iv.Planets))
		for _, p := range iv.Planets {
			names = append(names, forecastPlanetRuByCode(p))
		}
		m := map[string]any{
			"type":     forecastConfigTypeRu(iv.Type),
			"planets":  names,
			"from":     forecastDateYMD(iv.From),
			"to":       forecastDateYMD(iv.To),
			"strength": iv.Strength,
		}
		if iv.Apex != "" {
			m["apex"] = forecastPlanetRuByCode(iv.Apex)
		}
		if iv.Peak != "" {
			m["peak"] = forecastDateYMD(iv.Peak)
		}
		if iv.MoonTriggered {
			m["moon_triggered"] = true
		}
		if mn := forecastConfigMeaning(iv.Type); mn != "" {
			m["meaning"] = mn
		}
		if a.priority == 0 {
			m["major"] = true
		} else if a.priority == 1 {
			m["key"] = true
		}
		out = append(out, m)
	}
	return out
}

func forecastPromptNamedAspects(ivs []ForecastNamedAspect) []map[string]any {
	if len(ivs) == 0 {
		return nil
	}
	list := make([]ForecastNamedAspect, len(ivs))
	copy(list, ivs)
	// Сначала ключевые пары (их показывает основной список UI), затем пары
	// с медленными планетами (Юпитер–Плутон), затем по силе.
	sort.SliceStable(list, func(i, j int) bool {
		ki, kj := forecastNamedAspectIsKey(list[i].Pair), forecastNamedAspectIsKey(list[j].Pair)
		if ki != kj {
			return ki
		}
		si, sj := 0, 0
		for _, p := range list[i].Pair {
			if forecastConfigSlowPlanet(p) {
				si++
			}
		}
		for _, p := range list[j].Pair {
			if forecastConfigSlowPlanet(p) {
				sj++
			}
		}
		if si != sj {
			return si > sj
		}
		if list[i].Strength != list[j].Strength {
			return list[i].Strength > list[j].Strength
		}
		if list[i].From != list[j].From {
			return list[i].From < list[j].From
		}
		return forecastNamedAspectKey(list[i]) < forecastNamedAspectKey(list[j])
	})
	// Лимит 40 не должен выкидывать ключевые пары (они отсортированы первыми).
	if len(list) > 40 {
		kept := make([]ForecastNamedAspect, 0, 40)
		restCap := 40
		for _, na := range list {
			if forecastNamedAspectIsKey(na.Pair) {
				kept = append(kept, na)
				restCap--
			}
		}
		if restCap < 0 {
			restCap = 0
		}
		for _, na := range list {
			if !forecastNamedAspectIsKey(na.Pair) && restCap > 0 {
				kept = append(kept, na)
				restCap--
			}
		}
		list = kept
	}
	sort.SliceStable(list, func(i, j int) bool {
		if list[i].From != list[j].From {
			return list[i].From < list[j].From
		}
		if list[i].To != list[j].To {
			return list[i].To < list[j].To
		}
		return forecastNamedAspectKey(list[i]) < forecastNamedAspectKey(list[j])
	})
	out := make([]map[string]any, 0, len(list))
	for _, na := range list {
		pair := make([]string, 0, len(na.Pair))
		for _, p := range na.Pair {
			pair = append(pair, forecastPlanetRuByCode(p))
		}
		m := map[string]any{
			"pair":     pair,
			"name":     forecastNamedAspectName(na.Pair),
			"aspect":   forecastNamedAspectRu(na.Aspect),
			"from":     forecastDateYMD(na.From),
			"to":       forecastDateYMD(na.To),
			"strength": na.Strength,
		}
		if na.Peak != "" {
			m["peak"] = forecastDateYMD(na.Peak)
		}
		if na.MoonTriggered {
			m["moon_triggered"] = true
		}
		if forecastNamedAspectIsKey(na.Pair) {
			m["key"] = true
		}
		if mn := forecastNamedAspectMeaning(na.Pair); mn != "" {
			m["meaning"] = mn
		}
		out = append(out, m)
	}
	return out
}

func forecastPromptEmphasis(e []ForecastEmphasis) []map[string]any {
	if len(e) > 6 {
		e = e[:6]
	}
	out := make([]map[string]any, 0, len(e))
	for _, x := range e {
		out = append(out, map[string]any{"house": x.House, "score": x.Score})
	}
	return out
}

func forecastPromptRulers(r []ForecastRuler) []map[string]any {
	out := make([]map[string]any, 0, len(r))
	for _, x := range r {
		out = append(out, map[string]any{
			"planet": forecastPlanetRuByCode(x.Planet),
			"sign":   astro.GetSignRu(x.Sign),
			"house":  x.House,
			"weight": x.Weight,
		})
	}
	return out
}

func forecastPromptJones(j astro.JonesFigure) map[string]any {
	m := map[string]any{"type": j.Type, "span": j.Span, "gap": j.Gap}
	if j.Base != "" {
		m["base"] = j.Base
	}
	if j.Handle != "" {
		m["handle"] = forecastPlanetRuByCode(j.Handle)
	}
	return m
}

func forecastPromptRetrogrades(rs []ForecastRetrograde) []map[string]any {
	out := make([]map[string]any, 0, len(rs))
	for _, r := range rs {
		out = append(out, map[string]any{
			"planet": forecastPlanetRuByCode(r.Planet),
			"from":   forecastDateYMD(r.From),
			"to":     forecastDateYMD(r.To),
		})
	}
	return out
}

func forecastClipConfigsToWindow(ivs []ForecastConfigInterval, from, to time.Time) []ForecastConfigInterval {
	fromD := from.Format("2006-01-02")
	lastD := to.AddDate(0, 0, -1).Format("2006-01-02")
	out := make([]ForecastConfigInterval, 0, len(ivs))
	for _, iv := range ivs {
		dFrom, dTo := forecastDateYMD(iv.From), forecastDateYMD(iv.To)
		if dFrom > lastD || dTo < fromD {
			continue
		}
		cp := iv
		if dFrom < fromD {
			cp.From = fromD + "T00:00:00Z"
		}
		if dTo > lastD {
			cp.To = lastD + "T00:00:00Z"
		}
		if cp.Peak != "" {
			p := forecastDateYMD(cp.Peak)
			if p < fromD || p > lastD {
				cp.Peak = ""
			}
		}
		out = append(out, cp)
	}
	return out
}

func forecastClipNamedAspectsToWindow(ivs []ForecastNamedAspect, from, to time.Time) []ForecastNamedAspect {
	fromD := from.Format("2006-01-02")
	lastD := to.AddDate(0, 0, -1).Format("2006-01-02")
	out := make([]ForecastNamedAspect, 0, len(ivs))
	for _, iv := range ivs {
		dFrom, dTo := forecastDateYMD(iv.From), forecastDateYMD(iv.To)
		if dFrom > lastD || dTo < fromD {
			continue
		}
		cp := iv
		if dFrom < fromD {
			cp.From = fromD + "T00:00:00Z"
		}
		if dTo > lastD {
			cp.To = lastD + "T00:00:00Z"
		}
		if cp.Peak != "" {
			p := forecastDateYMD(cp.Peak)
			if p < fromD || p > lastD {
				cp.Peak = ""
			}
		}
		out = append(out, cp)
	}
	return out
}

// forecastPromptKeyConfigs — ключевые конфигурации года ровно как в основном
// списке UI «Ключевые конфигурации»: активированные Луной, не стеллиумы,
// длятся от 2 дней, major или редкая фигура с медленной планетой. Именно их
// интерпретирует ИИ; остальные не засоряют summary. Если major/key нет вовсе,
// отдаём до 3 самых сильных moon_triggered — как и просит промпт.
func forecastPromptKeyConfigs(ivs []ForecastConfigInterval) []ForecastConfigInterval {
	out := make([]ForecastConfigInterval, 0, len(ivs))
	fallback := make([]ForecastConfigInterval, 0, 3)
	for _, iv := range ivs {
		if iv.Type == "stellium" || !iv.MoonTriggered {
			continue
		}
		if forecastDateYMD(iv.From) >= forecastDateYMD(iv.To) {
			continue
		}
		if forecastConfigPriority(iv) <= 1 {
			out = append(out, iv)
		} else {
			fallback = append(fallback, iv)
		}
	}
	if len(out) == 0 && len(fallback) > 0 {
		sort.SliceStable(fallback, func(i, j int) bool {
			if fallback[i].Strength != fallback[j].Strength {
				return fallback[i].Strength > fallback[j].Strength
			}
			return forecastConfigIntervalKey(fallback[i]) < forecastConfigIntervalKey(fallback[j])
		})
		if len(fallback) > 3 {
			fallback = fallback[:3]
		}
		out = append(out, fallback...)
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].From != out[j].From {
			return out[i].From < out[j].From
		}
		return forecastConfigIntervalKey(out[i]) < forecastConfigIntervalKey(out[j])
	})
	return out
}

// forecastPromptKeyNamedAspects — ключевые именные аспекты как в основном
// списке UI: пары из справочника, активированные Луной. Остальные именные
// аспекты в годовой промпт не входят.
func forecastPromptKeyNamedAspects(ivs []ForecastNamedAspect) []ForecastNamedAspect {
	out := make([]ForecastNamedAspect, 0, len(ivs))
	for _, iv := range ivs {
		if iv.MoonTriggered && forecastNamedAspectIsKey(iv.Pair) {
			out = append(out, iv)
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].From != out[j].From {
			return out[i].From < out[j].From
		}
		return forecastNamedAspectKey(out[i]) < forecastNamedAspectKey(out[j])
	})
	return out
}

// forecastPromptData — payload для промпта: единый JSON с полями юнита.
func forecastPromptData(unit ForecastUnitFacts, configs []ForecastConfigInterval, named []ForecastNamedAspect, retros []ForecastRetrograde, jones *astro.JonesFigure) string {
	return forecastPromptDataEx(unit, configs, named, retros, jones, false)
}

func forecastPromptDataEx(unit ForecastUnitFacts, configs []ForecastConfigInterval, named []ForecastNamedAspect, retros []ForecastRetrograde, jones *astro.JonesFigure, shortEvents bool) string {
	payload := map[string]any{
		"events": forecastPromptEventsEx(unit.Events, shortEvents),
	}
	if len(configs) > 0 {
		payload["configurations"] = forecastPromptConfigs(configs)
	}
	if len(named) > 0 {
		payload["named_aspects"] = forecastPromptNamedAspects(named)
	}
	if len(unit.Emphasis) > 0 {
		payload["emphasis"] = forecastPromptEmphasis(unit.Emphasis)
	}
	if len(unit.Rulers) > 0 {
		payload["rulers"] = forecastPromptRulers(unit.Rulers)
	}
	if jones != nil {
		payload["jones"] = forecastPromptJones(*jones)
	}
	if len(retros) > 0 {
		payload["retrogrades"] = forecastPromptRetrogrades(retros)
	}
	b, _ := json.Marshal(payload)
	return string(b)
}

// forecastDefaultYearPrompt — запасной промпт, если нет prompts/forecast_year.txt.
const forecastDefaultYearPrompt = `Ты — опытный астролог. Составь годовой прогноз на {{PERIOD}} для {{SUBJECT}}.
Ниже — детерминированные астрологические факты (JSON): события года (затмения, станции, ингрессии, новолуния/полнолуния, точные аспекты), конфигурации (с пометками major/key, периодом from–to, пиком peak, вершиной apex, смыслом meaning и moon_triggered), именные аспекты планет (key, meaning), фигура Джонса, ретроградные периоды, акцентированные дома и положения управителей (если есть).
{{DATA}}
Требования к формату: верни ТОЛЬКО корректный JSON без markdown и без пояснений:
{"summary":"связный текст 400–1000 символов: только главная тема года и общий смысл ключевых влияний, без дат, месяцев, годов, периодов и пиков, без названий конфигураций","highlights":[{"date":"YYYY-MM-DD","fact":"id факта из списка","text":"80–250 символов"}],"spheres":{"career":"...","love":"...","money":"...","health":"...","home":"...","growth":"..."},"advice":"150–400 символов"}
Правила: summary — 1 абзац о главной теме года и общем смысле ключевых влияний (major/key и поле meaning — как основа, без дат, месяцев, годов, периодов from–to, пиков peak и названий конфигураций: они уже выводятся в отдельных блоках highlights/сферы/совет); не дублируй списки событий и не выдумывай отсутствующие в JSON; highlights — 3–6 событий, fact — id из events, дата совпадает, точная дата — пик или начало влияния, пиши о периоде; spheres — только сферы (career, love, money, health, home, growth) с реальными основаниями, в каждой свяжи подходящие ключевые конфигурации/именные аспекты с темой и периодом; advice — совет с опорой на длительные ключевые периоды. Пиши по-русски, простым текстом без markdown, без списков и заголовков. Не выдумывай события, дат и планет, которых нет в фактах. Спокойный тон, без медицинских и финансовых рекомендаций.`

const forecastDefaultMonthPrompt = `Ты — опытный астролог. Составь прогноз на {{PERIOD}} для {{SUBJECT}}.
Данные (факты месяца): {{DATA}}
Требования к формату: верни ТОЛЬКО корректный JSON без markdown и без пояснений:
{"summary":"связный текст 200–500 символов — только главная тема месяца, без дат, месяцев, годов, периодов и пиков, без названий конфигураций","highlights":[{"date":"YYYY-MM-DD","fact":"id факта из списка","text":"80–250 символов"}],"spheres":{"career":"...","love":"...","money":"...","health":"...","home":"...","growth":"..."}}
Правила: summary — 1 абзац о главной теме месяца и общем смысле ключевых влияний (major/key и поле meaning — как основа, без дат, месяцев, годов, периодов from–to, пиков peak и названий конфигураций: они уже выводятся в highlights); не дублируй список событий и не выдумывай отсутствующие в JSON; highlights — 2–4 события, fact — id из events, дата совпадает, точная дата — пик или начало влияния, пиши о периоде; spheres — только сферы (career, love, money, health, home, growth) с реальными основаниями в фактах месяца, по 90–260 символов (цель 110–200; если событий много — сокращай формулировки, сохраняй все даты и периоды), в каждой свяжи тему с подходящими событиями/конфигурациями/именными аспектами и при необходимости назови период или пик. Пиши по-русски, простым текстом без markdown, без списков и заголовков. Не выдумывай события, дат и планет, которых нет в фактах. Спокойный тон, без медицинских и финансовых рекомендаций.`

func forecastReadPrompt(file, fallback string) string {
	if data, err := os.ReadFile(file); err == nil && len(bytes.TrimSpace(data)) > 0 {
		return string(data)
	}
	return fallback
}

func forecastFillPrompt(tmpl, period, subject, data string) string {
	out := strings.ReplaceAll(tmpl, "{{PERIOD}}", period)
	out = strings.ReplaceAll(out, "{{SUBJECT}}", subject)
	out = strings.ReplaceAll(out, "{{DATA}}", data)
	return out
}

// forecastJSONObject вырезает первый JSON-объект из ответа модели.
func forecastJSONObject(s string) (string, bool) {
	i := strings.Index(s, "{")
	j := strings.LastIndex(s, "}")
	if i < 0 || j <= i {
		return "", false
	}
	return s[i : j+1], true
}

// forecastExtractError — короткая причина, если ответ модели не JSON.
func forecastExtractError(s string) string {
	if len(s) > 120 {
		return s[:120]
	}
	return s
}

// forecastAllowedSpheres — оставляет только известные сферы и непустые строки.
func forecastCleanSpheres(in map[string]string) map[string]string {
	out := map[string]string{}
	for _, k := range forecastSphereKeys {
		if v := strings.TrimSpace(in[k]); v != "" {
			out[k] = v
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// forecastNormalizeHighlights — проверяет ссылки на факты и даты.
func forecastNormalizeHighlights(hs []ForecastHighlight, facts []ForecastFact) []ForecastHighlight {
	byID := make(map[string]ForecastFact, len(facts))
	byDate := map[string]bool{}
	for _, f := range facts {
		byID[f.ID] = f
		byDate[forecastDateYMD(f.Date)] = true
	}
	out := make([]ForecastHighlight, 0, len(hs))
	for _, h := range hs {
		h.Text = strings.TrimSpace(h.Text)
		h.Fact = strings.TrimSpace(h.Fact)
		h.Date = strings.TrimSpace(h.Date)
		if h.Text == "" {
			continue
		}
		if f, ok := byID[h.Fact]; ok {
			h.Date = forecastDateYMD(f.Date)
			out = append(out, h)
			continue
		}
		// Модель могла указать не id, а дату события — это допустимо.
		if h.Date != "" && byDate[h.Date[:minInt(len(h.Date), 10)]] {
			h.Date = h.Date[:10]
			h.Fact = ""
			out = append(out, h)
		}
	}
	return forecastSortHighlights(out)
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}

// forecastParseYearDraft разбирает ответ модели на годовой юнит.
func forecastParseYearDraft(reply string, facts []ForecastFact) (ForecastTextUnit, bool) {
	raw, ok := forecastJSONObject(reply)
	if !ok {
		return ForecastTextUnit{}, false
	}
	var d ForecastTextUnit
	if err := json.Unmarshal([]byte(raw), &d); err != nil {
		return ForecastTextUnit{}, false
	}
	d.Summary = strings.TrimSpace(d.Summary)
	d.Advice = strings.TrimSpace(d.Advice)
	uy, um := forecastFactsYearMonth(facts)
	d.Spheres = forecastSortSpheresChronology(forecastCleanSpheres(d.Spheres), uy, um)
	d.Highlights = forecastNormalizeHighlights(d.Highlights, facts)
	if d.Summary == "" {
		return ForecastTextUnit{}, false
	}
	return d, true
}

// forecastParseMonthDraft разбирает ответ модели на месячный юнит.
func forecastParseMonthDraft(reply string, facts []ForecastFact) (ForecastTextUnit, bool) {
	unit, ok := forecastParseYearDraft(reply, facts)
	if !ok {
		return ForecastTextUnit{}, false
	}
	// У месяца summary, highlights и spheres; совета нет.
	unit.Advice = ""
	return unit, true
}

// Лимиты ответа reasoning-модели: 6000–8000 токенов уходят в размышления,
// поэтому на публичный юнит стартуем с 8000 и поднимаем до 16000.
const (
	forecastLLMInitialTokens = 8000
	forecastLLMMaxTokens     = 16000
)

// forecastCallUnitLLM вызывает модель и разбирает годовой/месячный юнит.
// Повторяет запрос при обрезанном ответе (finish=length) и невалидном JSON.
func forecastCallUnitLLM(ctx context.Context, prompt string, facts []ForecastFact, monthly bool, usage *forecastUsage) (ForecastTextUnit, string, error) {
	models := resolveForecastModelsCtx(ctx, llmEngineRouterAI)
	if len(models) == 0 {
		return ForecastTextUnit{}, "", fmt.Errorf("нет доступных моделей RouterAI: задайте ai.default.model в bl_site_defaults")
	}
	var lastErr error
	for _, model := range models {
		limit := forecastLLMInitialTokens
		q := prompt
		for tries := 0; tries < 4; tries++ {
			if err := ctx.Err(); err != nil {
				return ForecastTextUnit{}, "", err
			}
			reply, err := chatCompleteLLMEngineCtx(ctx, llmEngineRouterAI, model, q, limit, 0.6)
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
			var unit ForecastTextUnit
			var ok bool
			if monthly {
				unit, ok = forecastParseMonthDraft(text, facts)
			} else {
				unit, ok = forecastParseYearDraft(text, facts)
			}
			if ok {
				return unit, model, nil
			}
			lastErr = fmt.Errorf("%s: невалидный JSON прогноза: %s", model, forecastExtractError(text))
			q = prompt + "\n\nВерни строго корректный JSON по схеме из задания, без markdown и пояснений. Предыдущий ответ не разобрался."
			// Не сбрасываем лимит вниз: следующий повтор может снова упереться
			// в размышления reasoning-модели.
			if limit < forecastLLMMaxTokens {
				limit = forecastLLMMaxTokens
			}
		}
	}
	if lastErr == nil {
		lastErr = fmt.Errorf("все модели недоступны")
	}
	return ForecastTextUnit{}, "", lastErr
}

// forecastEnsureFacts вычисляет и сохраняет факты года, если файлов нет или
// версия устарела. force — пересчитать всегда. Возвращает путь к facts.json
// после успешного сохранения/проверки.
func forecastEnsureFacts(ctx context.Context, calc *astro.Calculator, year int, force bool) error {
	if !force {
		if facts, err := forecastLoadFacts(year); err == nil && facts.Year == year {
			if _, errSigns := forecastLoadSign(year, 11); errSigns == nil {
				return nil
			}
		}
	}
	facts, signs, err := forecastComputeFacts(ctx, calc, year)
	if err != nil {
		return err
	}
	return forecastWriteFacts(facts, signs)
}

// forecastPreTranslate подставляет канонические английские термины прогноза
// перед Google Translate: иначе «секира» превращается в axe/axis (путается с
// осью дома), а «вершина» — в top/vertex. Замены действуют только RU→EN.
func forecastPreTranslate(text, from, to string) string {
	if strings.ToLower(from) != "ru" || strings.ToLower(to) != "en" {
		return text
	}
	out := text
	for _, rep := range forecastRuEnTerms {
		out = rep.re.ReplaceAllStringFunc(out, func(m string) string {
			if r := []rune(m); len(r) > 0 && unicode.IsUpper(r[0]) {
				return strings.ToUpper(rep.en[:1]) + rep.en[1:]
			}
			return rep.en
		})
	}
	return out
}

var forecastRuEnTerms = []struct {
	re *regexp.Regexp
	en string
}{
	{regexp.MustCompile(`(?i)секир(?:а|ы|у|е|ой|ою|ам|ами|ах)?`), "Thor's Hammer"},
	{regexp.MustCompile(`(?i)вершин(?:а|ы|у|е|ой|ою|ам|ами|ах)?`), "apex"},
	{regexp.MustCompile(`(?i)мал(?:ый|ые|ого|ому|ым|ом) тригон(?:ы|а|у|ом|е)?`), "minor grand trine"},
	{regexp.MustCompile(`(?i)больш(?:ой|ие|ого|ому|им|ом) тригон(?:ы|а|у|ом|е)?`), "grand trine"},
	{regexp.MustCompile(`(?i)тау-квадрат(?:а|у|ом|е|ы|ов)?`), "T-square"},
	{regexp.MustCompile(`(?i)мистическ(?:ий|ие|ого|ому|им|ом) прямоугольник(?:а|у|ом|е|и|ов)?`), "mystic rectangle"},
	{regexp.MustCompile(`(?i)звезд[аы] Давид(?:а|ы|ой|у)?`), "Star of David"},
	{regexp.MustCompile(`(?i)больш(?:ой|ие|ого|ому|им|ом) крест(?:а|у|ом|е|ы|ов)?`), "grand cross"},
	{regexp.MustCompile(`(?i)колыбел(?:ь|и|ей|ям|ями|ях|ью)?`), "cradle"},
	{regexp.MustCompile(`(?i)бумеранг(?:а|у|ом|е|и|ов)?`), "boomerang"},
	{regexp.MustCompile(`(?i)дротик(?:а|у|ом|е|и|ов)?`), "dart"},
	{regexp.MustCompile(`(?i)кайт(?:а|у|ом|е|ы|ов)?`), "kite"},
	{regexp.MustCompile(`(?i)йод(?:а|у|ом|е|ы|ов)?`), "Yod"},
	{regexp.MustCompile(`(?i)стеллиум(?:а|у|ом|е|ы|ов)?`), "stellium"},
}

// forecastTranslateEndpoint — адрес публичного переводчика (подменяется в тестах).
var forecastTranslateEndpoint = "https://clients5.google.com/translate_a/t"

// forecastTranslateText переводит строку через тот же публичный сервис,
// что использует /api/translate (clients5.google.com).
func forecastTranslateText(text, from, to string) (string, error) {
	text = strings.TrimSpace(text)
	if text == "" {
		return "", nil
	}
	text = forecastPreTranslate(text, from, to)
	u := fmt.Sprintf("%s?client=dict-chrome-ex&sl=%s&tl=%s&q=%s",
		forecastTranslateEndpoint, url.QueryEscape(from), url.QueryEscape(to), url.QueryEscape(text))
	client := &http.Client{Timeout: 25 * time.Second}
	resp, err := client.Get(u)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("translate: HTTP %d", resp.StatusCode)
	}
	var raw []any
	if err := json.NewDecoder(resp.Body).Decode(&raw); err != nil {
		return "", fmt.Errorf("translate: ответ не JSON: %w", err)
	}
	if len(raw) == 0 {
		return "", fmt.Errorf("translate: пустой ответ")
	}
	switch v := raw[0].(type) {
	case string:
		return v, nil
	case []any:
		if len(v) > 0 {
			if s, ok := v[0].(string); ok {
				return s, nil
			}
		}
	}
	return "", fmt.Errorf("translate: неожиданный формат ответа")
}

// forecastTranslateUnit переводит все поля юнита RU -> EN.
func forecastTranslateUnit(unit ForecastTextUnit, from, to string) (ForecastTextUnit, error) {
	out := ForecastTextUnit{}
	var err error
	if unit.Summary != "" {
		if out.Summary, err = forecastTranslateText(unit.Summary, from, to); err != nil {
			return out, err
		}
	}
	if unit.Advice != "" {
		if out.Advice, err = forecastTranslateText(unit.Advice, from, to); err != nil {
			return out, err
		}
	}
	if len(unit.Spheres) > 0 {
		out.Spheres = map[string]string{}
		keys := make([]string, 0, len(unit.Spheres))
		for k := range unit.Spheres {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			tr, e := forecastTranslateText(unit.Spheres[k], from, to)
			if e != nil {
				return out, e
			}
			out.Spheres[k] = tr
		}
	}
	for _, h := range unit.Highlights {
		tr, e := forecastTranslateText(h.Text, from, to)
		if e != nil {
			return out, e
		}
		out.Highlights = append(out.Highlights, ForecastHighlight{Date: h.Date, Fact: h.Fact, Text: tr})
	}
	return out, nil
}

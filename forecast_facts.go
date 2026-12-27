package main

// forecast_facts.go — детерминированный слой фактов годового прогноза.
//
// Факты считаются по календарю событий (ингрессии, станции, лунации,
// затмения, точные аспекты), снимкам неба на ключевых событиях (фигуры
// Джонса и аспектные конфигурации) и полнознаковым домам для знаков Зодиака.
// Тексты ИИ лежат отдельно (texts.<lang>.json) и ссылаются на id фактов.
//
// Файлы: html/data/forecast/<год>/facts.json и signs.json (атомарная запись).

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/damirmur/swisseph_build/pkg/astro"
)

const (
	forecastFactsVersion = "forecast/v1;se=2.10.03;rules=2"
	forecastFactsSchema  = 1
	forecastPlanetsYear  = "5,6,7,8,9,4,10,12" // Юпитер–Плутон, Марс, узлы, Лилит
)

// ForecastFact — одно событие/факт годового прогноза. Даты в UTC (RFC3339).
type ForecastFact struct {
	ID       string   `json:"id"`
	Date     string   `json:"date"`
	Type     string   `json:"type"` // ingress, station, lunation, eclipse, aspect, config
	Planet   string   `json:"planet,omitempty"`
	Planets  []string `json:"planets,omitempty"`
	Sign     *int     `json:"sign,omitempty"`
	House    int      `json:"house,omitempty"`
	Houses   []int    `json:"houses,omitempty"`
	Aspect   string   `json:"aspect,omitempty"`
	Kind     string   `json:"kind,omitempty"`
	Degrees  []int    `json:"degrees,omitempty"`
	Strength float64  `json:"strength,omitempty"`
	Apex     string   `json:"apex,omitempty"`
}

// ForecastConfigInterval — конфигурация, державшаяся от снимка к снимку.
type ForecastConfigInterval struct {
	Type     string   `json:"type"`
	Planets  []string `json:"planets"`
	Apex     string   `json:"apex,omitempty"`
	Sign     *int     `json:"sign,omitempty"`
	Strength float64  `json:"strength"`
	From     string   `json:"from"`
	To       string   `json:"to"`
	Houses   []int    `json:"houses,omitempty"`
	Signs    []int    `json:"signs,omitempty"` // знаки участников (0-11), порядок как Planets
}

// ForecastEmphasis — вклад дома в акцент знакового прогноза.
type ForecastEmphasis struct {
	House   int      `json:"house"`
	Score   float64  `json:"score"`
	Reasons []string `json:"reasons,omitempty"`
}

// ForecastRuler — положение управителя знака в юните (месяце/году).
type ForecastRuler struct {
	Planet string  `json:"planet"`
	Sign   int     `json:"sign"`
	House  int     `json:"house"`
	Weight float64 `json:"weight"`
}

// ForecastRetrograde — период ретроградности планеты, пересекающий год.
type ForecastRetrograde struct {
	Planet string `json:"planet"`
	From   string `json:"from"`
	To     string `json:"to"`
	SignAt string `json:"sign_at_start,omitempty"`
	SignTo string `json:"sign_at_end,omitempty"`
}

// ForecastUnitFacts — факты одного юнита (год/месяц, общий/знаковый).
type ForecastUnitFacts struct {
	Label          string                   `json:"label,omitempty"`
	Events         []ForecastFact           `json:"events,omitempty"`
	Configurations []ForecastConfigInterval `json:"configurations,omitempty"`
	Emphasis       []ForecastEmphasis       `json:"emphasis,omitempty"`
	Rulers         []ForecastRuler          `json:"rulers,omitempty"`
	Jones          *astro.JonesFigure       `json:"jones,omitempty"`
}

// ForecastFacts — общие факты года (общий прогноз по месяцам).
type ForecastFacts struct {
	Schema     int                          `json:"schema"`
	Version    string                       `json:"version"`
	Year       int                          `json:"year"`
	ComputedAt string                       `json:"computed_at"`
	Sky        ForecastSkyFacts             `json:"sky"`
	General    ForecastUnitFacts            `json:"general"`
	Months     map[string]ForecastUnitFacts `json:"months"`
}

// ForecastSkyFacts — общая картина неба года.
type ForecastSkyFacts struct {
	Jones       astro.JonesFigure    `json:"jones"`
	Retrogrades []ForecastRetrograde `json:"retrogrades,omitempty"`
	SnapshotAt  string               `json:"snapshot_at,omitempty"`
}

// ForecastSignFacts — факты одного знака (год + 12 месяцев).
type ForecastSignFacts struct {
	Sign        int                          `json:"sign"`
	Name        string                       `json:"name"`
	Ruler       string                       `json:"ruler"`
	ModernRuler string                       `json:"modern_ruler,omitempty"`
	Jones       astro.JonesFigure            `json:"jones"`
	Year        ForecastUnitFacts            `json:"year"`
	Months      map[string]ForecastUnitFacts `json:"months"`
}

// ForecastSignsFacts — факты всех 12 знаков.
type ForecastSignsFacts struct {
	Schema     int                          `json:"schema"`
	Version    string                       `json:"version"`
	Year       int                          `json:"year"`
	ComputedAt string                       `json:"computed_at"`
	Signs      map[string]ForecastSignFacts `json:"signs"`
}

// Знак -> традиционный и современный управитель (коды планет календаря).
var forecastSignRulers = [12]struct {
	Trad string
	Mod  string
}{
	{"4", ""},  // Овен — Марс
	{"3", ""},  // Телец — Венера
	{"2", ""},  // Близнецы — Меркурий
	{"1", ""},  // Рак — Луна
	{"0", ""},  // Лев — Солнце
	{"2", ""},  // Дева — Меркурий
	{"3", ""},  // Весы — Венера
	{"4", "9"}, // Скорпион — Марс / Плутон
	{"5", ""},  // Стрелец — Юпитер
	{"6", ""},  // Козерог — Сатурн
	{"6", "7"}, // Водолей — Сатурн / Уран
	{"5", "8"}, // Рыбы — Юпитер / Нептун
}

var forecastSignNames = [12]string{
	"Овен", "Телец", "Близнецы", "Рак", "Лев", "Дева",
	"Весы", "Скорпион", "Стрелец", "Козерог", "Водолей", "Рыбы",
}

var forecastMonthNames = [12]string{
	"январь", "февраль", "март", "апрель", "май", "июнь",
	"июль", "август", "сентябрь", "октябрь", "ноябрь", "декабрь",
}

func forecastStoreDir() string {
	if v := strings.TrimSpace(os.Getenv("FORECAST_STORE_DIR")); v != "" {
		return v
	}
	return filepath.Join("html", "data", "forecast")
}

func forecastYearDir(year int) string {
	return filepath.Join(forecastStoreDir(), strconv.Itoa(year))
}

func forecastFactsPath(year int) string {
	return filepath.Join(forecastYearDir(year), "facts.json")
}

func forecastSignPath(year, sign int) string {
	return filepath.Join(forecastYearDir(year), "signs", strconv.Itoa(sign)+".json")
}

// forecastSignsIndex — лёгкий манифест знаковых файлов года.
type forecastSignsIndex struct {
	Schema     int      `json:"schema"`
	Version    string   `json:"version"`
	Year       int      `json:"year"`
	ComputedAt string   `json:"computed_at"`
	Signs      []string `json:"signs"`
}

// parseForecastCalTime переводит дату календаря (UTC, YYYY-MM-DDTHH:MM) в time.
func parseForecastCalTime(s string) (time.Time, bool) {
	t, err := time.Parse("2006-01-02T15:04", strings.TrimSpace(s))
	if err != nil {
		return time.Time{}, false
	}
	return t.UTC(), true
}

func forecastRFC3339(s string) string {
	if t, ok := parseForecastCalTime(s); ok {
		return t.Format(time.RFC3339)
	}
	if t, err := time.Parse(time.RFC3339, s); err == nil {
		return t.UTC().Format(time.RFC3339)
	}
	return s
}

func forecastDateYMD(s string) string {
	if len(s) >= 10 {
		return s[:10]
	}
	return s
}

// forecastFactID строит стабильный id события; при совпадении добавляет суффикс.
func forecastFactID(used map[string]bool, typ string, planets []string, date string) string {
	base := typ + "-" + strings.Join(planets, "") + "-" + strings.NewReplacer("-", "", ":", "", "T", "").Replace(date)
	id := base
	for n := 2; used[id]; n++ {
		id = base + "-" + strconv.Itoa(n)
	}
	used[id] = true
	return id
}

// intPtrForecast — указатель на знак для JSON.
func intPtrForecast(v int) *int { return &v }

// forecastSignOfEvent — знак первого участника события из Degrees или Sign.
func forecastSignOfEvent(e astro.CalendarEvent) int {
	if len(e.Degrees) > 0 {
		return ((e.Degrees[0] % 360) + 360) % 360 / 30
	}
	if e.Sign != nil && *e.Sign >= 0 && *e.Sign < 12 {
		return *e.Sign
	}
	return -1
}

// forecastSignsOfEvent — знаки всех участников события.
func forecastSignsOfEvent(e astro.CalendarEvent) []int {
	if len(e.Planets) == 0 {
		return nil
	}
	out := make([]int, len(e.Planets))
	for i := range e.Planets {
		s := -1
		switch {
		case len(e.Degrees) > i:
			s = ((e.Degrees[i] % 360) + 360) % 360 / 30
		case e.Sign != nil && i == 0:
			s = *e.Sign
		}
		out[i] = s
	}
	return out
}

// forecastKind — человеко-независимый код вида события для фактов.
func forecastKindCalendarEvent(e astro.CalendarEvent) string {
	switch e.Type {
	case "chS":
		return "ingress"
	case "r":
		if e.Aspect == "R" || e.Aspect == "D" {
			return "station"
		}
		return "station"
	case "exA":
		if (len(e.Planets) == 2) && ((e.Planets[0] == "0" && e.Planets[1] == "1") || (e.Planets[0] == "1" && e.Planets[1] == "0")) {
			switch e.Aspect {
			case "0":
				return "lunation_new"
			case "180":
				return "lunation_full"
			case "90":
				return "lunation_quarter"
			}
			return "lunation_other"
		}
		return "aspect"
	case "eclS":
		return "eclipse_solar"
	case "eclL":
		return "eclipse_lunar"
	}
	return e.Type
}

// forecastBuildFactFromCalendar переводит событие календаря в факт прогноза.
func forecastBuildFactFromCalendar(used map[string]bool, e astro.CalendarEvent) ForecastFact {
	date := forecastRFC3339(e.Date)
	typ := forecastKindCalendarEvent(e)
	f := ForecastFact{
		Date:    date,
		Type:    typ,
		Planets: append([]string(nil), e.Planets...),
	}
	if len(e.Planets) > 0 {
		f.Planet = e.Planets[0]
	}
	if e.Sign != nil && *e.Sign >= 0 && *e.Sign < 12 && (e.Type == "chS" || e.Type == "r" || e.Type == "exA" && false) {
		f.Sign = intPtrForecast(*e.Sign)
	} else if s := forecastSignOfEvent(e); s >= 0 {
		f.Sign = intPtrForecast(s)
	}
	if len(e.Degrees) > 0 {
		f.Degrees = append([]int(nil), e.Degrees...)
	}
	switch e.Type {
	case "r":
		f.Kind = e.Aspect
	case "exA":
		if strings.HasPrefix(typ, "lunation") {
			f.Kind = strings.TrimPrefix(typ, "lunation_")
			if f.Kind == "other" {
				f.Kind = "phase"
			}
		} else {
			f.Kind = "exact"
		}
		f.Aspect = e.Aspect
	case "chS":
		f.Kind = "ingress"
	case "eclS", "eclL":
		f.Aspect = e.Aspect
		f.Kind = e.Aspect
	}
	f.ID = forecastFactID(used, typ, append([]string{f.Planet}, f.Planets...), date)
	return f
}

// forecastSnapshots — моменты снимков неба: начало года + все ключевые события
// (лунации, ингрессии, станции, затмения), без дублей в пределах 12 часов.
func forecastSnapshots(year int, events []astro.CalendarEvent) []time.Time {
	var times []time.Time
	start := time.Date(year, 1, 1, 0, 0, 0, 0, time.UTC)
	times = append(times, start)
	yearEnd := time.Date(year+1, 1, 1, 0, 0, 0, 0, time.UTC)
	for _, e := range events {
		if e.Type != "chS" && e.Type != "r" && e.Type != "eclS" && e.Type != "eclL" {
			if e.Type != "exA" || len(e.Planets) != 2 {
				continue
			}
			a, b := e.Planets[0], e.Planets[1]
			if !((a == "0" && b == "1") || (a == "1" && b == "0")) {
				continue
			}
		}
		t, ok := parseForecastCalTime(e.Date)
		if !ok {
			continue
		}
		if !t.After(start.Add(-12*time.Hour)) && !t.Before(yearEnd.Add(12*time.Hour)) {
			continue
		}
		if t.Before(start) || !t.Before(yearEnd) {
			continue
		}
		if len(times) > 0 && t.Sub(times[len(times)-1]) < 12*time.Hour {
			continue
		}
		times = append(times, t)
	}
	sort.Slice(times, func(i, j int) bool { return times[i].Before(times[j]) })
	return times
}

// forecastConfigKey — ключ конфигурации для склейки в интервалы.
func forecastConfigKey(c astro.Configuration) string {
	ps := append([]string(nil), c.Planets...)
	sort.Strings(ps)
	return c.Type + "|" + strings.Join(ps, ",") + "|" + c.Apex
}

// forecastSignIndexByName переводит английское имя знака из patterns.go в 0-11.
func forecastSignIndexByName(name string) (int, bool) {
	name = strings.TrimSpace(name)
	if name == "" {
		return 0, false
	}
	for k, v := range astro.SignDict {
		if strings.EqualFold(v, name) {
			if n, err := strconv.Atoi(k); err == nil && n >= 0 && n < 12 {
				return n, true
			}
		}
	}
	return 0, false
}

// forecastComputeSky считает снимки, Jones, конфигурации и ретрограды.
func forecastComputeSky(calc *astro.Calculator, year int, events []astro.CalendarEvent) (ForecastSkyFacts, []ForecastConfigInterval, error) {
	sky := ForecastSkyFacts{}
	ids := []int{0, 1, 2, 3, 4, 5, 6, 7, 8, 9}
	snapTimes := forecastSnapshots(year, events)
	if len(snapTimes) == 0 {
		return sky, nil, fmt.Errorf("нет снимков для %d", year)
	}
	type activeInterval struct {
		idx int
		iv  ForecastConfigInterval
	}
	active := map[string]*activeInterval{}
	var done []ForecastConfigInterval
	snapshotsJones := map[string]int{}
	first := true
	for _, st := range snapTimes {
		positions := calc.PlanetPositions(st, ids)
		posByID := make(map[int]astro.PlanetPoint, len(positions))
		for _, p := range positions {
			posByID[p.ID] = p
		}
		set := astro.DetectPatternsWithOrbs(positions, nil)
		if first {
			sky.Jones = set.Jones
			sky.SnapshotAt = st.Format(time.RFC3339)
			first = false
		}
		snapshotsJones[set.Jones.Type]++
		dateStr := st.Format(time.RFC3339)
		cur := map[string]bool{}
		for _, c := range set.Configurations {
			key := forecastConfigKey(c)
			cur[key] = true
			cfgSigns := make([]int, len(c.Planets))
			for i, name := range c.Planets {
				if id, ok := forecastPlanetEnglishToID(name); ok {
					if p, ok := posByID[id]; ok {
						cfgSigns[i] = int(p.Longitude/30) % 12
					}
				}
			}
			if a, ok := active[key]; ok {
				a.iv.To = dateStr
				if c.Strength > a.iv.Strength {
					a.iv.Strength = c.Strength
				}
				if len(a.iv.Signs) == 0 && len(cfgSigns) > 0 {
					a.iv.Signs = cfgSigns
				}
				if c.Sign != "" && a.iv.Sign == nil {
					if sg, ok := forecastSignIndexByName(c.Sign); ok {
						a.iv.Sign = intPtrForecast(sg)
					}
				}
			} else {
				iv := ForecastConfigInterval{
					Type:     c.Type,
					Planets:  append([]string(nil), c.Planets...),
					Apex:     c.Apex,
					Strength: c.Strength,
					From:     dateStr,
					To:       dateStr,
					Signs:    cfgSigns,
				}
				if c.Sign != "" {
					if sg, ok := forecastSignIndexByName(c.Sign); ok {
						iv.Sign = intPtrForecast(sg)
					}
				}
				active[key] = &activeInterval{idx: len(done), iv: iv}
			}
		}
		// Закрываем конфигурации, которых нет в текущем снимке.
		for key, a := range active {
			if !cur[key] {
				done = append(done, a.iv)
				delete(active, key)
			}
		}
	}
	// Оставшиеся на последнем снимке — до конца года.
	yearEnd := time.Date(year+1, 1, 1, 0, 0, 0, 0, time.UTC).Format(time.RFC3339)
	for _, a := range active {
		a.iv.To = yearEnd
		done = append(done, a.iv)
	}
	// Сортируем интервалы по началу и силе.
	sort.SliceStable(done, func(i, j int) bool {
		if done[i].From != done[j].From {
			return done[i].From < done[j].From
		}
		return done[i].Strength > done[j].Strength
	})
	sky.Retrogrades = forecastRetrogrades(year, events)
	return sky, done, nil
}

// forecastRetrogrades склеивает станции R/D в периоды ретроградности.
func forecastRetrogrades(year int, events []astro.CalendarEvent) []ForecastRetrograde {
	type pair struct {
		from string
		sign int
	}
	open := map[string]pair{}
	var out []ForecastRetrograde
	yearStart := time.Date(year, 1, 1, 0, 0, 0, 0, time.UTC)
	yearEnd := time.Date(year+1, 1, 1, 0, 0, 0, 0, time.UTC)
	for _, e := range events {
		if e.Type != "r" || len(e.Planets) == 0 {
			continue
		}
		t, ok := parseForecastCalTime(e.Date)
		if !ok {
			continue
		}
		pid := e.Planets[0]
		sign := forecastSignOfEvent(e)
		switch e.Aspect {
		case "R":
			if _, exists := open[pid]; !exists {
				open[pid] = pair{from: t.Format(time.RFC3339), sign: sign}
			}
		case "D":
			if p, ok := open[pid]; ok {
				out = append(out, forecastRetroInterval(pid, p.from, p.sign, t.Format(time.RFC3339), sign, yearStart, yearEnd))
				delete(open, pid)
			}
		}
	}
	for pid, p := range open {
		// Период ещё не закончился в окне расчёта: закрываем концом года.
		out = append(out, forecastRetroInterval(pid, p.from, p.sign, yearEnd.Format(time.RFC3339), p.sign, yearStart, yearEnd))
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].From < out[j].From })
	return out
}

func forecastRetroInterval(pid, from string, signFrom int, to string, signTo int, yearStart, yearEnd time.Time) ForecastRetrograde {
	r := ForecastRetrograde{Planet: pid, From: from, To: to}
	if signFrom >= 0 {
		r.SignAt = strconv.Itoa(signFrom)
	}
	if signTo >= 0 {
		r.SignTo = strconv.Itoa(signTo)
	}
	return r
}

// forecastUnitEvents — факты событий, попадающих в [from, to).
func forecastUnitEvents(used map[string]bool, events []astro.CalendarEvent, from, to time.Time) []ForecastFact {
	out := make([]ForecastFact, 0, 64)
	for _, e := range events {
		t, ok := parseForecastCalTime(e.Date)
		if !ok || t.Before(from) || !t.Before(to) {
			continue
		}
		if e.Type == "lunD" || e.Type == "noC" {
			continue
		}
		f := forecastBuildFactFromCalendar(used, e)
		if f.Type == "aspect" && len(f.Planets) == 2 && (f.Planets[0] == "1" || f.Planets[1] == "1") {
			// Точные аспекты Луны к планетам — шум; лунации уже отдельные типы.
			continue
		}
		out = append(out, f)
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Date < out[j].Date })
	return out
}

// forecastHousesForFact — дома участников факта относительно знака asc.
func forecastHousesForFact(f ForecastFact, asc int) []int {
	if len(f.Planets) == 0 {
		return nil
	}
	out := make([]int, len(f.Planets))
	for i := range f.Planets {
		s := -1
		if len(f.Degrees) > i {
			s = ((f.Degrees[i] % 360) + 360) % 360 / 30
		} else if f.Sign != nil {
			s = *f.Sign
		}
		if s >= 0 {
			out[i] = astro.WholeSignHouse(s, asc)
		}
	}
	return out
}

// forecastHouseWeights — вес факта по типу события для акцента домов.
func forecastHouseWeight(f ForecastFact, rulerTrad, rulerMod string, asc int) (house int, score float64, reason string) {
	switch {
	case f.Type == "eclipse_solar" || f.Type == "eclipse_lunar":
		score = 3
		reason = "затмение"
	case f.Type == "station":
		score = 2
		reason = "станция"
	case f.Type == "lunation_new" || f.Type == "lunation_full":
		score = 1.5
		reason = "лунация"
	case f.Type == "ingress":
		score = 1
		reason = "ингрессия"
	case f.Type == "config":
		score = 1
		reason = "конфигурация"
	default:
		score = 0.25
		reason = "аспект"
	}
	house = 0
	if len(f.Houses) > 0 {
		house = f.Houses[0]
	} else if len(f.Planets) > 0 && len(f.Degrees) > 0 {
		s := ((f.Degrees[0] % 360) + 360) % 360 / 30
		house = astro.WholeSignHouse(s, asc)
	}
	if f.Planet == rulerTrad && rulerTrad != "" {
		score *= 2
		reason += " управителя"
	} else if f.Planet == rulerMod && rulerMod != "" {
		score *= 1.5
		reason += " совр. управителя"
	}
	return house, score, reason
}

// forecastEmphasis — топ домов по накопленному весу событий.
func forecastEmphasis(facts []ForecastFact, asc int, rulerTrad, rulerMod string) []ForecastEmphasis {
	type acc struct {
		score   float64
		reasons map[string]bool
	}
	m := map[int]*acc{}
	add := func(h int, score float64, reason string) {
		if h < 1 || h > 12 || score <= 0 {
			return
		}
		if m[h] == nil {
			m[h] = &acc{reasons: map[string]bool{}}
		}
		m[h].score += score
		if reason != "" {
			m[h].reasons[reason] = true
		}
	}
	for _, f := range facts {
		h, score, reason := forecastHouseWeight(f, rulerTrad, rulerMod, asc)
		if h > 0 {
			add(h, score, reason)
		}
		// Многоточечные события (конфигурации/аспекты) задевают несколько домов.
		if len(f.Houses) > 1 {
			for i, hh := range f.Houses {
				if i == 0 {
					continue
				}
				add(hh, score*0.5, reason)
			}
		}
	}
	out := make([]ForecastEmphasis, 0, len(m))
	for h, a := range m {
		reasons := make([]string, 0, len(a.reasons))
		for r := range a.reasons {
			reasons = append(reasons, r)
		}
		sort.Strings(reasons)
		out = append(out, ForecastEmphasis{House: h, Score: round2(a.score), Reasons: reasons})
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Score != out[j].Score {
			return out[i].Score > out[j].Score
		}
		return out[i].House < out[j].House
	})
	return out
}

func round2(v float64) float64 {
	return float64(int64(v*100+0.5)) / 100
}

// forecastApplyHousesForSign — копия фактов с домами относительно знака asc.
func forecastApplyHousesForSign(facts []ForecastFact, asc int) []ForecastFact {
	out := make([]ForecastFact, 0, len(facts))
	for _, f := range facts {
		nf := f
		nf.Houses = forecastHousesForFact(f, asc)
		if len(nf.Houses) > 0 {
			nf.House = nf.Houses[0]
		}
		out = append(out, nf)
	}
	return out
}

// forecastRulersAt — положения управителей знака на момент t.
func forecastRulersAt(calc *astro.Calculator, t time.Time, asc int) []ForecastRuler {
	r := forecastSignRulers[asc]
	ids := []int{}
	trad, _ := strconv.Atoi(r.Trad)
	ids = append(ids, trad)
	if r.Mod != "" {
		if m, err := strconv.Atoi(r.Mod); err == nil {
			ids = append(ids, m)
		}
	}
	pos := calc.PlanetPositions(t, ids)
	out := make([]ForecastRuler, 0, len(pos))
	for _, p := range pos {
		weight := 1.0
		if strconv.Itoa(p.ID) == r.Trad {
			weight = 2.0
		}
		sign := int(p.Longitude/30) % 12
		out = append(out, ForecastRuler{
			Planet: strconv.Itoa(p.ID),
			Sign:   sign,
			House:  astro.WholeSignHouse(sign, asc),
			Weight: weight,
		})
	}
	return out
}

// forecastConfigIntervalsForSign — те же интервалы конфигураций, но с домами
// участников относительно знака asc.
func forecastConfigIntervalsForSign(ivs []ForecastConfigInterval, asc int) []ForecastConfigInterval {
	out := make([]ForecastConfigInterval, 0, len(ivs))
	// Имена планет в Configuration — английские (из patterns.go), а у нас
	// идентификаторы id; для домов нужны знаки. Позиции даёт снимок, поэтому
	// для знакового юнита дома конфигураций считаются по текущему снимку в
	// forecastSignConfigHouses (см. ниже).
	for _, iv := range ivs {
		n := iv
		if n.Planets != nil {
			n.Planets = append([]string(nil), iv.Planets...)
		}
		out = append(out, n)
	}
	return out
}

// forecastComputeFacts собирает оба файла фактов года.
func forecastComputeFacts(ctx context.Context, calc *astro.Calculator, year int) (*ForecastFacts, *ForecastSignsFacts, error) {
	if year < 1 || year > 9999 {
		return nil, nil, fmt.Errorf("недопустимый год %d", year)
	}
	// Окно шире года: ретрограды и события на стыке лет не должны рваться.
	winStart := time.Date(year-1, 10, 1, 0, 0, 0, 0, time.UTC)
	winEnd := time.Date(year+1, 3, 1, 0, 0, 0, 0, time.UTC)
	res, err := calc.ComputeCalendarWithOrbs(ctx, winStart, winEnd, time.UTC, nil)
	if err != nil {
		return nil, nil, fmt.Errorf("календарь %d: %w", year, err)
	}
	events := res.Events

	sky, allConfigs, err := forecastComputeSky(calc, year, events)
	if err != nil {
		return nil, nil, err
	}
	now := time.Now().UTC().Format(time.RFC3339)
	used := map[string]bool{}

	yearStart := time.Date(year, 1, 1, 0, 0, 0, 0, time.UTC)
	yearEnd := time.Date(year+1, 1, 1, 0, 0, 0, 0, time.UTC)

	yearEvents := forecastUnitEvents(used, events, yearStart, yearEnd)
	// Конфигурации как факты (для акцента домов); без дублирования yearEvents.
	configFacts := forecastConfigFacts(allConfigs)
	yearAllFacts := append(append([]ForecastFact{}, yearEvents...), configFacts...)
	yearAllFacts = forecastSortFacts(yearAllFacts)

	facts := &ForecastFacts{
		Schema:     forecastFactsSchema,
		Version:    forecastFactsVersion,
		Year:       year,
		ComputedAt: now,
		Sky:        sky,
		General: ForecastUnitFacts{
			Label:          fmt.Sprintf("%d год", year),
			Events:         forecastYearKeyEvents(yearEvents),
			Configurations: allConfigs,
		},
		Months: map[string]ForecastUnitFacts{},
	}

	// Помесячные факты и знаковые факты.
	signs := &ForecastSignsFacts{
		Schema:     forecastFactsSchema,
		Version:    forecastFactsVersion,
		Year:       year,
		ComputedAt: now,
		Signs:      map[string]ForecastSignFacts{},
	}
	for m := 1; m <= 12; m++ {
		mStart := time.Date(year, time.Month(m), 1, 0, 0, 0, 0, time.UTC)
		mEnd := mStart.AddDate(0, 1, 0)
		mKey := strconv.Itoa(m)
		mEvents := forecastUnitEvents(used, events, mStart, mEnd)
		mConfigs := forecastFilterConfigsByWindow(allConfigs, mStart, mEnd)
		facts.Months[mKey] = ForecastUnitFacts{
			Label:          fmt.Sprintf("%s %d", forecastMonthNames[m-1], year),
			Events:         mEvents,
			Configurations: mConfigs,
		}
	}

	// Знаковые юниты.
	for s := 0; s < 12; s++ {
		r := forecastSignRulers[s]
		asc := s
		yf := forecastApplyHousesForSign(yearAllFacts, asc)
		// Rulers на середину года и по месяцам.
		yr := forecastRulersAt(calc, time.Date(year, 7, 1, 12, 0, 0, 0, time.UTC), asc)
		yearUnit := ForecastUnitFacts{
			Label:    fmt.Sprintf("%s — %d год", forecastSignNames[s], year),
			Events:   forecastYearKeyEvents(yf),
			Emphasis: forecastEmphasis(yf, asc, r.Trad, r.Mod),
			Rulers:   yr,
		}
		sf := ForecastSignFacts{
			Sign:        s,
			Name:        forecastSignNames[s],
			Ruler:       r.Trad,
			ModernRuler: r.Mod,
			Jones:       sky.Jones,
			Year:        yearUnit,
			Months:      map[string]ForecastUnitFacts{},
		}
		for m := 1; m <= 12; m++ {
			mStart := time.Date(year, time.Month(m), 1, 0, 0, 0, 0, time.UTC)
			mEnd := mStart.AddDate(0, 1, 0)
			mKey := strconv.Itoa(m)
			mEvents := forecastApplyHousesForSign(facts.Months[mKey].Events, asc)
			mConfigs := forecastFilterConfigsByWindow(allConfigs, mStart, mEnd)
			mForEmphasis := append([]ForecastFact{}, mEvents...)
			mForEmphasis = append(mForEmphasis, forecastApplyHousesForSign(forecastConfigFacts(mConfigs), asc)...)
			sf.Months[mKey] = ForecastUnitFacts{
				Label:    fmt.Sprintf("%s — %s %d", forecastSignNames[s], forecastMonthNames[m-1], year),
				Events:   mEvents,
				Emphasis: forecastEmphasis(mForEmphasis, asc, r.Trad, r.Mod),
				Rulers:   forecastRulersAt(calc, mStart.AddDate(0, 0, 14), asc),
			}
		}
		signs.Signs[strconv.Itoa(s)] = sf
	}
	return facts, signs, nil
}

// forecastYearKeyEvents отбирает ключевые события для годового юнита:
// затмения, станции, ингрессии, новолуния/полнолуния и ретрограды.
func forecastYearKeyEvents(events []ForecastFact) []ForecastFact {
	out := make([]ForecastFact, 0, len(events))
	for _, f := range events {
		switch f.Type {
		case "eclipse_solar", "eclipse_lunar", "station", "ingress", "lunation_new", "lunation_full":
			out = append(out, f)
		}
	}
	return out
}

// forecastFilterConfigsByWindow оставляет конфигурации, пересекающие окно.
func forecastFilterConfigsByWindow(ivs []ForecastConfigInterval, from, to time.Time) []ForecastConfigInterval {
	out := make([]ForecastConfigInterval, 0, 16)
	fromS := from.Format(time.RFC3339)
	toS := to.Format(time.RFC3339)
	for _, iv := range ivs {
		// Пересечение интервалов: iv.From <= to && iv.To >= from.
		if iv.From <= toS && iv.To >= fromS {
			out = append(out, iv)
		}
	}
	return out
}

// forecastConfigFacts превращает интервалы конфигураций в факты для акцента домов.
// Участники переводятся в коды планет; долготы — середины знаков из Signs,
// чтобы forecastApplyHousesForSign посчитал дома.
func forecastConfigFacts(ivs []ForecastConfigInterval) []ForecastFact {
	out := make([]ForecastFact, 0, len(ivs))
	for _, iv := range ivs {
		f := ForecastFact{
			ID:       "config-" + iv.Type + "-" + iv.From + "-" + strings.Join(iv.Planets, "-"),
			Date:     iv.From,
			Type:     "config",
			Apex:     iv.Apex,
			Kind:     iv.Type,
			Sign:     iv.Sign,
			Strength: iv.Strength,
		}
		for i, name := range iv.Planets {
			id, ok := forecastPlanetEnglishToID(name)
			if !ok {
				f.Planets = append(f.Planets, name)
				continue
			}
			f.Planets = append(f.Planets, strconv.Itoa(id))
			if len(iv.Signs) > i && iv.Signs[i] >= 0 && iv.Signs[i] < 12 {
				f.Degrees = append(f.Degrees, iv.Signs[i]*30+15)
			}
		}
		if len(f.Planets) > 0 {
			f.Planet = f.Planets[0]
		}
		if f.Sign == nil && len(iv.Signs) > 0 && iv.Signs[0] >= 0 && iv.Signs[0] < 12 {
			f.Sign = intPtrForecast(iv.Signs[0])
		}
		out = append(out, f)
	}
	return out
}

func forecastSortFacts(facts []ForecastFact) []ForecastFact {
	sort.SliceStable(facts, func(i, j int) bool {
		if facts[i].Date != facts[j].Date {
			return facts[i].Date < facts[j].Date
		}
		return facts[i].ID < facts[j].ID
	})
	return facts
}

// forecastWriteJSON атомарно пишет компактный JSON-файл (уникальный tmp +
// rename): фиксированный path.tmp ломался при параллельной записи.
func forecastWriteJSON(path string, v any) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	data, err := json.Marshal(v)
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, "."+filepath.Base(path)+".tmp-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	_ = tmp.Chmod(0o644)
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmpName, path)
}

// forecastWriteFacts пишет facts.json, манифест знаков и файл каждого знака.
func forecastWriteFacts(facts *ForecastFacts, signs *ForecastSignsFacts) error {
	if err := forecastWriteJSON(forecastFactsPath(facts.Year), facts); err != nil {
		return err
	}
	idx := forecastSignsIndex{
		Schema:     forecastFactsSchema,
		Version:    forecastFactsVersion,
		Year:       facts.Year,
		ComputedAt: facts.ComputedAt,
		Signs:      make([]string, 12),
	}
	for s := 0; s < 12; s++ {
		key := strconv.Itoa(s)
		idx.Signs[s] = key
		sf := signs.Signs[key]
		if err := forecastWriteJSON(forecastSignPath(facts.Year, s), &sf); err != nil {
			return err
		}
	}
	// signs.json — манифест (старое имя файла года).
	return forecastWriteJSON(filepath.Join(forecastYearDir(facts.Year), "signs.json"), idx)
}

// forecastLoadSign читает факты одного знака.
func forecastLoadSign(year, sign int) (*ForecastSignFacts, error) {
	data, err := os.ReadFile(forecastSignPath(year, sign))
	if err != nil {
		return nil, err
	}
	var f ForecastSignFacts
	if err := json.Unmarshal(data, &f); err != nil {
		return nil, err
	}
	return &f, nil
}

// forecastLoadFacts читает facts.json года.
func forecastLoadFacts(year int) (*ForecastFacts, error) {
	data, err := os.ReadFile(forecastFactsPath(year))
	if err != nil {
		return nil, err
	}
	var f ForecastFacts
	if err := json.Unmarshal(data, &f); err != nil {
		return nil, err
	}
	if f.Version != forecastFactsVersion {
		return nil, fmt.Errorf("facts %d: версия %q, нужна %q", year, f.Version, forecastFactsVersion)
	}
	return &f, nil
}

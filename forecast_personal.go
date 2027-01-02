package main

// forecast_personal.go — личный годовой прогноз: факты транзитов к наталу,
// конфигурации и механический резонанс (градусные попадания в натальные
// кластеры). Тексты личного прогноза генерируются отдельно.

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/damirmur/swisseph_build/pkg/astro"
)

const (
	personalFactsVersion = "forecast/personal/v1;se=2.10.03;rules=6"
	personalFactsSchema  = 1
)

// Веса транзитных планет и аспектов для резонанса.
var forecastResonancePlanetWeight = map[int]float64{
	9: 3.0, 8: 3.0, 7: 3.0, 6: 3.0, // Плутон, Нептун, Уран, Сатурн
	5: 2.5,                 // Юпитер
	4: 2.0,                 // Марс
	0: 1.5, 3: 1.5, 2: 1.5, // Солнце, Венера, Меркурий
	1: 0.5, // Луна
}

func forecastAspectWeight(angle float64) float64 {
	switch int(math.Round(angle)) {
	case 0, 180:
		return 1.0
	case 90:
		return 0.9
	case 120:
		return 0.7
	case 60:
		return 0.5
	case 30, 45, 72, 135, 150:
		// Минорные аспекты — если пользователь включил их в настройках.
		return 0.3
	}
	return 0
}

// ForecastResonanceHit — одно попадание транзита в натальную точку.
type ForecastResonanceHit struct {
	Planet  string  `json:"planet"` // код транзитной планеты
	Target  string  `json:"target"` // ключ натальной точки: sun, moon, asc, ...
	Cluster string  `json:"cluster"`
	Aspect  float64 `json:"aspect"` // угол аспекта
	Orb     float64 `json:"orb"`
	Exact   string  `json:"exact"` // RFC3339 UTC
	Score   float64 `json:"score"`
	Moon    bool    `json:"moon,omitempty"`
}

// ForecastResonanceWindow — окно резонанса (склейка попаданий ±5 дней).
type ForecastResonanceWindow struct {
	From   string                 `json:"from"`
	To     string                 `json:"to"`
	Score  float64                `json:"score"`
	Band   string                 `json:"band"`
	Config string                 `json:"config,omitempty"` // гибридная конфигурация
	Hits   []ForecastResonanceHit `json:"hits"`
}

// ForecastResonance — резонанс юнита (года/месяца).
type ForecastResonance struct {
	Score   float64                   `json:"score"` // максимум окна (пик)
	Total   float64                   `json:"total"` // сумма окон
	Band    string                    `json:"band"`
	Windows []ForecastResonanceWindow `json:"windows,omitempty"`
}

// ForecastSemanticResonance — второстепенный смысловой блок (тема/поддержка).
type ForecastSemanticResonance struct {
	Score    int      `json:"score"`
	Band     string   `json:"band"`
	Support  []string `json:"support,omitempty"`
	Conflict []string `json:"conflict,omitempty"`
	Note     string   `json:"note,omitempty"`
}

// PersonalPoint — натальная точка, участвующая в резонансе.
type PersonalPoint struct {
	Key       string  `json:"key"` // sun, moon, ..., asc, dsc, mc, ic
	Planet    string  `json:"planet,omitempty"`
	Name      string  `json:"name"`
	Longitude float64 `json:"longitude"`
	Sign      int     `json:"sign"`
	Degree    float64 `json:"degree"`
	House     int     `json:"house,omitempty"`
	Weight    float64 `json:"weight"`
	Cluster   string  `json:"cluster"`
}

// PersonalCluster — кластер натальных точек (близость ≤8° + конфигурации).
type PersonalCluster struct {
	ID      string   `json:"id"`
	Members []string `json:"members"`
	Weight  float64  `json:"weight"`
	Configs []string `json:"configs,omitempty"`
}

// PersonalPatterns — фигуры натала, транзитные и гибридные конфигурации.
type PersonalPatterns struct {
	Natal   astro.PatternSet         `json:"natal"`
	Transit []astro.Configuration    `json:"transit,omitempty"`
	Hybrid  []ForecastConfigInterval `json:"hybrid,omitempty"`
}

// PersonalUnitFacts — факты года/месяца для личной карты.
type PersonalUnitFacts struct {
	Label           string                      `json:"label,omitempty"`
	Events          []ForecastFact              `json:"events,omitempty"`
	Resonance       ForecastResonance           `json:"resonance"`
	FieldResonance  *PersonalFieldResonance     `json:"field_resonance,omitempty"`
	Semantic        *ForecastSemanticResonance  `json:"semantic,omitempty"`
	TransitPatterns []astro.Configuration       `json:"transit_patterns,omitempty"`
	Background      []PersonalTransitBackground `json:"background,omitempty"`
	SlowPlanets     []PersonalSlowTransit       `json:"slow_transits,omitempty"`
}

// PersonalForecastFacts — полный слой фактов личного прогноза.
type PersonalForecastFacts struct {
	Schema       int                          `json:"schema"`
	Version      string                       `json:"version"`
	Year         int                          `json:"year"`
	ComputedAt   string                       `json:"computed_at"`
	ChartHash    string                       `json:"chart_hash"`
	Hsys         string                       `json:"hsys"`
	Orbs         map[string]float64           `json:"orbs,omitempty"`
	Aspects      []float64                    `json:"aspects,omitempty"`
	PatternOrbs  map[string]float64           `json:"pattern_orbs,omitempty"`
	CalendarOrbs map[string]float64           `json:"calendar_orbs,omitempty"`
	AscSign      int                          `json:"asc_sign"`
	SunSign      int                          `json:"sun_sign"`
	MoonSign     int                          `json:"moon_sign"`
	Points       []PersonalPoint              `json:"points"`
	Clusters     []PersonalCluster            `json:"clusters"`
	Patterns     PersonalPatterns             `json:"patterns"`
	Profile      *ForecastPersonProfile       `json:"profile,omitempty"`
	Field        *PersonalSignField           `json:"field,omitempty"`
	Annual       PersonalUnitFacts            `json:"annual"`
	Months       map[string]PersonalUnitFacts `json:"months"`
}

// ForecastPersonalHash — стабильный хэш параметров карты и настроек орбисов
// для PB-кэша: смена орбисов/аспектов даёт новый ключ.
func forecastPersonalHash(natalTime time.Time, lat, lon float64, hsys string, settingsKey ...string) string {
	s := fmt.Sprintf("%s|%.6f|%.6f|%s", natalTime.UTC().Format("2006-01-02T15:04Z"), lat, lon, strings.ToUpper(hsys))
	if len(settingsKey) > 0 && strings.TrimSpace(settingsKey[0]) != "" {
		s += "|" + settingsKey[0]
	}
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:8])
}

func forecastPlanetEnglishToID(name string) (int, bool) {
	name = strings.TrimSpace(name)
	for k, v := range astro.PlanetDict {
		if strings.EqualFold(v, name) {
			id, err := strconv.Atoi(k)
			if err == nil {
				return id, true
			}
		}
	}
	return 0, false
}

func forecastPointKey(id int) string {
	switch {
	case id == 0:
		return "sun"
	case id == 1:
		return "moon"
	case id >= 2 && id <= 10:
		switch id {
		case 2:
			return "mercury"
		case 3:
			return "venus"
		case 4:
			return "mars"
		case 5:
			return "jupiter"
		case 6:
			return "saturn"
		case 7:
			return "uranus"
		case 8:
			return "neptune"
		case 9:
			return "pluto"
		case 10:
			return "node"
		}
	case id == 12:
		return "lilith"
	}
	return strconv.Itoa(id)
}

func forecastAngleKey(housePoint int) string {
	switch housePoint {
	case 1:
		return "asc"
	case 4:
		return "ic"
	case 7:
		return "dsc"
	case 10:
		return "mc"
	}
	return ""
}

func forecastAngleRuName(key string) string {
	switch key {
	case "asc":
		return "Асцендент"
	case "dsc":
		return "Десцендент"
	case "mc":
		return "Середина неба (MC)"
	case "ic":
		return "IC (основа неба)"
	}
	return key
}

func forecastPointWeight(key string) float64 {
	switch key {
	case "sun", "moon", "asc", "dsc", "mc", "ic":
		return 3.0
	case "node", "lilith":
		return 1.0
	default:
		return 2.0
	}
}

func forecastAngularDist(a, b float64) float64 {
	d := math.Abs(math.Mod(a-b, 360))
	if d > 180 {
		d = 360 - d
	}
	return d
}

// forecastBuildPoints собирает натальные точки: планеты + углы Asc/IC/Dsc/MC.
func forecastBuildPoints(natal *astro.AstroResult) []PersonalPoint {
	out := make([]PersonalPoint, 0, len(natal.Planets)+4)
	// Натальные планеты.
	for _, p := range natal.Planets {
		key := forecastPointKey(p.ID)
		if key == "" {
			continue
		}
		name := forecastPlanetRuByCode(strconv.Itoa(p.ID))
		if p.ID == 10 {
			name = "Узел"
		}
		out = append(out, PersonalPoint{
			Key:       key,
			Planet:    strconv.Itoa(p.ID),
			Name:      name,
			Longitude: p.Longitude,
			Sign:      int(p.Longitude/30) % 12,
			Degree:    p.Longitude - math.Floor(p.Longitude/30)*30,
			Weight:    forecastPointWeight(key),
		})
	}
	// Углы: cusp 1 = Asc, cusp 10 = MC, cusp 7 = Dsc, cusp 4 = IC.
	houseCusp := func(n int) (float64, bool) {
		for _, h := range natal.Houses {
			if h.Number == n {
				return h.Longitude, true
			}
		}
		return 0, false
	}
	for _, x := range []struct {
		hp   int
		key  string
		name string
	}{
		{1, "asc", forecastAngleRuName("asc")},
		{4, "ic", forecastAngleRuName("ic")},
		{7, "dsc", forecastAngleRuName("dsc")},
		{10, "mc", forecastAngleRuName("mc")},
	} {
		if lon, ok := houseCusp(x.hp); ok {
			out = append(out, PersonalPoint{
				Key:       x.key,
				Name:      x.name,
				Longitude: lon,
				Sign:      int(lon/30) % 12,
				Degree:    lon - math.Floor(lon/30)*30,
				Weight:    forecastPointWeight(x.key),
			})
		}
	}
	return out
}

// forecastBuildClusters группирует точки по близости ≤8° и объединяет кластеры
// натальными конфигурациями. Возвращает кластеры и проставляет Cluster у точек.
func forecastBuildClusters(points []PersonalPoint, natalPatterns astro.PatternSet) []PersonalCluster {
	n := len(points)
	parent := make([]int, n)
	for i := range parent {
		parent[i] = i
	}
	var find func(int) int
	find = func(x int) int {
		for parent[x] != x {
			parent[x] = parent[parent[x]]
			x = parent[x]
		}
		return x
	}
	union := func(a, b int) {
		ra, rb := find(a), find(b)
		if ra != rb {
			parent[rb] = ra
		}
	}
	// Близость ≤8° по кругу.
	for i := 0; i < n; i++ {
		for j := i + 1; j < n; j++ {
			if forecastAngularDist(points[i].Longitude, points[j].Longitude) <= 8.0 {
				union(i, j)
			}
		}
	}
	// Собираем кластеры.
	groups := map[int][]int{}
	for i := range points {
		r := find(i)
		groups[r] = append(groups[r], i)
	}
	rootConfigs := map[int]map[string]bool{}
	for r := range groups {
		// Конфигурации, участники которых входят в этот кластер.
		if cm := rootConfigs[r]; cm == nil {
			rootConfigs[r] = map[string]bool{}
		}
	}
	// Пересчёт конфигураций под финальные корни (после всех union близости).
	for _, c := range natalPatterns.Configurations {
		for _, name := range c.Planets {
			if id, ok := forecastPlanetEnglishToID(name); ok {
				key := forecastPointKey(id)
				for i := range points {
					if points[i].Key == key {
						rootConfigs[find(i)][c.Type] = true
						break
					}
				}
			}
		}
	}
	roots := make([]int, 0, len(groups))
	for r := range groups {
		roots = append(roots, r)
	}
	sort.Ints(roots)
	clusters := make([]PersonalCluster, 0, len(roots))
	for ci, r := range roots {
		idxs := groups[r]
		cid := fmt.Sprintf("c%d", ci+1)
		cl := PersonalCluster{ID: cid}
		for _, i := range idxs {
			points[i].Cluster = cid
			cl.Members = append(cl.Members, points[i].Key)
			cl.Weight += points[i].Weight
		}
		for typ := range rootConfigs[r] {
			cl.Configs = append(cl.Configs, typ)
		}
		sort.Strings(cl.Configs)
		sort.Strings(cl.Members)
		clusters = append(clusters, cl)
	}
	return clusters
}

func forecastResonanceBand(score float64) string {
	switch {
	case score >= 120:
		return "peak"
	case score >= 80:
		return "strong"
	case score >= 40:
		return "notable"
	default:
		return "weak"
	}
}

// forecastResonance — расчёт попаданий, окон и их склейка.
func forecastResonance(hits []ForecastResonanceHit, points []PersonalPoint, patterns astro.PatternSet, year int) ForecastResonance {
	// Сначала фильтруем Луну: только в активном окне другой планеты (±2 дня)
	// или на углах.
	var nonMoon []ForecastResonanceHit
	for _, h := range hits {
		if h.Planet != "1" {
			nonMoon = append(nonMoon, h)
		}
	}
	filtered := make([]ForecastResonanceHit, 0, len(hits))
	for _, h := range hits {
		if h.Planet == "1" {
			if h.Target == "asc" || h.Target == "dsc" || h.Target == "mc" || h.Target == "ic" {
				filtered = append(filtered, h)
				continue
			}
			ht, _ := time.Parse(time.RFC3339, h.Exact)
			active := false
			for _, o := range nonMoon {
				ot, _ := time.Parse(time.RFC3339, o.Exact)
				if math.Abs(ht.Sub(ot).Hours()) <= 48 {
					active = true
					break
				}
			}
			if active {
				filtered = append(filtered, h)
			}
			continue
		}
		filtered = append(filtered, h)
	}
	sort.SliceStable(filtered, func(i, j int) bool { return filtered[i].Exact < filtered[j].Exact })

	// Группируем попадания в окна: каждое окно начинается с ещё не занятого
	// попадания и забирает все попадания в пределах ±5 дней от него. Склейка
	// не цепная — иначе частые аспекты Солнца склеили бы весь год в одно окно.
	type group struct {
		hits []ForecastResonanceHit
	}
	var groups []group
	used := make([]bool, len(filtered))
	for i, h := range filtered {
		if used[i] {
			continue
		}
		center, _ := time.Parse(time.RFC3339, h.Exact)
		g := group{hits: []ForecastResonanceHit{h}}
		used[i] = true
		for j := i + 1; j < len(filtered); j++ {
			if used[j] {
				continue
			}
			t, _ := time.Parse(time.RFC3339, filtered[j].Exact)
			if math.Abs(t.Sub(center).Hours()) <= 5*24 {
				g.hits = append(g.hits, filtered[j])
				used[j] = true
			}
		}
		groups = append(groups, g)
	}

	// Конфигурации натала: наборы ключей точек по типу.
	natalConfigKinds := map[string][]string{}
	for _, c := range patterns.Configurations {
		var members []string
		for _, name := range c.Planets {
			if id, ok := forecastPlanetEnglishToID(name); ok {
				members = append(members, forecastPointKey(id))
			}
		}
		if len(members) > 0 {
			natalConfigKinds[c.Type] = append(natalConfigKinds[c.Type], members...)
		}
	}

	yearStart := time.Date(year, 1, 1, 0, 0, 0, 0, time.UTC)
	yearEnd := time.Date(year+1, 1, 1, 0, 0, 0, 0, time.UTC)
	windows := make([]ForecastResonanceWindow, 0, len(groups))
	for _, g := range groups {
		// Группировка по кластерам и усиление несколькими транзитными планетами.
		perCluster := map[string][]ForecastResonanceHit{}
		targetSet := map[string]bool{}
		for _, h := range g.hits {
			perCluster[h.Cluster] = append(perCluster[h.Cluster], h)
			targetSet[h.Target] = true
		}
		score := 0.0
		for _, hs := range perCluster {
			planets := map[string]bool{}
			sum := 0.0
			for _, h := range hs {
				planets[h.Planet] = true
				sum += h.Score
			}
			k := float64(len(planets))
			if k < 1 {
				k = 1
			}
			score += sum * (1 + 0.5*(k-1))
		}
		// Гибридная конфигурация: попадания задевают ≥2 точки одной натальной
		// конфигурации.
		config := ""
		for typ, members := range natalConfigKinds {
			cnt := 0
			seen := map[string]bool{}
			for _, m := range members {
				if targetSet[m] && !seen[m] {
					cnt++
					seen[m] = true
				}
			}
			if cnt >= 2 {
				config = typ
				score *= 1.5 // бонус гибридной конфигурации +0.5
				break
			}
		}
		firstT, _ := time.Parse(time.RFC3339, g.hits[0].Exact)
		lastT, _ := time.Parse(time.RFC3339, g.hits[len(g.hits)-1].Exact)
		from := firstT.Add(-48 * time.Hour)
		to := lastT.Add(48 * time.Hour)
		if from.Before(yearStart) {
			from = yearStart
		}
		if to.After(yearEnd) {
			to = yearEnd
		}
		win := ForecastResonanceWindow{
			From:   from.Format("2006-01-02"),
			To:     to.Format("2006-01-02"),
			Score:  round2(score),
			Band:   forecastResonanceBand(round2(score)),
			Config: config,
			Hits:   append([]ForecastResonanceHit(nil), g.hits...),
		}
		windows = append(windows, win)
	}
	res := ForecastResonance{}
	if len(windows) == 0 {
		res.Band = "weak"
		return res
	}
	sort.SliceStable(windows, func(i, j int) bool {
		if windows[i].Score != windows[j].Score {
			return windows[i].Score > windows[j].Score
		}
		return windows[i].From < windows[j].From
	})
	res.Score = windows[0].Score
	res.Band = windows[0].Band
	res.Total = 0
	for _, w := range windows {
		res.Total += w.Score
	}
	res.Total = round2(res.Total)
	res.Windows = windows
	return res
}

// forecastPersonalResonanceHits — собирает попадания из точных аспектов
// транзит→натал. Порог орбиса берётся из настроек пользователя по углу
// аспекта (или fallback), вес натальной точки влияет только на score.
func forecastPersonalResonanceHits(events []astro.TransitAspectEvent, points []PersonalPoint, clusters []PersonalCluster, transitOrbs map[float64]float64) []ForecastResonanceHit {
	pointByKey := map[string]PersonalPoint{}
	for _, p := range points {
		pointByKey[p.Key] = p
	}
	out := make([]ForecastResonanceHit, 0, len(events))
	for _, ev := range events {
		if ev.Kind != "exact" {
			continue
		}
		// Цель: натальная планета или угол (начало дома 1/4/7/10).
		key := ""
		if h, ok := astro.IsHousePointID(ev.NatalID); ok {
			key = forecastAngleKey(h)
		} else {
			key = forecastPointKey(ev.NatalID)
		}
		pt, ok := pointByKey[key]
		if !ok {
			continue
		}
		maxOrb := forecastOrbForAngle(transitOrbs, ev.Angle, 1.0)
		if maxOrb <= 0 || ev.Orb > maxOrb {
			continue
		}
		pw := forecastResonancePlanetWeight[ev.TransitID]
		aw := forecastAspectWeight(ev.Angle)
		if pw == 0 || aw == 0 {
			continue
		}
		score := pw * aw * (1 - ev.Orb/maxOrb) * pt.Weight
		score = round2(score)
		out = append(out, ForecastResonanceHit{
			Planet:  strconv.Itoa(ev.TransitID),
			Target:  key,
			Cluster: pt.Cluster,
			Aspect:  ev.Angle,
			Orb:     round2(ev.Orb),
			Exact:   forecastRFC3339(ev.Date),
			Score:   score,
			Moon:    ev.TransitID == 1,
		})
	}
	return out
}

// forecastHouseOfLon — номер дома натала для долготы (1..12).
func forecastHouseOfLon(lon float64, cusps []float64) int {
	return astro.HouseOfLongitude(lon, cusps)
}

// forecastTransitHouseIngresses — смена дома транзитной планетой по дневным
// срезам (события «планета вошла в дом N»).
func forecastTransitHouseIngresses(series astro.TransitSeriesData, year int) []ForecastFact {
	type state struct {
		house int
		lon   float64
	}
	prev := map[int]state{}
	dates := series.Date
	if len(dates) == 0 {
		return nil
	}
	// Планеты в серии отсортированы по коду для детерминизма.
	ids := make([]int, 0, len(series.Planets))
	for k := range series.Planets {
		if id, err := strconv.Atoi(k); err == nil {
			ids = append(ids, id)
		}
	}
	sort.Ints(ids)
	out := []ForecastFact{}
	yearStart := time.Date(year, 1, 1, 0, 0, 0, 0, time.UTC)
	yearEnd := time.Date(year+1, 1, 1, 0, 0, 0, 0, time.UTC)
	for _, id := range ids {
		// Входы в дома быстрых планет (Солнце, Луна, Меркурий, Венера) дают
		// десятки шумных событий в год; для прогноза важны Марс и медленные.
		if id < 4 || id > 9 {
			continue
		}
		key := strconv.Itoa(id)
		rows := series.Planets[key]
		for i, pt := range rows {
			if i >= len(dates) {
				break
			}
			t, err := time.Parse(time.RFC3339, dates[i])
			if err != nil {
				continue
			}
			if i == 0 {
				prev[id] = state{house: pt.House, lon: pt.Longitude}
				continue
			}
			p := prev[id]
			if pt.House != p.house && pt.House >= 1 && pt.House <= 12 && !t.Before(yearStart) && t.Before(yearEnd) {
				sign := int(pt.Longitude/30) % 12
				out = append(out, ForecastFact{
					ID:      fmt.Sprintf("house-%d-%s-%s", pt.House, key, t.Format("20060102")),
					Date:    t.Format(time.RFC3339),
					Type:    "house_ingress",
					Planet:  key,
					Sign:    intPtrForecast(sign),
					House:   pt.House,
					Degrees: []int{int(pt.Longitude)},
				})
			}
			prev[id] = state{house: pt.House, lon: pt.Longitude}
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Date < out[j].Date })
	return out
}

// forecastPersonalCalendarEvents — ключевые события года (из общих фактов) с
// домами натальной карты (транзитное положение в домах).
func forecastPersonalCalendarEvents(facts *ForecastFacts, cusps []float64) []ForecastFact {
	if facts == nil {
		return nil
	}
	out := make([]ForecastFact, 0, len(facts.General.Events))
	for _, f := range facts.General.Events {
		nf := f
		if len(f.Degrees) > 0 {
			house := forecastHouseOfLon(float64(f.Degrees[0]), cusps)
			nf.House = house
			if len(f.Planets) > 1 {
				nd := make([]int, len(f.Planets))
				for i := range f.Planets {
					lon := 0.0
					if len(f.Degrees) > i {
						lon = float64(f.Degrees[i])
					}
					nd[i] = forecastHouseOfLon(lon, cusps)
				}
				nf.Houses = nd
			}
		}
		out = append(out, nf)
	}
	return out
}

// forecastPersonalMonthEvents — факты месяца: календарные события месяца,
// входы транзитов в дома, резонансные окна месяца.
func forecastPersonalMonthEvents(all []ForecastFact, from, to time.Time) []ForecastFact {
	out := make([]ForecastFact, 0, 32)
	for _, f := range all {
		t, err := time.Parse(time.RFC3339, f.Date)
		if err != nil {
			continue
		}
		if t.Before(from) || !t.Before(to) {
			continue
		}
		out = append(out, f)
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Date < out[j].Date })
	return out
}

// forecastComputePersonalFacts — главная функция личного слоя фактов.
// opts — орбисы/аспекты из настроек пользователя; без них действуют дефолты
// astro.orbs.transit (1° мажорные).
func forecastComputePersonalFacts(ctx context.Context, calc *astro.Calculator, natalTime time.Time, lat, lon float64, hsys string, year int, optsIn ...forecastPersonalOptions) (*PersonalForecastFacts, error) {
	opts := forecastResolvePersonalOptions(optsIn)
	if hsys == "" {
		hsys = "P"
	}
	natal, err := calc.ComputeNatal(ctx, natalTime, lat, lon, hsys)
	if err != nil {
		return nil, fmt.Errorf("натальная карта: %w", err)
	}
	cusps := make([]float64, 0, 12)
	for _, h := range natal.Houses {
		cusps = append(cusps, h.Longitude)
	}
	// Натальные конфигурации и Jones (только планеты 0..9).
	natalBodyPoints := make([]astro.PlanetPoint, 0, 10)
	for _, p := range natal.Planets {
		if p.ID <= 9 {
			natalBodyPoints = append(natalBodyPoints, astro.PlanetPoint{ID: p.ID, Longitude: p.Longitude, Speed: p.Speed})
		}
	}
	natalPatterns := astro.DetectPatternsWithOrbs(natalBodyPoints, opts.PatternOrbs)

	points := forecastBuildPoints(natal)
	clusters := forecastBuildClusters(points, natalPatterns)
	sunSign, moonSign := -1, -1
	for _, p := range points {
		if p.Key == "sun" {
			sunSign = p.Sign
		}
		if p.Key == "moon" {
			moonSign = p.Sign
		}
	}

	// Натальные дома для точек (для отображения).
	for i := range points {
		if points[i].Key == "asc" {
			points[i].House = 1
		} else if points[i].Key == "dsc" {
			points[i].House = 7
		} else if points[i].Key == "mc" {
			points[i].House = 10
		} else if points[i].Key == "ic" {
			points[i].House = 4
		} else if h := forecastHouseOfLon(points[i].Longitude, cusps); h > 0 {
			points[i].House = h
		}
	}

	// Транзиты: дневные срезы с домами натала + точные аспекты к наталу.
	start := time.Date(year, 1, 1, 0, 0, 0, 0, time.UTC)
	end := time.Date(year, 12, 31, 23, 0, 0, 0, time.UTC)
	transitIDs := []int{0, 1, 2, 3, 4, 5, 6, 7, 8, 9}
	fallbackOrb := opts.MaxOrb
	if fallbackOrb <= 0 {
		fallbackOrb = 1.0
	}
	period, err := calc.ComputeNatalPeriodWithOrbs(ctx, natalTime, lat, lon, hsys, start, end, 24,
		transitIDs, fallbackOrb, opts.AspectAngles, opts.TransitOrbs, []int{1, 4, 7, 10}, time.UTC)
	if err != nil {
		return nil, fmt.Errorf("транзиты к наталу: %w", err)
	}
	hits := forecastPersonalResonanceHits(period.Aspects, points, clusters, opts.TransitOrbs)
	yearRes := forecastResonance(hits, points, natalPatterns, year)
	allWins := yearRes.Windows
	yearResDisplay := yearRes
	if len(yearResDisplay.Windows) > 12 {
		yearResDisplay.Windows = append([]ForecastResonanceWindow(nil), yearResDisplay.Windows[:12]...)
	} else {
		yearResDisplay.Windows = append([]ForecastResonanceWindow(nil), yearResDisplay.Windows...)
	}
	yearResDisplay.Windows = forecastSortResonanceWindows(yearResDisplay.Windows)

	// Факты календаря года с домами натала. При дефолтных calendar-орбисах
	// берём общие facts.json; при пользовательских (нестандартных) орбисах
	// считаем факты года в памяти с этими орбисами, не записывая в общий файл.
	// Поле знака натального Солнца (река) — из signs/<s>.json или из тех же
	// фактов в памяти; без него личный прогноз работает как раньше.
	var general *ForecastFacts
	var signFacts *ForecastSignFacts
	customCalendar := len(opts.CalendarOrbs) > 0 && !orbsAreCalendarDefault(opts.CalendarOrbs)
	if !customCalendar {
		if gf, err := forecastLoadFacts(year); err == nil {
			general = gf
			if sf, err := forecastLoadSign(year, sunSign); err == nil {
				signFacts = sf
			}
		} else if gf, signs, e := forecastComputeFacts(ctx, calc, year); e == nil {
			general = gf
			signFacts = forecastPickSignFacts(signs, sunSign)
		}
		if signFacts == nil && sunSign >= 0 && sunSign < 12 {
			if sf, err := forecastLoadSign(year, sunSign); err == nil {
				signFacts = sf
			} else if _, signs, e := forecastComputeFacts(ctx, calc, year); e == nil {
				signFacts = forecastPickSignFacts(signs, sunSign)
			}
		}
	} else if gf, signs, e := forecastComputeFactsWithOrbs(ctx, calc, year, opts.CalendarOrbs); e == nil {
		general = gf
		signFacts = forecastPickSignFacts(signs, sunSign)
	}
	field := forecastBuildSignField(signFacts, sunSign)
	var calEvents []ForecastFact
	if general != nil {
		calEvents = forecastPersonalCalendarEvents(general, cusps)
	}
	houseIngresses := forecastTransitHouseIngresses(period.Transits, year)
	allEvents := append(calEvents, houseIngresses...)
	sort.SliceStable(allEvents, func(i, j int) bool { return allEvents[i].Date < allEvents[j].Date })

	// Фоновый слой: медленные транзиты к наталу и положения медленных планет.
	bgDates, bgOrbs := forecastPersonalBackgroundSeries(period.Transits, points, opts.AspectAngles)
	bgPeaks := forecastPersonalBackgroundPeaks(period.Aspects, points, opts.TransitOrbs, opts.AspectAngles)
	bgPeaks = forecastPersonalBackgroundPeaksFromSeries(bgDates, bgOrbs, points, opts.TransitOrbs, opts.AspectAngles, bgPeaks)
	yearStart := time.Date(year, 1, 1, 0, 0, 0, 0, time.UTC)
	yearEnd := time.Date(year+1, 1, 1, 0, 0, 0, 0, time.UTC)

	// Месяцы: события, резонансные окна, транзитные конфигурации (из общих facts).
	months := map[string]PersonalUnitFacts{}
	monthBound := func(m int) (time.Time, time.Time) {
		return time.Date(year, time.Month(m), 1, 0, 0, 0, 0, time.UTC), time.Date(year, time.Month(m+1), 1, 0, 0, 0, 0, time.UTC)
	}
	for m := 1; m <= 12; m++ {
		ms, me := monthBound(m)
		mevents := forecastPersonalMonthEvents(allEvents, ms, me)
		// Месячный резонанс: окна, пересекающие месяц (по From/To).
		var mw []ForecastResonanceWindow
		for _, w := range allWins {
			if w.From < me.Format("2006-01-02") && w.To >= ms.Format("2006-01-02") {
				mw = append(mw, w)
			}
		}
		var tres []astro.Configuration
		if general != nil {
			tres = transitConfigsForMonth(general, m)
		}
		mwAll := append([]ForecastResonanceWindow(nil), mw...)
		mr := ForecastResonance{}
		if len(mw) > 0 {
			sort.SliceStable(mw, func(i, j int) bool {
				if mw[i].Score != mw[j].Score {
					return mw[i].Score > mw[j].Score
				}
				return mw[i].From < mw[j].From
			})
			mr.Score = mw[0].Score
			mr.Band = mw[0].Band
			for _, w := range mw {
				mr.Total += w.Score
			}
			mr.Total = round2(mr.Total)
			if len(mw) > 8 {
				mw = mw[:8]
			}
			mr.Windows = forecastSortResonanceWindows(mw)
		} else {
			mr.Band = "weak"
		}
		monthFieldRes := forecastFieldResonance(forecastFieldUnitForMonth(field, m), forecastPersonalHitsHouseVector(mwAll, points))
		months[strconv.Itoa(m)] = PersonalUnitFacts{
			Label:           fmt.Sprintf("%s %d", forecastMonthNames[m-1], year),
			Events:          mevents,
			Resonance:       mr,
			FieldResonance:  monthFieldRes,
			TransitPatterns: tres,
			Background:      forecastPersonalBackgroundForUnit(bgDates, bgOrbs, bgPeaks, points, opts.TransitOrbs, opts.AspectAngles, ms, me, forecastBackgroundMonthLimit),
			SlowPlanets:     forecastSlowTransitPositions(period.Transits, ms, me),
		}
	}

	// Годовые события: все календарные + house ingress (для промпта/UI).
	yearFieldRes := forecastFieldResonance(forecastFieldUnitForMonth(field, 0), forecastPersonalHitsHouseVector(yearRes.Windows, points))
	yearUnit := PersonalUnitFacts{
		Label:           fmt.Sprintf("%d год", year),
		Events:          allEvents,
		Resonance:       yearResDisplay,
		FieldResonance:  yearFieldRes,
		TransitPatterns: transitConfigsForYear(general),
		Background:      forecastPersonalBackgroundForUnit(bgDates, bgOrbs, bgPeaks, points, opts.TransitOrbs, opts.AspectAngles, yearStart, yearEnd, forecastBackgroundYearLimit),
		SlowPlanets:     forecastSlowTransitPositions(period.Transits, yearStart, yearEnd),
	}

	ascSign := -1
	for _, p := range points {
		if p.Key == "asc" {
			ascSign = p.Sign
		}
	}

	profile := opts.Profile
	if profile == nil {
		profile = forecastBuildProfile(natalTime.Format("2006-01-02"), year, "", "")
	}
	return &PersonalForecastFacts{
		Schema:       personalFactsSchema,
		Profile:      profile,
		Version:      personalFactsVersion,
		Year:         year,
		ComputedAt:   time.Now().UTC().Format(time.RFC3339),
		ChartHash:    forecastPersonalHash(natalTime, lat, lon, hsys, forecastPersonalOrbsKey(opts)),
		Hsys:         hsys,
		Orbs:         forecastOrbsMapJSON(opts.TransitOrbs),
		Aspects:      append([]float64(nil), opts.AspectAngles...),
		PatternOrbs:  forecastOrbsMapJSON(opts.PatternOrbs),
		CalendarOrbs: forecastOrbsMapJSON(opts.CalendarOrbs),
		AscSign:      ascSign,
		SunSign:      sunSign,
		MoonSign:     moonSign,
		Points:       points,
		Clusters:     clusters,
		Patterns: PersonalPatterns{
			Natal:  natalPatterns,
			Hybrid: hybridConfigs(yearRes, points),
		},
		Field:  field,
		Annual: yearUnit,
		Months: months,
	}, nil
}

// hybridConfigs — гибридные конфигурации из окон резонанса.
func hybridConfigs(res ForecastResonance, points []PersonalPoint) []ForecastConfigInterval {
	out := []ForecastConfigInterval{}
	for _, w := range res.Windows {
		if w.Config == "" {
			continue
		}
		names := []string{}
		for _, h := range w.Hits {
			names = append(names, h.Target)
		}
		out = append(out, ForecastConfigInterval{
			Type:     w.Config,
			Planets:  names,
			Strength: 1,
			From:     w.From,
			To:       w.To,
		})
	}
	return out
}

// transitConfigsForMonth/Year — транзитные конфигурации неба из общих фактов
// (для личного слоя: те же снимки, но без привязки к домам натала).
func transitConfigsForMonth(f *ForecastFacts, m int) []astro.Configuration {
	// В общих фактах конфигурации хранятся интервалами; для личного слоя
	// достаточно отметить, какие типы активны в месяце.
	if f == nil {
		return nil
	}
	key := strconv.Itoa(m)
	ivs := f.Months[key].Configurations
	return configsFromIntervals(ivs)
}

func transitConfigsForYear(f *ForecastFacts) []astro.Configuration {
	if f == nil {
		return nil
	}
	return configsFromIntervals(f.General.Configurations)
}

func configsFromIntervals(ivs []ForecastConfigInterval) []astro.Configuration {
	out := make([]astro.Configuration, 0, len(ivs))
	for _, iv := range ivs {
		out = append(out, astro.Configuration{
			Type:     iv.Type,
			Planets:  append([]string(nil), iv.Planets...),
			Apex:     iv.Apex,
			Strength: iv.Strength,
		})
	}
	return out
}

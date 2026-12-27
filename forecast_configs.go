package main

// forecast_configs.go — аспектные конфигурации и именные аспекты годового
// прогноза: ежедневные интервалы, пик, продление через границы года,
// активация Луной и локальный набор конфигураций по справочнику
// «Образные названия аспектов и конфигураций»: большой тригон, бисекстиль
// (малый тригон), колыбель, парус (кайт), звезда Давида (большой секстиль),
// тау-квадрат, большой крест, секира, йод, бумеранг, мистический
// прямоугольник, дротик. Повозка в справочнике нестабильна (дублирует
// крест/прямоугольник), крылья и парус кармический не имеют общепринятого
// состава. Именные аспекты — таблица 2 справочника.

import (
	"math"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/damirmur/swisseph_build/pkg/astro"
)

const (
	forecastConfigTypeMinorTrine      = "minor_trine"
	forecastConfigTypeCradle          = "cradle"
	forecastConfigTypeGrandSextile    = "grand_sextile"
	forecastConfigTypeThorHammer      = "thor_hammer"
	forecastConfigTypeBoomerang       = "boomerang"
	forecastConfigTypeMysticRectangle = "mystic_rectangle"
	forecastConfigTypeDart            = "dart"
	forecastConfigExtendYears         = 8
	forecastSesquiquadrateOrb         = 3.0
	forecastSemisextileOrb            = 2.0
)

type forecastLocalAspect struct {
	Name     string
	Strength float64
}

type forecastAspectDef struct {
	Name       string
	Angle, Orb float64
}

func forecastAngleDiff(a, b float64) float64 {
	d := math.Abs(a - b)
	d = math.Mod(d, 360)
	if d > 180 {
		d = 360 - d
	}
	return d
}

func forecastAspectDefs() []forecastAspectDef {
	orbs := map[string]float64{}
	for _, a := range astro.DefaultPatternConfig().AspectOrbs {
		orbs[a.Name] = a.Orb
	}
	get := func(name string, def float64) float64 {
		if v, ok := orbs[name]; ok && v > 0 {
			return v
		}
		return def
	}
	return []forecastAspectDef{
		{"Conjunction", 0, get("Conjunction", 6)},
		{"Sextile", 60, get("Sextile", 4)},
		{"Square", 90, get("Square", 5)},
		{"Trine", 120, get("Trine", 6)},
		{"Quincunx", 150, get("Quincunx", 3)},
		{"Opposition", 180, get("Opposition", 4)},
		{"Sesquiquadrate", 135, forecastSesquiquadrateOrb},
		{"Semisextile", 30, forecastSemisextileOrb},
	}
}

func forecastLocalAspects(positions []astro.PlanetPoint) (map[int]float64, []int, map[[2]int]forecastLocalAspect) {
	lon := map[int]float64{}
	for _, p := range positions {
		if p.ID < 0 || p.ID > 9 {
			continue
		}
		if _, ok := lon[p.ID]; ok {
			continue
		}
		v := math.Mod(p.Longitude, 360)
		if v < 0 {
			v += 360
		}
		lon[p.ID] = v
	}
	ids := make([]int, 0, len(lon))
	for id := range lon {
		ids = append(ids, id)
	}
	sort.Ints(ids)
	defs := forecastAspectDefs()
	edges := map[[2]int]forecastLocalAspect{}
	for i := 0; i < len(ids); i++ {
		for j := i + 1; j < len(ids); j++ {
			a, b := ids[i], ids[j]
			diff := forecastAngleDiff(lon[a], lon[b])
			for _, d := range defs {
				ex := math.Abs(diff - d.Angle)
				if ex > d.Orb {
					continue
				}
				st := 1.0
				if d.Orb > 0 {
					st = 1 - ex/d.Orb
				}
				edges[[2]int{a, b}] = forecastLocalAspect{Name: d.Name, Strength: st}
				break
			}
		}
	}
	return lon, ids, edges
}

func forecastEdge(edges map[[2]int]forecastLocalAspect, a, b int, names ...string) (float64, bool) {
	if a > b {
		a, b = b, a
	}
	e, ok := edges[[2]int{a, b}]
	if !ok {
		return 0, false
	}
	for _, name := range names {
		if e.Name == name {
			return e.Strength, true
		}
	}
	return 0, false
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}

func forecastMinStrength(vals ...float64) float64 {
	m := 1.0
	for i, v := range vals {
		if i == 0 || v < m {
			m = v
		}
	}
	return m
}

func forecastPlanetNames(ids []int) []string {
	cp := append([]int(nil), ids...)
	sort.Ints(cp)
	out := make([]string, len(cp))
	for i, id := range cp {
		out[i] = astro.PlanetDict[strconv.Itoa(id)]
	}
	return out
}

func forecastPutConfig(dst *[]astro.Configuration, seen map[string]int, c astro.Configuration) {
	key := forecastConfigKey(c)
	if idx, ok := seen[key]; ok {
		if c.Strength > (*dst)[idx].Strength {
			(*dst)[idx] = c
		}
		return
	}
	seen[key] = len(*dst)
	*dst = append(*dst, c)
}

func forecastMinorTrinesFrom(ids []int, edges map[[2]int]forecastLocalAspect) []astro.Configuration {
	seen := map[string]int{}
	var out []astro.Configuration
	for i := 0; i < len(ids); i++ {
		for j := i + 1; j < len(ids); j++ {
			sT, okT := forecastEdge(edges, ids[i], ids[j], "Trine")
			if !okT {
				continue
			}
			for _, c := range ids {
				if c == ids[i] || c == ids[j] {
					continue
				}
				s1, ok1 := forecastEdge(edges, c, ids[i], "Sextile")
				s2, ok2 := forecastEdge(edges, c, ids[j], "Sextile")
				if !ok1 || !ok2 {
					continue
				}
				forecastPutConfig(&out, seen, astro.Configuration{
					Type:     forecastConfigTypeMinorTrine,
					Planets:  forecastPlanetNames([]int{ids[i], ids[j], c}),
					Apex:     astro.PlanetDict[strconv.Itoa(c)],
					Strength: forecastMinStrength(sT, s1, s2),
				})
			}
		}
	}
	return out
}

// forecastMinorTrines — малые тригоны по локальным рёбрам (для тестов).
func forecastMinorTrines(positions []astro.PlanetPoint) []astro.Configuration {
	_, ids, edges := forecastLocalAspects(positions)
	return forecastMinorTrinesFrom(ids, edges)
}

func forecastPermute4(q [4]int, fn func([4]int)) {
	var rec func(int)
	rec = func(k int) {
		if k == 4 {
			fn(q)
			return
		}
		for i := k; i < 4; i++ {
			q[k], q[i] = q[i], q[k]
			rec(k + 1)
			q[k], q[i] = q[i], q[k]
		}
	}
	rec(0)
}

func forecastLocalConfigs(lon map[int]float64, ids []int, edges map[[2]int]forecastLocalAspect) []astro.Configuration {
	seen := map[string]int{}
	var out []astro.Configuration
	for _, c := range forecastMinorTrinesFrom(ids, edges) {
		forecastPutConfig(&out, seen, c)
	}
	// Колыбель, мистический прямоугольник, бумеранг — 4 планеты.
	for ai := 0; ai < len(ids); ai++ {
		for bi := ai + 1; bi < len(ids); bi++ {
			for ci := bi + 1; ci < len(ids); ci++ {
				for di := ci + 1; di < len(ids); di++ {
					q := []int{ids[ai], ids[bi], ids[ci], ids[di]}
					var cradleBest, mysticBest float64 = -1, -1
					forecastPermute4([4]int{q[0], q[1], q[2], q[3]}, func(o [4]int) {
						if s1, ok1 := forecastEdge(edges, o[0], o[1], "Sextile"); ok1 {
							if s2, ok2 := forecastEdge(edges, o[1], o[2], "Sextile"); ok2 {
								if s3, ok3 := forecastEdge(edges, o[2], o[3], "Sextile"); ok3 {
									if t1, ok4 := forecastEdge(edges, o[0], o[2], "Trine"); ok4 {
										if t2, ok5 := forecastEdge(edges, o[1], o[3], "Trine"); ok5 {
											if op, ok6 := forecastEdge(edges, o[0], o[3], "Opposition"); ok6 {
												st := forecastMinStrength(s1, s2, s3, t1, t2, op)
												if st > cradleBest {
													cradleBest = st
												}
											}
										}
									}
								}
							}
						}
						if op1, ok1 := forecastEdge(edges, o[0], o[2], "Opposition"); ok1 {
							if op2, ok2 := forecastEdge(edges, o[1], o[3], "Opposition"); ok2 {
								if s1, ok3 := forecastEdge(edges, o[0], o[1], "Sextile"); ok3 {
									if s2, ok4 := forecastEdge(edges, o[2], o[3], "Sextile"); ok4 {
										if t1, ok5 := forecastEdge(edges, o[1], o[2], "Trine"); ok5 {
											if t2, ok6 := forecastEdge(edges, o[3], o[0], "Trine"); ok6 {
												st := forecastMinStrength(s1, s2, t1, t2, op1, op2)
												if st > mysticBest {
													mysticBest = st
												}
											}
										}
									}
								}
							}
						}
					})
					if cradleBest >= 0 {
						forecastPutConfig(&out, seen, astro.Configuration{
							Type: forecastConfigTypeCradle, Planets: forecastPlanetNames(q), Strength: cradleBest,
						})
					}
					if mysticBest >= 0 {
						forecastPutConfig(&out, seen, astro.Configuration{
							Type: forecastConfigTypeMysticRectangle, Planets: forecastPlanetNames(q), Strength: mysticBest,
						})
					}
					for apexIdx := 0; apexIdx < 4; apexIdx++ {
						apex := q[apexIdx]
						var rest []int
						for i, x := range q {
							if i != apexIdx {
								rest = append(rest, x)
							}
						}
						for k := 0; k < 3; k++ {
							opp := rest[k]
							b1, b2 := rest[(k+1)%3], rest[(k+2)%3]
							sOpp, okOpp := forecastEdge(edges, apex, opp, "Opposition")
							if !okOpp {
								continue
							}
							s1, ok1 := forecastEdge(edges, apex, b1, "Quincunx")
							s2, ok2 := forecastEdge(edges, apex, b2, "Quincunx")
							s3, ok3 := forecastEdge(edges, b1, b2, "Sextile")
							if ok1 && ok2 && ok3 {
								forecastPutConfig(&out, seen, astro.Configuration{
									Type:     forecastConfigTypeBoomerang,
									Planets:  forecastPlanetNames(q),
									Apex:     astro.PlanetDict[strconv.Itoa(apex)],
									Strength: forecastMinStrength(sOpp, s1, s2, s3),
								})
							}
						}
					}
				}
			}
		}
	}
	// Секира: квадратура в основании + два полутораквадрата (135°) к вершине.
	for ai := 0; ai < len(ids); ai++ {
		for bi := ai + 1; bi < len(ids); bi++ {
			for ci := bi + 1; ci < len(ids); ci++ {
				q := [3]int{ids[ai], ids[bi], ids[ci]}
				for apexIdx := 0; apexIdx < 3; apexIdx++ {
					apex := q[apexIdx]
					b1, b2 := q[(apexIdx+1)%3], q[(apexIdx+2)%3]
					sSq, okSq := forecastEdge(edges, b1, b2, "Square")
					if !okSq {
						continue
					}
					s1, ok1 := forecastEdge(edges, apex, b1, "Sesquiquadrate")
					s2, ok2 := forecastEdge(edges, apex, b2, "Sesquiquadrate")
					if !ok1 || !ok2 {
						continue
					}
					forecastPutConfig(&out, seen, astro.Configuration{
						Type:     forecastConfigTypeThorHammer,
						Planets:  forecastPlanetNames(q[:]),
						Apex:     astro.PlanetDict[strconv.Itoa(apex)],
						Strength: forecastMinStrength(sSq, s1, s2),
					})
				}
			}
		}
	}
	// Звезда Давида (большой секстиль): 6 планет с шагом 60°.
	if len(ids) >= 6 {
		for a := 0; a < len(ids); a++ {
			for b := a + 1; b < len(ids); b++ {
				for c := b + 1; c < len(ids); c++ {
					for d := c + 1; d < len(ids); d++ {
						for e := d + 1; e < len(ids); e++ {
							for f := e + 1; f < len(ids); f++ {
								q := []int{ids[a], ids[b], ids[c], ids[d], ids[e], ids[f]}
								sort.Slice(q, func(i, j int) bool { return lon[q[i]] < lon[q[j]] })
								ok := true
								st := 1.0
								for i := 0; i < 6 && ok; i++ {
									s, yes := forecastEdge(edges, q[i], q[(i+1)%6], "Sextile")
									if !yes {
										ok = false
										break
									}
									st = forecastMinStrength(st, s)
								}
								for i := 0; i < 3 && ok; i++ {
									s, yes := forecastEdge(edges, q[i], q[i+3], "Opposition")
									if !yes {
										ok = false
										break
									}
									st = forecastMinStrength(st, s)
								}
								if ok {
									forecastPutConfig(&out, seen, astro.Configuration{
										Type: forecastConfigTypeGrandSextile, Planets: forecastPlanetNames(q), Strength: st,
									})
								}
							}
						}
					}
				}
			}
		}
	}
	// Дротик: малый тригон + планета в двух полусекстилях (30°). Квинконсный
	// вариант по справочнику всегда совпадает с йодом на трёх из четырёх
	// планет — не дублируем его как отдельную фигуру.
	for i := 0; i < len(ids); i++ {
		for j := i + 1; j < len(ids); j++ {
			sT, okT := forecastEdge(edges, ids[i], ids[j], "Trine")
			if !okT {
				continue
			}
			for _, c := range ids {
				if c == ids[i] || c == ids[j] {
					continue
				}
				s1, ok1 := forecastEdge(edges, c, ids[i], "Sextile")
				s2, ok2 := forecastEdge(edges, c, ids[j], "Sextile")
				if !ok1 || !ok2 {
					continue
				}
				for _, d := range ids {
					if d == ids[i] || d == ids[j] || d == c {
						continue
					}
					var semi []float64
					for _, x := range []int{ids[i], ids[j], c} {
						if s, ok := forecastEdge(edges, d, x, "Semisextile"); ok {
							semi = append(semi, s)
						}
					}
					if len(semi) < 2 {
						continue
					}
					sort.Sort(sort.Reverse(sort.Float64Slice(semi)))
					forecastPutConfig(&out, seen, astro.Configuration{
						Type:     forecastConfigTypeDart,
						Planets:  forecastPlanetNames([]int{ids[i], ids[j], c, d}),
						Strength: forecastMinStrength(sT, s1, s2, semi[0], semi[1]),
					})
				}
			}
		}
	}
	return out
}

func forecastConfigMoonTriggered(c astro.Configuration, moonTargets map[int]bool) bool {
	for _, name := range c.Planets {
		id, ok := forecastPlanetEnglishToID(name)
		if !ok {
			continue
		}
		if id == 1 || moonTargets[id] {
			return true
		}
	}
	return false
}

func forecastDetectNamedAspects(edges map[[2]int]forecastLocalAspect) []ForecastNamedAspect {
	out := make([]ForecastNamedAspect, 0, len(forecastNamedAspectDefs))
	for _, def := range forecastNamedAspectDefs {
		a, ok1 := forecastPlanetEnglishToID(def.A)
		b, ok2 := forecastPlanetEnglishToID(def.B)
		if !ok1 || !ok2 {
			continue
		}
		s, ok := forecastEdge(edges, a, b, "Conjunction", "Sextile", "Square", "Trine", "Opposition")
		if !ok {
			continue
		}
		out = append(out, ForecastNamedAspect{
			Pair: []string{def.A, def.B}, Aspect: strings.ToLower(edges[[2]int{minInt(a, b), maxInt(a, b)}].Name),
			Strength: s,
		})
	}
	return out
}

func forecastDetectDay(positions []astro.PlanetPoint) ([]astro.Configuration, []ForecastNamedAspect, map[int]bool) {
	cfg := astro.DefaultPatternConfig()
	cfg.MaxConfigurations = 0
	set := astro.DetectPatternsWith(positions, cfg)
	lon, ids, edges := forecastLocalAspects(positions)
	out := append([]astro.Configuration(nil), set.Configurations...)
	seen := map[string]int{}
	for i, c := range out {
		seen[forecastConfigKey(c)] = i
	}
	for _, c := range forecastLocalConfigs(lon, ids, edges) {
		forecastPutConfig(&out, seen, c)
	}
	moonTargets := map[int]bool{}
	for _, id := range ids {
		if id == 1 {
			continue
		}
		if _, ok := forecastEdge(edges, 1, id, "Conjunction", "Sextile", "Square", "Trine", "Opposition"); ok {
			moonTargets[id] = true
		}
	}
	return out, forecastDetectNamedAspects(edges), moonTargets
}

func forecastConfigSigns(c astro.Configuration, posByID map[int]astro.PlanetPoint) []int {
	out := make([]int, len(c.Planets))
	for i, name := range c.Planets {
		out[i] = -1
		if id, ok := forecastPlanetEnglishToID(name); ok {
			if p, ok := posByID[id]; ok {
				out[i] = int(p.Longitude/30) % 12
			}
		}
	}
	return out
}

func forecastConfigIntervalKey(iv ForecastConfigInterval) string {
	ps := append([]string(nil), iv.Planets...)
	sort.Strings(ps)
	return iv.Type + "|" + strings.Join(ps, ",") + "|" + iv.Apex
}

// forecastExtendSkyIntervals продлевает конфигурации и именные аспекты,
// активные на 1 января или 31 декабря, до их реальных границ (±8 лет) и
// уточняет пик/активацию Луной по всему периоду.
func forecastExtendSkyIntervals(calc *astro.Calculator, year int, cfgs []ForecastConfigInterval, named []ForecastNamedAspect) {
	ids := []int{0, 1, 2, 3, 4, 5, 6, 7, 8, 9}
	yearStart := time.Date(year, 1, 1, 0, 0, 0, 0, time.UTC)
	yearEnd := time.Date(year+1, 1, 1, 0, 0, 0, 0, time.UTC)
	lastDay := yearEnd.AddDate(0, 0, -1)
	startStr := yearStart.Format(time.RFC3339)
	lastStr := lastDay.Format(time.RFC3339)

	backC, backN := map[string]int{}, map[string]int{}
	fwdC, fwdN := map[string]int{}, map[string]int{}
	for i := range cfgs {
		k := forecastConfigIntervalKey(cfgs[i])
		if cfgs[i].From == startStr {
			backC[k] = i
		}
		if cfgs[i].To == lastStr {
			fwdC[k] = i
		}
	}
	for i := range named {
		k := forecastNamedAspectKey(named[i])
		if named[i].From == startStr {
			backN[k] = i
		}
		if named[i].To == lastStr {
			fwdN[k] = i
		}
	}

	step := func(t time.Time, dir int) {
		positions := calc.PlanetPositions(t, ids)
		dayC, dayN, moonTargets := forecastDetectDay(positions)
		cfgMap := map[string]astro.Configuration{}
		for _, c := range dayC {
			cfgMap[forecastConfigKey(c)] = c
		}
		namedMap := map[string]ForecastNamedAspect{}
		for _, na := range dayN {
			namedMap[forecastNamedAspectKey(na)] = na
		}
		ds := t.Format(time.RFC3339)
		if dir < 0 {
			for k, i := range backC {
				c, ok := cfgMap[k]
				if !ok {
					delete(backC, k)
					continue
				}
				cfgs[i].From = ds
				if c.Strength > cfgs[i].Strength {
					cfgs[i].Strength = c.Strength
					cfgs[i].Peak = ds
				}
				if !cfgs[i].MoonTriggered && forecastConfigMoonTriggered(c, moonTargets) {
					cfgs[i].MoonTriggered = true
				}
			}
			for k, i := range backN {
				na, ok := namedMap[k]
				if !ok {
					delete(backN, k)
					continue
				}
				named[i].From = ds
				if na.Strength > named[i].Strength {
					named[i].Strength = na.Strength
					named[i].Peak = ds
				}
				if !named[i].MoonTriggered && forecastNamedAspectMoonTrigger(na, moonTargets) {
					named[i].MoonTriggered = true
				}
			}
		} else {
			for k, i := range fwdC {
				c, ok := cfgMap[k]
				if !ok {
					delete(fwdC, k)
					continue
				}
				cfgs[i].To = ds
				if c.Strength > cfgs[i].Strength {
					cfgs[i].Strength = c.Strength
					cfgs[i].Peak = ds
				}
				if !cfgs[i].MoonTriggered && forecastConfigMoonTriggered(c, moonTargets) {
					cfgs[i].MoonTriggered = true
				}
			}
			for k, i := range fwdN {
				na, ok := namedMap[k]
				if !ok {
					delete(fwdN, k)
					continue
				}
				named[i].To = ds
				if na.Strength > named[i].Strength {
					named[i].Strength = na.Strength
					named[i].Peak = ds
				}
				if !named[i].MoonTriggered && forecastNamedAspectMoonTrigger(na, moonTargets) {
					named[i].MoonTriggered = true
				}
			}
		}
	}

	limitBack := yearStart.AddDate(-forecastConfigExtendYears, 0, 0)
	for d := yearStart.AddDate(0, 0, -1); !d.Before(limitBack) && (len(backC) > 0 || len(backN) > 0); d = d.AddDate(0, 0, -1) {
		step(d, -1)
	}
	limitFwd := yearEnd.AddDate(forecastConfigExtendYears, 0, 0)
	for d := yearEnd; d.Before(limitFwd) && (len(fwdC) > 0 || len(fwdN) > 0); d = d.AddDate(0, 0, 1) {
		step(d, 1)
	}
}

// forecastComputeConfigIntervals — ежедневный проход по году: интервалы
// конфигураций и именных аспектов с пиком и отметкой активации Луной.
func forecastComputeConfigIntervals(calc *astro.Calculator, year int) ([]ForecastConfigInterval, []ForecastNamedAspect) {
	ids := []int{0, 1, 2, 3, 4, 5, 6, 7, 8, 9}
	yearStart := time.Date(year, 1, 1, 0, 0, 0, 0, time.UTC)
	yearEnd := time.Date(year+1, 1, 1, 0, 0, 0, 0, time.UTC)

	activeC := map[string]*ForecastConfigInterval{}
	activeN := map[string]*ForecastNamedAspect{}
	var doneC []ForecastConfigInterval
	var doneN []ForecastNamedAspect
	for d := yearStart; d.Before(yearEnd); d = d.AddDate(0, 0, 1) {
		positions := calc.PlanetPositions(d, ids)
		dayC, dayN, moonTargets := forecastDetectDay(positions)
		dateStr := d.Format(time.RFC3339)
		posByID := make(map[int]astro.PlanetPoint, len(positions))
		for _, p := range positions {
			posByID[p.ID] = p
		}
		curC := map[string]bool{}
		for _, c := range dayC {
			key := forecastConfigKey(c)
			if curC[key] {
				continue
			}
			curC[key] = true
			hit := forecastConfigMoonTriggered(c, moonTargets)
			if a, ok := activeC[key]; ok {
				a.To = dateStr
				if c.Strength > a.Strength {
					a.Strength = c.Strength
					a.Peak = dateStr
				}
				a.MoonTriggered = a.MoonTriggered || hit
				if len(a.Signs) == 0 {
					a.Signs = forecastConfigSigns(c, posByID)
				}
				if c.Sign != "" && a.Sign == nil {
					if sg, ok := forecastSignIndexByName(c.Sign); ok {
						a.Sign = intPtrForecast(sg)
					}
				}
				continue
			}
			iv := &ForecastConfigInterval{
				Type:          c.Type,
				Planets:       append([]string(nil), c.Planets...),
				Apex:          c.Apex,
				Strength:      c.Strength,
				From:          dateStr,
				To:            dateStr,
				Peak:          dateStr,
				MoonTriggered: hit,
				Signs:         forecastConfigSigns(c, posByID),
			}
			if c.Sign != "" {
				if sg, ok := forecastSignIndexByName(c.Sign); ok {
					iv.Sign = intPtrForecast(sg)
				}
			}
			activeC[key] = iv
		}
		for key, iv := range activeC {
			if !curC[key] {
				doneC = append(doneC, *iv)
				delete(activeC, key)
			}
		}

		curN := map[string]bool{}
		for _, na := range dayN {
			key := forecastNamedAspectKey(na)
			if curN[key] {
				continue
			}
			curN[key] = true
			hit := forecastNamedAspectMoonTrigger(na, moonTargets)
			if a, ok := activeN[key]; ok {
				a.To = dateStr
				if na.Strength > a.Strength {
					a.Strength = na.Strength
					a.Peak = dateStr
				}
				a.MoonTriggered = a.MoonTriggered || hit
				continue
			}
			activeN[key] = &ForecastNamedAspect{
				Pair: append([]string(nil), na.Pair...), Aspect: na.Aspect, Strength: na.Strength,
				From: dateStr, To: dateStr, Peak: dateStr, MoonTriggered: hit,
			}
		}
		for key, iv := range activeN {
			if !curN[key] {
				doneN = append(doneN, *iv)
				delete(activeN, key)
			}
		}
	}
	for _, iv := range activeC {
		doneC = append(doneC, *iv)
	}
	for _, iv := range activeN {
		doneN = append(doneN, *iv)
	}
	forecastExtendSkyIntervals(calc, year, doneC, doneN)

	sort.SliceStable(doneC, func(i, j int) bool {
		if doneC[i].From != doneC[j].From {
			return doneC[i].From < doneC[j].From
		}
		if doneC[i].Strength != doneC[j].Strength {
			return doneC[i].Strength > doneC[j].Strength
		}
		return forecastConfigIntervalKey(doneC[i]) < forecastConfigIntervalKey(doneC[j])
	})
	sort.SliceStable(doneN, func(i, j int) bool {
		if doneN[i].From != doneN[j].From {
			return doneN[i].From < doneN[j].From
		}
		if doneN[i].Strength != doneN[j].Strength {
			return doneN[i].Strength > doneN[j].Strength
		}
		return forecastNamedAspectKey(doneN[i]) < forecastNamedAspectKey(doneN[j])
	})
	return doneC, doneN
}

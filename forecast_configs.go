package main

// forecast_configs.go — аспектные конфигурации годового прогноза:
// ежедневные интервалы, продолжение через границы года и пик силы.
//
// Поверх общего детектора (pkg/astro/patterns.go) прогноз распознаёт ещё
// малый тригон (two planets in trine + third in sextile to both; apex — третья
// планета) — например, Уран–Нептун–Плутон в 2025–2029 годах. У общего
// детектора набор типов не меняется.

import (
	"math"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/damirmur/swisseph_build/pkg/astro"
)

const (
	forecastConfigTypeMinorTrine = "minor_trine"
	forecastConfigExtendYears    = 8
)

// forecastMinorTrines — малые тригоны по тем же орбисам, что у общего
// детектора (трин 6°, секстиль 4°): A–B трин, C в секстиле к обоим.
func forecastMinorTrines(positions []astro.PlanetPoint) []astro.Configuration {
	orb := astro.DefaultPatternConfig().AspectOrbs
	trineOrb, sextileOrb := 0.0, 0.0
	for _, a := range orb {
		switch a.Name {
		case "Trine":
			trineOrb = a.Orb
		case "Sextile":
			sextileOrb = a.Orb
		}
	}
	if trineOrb <= 0 || sextileOrb <= 0 {
		return nil
	}
	lon := map[int]float64{}
	for _, p := range positions {
		if p.ID < 0 || p.ID > 9 {
			continue
		}
		if _, seen := lon[p.ID]; seen {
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
	strength := func(a, b int, angle, maxOrb float64) (float64, bool) {
		d := math.Abs(lon[a] - lon[b])
		d = math.Mod(d, 360)
		if d > 180 {
			d = 360 - d
		}
		exact := math.Abs(d - angle)
		if exact > maxOrb {
			return 0, false
		}
		return 1 - exact/maxOrb, true
	}
	seen := map[string]bool{}
	var out []astro.Configuration
	for i := 0; i < len(ids); i++ {
		for j := i + 1; j < len(ids); j++ {
			sT, okT := strength(ids[i], ids[j], 120, trineOrb)
			if !okT {
				continue
			}
			for k := 0; k < len(ids); k++ {
				c := ids[k]
				if c == ids[i] || c == ids[j] {
					continue
				}
				s1, ok1 := strength(c, ids[i], 60, sextileOrb)
				s2, ok2 := strength(c, ids[j], 60, sextileOrb)
				if !ok1 || !ok2 {
					continue
				}
				parts := []int{ids[i], ids[j], c}
				sort.Ints(parts)
				planets := []string{
					astro.PlanetDict[strconv.Itoa(parts[0])],
					astro.PlanetDict[strconv.Itoa(parts[1])],
					astro.PlanetDict[strconv.Itoa(parts[2])],
				}
				key := forecastConfigKey(astro.Configuration{
					Type:    forecastConfigTypeMinorTrine,
					Planets: planets,
					Apex:    astro.PlanetDict[strconv.Itoa(c)],
				})
				if seen[key] {
					continue
				}
				seen[key] = true
				out = append(out, astro.Configuration{
					Type:     forecastConfigTypeMinorTrine,
					Planets:  planets,
					Apex:     astro.PlanetDict[strconv.Itoa(c)],
					Strength: math.Min(sT, math.Min(s1, s2)),
				})
			}
		}
	}
	return out
}

// forecastDetectConfigs — общие конфигурации + малый тригон (только прогноз).
// Без лимита MaxConfigurations: иначе в «шумный» день медленная конфигурация
// может выпасть из-за обрезки и дать искусственный разрыв интервала.
func forecastDetectConfigs(positions []astro.PlanetPoint) []astro.Configuration {
	cfg := astro.DefaultPatternConfig()
	cfg.MaxConfigurations = 0
	set := astro.DetectPatternsWith(positions, cfg)
	out := set.Configurations
	out = append(out, forecastMinorTrines(positions)...)
	return out
}

func forecastConfigIntervalKey(iv ForecastConfigInterval) string {
	ps := append([]string(nil), iv.Planets...)
	sort.Strings(ps)
	return iv.Type + "|" + strings.Join(ps, ",") + "|" + iv.Apex
}

// forecastConfigStrengthAt — сила активных конфигураций на момент t по ключу.
func forecastConfigStrengthAt(calc *astro.Calculator, ids []int, t time.Time) map[string]float64 {
	positions := calc.PlanetPositions(t, ids)
	out := map[string]float64{}
	for _, c := range forecastDetectConfigs(positions) {
		key := forecastConfigKey(c)
		if c.Strength > out[key] {
			out[key] = c.Strength
		}
	}
	return out
}

// forecastExtendConfigIntervals продлевает конфигурации, активные на 1 января
// или 31 декабря, до их реальных границ (до forecastConfigExtendYears лет) и
// уточняет пик по всему периоду.
func forecastExtendConfigIntervals(calc *astro.Calculator, year int, ivs []ForecastConfigInterval) {
	ids := []int{0, 1, 2, 3, 4, 5, 6, 7, 8, 9}
	yearStart := time.Date(year, 1, 1, 0, 0, 0, 0, time.UTC)
	yearEnd := time.Date(year+1, 1, 1, 0, 0, 0, 0, time.UTC)
	lastDay := yearEnd.AddDate(0, 0, -1)
	startStr := yearStart.Format(time.RFC3339)
	lastStr := lastDay.Format(time.RFC3339)

	back := map[string]int{}
	for i := range ivs {
		if ivs[i].From == startStr {
			back[forecastConfigIntervalKey(ivs[i])] = i
		}
	}
	if len(back) > 0 {
		limit := yearStart.AddDate(-forecastConfigExtendYears, 0, 0)
		for d := yearStart.AddDate(0, 0, -1); !d.Before(limit) && len(back) > 0; d = d.AddDate(0, 0, -1) {
			at := forecastConfigStrengthAt(calc, ids, d)
			ds := d.Format(time.RFC3339)
			for key, i := range back {
				st, ok := at[key]
				if !ok {
					delete(back, key)
					continue
				}
				ivs[i].From = ds
				if st > ivs[i].Strength {
					ivs[i].Strength = st
					ivs[i].Peak = ds
				}
			}
		}
	}

	fwd := map[string]int{}
	for i := range ivs {
		if ivs[i].To == lastStr {
			fwd[forecastConfigIntervalKey(ivs[i])] = i
		}
	}
	if len(fwd) > 0 {
		limit := yearEnd.AddDate(forecastConfigExtendYears, 0, 0)
		for d := yearEnd; d.Before(limit) && len(fwd) > 0; d = d.AddDate(0, 0, 1) {
			at := forecastConfigStrengthAt(calc, ids, d)
			ds := d.Format(time.RFC3339)
			for key, i := range fwd {
				st, ok := at[key]
				if !ok {
					delete(fwd, key)
					continue
				}
				ivs[i].To = ds
				if st > ivs[i].Strength {
					ivs[i].Strength = st
					ivs[i].Peak = ds
				}
			}
		}
	}
}

// forecastComputeConfigIntervals — ежедневный проход по году: интервалы
// конфигураций с точными границами и пиком, затем продление через границы.
func forecastComputeConfigIntervals(calc *astro.Calculator, year int) []ForecastConfigInterval {
	ids := []int{0, 1, 2, 3, 4, 5, 6, 7, 8, 9}
	yearStart := time.Date(year, 1, 1, 0, 0, 0, 0, time.UTC)
	yearEnd := time.Date(year+1, 1, 1, 0, 0, 0, 0, time.UTC)

	active := map[string]*ForecastConfigInterval{}
	var done []ForecastConfigInterval
	for d := yearStart; d.Before(yearEnd); d = d.AddDate(0, 0, 1) {
		positions := calc.PlanetPositions(d, ids)
		posByID := make(map[int]astro.PlanetPoint, len(positions))
		for _, p := range positions {
			posByID[p.ID] = p
		}
		dateStr := d.Format(time.RFC3339)
		cur := map[string]bool{}
		for _, c := range forecastDetectConfigs(positions) {
			key := forecastConfigKey(c)
			if cur[key] {
				continue
			}
			cur[key] = true
			if a, ok := active[key]; ok {
				a.To = dateStr
				if c.Strength > a.Strength {
					a.Strength = c.Strength
					a.Peak = dateStr
				}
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
			iv := ForecastConfigInterval{
				Type:     c.Type,
				Planets:  append([]string(nil), c.Planets...),
				Apex:     c.Apex,
				Strength: c.Strength,
				From:     dateStr,
				To:       dateStr,
				Peak:     dateStr,
				Signs:    forecastConfigSigns(c, posByID),
			}
			if c.Sign != "" {
				if sg, ok := forecastSignIndexByName(c.Sign); ok {
					iv.Sign = intPtrForecast(sg)
				}
			}
			active[key] = &iv
		}
		for key, iv := range active {
			if !cur[key] {
				done = append(done, *iv)
				delete(active, key)
			}
		}
	}
	for _, iv := range active {
		done = append(done, *iv)
	}
	forecastExtendConfigIntervals(calc, year, done)
	sort.SliceStable(done, func(i, j int) bool {
		if done[i].From != done[j].From {
			return done[i].From < done[j].From
		}
		if done[i].Strength != done[j].Strength {
			return done[i].Strength > done[j].Strength
		}
		return forecastConfigIntervalKey(done[i]) < forecastConfigIntervalKey(done[j])
	})
	return done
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

package main

// forecast_personal_background.go — фоновый слой личного прогноза:
// медленные транзиты к натальным точкам (Юпитер–Плутон), которые действуют
// месяцами, даже когда в месяце нет точного аспекта.
//
// Правила фона:
//   - применяется до точного аспекта — в пределах орбиса угла из настроек
//     пользователя (astro.orbs.transit; по умолчанию 1°);
//   - между ретроградными пиками — это ещё не окончательное расхождение,
//     держим в фоне в пределах обычного орба, пока впереди есть точный пик;
//   - после последнего точного пика — только короткий хвост, пока орб ≤1°;
//     как только орб стал больше 1° в сторону расхождения, фон убираем;
//   - быстрые планеты и Луна фоном не считаются (они уже в events/окнах).

import (
	"math"
	"sort"
	"strconv"
	"time"

	"github.com/damirmur/swisseph_build/pkg/astro"
)

const (
	forecastBackgroundTailOrb    = 1.0
	forecastBackgroundExactOrb   = 0.5 // «точный пик»: минимум орба не дальше 0.5°
	forecastBackgroundActiveDays = 3
	forecastBackgroundMonthLimit = 10
	forecastBackgroundYearLimit  = 16
)

// forecastBackgroundPlanetIDs — медленные планеты фонового слоя:
// Юпитер, Сатурн, Уран, Нептун, Плутон.
var forecastBackgroundPlanetIDs = []int{5, 6, 7, 8, 9}

func forecastIsBackgroundPlanet(id int) bool {
	for _, pid := range forecastBackgroundPlanetIDs {
		if pid == id {
			return true
		}
	}
	return false
}

func forecastIsBackgroundAngle(angle float64, angles []float64) bool {
	for _, a := range angles {
		if math.Abs(angle-a) < 0.5 {
			return true
		}
	}
	return false
}

// PersonalTransitBackground — один фоновый медленный транзит к натальной точке.
type PersonalTransitBackground struct {
	Planet string  `json:"planet"`          // код транзитной планеты
	Target string  `json:"target"`          // ключ натальной точки: sun, moon, asc, ...
	Aspect float64 `json:"aspect"`          // угол аспекта
	Orb    float64 `json:"orb"`             // орб на опорный день месяца/года
	Phase  string  `json:"phase"`           // applying | exact | separating
	Exact  string  `json:"exact,omitempty"` // точный пик внутри юнита (YYYY-MM-DD)
	Score  float64 `json:"score"`
}

// PersonalSlowTransit — положение медленной транзитной планеты в знаке и
// натальном доме на середину месяца/года.
type PersonalSlowTransit struct {
	Planet string  `json:"planet"`
	Sign   int     `json:"sign"`
	Degree float64 `json:"degree"`
	House  int     `json:"house,omitempty"`
	Retro  bool    `json:"retro,omitempty"`
}

type forecastBackgroundKey struct {
	Planet int
	Target string
	Angle  int
}

// forecastBackgroundTransitActive — действует ли транзит как фон в этот день.
// orb — текущий орб, maxOrb — орб точки; applying — орб уменьшается;
// hasFutureExact — впереди есть точный пик (в пределах года расчёта).
func forecastBackgroundTransitActive(orb, maxOrb float64, applying, hasFutureExact bool) bool {
	if orb > maxOrb {
		return false
	}
	return applying || hasFutureExact || orb <= forecastBackgroundTailOrb
}

func forecastBackgroundOrb(transitLon, natalLon, angle float64) float64 {
	diff := math.Abs(transitLon - natalLon)
	if diff > 180 {
		diff = 360 - diff
	}
	return math.Abs(diff - angle)
}

// forecastPersonalBackgroundSeries — дневные орбы медленных транзитов к
// натальным точкам по ряду period.Transits (шаг 1 день).
func forecastPersonalBackgroundSeries(series astro.TransitSeriesData, points []PersonalPoint, angles []float64) ([]time.Time, map[forecastBackgroundKey][]float64) {
	dates := make([]time.Time, 0, len(series.Date))
	dateIdx := make([]int, 0, len(series.Date))
	for idx, ds := range series.Date {
		t, err := time.Parse(time.RFC3339, ds)
		if err != nil {
			continue
		}
		dates = append(dates, t.UTC())
		dateIdx = append(dateIdx, idx)
	}
	orbs := map[forecastBackgroundKey][]float64{}
	if len(dates) == 0 {
		return dates, orbs
	}
	for _, id := range forecastBackgroundPlanetIDs {
		rows := series.Planets[strconv.Itoa(id)]
		if len(rows) != len(series.Date) {
			continue
		}
		for _, pt := range points {
			for _, angle := range angles {
				key := forecastBackgroundKey{Planet: id, Target: pt.Key, Angle: int(angle)}
				vals := make([]float64, len(dates))
				for i := range dates {
					vals[i] = forecastBackgroundOrb(rows[dateIdx[i]].Longitude, pt.Longitude, angle)
				}
				orbs[key] = vals
			}
		}
	}
	return dates, orbs
}

// forecastPersonalBackgroundPeaks — точные пики пар «планета→точка/аспект»
// из period.Aspects.
func forecastPersonalBackgroundPeaks(events []astro.TransitAspectEvent, points []PersonalPoint, transitOrbs map[float64]float64, angles []float64) map[forecastBackgroundKey][]time.Time {
	pointByKey := map[string]PersonalPoint{}
	for _, p := range points {
		pointByKey[p.Key] = p
	}
	peaks := map[forecastBackgroundKey][]time.Time{}
	for _, ev := range events {
		if ev.Kind != "exact" {
			continue
		}
		if !forecastIsBackgroundPlanet(ev.TransitID) {
			continue
		}
		if !forecastIsBackgroundAngle(ev.Angle, angles) {
			continue
		}
		maxOrb := forecastOrbForAngle(transitOrbs, ev.Angle, 1.0)
		exactOrb := math.Min(forecastBackgroundExactOrb, maxOrb)
		if maxOrb <= 0 || ev.Orb > exactOrb {
			continue
		}
		key := ""
		if h, ok := astro.IsHousePointID(ev.NatalID); ok {
			key = forecastAngleKey(h)
		} else {
			key = forecastPointKey(ev.NatalID)
		}
		if _, ok := pointByKey[key]; !ok {
			continue
		}
		t, err := time.Parse(time.RFC3339, ev.Date)
		if err != nil {
			continue
		}
		k := forecastBackgroundKey{Planet: ev.TransitID, Target: key, Angle: int(math.Round(ev.Angle))}
		peaks[k] = append(peaks[k], t.UTC())
	}
	for k := range peaks {
		sort.Slice(peaks[k], func(i, j int) bool { return peaks[k][i].Before(peaks[k][j]) })
	}
	return peaks
}

// forecastPersonalBackgroundPeaksFromSeries дополняет точные пики локальными
// минимумами орба из дневного ряда: period.Aspects даёт один «exact» на
// непрерывный эпизод внутри орба, а ретроградная петля может дать несколько
// пиков, не выходя из орба.
func forecastPersonalBackgroundPeaksFromSeries(dates []time.Time, orbs map[forecastBackgroundKey][]float64,
	points []PersonalPoint, transitOrbs map[float64]float64, angles []float64, peaks map[forecastBackgroundKey][]time.Time) map[forecastBackgroundKey][]time.Time {
	pointByKey := map[string]PersonalPoint{}
	for _, p := range points {
		pointByKey[p.Key] = p
	}
	for key, vals := range orbs {
		if _, ok := pointByKey[key.Target]; !ok || len(vals) != len(dates) {
			continue
		}
		maxOrb := forecastOrbForAngle(transitOrbs, float64(key.Angle), 1.0)
		exactOrb := math.Min(forecastBackgroundExactOrb, maxOrb)
		var local []time.Time
		for i := 1; i+1 < len(vals); i++ {
			// Точный пик — только минимум у самой точки; станция в 2° от
			// аспекта не является точным пиком.
			if maxOrb <= 0 || vals[i] > maxOrb || vals[i] > exactOrb {
				continue
			}
			if vals[i] <= vals[i-1] && vals[i] <= vals[i+1] && (vals[i] < vals[i-1] || vals[i] < vals[i+1]) {
				local = append(local, dates[i])
			}
		}
		for _, t := range local {
			near := false
			for _, p := range peaks[key] {
				diff := p.Sub(t)
				if diff < 0 {
					diff = -diff
				}
				if diff <= 72*time.Hour {
					near = true
					break
				}
			}
			if !near {
				peaks[key] = append(peaks[key], t)
			}
		}
		if len(peaks[key]) > 0 {
			sort.Slice(peaks[key], func(i, j int) bool { return peaks[key][i].Before(peaks[key][j]) })
		}
	}
	return peaks
}

func forecastBackgroundApplying(orbs []float64, i int) bool {
	if i < 0 || i >= len(orbs) {
		return false
	}
	if i+1 < len(orbs) {
		return orbs[i+1] < orbs[i]-1e-4
	}
	if i > 0 {
		return orbs[i] < orbs[i-1]-1e-4
	}
	return false
}

func forecastBackgroundHasFutureExact(peaks []time.Time, day time.Time) bool {
	for _, t := range peaks {
		if !t.Before(day) {
			return true
		}
	}
	return false
}

func forecastBackgroundScore(planet int, pt PersonalPoint, angle, orb, maxOrb float64) float64 {
	pw := forecastResonancePlanetWeight[planet]
	aw := forecastAspectWeight(angle)
	if pw == 0 || aw == 0 || maxOrb <= 0 {
		return 0
	}
	score := pw * aw * (1 - orb/maxOrb) * pt.Weight
	if score < 0 {
		score = 0
	}
	return round2(score)
}

// forecastPersonalBackgroundEntry строит фоновую запись для одной пары
// «медленная планета → натальная точка → аспект» на один юнит (месяц/год).
func forecastPersonalBackgroundEntry(planet int, pt PersonalPoint, angle float64,
	dates []time.Time, orbs []float64, peaks []time.Time, transitOrbs map[float64]float64,
	unitStart, unitEnd time.Time) (PersonalTransitBackground, bool) {
	if len(dates) == 0 || len(orbs) != len(dates) {
		return PersonalTransitBackground{}, false
	}
	maxOrb := forecastOrbForAngle(transitOrbs, angle, 1.0)
	if maxOrb <= 0 {
		return PersonalTransitBackground{}, false
	}
	mid := unitStart.Add(unitEnd.Sub(unitStart) / 2)
	activeIdx := make([]int, 0, len(dates))
	for i, d := range dates {
		if d.Before(unitStart) || !d.Before(unitEnd) {
			continue
		}
		orb := orbs[i]
		applying := forecastBackgroundApplying(orbs, i)
		future := forecastBackgroundHasFutureExact(peaks, d)
		if forecastBackgroundTransitActive(orb, maxOrb, applying, future) {
			activeIdx = append(activeIdx, i)
		}
	}
	if len(activeIdx) < forecastBackgroundActiveDays {
		return PersonalTransitBackground{}, false
	}
	rep := activeIdx[0]
	bestDiff := math.Abs(dates[rep].Sub(mid).Seconds())
	for _, i := range activeIdx[1:] {
		if diff := math.Abs(dates[i].Sub(mid).Seconds()); diff < bestDiff {
			bestDiff = diff
			rep = i
		}
	}
	orb := round2(orbs[rep])
	applying := forecastBackgroundApplying(orbs, rep)
	phase := "separating"
	if applying {
		phase = "applying"
	}
	var nearest time.Time
	var nearestDiff time.Duration
	for _, t := range peaks {
		diff := dates[rep].Sub(t)
		if diff < 0 {
			diff = -diff
		}
		if nearest.IsZero() || diff < nearestDiff {
			nearest = t
			nearestDiff = diff
		}
	}
	if !nearest.IsZero() && nearestDiff <= 24*time.Hour {
		phase = "exact"
	}
	exact := ""
	if !nearest.IsZero() && !nearest.Before(unitStart) && nearest.Before(unitEnd) {
		exact = nearest.UTC().Format("2006-01-02")
	}
	return PersonalTransitBackground{
		Planet: strconv.Itoa(planet),
		Target: pt.Key,
		Aspect: angle,
		Orb:    orb,
		Phase:  phase,
		Exact:  exact,
		Score:  forecastBackgroundScore(planet, pt, angle, orbs[rep], maxOrb),
	}, true
}

// forecastPersonalBackgroundForUnit — фоновые медленные транзиты на юнит
// (месяц или год), отсортированные по силе и ограниченные limit.
func forecastPersonalBackgroundForUnit(dates []time.Time, orbs map[forecastBackgroundKey][]float64,
	peaks map[forecastBackgroundKey][]time.Time, points []PersonalPoint,
	transitOrbs map[float64]float64, angles []float64,
	unitStart, unitEnd time.Time, limit int) []PersonalTransitBackground {
	out := make([]PersonalTransitBackground, 0, 16)
	for _, planet := range forecastBackgroundPlanetIDs {
		for _, pt := range points {
			for _, angle := range angles {
				key := forecastBackgroundKey{Planet: planet, Target: pt.Key, Angle: int(angle)}
				vals, ok := orbs[key]
				if !ok {
					continue
				}
				if entry, ok := forecastPersonalBackgroundEntry(planet, pt, angle, dates, vals, peaks[key], transitOrbs, unitStart, unitEnd); ok {
					out = append(out, entry)
				}
			}
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Score != out[j].Score {
			return out[i].Score > out[j].Score
		}
		if out[i].Planet != out[j].Planet {
			return out[i].Planet < out[j].Planet
		}
		if out[i].Target != out[j].Target {
			return out[i].Target < out[j].Target
		}
		return out[i].Aspect < out[j].Aspect
	})
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	return out
}

// forecastSlowTransitPositions — положения Юпитера–Плутона в знаках и
// натальных домах на середину юнита.
func forecastSlowTransitPositions(series astro.TransitSeriesData, unitStart, unitEnd time.Time) []PersonalSlowTransit {
	mid := unitStart.Add(unitEnd.Sub(unitStart) / 2)
	out := make([]PersonalSlowTransit, 0, len(forecastBackgroundPlanetIDs))
	for _, id := range forecastBackgroundPlanetIDs {
		rows := series.Planets[strconv.Itoa(id)]
		if len(rows) == 0 || len(rows) != len(series.Date) {
			continue
		}
		bestIdx := -1
		bestDiff := time.Duration(0)
		for i, ds := range series.Date {
			if i >= len(rows) {
				break
			}
			t, err := time.Parse(time.RFC3339, ds)
			if err != nil {
				continue
			}
			diff := t.Sub(mid)
			if diff < 0 {
				diff = -diff
			}
			if bestIdx < 0 || diff < bestDiff {
				bestIdx = i
				bestDiff = diff
			}
		}
		if bestIdx < 0 {
			continue
		}
		row := rows[bestIdx]
		lon := math.Mod(row.Longitude, 360)
		if lon < 0 {
			lon += 360
		}
		sign := int(lon/30) % 12
		out = append(out, PersonalSlowTransit{
			Planet: strconv.Itoa(id),
			Sign:   sign,
			Degree: round2(lon - float64(sign)*30),
			House:  row.House,
			Retro:  row.Speed < 0,
		})
	}
	return out
}

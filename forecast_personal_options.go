package main

// forecast_personal_options.go — орбисы и набор аспектов личного прогноза
// из настроек пользователя (/setting.html, astro-sec-orbs). По умолчанию
// используются дефолты «как на сайте»: transit 1° по мажорным аспектам,
// calendar 6/4/5/6/4, patterns — дефолт сервера.

import (
	"fmt"
	"math"
	"net/url"
	"sort"
	"strconv"
	"strings"
)

var forecastDefaultTransitOrbs = map[float64]float64{
	0: 1, 60: 1, 90: 1, 120: 1, 180: 1,
}

var forecastDefaultCalendarOrbs = map[float64]float64{
	0: 6, 60: 4, 90: 5, 120: 6, 180: 4,
}

// forecastPersonalOptions — разобранные параметры запроса личного прогноза.
type forecastPersonalOptions struct {
	TransitOrbs  map[float64]float64
	AspectAngles []float64
	PatternOrbs  map[float64]float64
	CalendarOrbs map[float64]float64
	MaxOrb       float64
	MaxOrbSet    bool
	Profile      *ForecastPersonProfile
}

// forecastDefaultPersonalOptions — значения, если клиент не передал настройки.
func forecastDefaultPersonalOptions() forecastPersonalOptions {
	orbs := make(map[float64]float64, len(forecastDefaultTransitOrbs))
	for a, v := range forecastDefaultTransitOrbs {
		orbs[a] = v
	}
	angles := make([]float64, 0, len(orbs))
	for a := range orbs {
		angles = append(angles, a)
	}
	sort.Float64s(angles)
	return forecastPersonalOptions{
		TransitOrbs:  orbs,
		AspectAngles: angles,
		MaxOrb:       1.0,
	}
}

func forecastAllowedAspect(angle float64) bool {
	return allowedOrbAngles[angle]
}

// forecastNormalizeAngles — только допустимые углы, без дублей, по возрастанию.
func forecastNormalizeAngles(in []float64) []float64 {
	seen := map[float64]bool{}
	out := make([]float64, 0, len(in))
	for _, a := range in {
		if !forecastAllowedAspect(a) || seen[a] {
			continue
		}
		seen[a] = true
		out = append(out, a)
	}
	sort.Float64s(out)
	return out
}

// forecastPersonalOptionsFromQuery разбирает orbs, aspects, pattern_orbs,
// calendar_orbs и max_orb. Пустые значения дают дефолты «как на сайте».
func forecastPersonalOptionsFromQuery(q url.Values) (forecastPersonalOptions, error) {
	opts := forecastDefaultPersonalOptions()

	orbs, err := parseOrbMap(q.Get("orbs"))
	if err != nil {
		return opts, err
	}
	if anglesRaw := q.Get("aspects"); strings.TrimSpace(anglesRaw) != "" {
		angles := make([]float64, 0, 5)
		for _, part := range strings.Split(anglesRaw, ",") {
			part = strings.TrimSpace(part)
			if part == "" {
				continue
			}
			v, err := strconv.ParseFloat(part, 64)
			if err != nil || !forecastAllowedAspect(v) {
				return opts, fmt.Errorf("parameter 'aspects' содержит недопустимый угол %q", part)
			}
			angles = append(angles, v)
		}
		angles = forecastNormalizeAngles(angles)
		if len(angles) == 0 {
			return opts, fmt.Errorf("parameter 'aspects' не содержит допустимых углов аспектов")
		}
		opts.AspectAngles = angles
	} else if len(orbs) > 0 {
		angles := make([]float64, 0, len(orbs))
		for a := range orbs {
			angles = append(angles, a)
		}
		sort.Float64s(angles)
		opts.AspectAngles = angles
	}

	if mo := strings.TrimSpace(q.Get("max_orb")); mo != "" {
		v, err := strconv.ParseFloat(mo, 64)
		if err != nil || math.IsNaN(v) || math.IsInf(v, 0) || v < 0 || v > 15 {
			return opts, fmt.Errorf("parameter 'max_orb' must be 0..15 (got %q)", mo)
		}
		opts.MaxOrb = v
		opts.MaxOrbSet = true
	}

	if len(orbs) == 0 {
		// Без явной карты: орбис 1° как дефолт astro.orbs.transit, для
		// дополнительных/минорных углов из aspects — тот же дефолт (или max_orb).
		orbs = map[float64]float64{}
		for _, a := range opts.AspectAngles {
			if v, ok := forecastDefaultTransitOrbs[a]; ok {
				orbs[a] = v
			} else {
				orbs[a] = 1.0
			}
		}
	}
	if opts.MaxOrbSet {
		for a, v := range orbs {
			if v > opts.MaxOrb {
				orbs[a] = opts.MaxOrb
			}
		}
	}
	opts.TransitOrbs = make(map[float64]float64, len(opts.AspectAngles))
	for _, a := range opts.AspectAngles {
		if v, ok := orbs[a]; ok {
			opts.TransitOrbs[a] = v
		} else {
			v := opts.MaxOrb
			if !opts.MaxOrbSet {
				v = 1.0
			}
			opts.TransitOrbs[a] = v
		}
	}

	if po, err := parseOrbMap(q.Get("pattern_orbs")); err != nil {
		return opts, fmt.Errorf("pattern_orbs: %w", err)
	} else if len(po) > 0 {
		opts.PatternOrbs = po
	}
	if co, err := parseOrbMap(q.Get("calendar_orbs")); err != nil {
		return opts, fmt.Errorf("calendar_orbs: %w", err)
	} else if len(co) > 0 {
		opts.CalendarOrbs = co
	}
	return opts, nil
}

// forecastOrbForAngle возвращает порог орбиса для угла; fallback — если
// угол не задан в таблице.
func forecastOrbForAngle(orbs map[float64]float64, angle, fallback float64) float64 {
	if v, ok := orbs[angle]; ok {
		return v
	}
	// Допускаем хранение ключей с плавающей точкой вблизи целого.
	for a, v := range orbs {
		if math.Abs(a-angle) < 1e-6 {
			return v
		}
	}
	return fallback
}

func forecastPersonalOrbsKey(opts forecastPersonalOptions) string {
	var b strings.Builder
	b.WriteString("orbs=")
	b.WriteString(forecastOrbsParam(opts.TransitOrbs))
	b.WriteString(";aspects=")
	angles := make([]string, 0, len(opts.AspectAngles))
	for _, a := range opts.AspectAngles {
		angles = append(angles, strconv.FormatFloat(a, 'f', -1, 64))
	}
	b.WriteString(strings.Join(angles, ","))
	if len(opts.PatternOrbs) > 0 {
		b.WriteString(";patterns=")
		b.WriteString(forecastOrbsParam(opts.PatternOrbs))
	}
	if len(opts.CalendarOrbs) > 0 {
		b.WriteString(";calendar=")
		b.WriteString(forecastOrbsParam(opts.CalendarOrbs))
	}
	if opts.MaxOrbSet {
		b.WriteString(";max_orb=")
		b.WriteString(strconv.FormatFloat(opts.MaxOrb, 'f', -1, 64))
	}
	return b.String()
}

func forecastOrbsParam(orbs map[float64]float64) string {
	if len(orbs) == 0 {
		return ""
	}
	angles := make([]float64, 0, len(orbs))
	for a := range orbs {
		angles = append(angles, a)
	}
	sort.Float64s(angles)
	parts := make([]string, 0, len(angles))
	for _, a := range angles {
		parts = append(parts, strconv.FormatFloat(a, 'f', -1, 64)+":"+
			strconv.FormatFloat(orbs[a], 'f', -1, 64))
	}
	return strings.Join(parts, ",")
}

func forecastOrbsMapJSON(orbs map[float64]float64) map[string]float64 {
	if len(orbs) == 0 {
		return nil
	}
	out := make(map[string]float64, len(orbs))
	for a, v := range orbs {
		out[strconv.FormatFloat(a, 'f', -1, 64)] = v
	}
	return out
}

// forecastResolvePersonalOptions — заполняет пустые поля дефолтами (для
// прямых вызовов без HTTP-разбора).
func forecastResolvePersonalOptions(in []forecastPersonalOptions) forecastPersonalOptions {
	opts := forecastDefaultPersonalOptions()
	if len(in) == 0 {
		return opts
	}
	got := in[0]
	if len(got.AspectAngles) == 0 {
		got.AspectAngles = opts.AspectAngles
	}
	if len(got.TransitOrbs) == 0 {
		got.TransitOrbs = map[float64]float64{}
		for _, a := range got.AspectAngles {
			got.TransitOrbs[a] = 1.0
		}
	}
	if got.MaxOrb <= 0 {
		got.MaxOrb = 1.0
	}
	return got
}

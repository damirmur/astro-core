package main

// forecast_personal_field.go — «река и лодка»: поле знака натального Солнца
// (whole-sign солнечные дома) как основа личного прогноза и числовой резонанс
// между полем знака и натальной проекцией. Поле — только транзиты и знаковая
// карта; дирекции, прогрессии, профекции, соляры и «три указания» не
// используются.

import (
	"math"
	"sort"
	"strconv"
)

const (
	forecastFieldYearEventLimit  = 12
	forecastFieldMonthEventLimit = 8
)

// PersonalFieldEvent — компактное событие знакового поля с солнечными домами.
type PersonalFieldEvent struct {
	Date   string `json:"date"`
	Type   string `json:"type"`
	Planet string `json:"planet,omitempty"`
	Aspect string `json:"aspect,omitempty"`
	Houses []int  `json:"houses,omitempty"`
}

// PersonalFieldHouse — компактный вклад солнечного дома (без Reasons).
type PersonalFieldHouse struct {
	House int     `json:"house"`
	Score float64 `json:"score"`
}

// PersonalFieldUnit — поле знака на год или месяц.
type PersonalFieldUnit struct {
	Emphasis []PersonalFieldHouse `json:"emphasis,omitempty"`
	Rulers   []ForecastRuler      `json:"rulers,omitempty"`
	Events   []PersonalFieldEvent `json:"events,omitempty"`
}

// PersonalSignField — поле знака натального Солнца (река).
type PersonalSignField struct {
	Sign          int                          `json:"sign"`
	Name          string                       `json:"name"`
	SourceVersion string                       `json:"source_version,omitempty"`
	Year          PersonalFieldUnit            `json:"year"`
	Months        map[string]PersonalFieldUnit `json:"months,omitempty"`
}

// PersonalFieldResonance — числовое согласие поля знака и натального отклика
// по 12 домам (косинус нормированных векторов акцентов).
type PersonalFieldResonance struct {
	Score              int    `json:"score"`
	Band               string `json:"band"`
	SharedHouses       []int  `json:"shared_houses,omitempty"`
	FieldOnlyHouses    []int  `json:"field_only_houses,omitempty"`
	PersonalOnlyHouses []int  `json:"personal_only_houses,omitempty"`
}

// forecastPickSignFacts — знак из набора фактов (копия значения).
func forecastPickSignFacts(signs *ForecastSignsFacts, sign int) *ForecastSignFacts {
	if signs == nil || sign < 0 || sign > 11 {
		return nil
	}
	sf, ok := signs.Signs[strconv.Itoa(sign)]
	if !ok {
		return nil
	}
	cp := sf
	return &cp
}

// forecastBuildSignField — поле знака из фактов signs/<s>.json (или из
// фактов, посчитанных в памяти для нестандартных орбисов).
func forecastBuildSignField(sf *ForecastSignFacts, sign int) *PersonalSignField {
	if sf == nil {
		return nil
	}
	if sign < 0 || sign > 11 {
		sign = sf.Sign
	}
	srcVersion := sf.Version
	if srcVersion == "" {
		srcVersion = forecastFactsVersion
	}
	field := &PersonalSignField{
		Sign:          sign,
		Name:          sf.Name,
		SourceVersion: srcVersion,
		Year:          forecastFieldUnitFromSign(sf.Year, forecastFieldYearEventLimit),
		Months:        map[string]PersonalFieldUnit{},
	}
	for m := 1; m <= 12; m++ {
		key := strconv.Itoa(m)
		unit, ok := sf.Months[key]
		if !ok {
			continue
		}
		field.Months[key] = forecastFieldUnitFromSign(unit, forecastFieldMonthEventLimit)
	}
	return field
}

func forecastFieldUnitFromSign(u ForecastUnitFacts, eventLimit int) PersonalFieldUnit {
	houses := make([]PersonalFieldHouse, 0, len(u.Emphasis))
	for _, e := range u.Emphasis {
		if e.House < 1 || e.House > 12 || e.Score <= 0 {
			continue
		}
		houses = append(houses, PersonalFieldHouse{House: e.House, Score: e.Score})
	}
	out := PersonalFieldUnit{
		Emphasis: houses,
		Rulers:   append([]ForecastRuler(nil), u.Rulers...),
		Events:   forecastFieldEvents(u.Events, eventLimit),
	}
	return out
}

func forecastFieldEvents(in []ForecastFact, limit int) []PersonalFieldEvent {
	out := make([]PersonalFieldEvent, 0, len(in))
	for _, f := range in {
		if limit > 0 && len(out) >= limit {
			break
		}
		ev := PersonalFieldEvent{
			Date:   f.Date,
			Type:   f.Type,
			Planet: f.Planet,
			Aspect: f.Aspect,
			Houses: append([]int(nil), f.Houses...),
		}
		if len(ev.Houses) == 0 && f.House > 0 {
			ev.Houses = []int{f.House}
		}
		out = append(out, ev)
	}
	return out
}

// forecastFieldUnitForMonth — юнит поля из PersonalSignField (0 — год).
func forecastFieldUnitForMonth(field *PersonalSignField, month int) *PersonalFieldUnit {
	if field == nil {
		return nil
	}
	if month <= 0 {
		return &field.Year
	}
	u, ok := field.Months[strconv.Itoa(month)]
	if !ok {
		return nil
	}
	return &u
}

func forecastHouseVectorFromEmphasis(e []PersonalFieldHouse) [12]float64 {
	var v [12]float64
	for _, item := range e {
		if item.House >= 1 && item.House <= 12 && item.Score > 0 {
			v[item.House-1] += item.Score
		}
	}
	return v
}

// forecastPersonalHitsHouseVector — акценты натальных домов из резонансных
// попаданий: цель попадания → её натальный дом.
func forecastPersonalHitsHouseVector(windows []ForecastResonanceWindow, points []PersonalPoint) [12]float64 {
	houses := map[string]int{}
	for _, p := range points {
		if p.House >= 1 && p.House <= 12 {
			houses[p.Key] = p.House
		}
	}
	var v [12]float64
	for _, w := range windows {
		for _, h := range w.Hits {
			house := houses[h.Target]
			if house < 1 || house > 12 {
				continue
			}
			score := h.Score
			if score <= 0 {
				score = 1
			}
			v[house-1] += score
		}
	}
	return v
}

func forecastNormalizeHouseVector(v [12]float64) [12]float64 {
	var sum float64
	for _, x := range v {
		if x > 0 {
			sum += x * x
		}
	}
	if sum <= 0 {
		return v
	}
	norm := math.Sqrt(sum)
	for i := range v {
		v[i] /= norm
	}
	return v
}

func forecastCosine12(a, b [12]float64) float64 {
	na := forecastNormalizeHouseVector(a)
	nb := forecastNormalizeHouseVector(b)
	var normA, normB, dot float64
	for i := 0; i < 12; i++ {
		normA += na[i] * na[i]
		normB += nb[i] * nb[i]
		dot += na[i] * nb[i]
	}
	if normA <= 0 || normB <= 0 {
		return 0
	}
	return dot / (math.Sqrt(normA) * math.Sqrt(normB))
}

func forecastTopHouses(v [12]float64, k int) []int {
	type hw struct {
		house int
		value float64
	}
	items := make([]hw, 0, 12)
	for i, x := range v {
		if x > 0 {
			items = append(items, hw{house: i + 1, value: x})
		}
	}
	sort.SliceStable(items, func(i, j int) bool {
		if items[i].value != items[j].value {
			return items[i].value > items[j].value
		}
		return items[i].house < items[j].house
	})
	if len(items) > k {
		items = items[:k]
	}
	out := make([]int, 0, len(items))
	for _, it := range items {
		out = append(out, it.house)
	}
	sort.Ints(out)
	return out
}

func forecastIntersectHouses(a, b []int) []int {
	inB := map[int]bool{}
	for _, x := range b {
		inB[x] = true
	}
	var out []int
	for _, x := range a {
		if inB[x] {
			out = append(out, x)
		}
	}
	sort.Ints(out)
	return out
}

func forecastDiffHouses(a, b []int) []int {
	inB := map[int]bool{}
	for _, x := range b {
		inB[x] = true
	}
	var out []int
	for _, x := range a {
		if !inB[x] {
			out = append(out, x)
		}
	}
	sort.Ints(out)
	return out
}

// forecastFieldResonance — детерминированный резонанс поля знака и натального
// вектора (0–100). personal — уже агрегированный вектор по натальным домам.
func forecastFieldResonance(unit *PersonalFieldUnit, personal [12]float64) *PersonalFieldResonance {
	if unit == nil || len(unit.Emphasis) == 0 {
		return nil
	}
	fieldVec := forecastHouseVectorFromEmphasis(unit.Emphasis)
	normField := forecastNormalizeHouseVector(fieldVec)
	normPersonal := forecastNormalizeHouseVector(personal)
	var fieldNorm, personalNorm float64
	for i := 0; i < 12; i++ {
		fieldNorm += normField[i] * normField[i]
		personalNorm += normPersonal[i] * normPersonal[i]
	}
	if fieldNorm <= 0 {
		return nil
	}
	score := 0
	band := "weak"
	if personalNorm > 0 {
		cos := forecastCosine12(fieldVec, personal)
		if cos < 0 {
			cos = 0
		}
		if cos > 1 {
			cos = 1
		}
		score = int(math.Round(cos * 100))
		band = forecastSemanticBand(score)
	}
	topField := forecastTopHouses(fieldVec, 3)
	topPersonal := forecastTopHouses(personal, 3)
	shared := forecastIntersectHouses(topField, topPersonal)
	fieldOnly := forecastDiffHouses(topField, topPersonal)
	personalOnly := forecastDiffHouses(topPersonal, topField)
	return &PersonalFieldResonance{
		Score:              score,
		Band:               band,
		SharedHouses:       shared,
		FieldOnlyHouses:    fieldOnly,
		PersonalOnlyHouses: personalOnly,
	}
}

// forecastApplyFieldResonance — сервер авторитетно выставляет score/band
// semantic из field_resonance; модель отвечает только за пояснение.
func forecastApplyFieldResonance(u *PersonalTextUnit, fr *PersonalFieldResonance) {
	if u == nil || fr == nil {
		return
	}
	if u.Semantic == nil {
		u.Semantic = &ForecastSemanticResonance{}
	}
	u.Semantic.Score = fr.Score
	u.Semantic.Band = fr.Band
}

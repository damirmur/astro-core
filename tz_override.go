package main

// tz_override.go — ручное смещение UTC вместо пояса города.
//
// Зачем: пояс города из геокодера не всегда верен (спорные регионы, старые
// карты, «Донецк/Луганск»), а таблиц исключений и автоопределения спорных
// зон мы сознательно не держим. Клиент при необходимости сам задаёт смещение:
// параметр utc_offset (часы -12…+14, можно дробные: 5.5 — это UTC+05:30)
// заменяет пояс города при переводе местного времени в UTC и в подписях. Координаты и дома не меняются —
// значит, карта остаётся той же, меняется только привязка настенного времени.
//
// Приоритет: явно заданное смещение → пояс города. Без параметра поведение
// прежнее (пояс города, а в координатном режиме — UTC).

import (
	"fmt"
	"math"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/damirmur/swisseph_build/pkg/interactive"
)

// Пределы ручного смещения: ровно диапазон реальных зон UTC−12…+14.
// Арифметика та же, что у пояса города, поэтому расширять его незачем.
const (
	minUTCOffset = -12
	maxUTCOffset = 14
)

// optionalUTCOffset читает необязательное ручное смещение из query.
// nil — параметр не передан (работаем по поясу города). Дробные значения
// допустимы и округляются до минуты: 5.5 — это UTC+05:30 (Индия), 5.75 —
// UTC+05:45 (Непал). Секундная точность зонам не нужна, а «5.5001» из
// вычислений клиента должен давать тот же пояс, что и «5.5».
func optionalUTCOffset(q url.Values, name string) (*float64, error) {
	raw := strings.TrimSpace(q.Get(name))
	if raw == "" {
		return nil, nil
	}
	v, err := strconv.ParseFloat(raw, 64)
	if err != nil || math.IsNaN(v) || math.IsInf(v, 0) {
		return nil, fmt.Errorf("параметр '%s' (смещение от UTC в часах, %d…%d, можно дробное): %q", name, minUTCOffset, maxUTCOffset, raw)
	}
	v = math.Round(v*60) / 60
	if v < minUTCOffset || v > maxUTCOffset {
		return nil, fmt.Errorf("параметр '%s' вне диапазона %d…%d: %s", name, minUTCOffset, maxUTCOffset, raw)
	}
	return &v, nil
}

// utcOffsetLabel — подпись смещения в формате IANA-подобных фиксированных зон:
// «UTC», «UTC+03:00», «UTC-05:00». Тот же вид, что у зон daily.json и у
// редактора карт (charts-db/chartTime.js, offsetLabel).
func utcOffsetLabel(hours float64) string {
	if math.Abs(hours) < 1e-9 {
		return "UTC"
	}
	sign := "+"
	if hours < 0 {
		sign = "-"
		hours = -hours
	}
	hh := int(math.Floor(hours))
	mm := int(math.Round((hours - float64(hh)) * 60))
	if mm >= 60 {
		hh++
		mm -= 60
	}
	return fmt.Sprintf("UTC%s%02d:%02d", sign, hh, mm)
}

// fixedZone — фиксированная зона смещения (с точностью до минуты). DST не
// применяется: клиент выбрал конкретное смещение на конкретный момент, и
// повторное «уточнение» по историческим правилам зоны сломало бы именно то,
// что он исправлял.
func fixedZone(hours float64) *time.Location {
	return time.FixedZone(utcOffsetLabel(hours), int(math.Round(hours*60))*60)
}

// splitDateTime разбирает «YYYY-MM-DD HH:MM» на дату и время. Строка без
// времени возвращает пустое время — вызывающий подставляет своё умолчание.
func splitDateTime(s string) (date, tm string) {
	s = strings.TrimSpace(s)
	if i := strings.IndexAny(s, " T"); i > 0 {
		return strings.TrimSpace(s[:i]), strings.TrimSpace(s[i+1:])
	}
	return s, ""
}

// wallTimeAt переводит настенное время в UTC по заданной зоне.
func wallTimeAt(dateStr, timeStr string, loc *time.Location) (time.Time, error) {
	date, tm := splitDateTime(dateStr)
	if tm == "" {
		tm = strings.TrimSpace(timeStr)
	}
	if tm == "" {
		tm = "12:00"
	}
	t, err := time.ParseInLocation("2006-01-02 15:04", date+" "+tm, loc)
	if err != nil {
		return time.Time{}, err
	}
	return t.UTC(), nil
}

// resolveGeoAndTimeAt — resolveGeoAndTime с ручным смещением. Координаты и
// пояс города берутся из геокодера, а момент считается по выбранному смещению.
// offset == nil — прежнее поведение (пояс города).
func resolveGeoAndTimeAt(city, dateStr, timeStr string, offset *float64) (*interactive.GeoData, time.Time, error) {
	if offset == nil {
		return resolveGeoAndTime(city, dateStr, timeStr)
	}
	gd, _, err := resolveGeoAndTime(city, dateStr, timeStr)
	if err != nil {
		return nil, time.Time{}, err
	}
	utcTime, err := wallTimeAt(dateStr, timeStr, fixedZone(*offset))
	if err != nil {
		return nil, time.Time{}, err
	}
	return gd, utcTime, nil
}

// geoInfo — geo ответа расчётных ручек. Повторяет astro.GeoInfo и добавляет
// два поля: фактический пояс города (city_timezone) и признак переопределения.
// Нужно, чтобы клиент мог показать «по городу UTC+3, считаем UTC+5».
type geoInfo struct {
	City         string  `json:"city,omitempty"`
	Latitude     float64 `json:"latitude"`
	Longitude    float64 `json:"longitude"`
	Timezone     string  `json:"timezone"`
	UTCOffset    float64 `json:"utc_offset"`
	CityTimezone string  `json:"city_timezone,omitempty"`
	TZOverride   bool    `json:"tz_override,omitempty"`
}

// geoFrom собирает geo ответа: при ручном смещении подпись пояса — UTC±N,
// а фактический пояс города уходит в city_timezone. Без смещения — как было.
func geoFrom(gd *interactive.GeoData, offset *float64) geoInfo {
	g := geoInfo{
		City:      gd.City,
		Latitude:  gd.Latitude,
		Longitude: gd.Longitude,
		Timezone:  gd.Timezone,
		UTCOffset: gd.UTCOffset,
	}
	if offset != nil {
		// В координатном режиме города нет (gd.Timezone == "UTC"): подпись
		// «фактический пояс города» там была бы фикцией.
		if gd.Timezone != "" && gd.Timezone != "UTC" {
			g.CityTimezone = gd.Timezone
		}
		g.Timezone = utcOffsetLabel(*offset)
		g.UTCOffset = *offset
		g.TZOverride = true
	}
	return g
}

// geoInfoPair — geo синастрии (две карты), как astro.GeoInfoPair.
type geoInfoPair struct {
	Chart1 geoInfo `json:"chart1"`
	Chart2 geoInfo `json:"chart2"`
}

// natalPeriodGeoInfo — geo natal-period: пояс рождения и пояс окна транзитов
// могут отличаться (ручное смещение задаётся только для окна).
type natalPeriodGeoInfo struct {
	Natal  geoInfo `json:"natal"`
	Period geoInfo `json:"period"`
}

// returnsGeoInfo — geo возвратов: натал и опорная транзитная дата.
type returnsGeoInfo struct {
	Natal geoInfo `json:"natal"`
	Ref   geoInfo `json:"ref"`
}

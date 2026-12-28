package main

// horoscope_signs.go — справочник знаков и пути хранилища SEO-гороскопов
// (/horoscope/{sign}/{period}/ на сайте).
//
// Слюги знаков единые для всех языков: aries…pisces. Индекс знака совпадает
// с нумерацией astro.GetSignRu (0 — Овен, 7 — Скорпион).

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

const (
	horoscopeSchema      = 1
	horoscopeDailyDir    = "daily"
	horoscopeStateGemma  = "gemma"
	horoscopeStateDraft  = "google_draft"
	horoscopeStatePolish = "polished"
)

type horoscopeSignDef struct {
	Idx  int
	Slug string
	Ru   string
	En   string
}

var horoscopeSigns = [12]horoscopeSignDef{
	{0, "aries", "Овен", "Aries"},
	{1, "taurus", "Телец", "Taurus"},
	{2, "gemini", "Близнецы", "Gemini"},
	{3, "cancer", "Рак", "Cancer"},
	{4, "leo", "Лев", "Leo"},
	{5, "virgo", "Дева", "Virgo"},
	{6, "libra", "Весы", "Libra"},
	{7, "scorpio", "Скорпион", "Scorpio"},
	{8, "sagittarius", "Стрелец", "Sagittarius"},
	{9, "capricorn", "Козерог", "Capricorn"},
	{10, "aquarius", "Водолей", "Aquarius"},
	{11, "pisces", "Рыбы", "Pisces"},
}

// horoscopeSignBySlug — знак по слюгу (в нижнем регистре) или индексу.
// Пустое/неизвестное значение — false.
func horoscopeSignBySlug(raw string) (horoscopeSignDef, bool) {
	s := strings.ToLower(strings.TrimSpace(raw))
	if s == "" {
		return horoscopeSignDef{}, false
	}
	if n, err := strconv.Atoi(s); err == nil {
		if n >= 0 && n < len(horoscopeSigns) {
			return horoscopeSigns[n], true
		}
		return horoscopeSignDef{}, false
	}
	for _, d := range horoscopeSigns {
		if d.Slug == s || strings.ToLower(d.Ru) == s || strings.ToLower(d.En) == s {
			return d, true
		}
	}
	return horoscopeSignDef{}, false
}

func horoscopeSignName(d horoscopeSignDef, lang string) string {
	if lang == "ru" {
		return d.Ru
	}
	return d.En
}

// horoscopeStoreDir — корень хранилища гороскопов. Рядом с forecast:
// по умолчанию html/data/horoscope, переопределяется HOROSCOPE_STORE_DIR.
func horoscopeStoreDir() string {
	if v := strings.TrimSpace(os.Getenv("HOROSCOPE_STORE_DIR")); v != "" {
		return v
	}
	return filepath.Join("html", "data", "horoscope")
}

// horoscopeDailyPath — файл дневного прогноза знака:
// <store>/daily/<YYYY-MM-DD>/<lang>/<slug>.json.
func horoscopeDailyPath(date, lang, slug string) string {
	return filepath.Join(horoscopeStoreDir(), horoscopeDailyDir, date, lang, slug+".json")
}

// horoscopeDailyDirPath — каталог дня (для очистки устаревших дат).
func horoscopeDailyDirPath(date string) string {
	return filepath.Join(horoscopeStoreDir(), horoscopeDailyDir, date)
}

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
	horoscopeWeeklyDir   = "weekly"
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

// horoscopeSignNames — названия знаков для метаданных файлов/API на всех языках.
var horoscopeSignNames = map[string][12]string{
	"ru":    {"Овен", "Телец", "Близнецы", "Рак", "Лев", "Дева", "Весы", "Скорпион", "Стрелец", "Козерог", "Водолей", "Рыбы"},
	"en":    {"Aries", "Taurus", "Gemini", "Cancer", "Leo", "Virgo", "Libra", "Scorpio", "Sagittarius", "Capricorn", "Aquarius", "Pisces"},
	"fr":    {"Bélier", "Taureau", "Gémeaux", "Cancer", "Lion", "Vierge", "Balance", "Scorpion", "Sagittaire", "Capricorne", "Verseau", "Poissons"},
	"de":    {"Widder", "Stier", "Zwillinge", "Krebs", "Löwe", "Jungfrau", "Waage", "Skorpion", "Schütze", "Steinbock", "Wassermann", "Fische"},
	"es":    {"Aries", "Tauro", "Géminis", "Cáncer", "Leo", "Virgo", "Libra", "Escorpio", "Sagitario", "Capricornio", "Acuario", "Piscis"},
	"pt-br": {"Áries", "Touro", "Gêmeos", "Câncer", "Leão", "Virgem", "Libra", "Escorpião", "Sagitário", "Capricórnio", "Aquário", "Peixes"},
	"it":    {"Ariete", "Toro", "Gemelli", "Cancro", "Leone", "Vergine", "Bilancia", "Scorpione", "Sagittario", "Capricorno", "Acquario", "Pesci"},
}

func horoscopeSignName(d horoscopeSignDef, lang string) string {
	if names, ok := horoscopeSignNames[lang]; ok && d.Idx >= 0 && d.Idx < len(names) {
		return names[d.Idx]
	}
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

// horoscopeWeeklyPath — файл недельного прогноза знака:
// <store>/weekly/<YYYY-MM-DD>/<lang>/<slug>.json (дата — понедельник недели).
func horoscopeWeeklyPath(weekStart, lang, slug string) string {
	return filepath.Join(horoscopeStoreDir(), horoscopeWeeklyDir, weekStart, lang, slug+".json")
}

// horoscopeWeeklyDirPath — каталог недели (для очистки устаревших недель).
func horoscopeWeeklyDirPath(weekStart string) string {
	return filepath.Join(horoscopeStoreDir(), horoscopeWeeklyDir, weekStart)
}

package main

// daily_langs.go — языки ежедневного прогноза и локализованный детерминированный
// текст дня (без ИИ и Google).

import (
	"fmt"
	"strings"
	"time"
)

// Языки сайта для ежедневного прогноза. RU — генерация Gemma; остальные —
// Google-черновик и вычитка Gemma.
var dailyLangs = []string{"ru", "en", "fr", "de", "es", "pt-br", "it"}

const (
	dailyStateGemma    = "gemma"        // RU-генерация локальной моделью
	dailyStateDraft    = "google_draft" // Google-черновик, ожидает вычитки
	dailyStatePolished = "polished"     // вычитано Gemma (или легаси EN)
)

func dailyNormalizeLang(lang string) string {
	lang = strings.ToLower(strings.TrimSpace(lang))
	for _, l := range dailyLangs {
		if l == lang {
			return l
		}
	}
	return ""
}

// dailyTaskLangs — языки из params.languages, иначе все 7; RU всегда первый.
func dailyTaskLangs(p map[string]any) []string {
	var raw []string
	if p != nil {
		switch v := p["languages"].(type) {
		case []any:
			for _, x := range v {
				if s, ok := x.(string); ok {
					raw = append(raw, s)
				}
			}
		case []string:
			raw = append(raw, v...)
		}
	}
	seen := map[string]bool{}
	out := make([]string, 0, len(dailyLangs))
	if len(raw) == 0 {
		raw = dailyLangs
	}
	// RU всегда первым — от него делаются переводы.
	out = append(out, "ru")
	seen["ru"] = true
	for _, s := range raw {
		if l := dailyNormalizeLang(s); l != "" && !seen[l] {
			seen[l] = true
			out = append(out, l)
		}
	}
	return out
}

// dailyGoogleLang — код языка для бесплатного Google Translate.
func dailyGoogleLang(lang string) string {
	if lang == "pt-br" {
		return "pt"
	}
	return lang
}

var dailyWeekdaysByLang = map[string][7]string{
	"ru":    {"Воскресенье", "Понедельник", "Вторник", "Среда", "Четверг", "Пятница", "Суббота"},
	"en":    {"Sunday", "Monday", "Tuesday", "Wednesday", "Thursday", "Friday", "Saturday"},
	"fr":    {"Dimanche", "Lundi", "Mardi", "Mercredi", "Jeudi", "Vendredi", "Samedi"},
	"de":    {"Sonntag", "Montag", "Dienstag", "Mittwoch", "Donnerstag", "Freitag", "Samstag"},
	"es":    {"Domingo", "Lunes", "Martes", "Miércoles", "Jueves", "Viernes", "Sábado"},
	"pt-br": {"Domingo", "Segunda-feira", "Terça-feira", "Quarta-feira", "Quinta-feira", "Sexta-feira", "Sábado"},
	"it":    {"Domenica", "Lunedì", "Martedì", "Mercoledì", "Giovedì", "Venerdì", "Sabato"},
}

var dailyQuartersByLang = map[string][4]string{
	"ru":    {"I четверть", "II четверть", "III четверть", "IV четверть"},
	"en":    {"first quarter", "second quarter", "third quarter", "fourth quarter"},
	"fr":    {"1er quartier", "2e quartier", "3e quartier", "4e quartier"},
	"de":    {"1. Viertel", "2. Viertel", "3. Viertel", "4. Viertel"},
	"es":    {"1.er cuarto", "2.º cuarto", "3.er cuarto", "4.º cuarto"},
	"pt-br": {"1º quarto", "2º quarto", "3º quarto", "4º quarto"},
	"it":    {"1º quarto", "2º quarto", "3º quarto", "4º quarto"},
}

var dailyLunarUnitByLang = map[string]string{
	"ru": "л.д.", "en": "l.d.", "fr": "j. lunaire", "de": "Mondtag",
	"es": "d. lunar", "pt-br": "d. lunar", "it": "g. lunare",
}

var dailyTimeWordByLang = map[string]string{
	"ru": "Время", "en": "Time", "fr": "Heure", "de": "Zeit",
	"es": "Hora", "pt-br": "Hora", "it": "Ora",
}

var dailyMskLabelByLang = map[string]string{
	"ru": "мск", "en": "MSK", "fr": "MSK", "de": "MSK",
	"es": "MSK", "pt-br": "MSK", "it": "MSK",
}

var dailyEclipseBodyByLang = map[string][2]string{
	"ru":    {"Солнечное", "Лунное"},
	"en":    {"Solar eclipse", "Lunar eclipse"},
	"fr":    {"Éclipse solaire", "Éclipse lunaire"},
	"de":    {"Sonnenfinsternis", "Mondfinsternis"},
	"es":    {"Eclipse solar", "Eclipse lunar"},
	"pt-br": {"Eclipse solar", "Eclipse lunar"},
	"it":    {"Eclissi solare", "Eclissi lunare"},
}

var dailyEclipseKindByLang = map[string]map[string]string{
	"ru":    {"total": "полное", "annular": "кольцеобразное", "hybrid": "гибридное", "partial": "частное", "penumbral": "полутеневое"},
	"en":    {"total": "total", "annular": "annular", "hybrid": "hybrid", "partial": "partial", "penumbral": "penumbral"},
	"fr":    {"total": "totale", "annular": "annulaire", "hybrid": "hybride", "partial": "partielle", "penumbral": "pénombrale"},
	"de":    {"total": "total", "annular": "ringförmig", "hybrid": "hybrid", "partial": "partiell", "penumbral": "penumbral"},
	"es":    {"total": "total", "annular": "anular", "hybrid": "híbrido", "partial": "parcial", "penumbral": "penumbral"},
	"pt-br": {"total": "total", "annular": "anular", "hybrid": "híbrido", "partial": "parcial", "penumbral": "penumbral"},
	"it":    {"total": "totale", "annular": "anulare", "hybrid": "ibrida", "partial": "parziale", "penumbral": "penombrale"},
}

func dailyLangOr(lang, def string) string {
	if l := dailyNormalizeLang(lang); l != "" {
		return l
	}
	return def
}

func dailyWeekdayLang(t time.Time, lang string) string {
	lang = dailyLangOr(lang, "ru")
	if arr, ok := dailyWeekdaysByLang[lang]; ok {
		return arr[int(t.Weekday())]
	}
	return dailyWeekdaysByLang["ru"][int(t.Weekday())]
}

func dailyQuarterNameLang(lunarDay int, lang string) string {
	q := (lunarDay-1)/7 + 1
	if q < 1 {
		q = 1
	}
	if q > 4 {
		q = 4
	}
	lang = dailyLangOr(lang, "ru")
	if arr, ok := dailyQuartersByLang[lang]; ok {
		return arr[q-1]
	}
	return dailyQuartersByLang["ru"][q-1]
}

func dailyLunarUnit(lang string) string {
	lang = dailyLangOr(lang, "ru")
	if s, ok := dailyLunarUnitByLang[lang]; ok {
		return s
	}
	return dailyLunarUnitByLang["ru"]
}

func dailyTimeWord(lang string) string {
	lang = dailyLangOr(lang, "ru")
	if s, ok := dailyTimeWordByLang[lang]; ok {
		return s
	}
	return dailyTimeWordByLang["ru"]
}

func dailyEclipseKindLang(kind, lang string) string {
	lang = dailyLangOr(lang, "ru")
	if m, ok := dailyEclipseKindByLang[lang]; ok {
		if s, ok := m[kind]; ok {
			return s
		}
	}
	if m, ok := dailyEclipseKindByLang["ru"]; ok {
		if s, ok := m[kind]; ok {
			return s
		}
	}
	return kind
}

// dailyTextZoneLabelLang — подпись пояса в готовом тексте дня: «мск» для
// Москвы, «UTC+6» для мультизонных файлов.
func dailyTextZoneLabelLang(loc *time.Location, lang string) string {
	lang = dailyLangOr(lang, "ru")
	if loc == nil {
		return "UTC"
	}
	if loc.String() == dailyDefaultTZ {
		if s, ok := dailyMskLabelByLang[lang]; ok {
			return s
		}
		return "мск"
	}
	_, off := time.Now().In(loc).Zone()
	return fmt.Sprintf("UTC%+d", off/3600)
}

package main

// textcheck.go — детерминированная проверка текста ежедневного прогноза
// (кодировка, U+FFFD, иероглифы/чужие письменности, вставки другого языка).
// Дублирует webx.TextProblem из site-cloud: у сервисов отдельные модули.
// Отбракованный ответ не пишется в daily.json — модель просят переписать.

import (
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

// dailyTextProblem возвращает причину отбраковки ("" — текст годен).
func dailyTextProblem(s, lang string) string {
	if !utf8.ValidString(s) {
		return "невалидный UTF-8"
	}
	if strings.ContainsRune(s, utf8.RuneError) {
		return "символ замены U+FFFD (битая кодировка)"
	}
	for _, r := range s {
		if r == '\n' || r == '\r' || r == '\t' {
			continue
		}
		if unicode.IsControl(r) {
			return "управляющие символы в тексте"
		}
		if unicode.In(r, unicode.Han, unicode.Hiragana, unicode.Katakana, unicode.Hangul,
			unicode.Arabic, unicode.Hebrew, unicode.Thai, unicode.Devanagari,
			unicode.Armenian, unicode.Georgian) {
			return "иероглифы/чужая письменность в тексте"
		}
	}
	lang = strings.ToLower(strings.TrimSpace(lang))
	if lang != "ru" && lang != "en" {
		return ""
	}
	clean := dailyHTMLTagRe.ReplaceAllString(s, " ")
	clean = dailyLinkRe.ReplaceAllString(clean, " ")
	clean = dailyBareDomainRe.ReplaceAllString(clean, " ")
	var cyrLetters, latLetters, cyrWords, latWords, latStop, cyrStop int
	for _, w := range dailyWordRe.FindAllString(clean, -1) {
		low := strings.ToLower(w)
		isCyr, isLat := false, false
		for _, r := range low {
			switch {
			case unicode.Is(unicode.Cyrillic, r):
				cyrLetters++
				isCyr = true
			case r >= 'a' && r <= 'z':
				latLetters++
				isLat = true
			}
		}
		if isCyr {
			cyrWords++
			if dailyRuStopWords[low] {
				cyrStop++
			}
		}
		if isLat {
			latWords++
			if dailyEnStopWords[low] {
				latStop++
			}
		}
	}
	const minLetters = 20
	switch lang {
	case "ru":
		if cyrLetters == 0 && latLetters >= minLetters {
			return "текст не на русском языке"
		}
		if latStop >= 4 {
			return "английские слова в русском тексте"
		}
		if latWords >= 15 && cyrWords > 0 && latWords > cyrWords {
			return "слишком много латиницы в русском тексте"
		}
	case "en":
		if latLetters == 0 && cyrLetters >= minLetters {
			return "текст не на английском языке"
		}
		if cyrStop >= 4 {
			return "русские слова в английском тексте"
		}
		if cyrWords >= 15 && latWords > 0 && cyrWords > latWords {
			return "слишком много кириллицы в английском тексте"
		}
	}
	return ""
}

// dailyLangRetryNote — добавка к промпту при повторе после отбраковки.
func dailyLangRetryNote(lang, reason string) string {
	if strings.HasPrefix(strings.ToLower(strings.TrimSpace(lang)), "en") {
		return "\n\nIMPORTANT: your previous answer was rejected (" + reason + "). Write the forecast again from scratch, plain English text only, with no Chinese/Japanese/Korean characters and no Russian sentences."
	}
	return "\n\nВАЖНО: предыдущий ответ отбракован (" + reason + "). Напиши прогноз заново, только на русском языке обычным текстом, без иероглифов (китайских, японских, корейских), других чужих письменностей и английских фраз."
}

var (
	dailyHTMLTagRe    = regexp.MustCompile(`<[^>]*>`)
	dailyLinkRe       = regexp.MustCompile(`(?i)(https?://\S+|www\.\S+|\b[\w.+-]+@[\w.-]+\.[a-z]{2,}\b|(?:^|[\s(])/[A-Za-z0-9._~%/?=&;#+-]+)`)
	dailyBareDomainRe = regexp.MustCompile(`(?i)\b[a-z0-9-]+(?:\.[a-z0-9-]+)*\.(?:ru|com|org|net|io|ai|html?|php|md|json|png|jpe?g|webp|svg|gif|css|js|pdf)\b(?:/\S*)?`)
	dailyWordRe       = regexp.MustCompile(`[\p{L}\p{N}]+`)
)

var dailyEnStopWords = map[string]bool{
	"the": true, "and": true, "you": true, "your": true, "this": true, "that": true,
	"with": true, "for": true, "from": true, "are": true, "is": true, "was": true,
	"will": true, "can": true, "not": true, "have": true, "has": true, "but": true,
	"what": true, "how": true, "why": true, "when": true, "which": true, "there": true,
	"their": true, "they": true, "we": true, "our": true, "it": true, "of": true,
	"to": true, "in": true, "on": true, "be": true, "as": true, "at": true,
}

var dailyRuStopWords = map[string]bool{
	"и": true, "в": true, "во": true, "не": true, "на": true, "что": true,
	"с": true, "со": true, "по": true, "это": true, "как": true, "для": true,
	"от": true, "до": true, "за": true, "из": true, "у": true, "к": true,
	"о": true, "об": true, "но": true, "а": true, "или": true, "вы": true,
	"он": true, "она": true, "они": true, "мы": true, "его": true, "её": true,
	"то": true, "же": true, "бы": true, "ли": true, "при": true,
}

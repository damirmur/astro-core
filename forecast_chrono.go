package main

// forecast_chrono.go — хронологическая нормализация текстов прогноза.
//
// Модель (и legacy-путь) может вернуть highlights/сферы/резонанс не по
// порядку дат. Здесь детерминированно сортируем:
//   - highlights по дате (forecastSortHighlights);
//   - резонансные окна по началу периода (forecastSortResonanceWindows);
//   - предложения сфер по самой ранней дате периода (forecastSortSpheresChronology).
//
// Внутри предложения порядок дат проверяется отдельно (валидатор structured):
// переставлять фрагменты одного предложения без потери смысла нельзя, поэтому
// при нарушении модель просят переписать ответ. Для месячных юнитов
// «начало/середина/конец месяца» получают месяц юнита, а не январь.

import (
	"regexp"
	"sort"
	"strconv"
	"strings"
	"unicode"
)

const forecastChronologyPromptRule = "\n\nХРОНОЛОГИЯ: все даты, периоды, конфигурации и события перечисляй строго по возрастанию даты начала — от раннего к позднему. Не начинай список с более позднего периода. Каждый новый период оформляй отдельным предложением; не смешивай несколько периодов в одном предложении."

type forecastChronoKey struct {
	Year  int
	Month int
	Day   int
}

func (k forecastChronoKey) valid() bool { return k.Month >= 1 && k.Month <= 12 }

func (k forecastChronoKey) value() int {
	return k.Year*10000 + k.Month*100 + k.Day
}

func (k forecastChronoKey) less(o forecastChronoKey) bool {
	if k.Year != o.Year {
		return k.Year < o.Year
	}
	if k.Month != o.Month {
		return k.Month < o.Month
	}
	return k.Day < o.Day
}

var forecastRuMonthRe = regexp.MustCompile(`(?i)(январ[а-яё]*|феврал[а-яё]*|март[а-яё]*|апрел[а-яё]*|ма[йяею]|июн[а-яё]*|июл[а-яё]*|август[а-яё]*|сентябр[а-яё]*|октябр[а-яё]*|ноябр[а-яё]*|декабр[а-яё]*)`)

var forecastChronoRangeEndRe = regexp.MustCompile(`(?i)(\d{1,2})\s*[–—−-]\s*(\d{1,2})$`)
var forecastChronoDayBeforeRe = regexp.MustCompile(`(?i)(\d{1,2})(?:st|nd|rd|th|er|e|º|°|\.)?\s*(?:(?:de|di|del|du|of|d['’])\s*)?$`)
var forecastChronoDayAfterRe = regexp.MustCompile(`(?i)^\s*(?:(?:de|di|del|du|of|d['’])\s*)?(\d{1,2})(?:\s*[–—−-]\s*\d{1,2})?(?:st|nd|rd|th|er|e|º|°|\.)?(?:[^0-9]|$)`)
var forecastChronoYearAfterRe = regexp.MustCompile(`^\s*(?:года|г\.?|,)?\s*(1[89]\d{2}|20\d{2})\b`)
var forecastChronoAnyYearRe = regexp.MustCompile(`\b(1[89]\d{2}|20\d{2})\b`)
var forecastChronoOpenEndRe = regexp.MustCompile(`(?i)(?:^|[\s(])(?:до|until|till|jusqu['’]?\s*(?:à|au|a)?|bis|hasta|até|ate|fino\s+a)\s*(?:\d{1,2}(?:\.)?\s*(?:[–—−-]\s*\d{1,2}\s*)?)?$`)
var forecastChronoContinuationRe = regexp.MustCompile(`(?i)(?:^|[\s,])(?:по|до|к|ко|около|вблизи|ближе|пик|пика|пике|пиком|пику|peak|around|near|until|till|bis|hasta|até|ate|fine|fino|vers|environ|circa|особенно|to|au|à|a)\s*(?:\d{1,2}(?:[.,])?(?:\s*[–—−-]\s*\d{1,2})?\s*)?$`)
var forecastChronoRangeConnectorRe = regexp.MustCompile(`(?i)(?:^|[\s,])(?:по|до|to|until|till|bis|hasta|até|ate|jusqu|fino\s+a)(?:\s|$)`)
var forecastChronoStartYearRe = regexp.MustCompile(`(?i)(?:^|[\s(])(?:(?:с|в|к|от|со)\s+)?(?:начал[а-яё]*|начал[ео]|началу)\s+(?:года|году)|(?:beginning|start)\s+of\s+the\s+year|début\s+de\s+l['’]année|debut\s+de\s+l['’]annee|anfang\s+des\s+jahres|jahresanfang|(?:inicio|principio)\s+del\s+año|(?:início|inicio)\s+do\s+ano|inizio\s+dell['’]anno`)
var forecastChronoEndYearRe = regexp.MustCompile(`(?i)(?:^|[\s(])(?:(?:в|до|к|под)\s+)?(?:конец|конце|конца|концу)\s+(?:года|году)|(?:end)\s+of\s+the\s+year|fin\s+de\s+l['’]année|fin\s+de\s+l['’]annee|ende\s+des\s+jahres|jahresende|final\s+del\s+año|(?:final|fim)\s+do\s+ano|fine\s+dell['’]anno`)
var forecastChronoStartMonthRe = regexp.MustCompile(`(?i)(?:начал[а-яё]*|начал[ео]|началу)\s+месяца|(?:beginning|start)\s+of\s+the\s+month|début\s+du\s+mois|anfang\s+des\s+monats|(?:inicio|principio)\s+del\s+mes|início\s+do\s+mês|inizio\s+del\s+mese`)
var forecastChronoMidMonthRe = regexp.MustCompile(`(?i)(?:середин[а-яё]*)\s+месяца|middle\s+of\s+the\s+month|milieu\s+du\s+mois|mitte\s+des\s+monats|(?:mediados|mitad)\s+del\s+mes|meados\s+do\s+mês|metà\s+del\s+mese`)
var forecastChronoEndMonthRe = regexp.MustCompile(`(?i)(?:конец|конце|конца|концу)\s+месяца|(?:end)\s+of\s+the\s+month|fin\s+du\s+mois|ende\s+des\s+monats|final\s+del\s+mes|final\s+do\s+mês|fine\s+del\s+mese`)

func forecastRuMonthNum(w string) int {
	w = strings.ToLower(strings.TrimSpace(w))
	if w == "" {
		return 0
	}
	prefixes := []struct {
		p string
		m int
	}{
		{"январ", 1}, {"феврал", 2}, {"март", 3}, {"апрел", 4},
		{"май", 5}, {"мая", 5}, {"маю", 5}, {"маем", 5}, {"мае", 5}, {"июн", 6}, {"июл", 7},
		{"август", 8}, {"сентябр", 9}, {"октябр", 10}, {"ноябр", 11}, {"декабр", 12},
	}
	for _, x := range prefixes {
		if strings.HasPrefix(w, x.p) {
			return x.m
		}
	}
	return 0
}

func forecastChronoPrefixMonthDay(prefix string) int {
	p := strings.TrimRight(prefix, " \t")
	if m := forecastChronoRangeEndRe.FindStringSubmatch(p); m != nil {
		if n, err := strconv.Atoi(m[1]); err == nil && n >= 1 && n <= 31 {
			return n
		}
	}
	if m := forecastChronoDayBeforeRe.FindStringSubmatch(p); m != nil {
		if n, err := strconv.Atoi(m[1]); err == nil && n >= 1 && n <= 31 {
			return n
		}
	}
	return 0
}

type forecastChronoHit struct {
	pos          int
	key          forecastChronoKey
	continuation bool
	explicitYear bool
}

// forecastSentenceDateMatches — даты/периоды в предложении в порядке текста.
// defaultMonth используется для относительных «в начале/середине/конце месяца».
func forecastSentenceDateMatches(s string, defaultYear, defaultMonth int) []forecastChronoHit {
	var hits []forecastChronoHit
	// Если год юнита не задан, неявные даты относим к первому явному году
	// предложения.
	sentenceYear := defaultYear
	if sentenceYear == 0 {
		if m := forecastChronoAnyYearRe.FindStringSubmatch(s); m != nil {
			if n, err := strconv.Atoi(m[1]); err == nil {
				sentenceYear = n
			}
		}
	}
	ctxMonth := defaultMonth
	if ctxMonth < 1 || ctxMonth > 12 {
		ctxMonth = 1
	}
	// Относительные «начало/конец года/месяца».
	for _, mt := range forecastChronoStartYearRe.FindAllStringIndex(s, -1) {
		hits = append(hits, forecastChronoHit{pos: mt[0], key: forecastChronoKey{Year: sentenceYear, Month: 1, Day: 1}})
	}
	for _, mt := range forecastChronoEndYearRe.FindAllStringIndex(s, -1) {
		hits = append(hits, forecastChronoHit{pos: mt[0], key: forecastChronoKey{Year: sentenceYear, Month: 12, Day: 1}})
	}
	for _, mt := range forecastChronoStartMonthRe.FindAllStringIndex(s, -1) {
		hits = append(hits, forecastChronoHit{pos: mt[0], key: forecastChronoKey{Year: sentenceYear, Month: ctxMonth, Day: 1}})
	}
	for _, mt := range forecastChronoMidMonthRe.FindAllStringIndex(s, -1) {
		hits = append(hits, forecastChronoHit{pos: mt[0], key: forecastChronoKey{Year: sentenceYear, Month: ctxMonth, Day: 15}})
	}
	for _, mt := range forecastChronoEndMonthRe.FindAllStringIndex(s, -1) {
		hits = append(hits, forecastChronoHit{pos: mt[0], key: forecastChronoKey{Year: sentenceYear, Month: ctxMonth, Day: 25}})
	}
	// Даты с названием месяца.
	for _, mt := range forecastRuMonthRe.FindAllStringSubmatchIndex(s, -1) {
		word := s[mt[0]:mt[1]]
		month := forecastRuMonthNum(word)
		if month == 0 {
			continue
		}
		preStart := mt[0] - 48
		if preStart < 0 {
			preStart = 0
		}
		prefix := s[preStart:mt[0]]
		postEnd := mt[1] + 40
		if postEnd > len(s) {
			postEnd = len(s)
		}
		suffix := s[mt[1]:postEnd]
		day := forecastChronoPrefixMonthDay(prefix)
		if day == 0 {
			if m := forecastChronoDayAfterRe.FindStringSubmatch(suffix); m != nil {
				if n, err := strconv.Atoi(m[1]); err == nil && n >= 1 && n <= 31 {
					day = n
				}
			}
		}
		preLower := strings.ToLower(prefix)
		if day == 0 {
			switch {
			case strings.Contains(preLower, "середин") || strings.Contains(preLower, "mid") ||
				strings.Contains(preLower, "medio") || strings.Contains(preLower, "meio") ||
				strings.Contains(preLower, "metà") || strings.Contains(preLower, "metа"):
				day = 15
			case strings.Contains(preLower, "конец") || strings.Contains(preLower, "конце") ||
				strings.Contains(preLower, "конца") || strings.Contains(preLower, "end") ||
				strings.Contains(preLower, "fin ") || strings.Contains(preLower, "fin\""):
				day = 25
			default:
				day = 1
			}
		}
		year := sentenceYear
		explicitYear := false
		if m := forecastChronoYearAfterRe.FindStringSubmatch(suffix); m != nil {
			if n, err := strconv.Atoi(m[1]); err == nil {
				year = n
				explicitYear = true
			}
		}
		// Открытый конец периода «до 3 сентября»: начало влияния — с начала года.
		// Но если в предложении до «до» уже была дата — это конец периода, а не
		// его начало (например, «17 августа bis 3 октября»).
		openMatch := forecastChronoOpenEndRe.FindStringSubmatchIndex(prefix)
		openEnd := openMatch != nil
		if openEnd {
			globalBefore := s[:preStart+openMatch[0]]
			if forecastChronoAnyYearRe.MatchString(globalBefore) || forecastRuMonthRe.MatchString(globalBefore) ||
				regexp.MustCompile(`\d`).MatchString(globalBefore) {
				openEnd = false
			}
		}
		if openEnd {
			month = 1
			day = 1
		}
		// Дата после «по/до/пик/около…» — конец или пик уже начатого периода,
		// а не начало нового. При хронологической проверке её пропускаем,
		// если в предложении уже была стартовая дата.
		cont := forecastChronoContinuationRe.MatchString(prefix)
		hits = append(hits, forecastChronoHit{
			pos: mt[0], key: forecastChronoKey{Year: year, Month: month, Day: day},
			continuation: cont, explicitYear: explicitYear,
		})
	}
	sort.SliceStable(hits, func(i, j int) bool { return hits[i].pos < hits[j].pos })
	// Переход через декабрь→январь в диапазоне «с 20 декабря по 2 января»:
	// без явного года январь относится к следующему году; если явный год у
	// января, декабрь перед ним — к предыдущему.
	for i := 1; i < len(hits); i++ {
		prev := &hits[i-1]
		cur := &hits[i]
		if !prev.key.valid() || !cur.key.valid() {
			continue
		}
		if cur.key.Month >= prev.key.Month {
			continue
		}
		between := ""
		if prev.pos <= cur.pos && prev.pos >= 0 && cur.pos <= len(s) {
			between = s[prev.pos:cur.pos]
		}
		if !forecastChronoRangeConnectorRe.MatchString(between) {
			continue
		}
		if !cur.explicitYear && cur.key.Year <= prev.key.Year {
			cur.key.Year = prev.key.Year + 1
		} else if cur.explicitYear && !prev.explicitYear && cur.key.Year == prev.key.Year {
			prev.key.Year = cur.key.Year - 1
		}
	}
	return hits
}

func forecastSentenceDateKeys(s string, defaultYear, defaultMonth int) []forecastChronoKey {
	matches := forecastSentenceDateMatches(s, defaultYear, defaultMonth)
	out := make([]forecastChronoKey, 0, len(matches))
	seenStart := false
	for _, m := range matches {
		if !m.key.valid() {
			continue
		}
		if m.continuation && seenStart {
			continue
		}
		seenStart = true
		out = append(out, m.key)
	}
	return out
}

func forecastIsAbbrevDot(rs []rune, dot int) bool {
	i := dot - 1
	for i >= 0 && (rs[i] == ' ' || rs[i] == '\t' || rs[i] == '\n') {
		i--
	}
	if i < 0 {
		return false
	}
	start := i
	for start > 0 && unicode.IsLetter(rs[start-1]) {
		start--
	}
	w := strings.ToLower(string(rs[start : i+1]))
	if len([]rune(w)) == 1 {
		return true
	}
	switch w {
	case "т", "е", "г", "гг", "д", "п", "см", "рис", "ср", "в", "к", "н", "пр":
		return true
	}
	return false
}

func forecastSplitSentences(s string) []string {
	rs := []rune(strings.TrimSpace(s))
	if len(rs) == 0 {
		return nil
	}
	var out []string
	start := 0
	for i := 0; i < len(rs); i++ {
		ch := rs[i]
		if ch != '.' && ch != '!' && ch != '?' && ch != '…' {
			continue
		}
		if ch == '.' && forecastIsAbbrevDot(rs, i) {
			continue
		}
		j := i + 1
		for j < len(rs) && (rs[j] == '.' || rs[j] == '!' || rs[j] == '?' || rs[j] == '…') {
			j++
		}
		if j >= len(rs) {
			out = append(out, strings.TrimSpace(string(rs[start:j])))
			start = j
			break
		}
		if rs[j] != ' ' && rs[j] != '\t' && rs[j] != '\n' {
			continue
		}
		k := j
		for k < len(rs) && (rs[k] == ' ' || rs[k] == '\t' || rs[k] == '\n') {
			k++
		}
		if k >= len(rs) {
			out = append(out, strings.TrimSpace(string(rs[start:j])))
			start = len(rs)
			break
		}
		next := rs[k]
		if unicode.IsUpper(next) || unicode.IsDigit(next) {
			out = append(out, strings.TrimSpace(string(rs[start:j])))
			start = k
			i = k - 1
		}
	}
	if start < len(rs) {
		if tail := strings.TrimSpace(string(rs[start:])); tail != "" {
			out = append(out, tail)
		}
	}
	return out
}

// forecastSortProseChronology — сортирует предложения текста по самой ранней
// дате периода. Предложения без дат остаются на месте относительно предыдущей
// даты (вступление — в начале). month задаёт месяц юнита для «в конце месяца».
func forecastSortProseChronology(text string, year, month int) string {
	sentences := forecastSplitSentences(text)
	if len(sentences) < 2 {
		return strings.TrimSpace(text)
	}
	type item struct {
		text  string
		key   int
		order int
	}
	items := make([]item, len(sentences))
	prevKey := -1 << 30
	for i, s := range sentences {
		keys := forecastSentenceDateKeys(s, year, month)
		key := prevKey
		if len(keys) > 0 {
			best := keys[0]
			for _, k := range keys[1:] {
				if k.less(best) {
					best = k
				}
			}
			key = best.value()
			prevKey = key
		}
		items[i] = item{text: s, key: key, order: i}
	}
	sort.SliceStable(items, func(i, j int) bool { return items[i].key < items[j].key })
	out := make([]string, len(items))
	for i, it := range items {
		out[i] = it.text
	}
	return strings.Join(out, " ")
}

// forecastSphereChronologyProblems — даты внутри одного предложения сферы
// должны идти по возрастанию (иначе перестановкой предложений не исправить).
func forecastSphereChronologyProblems(key string, text string, year, month int) []string {
	var errs []string
	for _, s := range forecastSplitSentences(text) {
		keys := forecastSentenceDateKeys(s, year, month)
		for i := 1; i < len(keys); i++ {
			if keys[i].less(keys[i-1]) {
				errs = append(errs, "сфера "+key+": периоды внутри предложения идут не по хронологии — перечисли их от раннего к позднему")
				break
			}
		}
	}
	return errs
}

func forecastSortSpheresChronology(in map[string]string, year, month int) map[string]string {
	if len(in) == 0 {
		return in
	}
	out := make(map[string]string, len(in))
	for k, v := range in {
		out[k] = forecastSortProseChronology(v, year, month)
	}
	return out
}

func forecastSortHighlights(hs []ForecastHighlight) []ForecastHighlight {
	sort.SliceStable(hs, func(i, j int) bool {
		return forecastDateYMD(hs[i].Date) < forecastDateYMD(hs[j].Date)
	})
	return hs
}

// forecastFactsYearMonth — год и, если все события приходятся на один месяц,
// номер этого месяца (для месячных юнитов).
func forecastFactsYearMonth(facts []ForecastFact) (int, int) {
	year, month := 0, 0
	for _, f := range facts {
		d := strings.TrimSpace(f.Date)
		if len(d) < 7 {
			continue
		}
		y, err1 := strconv.Atoi(d[:4])
		m, err2 := strconv.Atoi(d[5:7])
		if err1 != nil || err2 != nil || y <= 0 || m < 1 || m > 12 {
			continue
		}
		if year == 0 {
			year, month = y, m
			continue
		}
		if y != year || m != month {
			return year, 0
		}
	}
	return year, month
}

func forecastFactsYear(facts []ForecastFact) int {
	y, _ := forecastFactsYearMonth(facts)
	return y
}

func forecastSortResonanceWindows(w []ForecastResonanceWindow) []ForecastResonanceWindow {
	sort.SliceStable(w, func(i, j int) bool {
		if w[i].From != w[j].From {
			return w[i].From < w[j].From
		}
		return w[i].To < w[j].To
	})
	return w
}

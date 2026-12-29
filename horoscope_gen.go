package main

// horoscope_gen.go — дневные SEO-гороскопы по знакам Зодиака.
//
// Отдельный слой поверх детерминированного /api/daily/sign: для каждого дня
// окна [вчера, +7] и каждого знака локальная Gemma пишет 4 блока (общее,
// любовь, работа, здоровье) строго по фактам дня, разложенным по солнечным
// домам знака. Остальные языки — Google-черновик + вычитка Gemma, как у
// общих ежедневных прогнозов. Файлы:
//
//	html/data/horoscope/daily/<YYYY-MM-DD>/<lang>/<slug>.json
//
// По умолчанию горизонт 7 дней вперёд и 1 назад (МСК); всё старше «вчера»
// удаляется. Приоритет — после общих ежедневных прогнозов (см. daily_rolling.go).

import (
	"encoding/json"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

const (
	horoscopeFutureDays     = 7
	horoscopePastDays       = 1
	horoscopeUnitCool       = time.Hour
	horoscopeGeneralMinLen  = 300
	horoscopeGeneralMaxLen  = 900
	horoscopeSectionMinLen  = 100
	horoscopeSectionMaxLen  = 500
	horoscopeDefaultMaxTok  = 4000
	horoscopeDefaultTemp    = 0.6
	horoscopeDefaultTimeout = 300 * time.Second

	// Недельные допуски шире дневных: промпт недели просит general 500–800 и
	// love/work/health 240–380, но Gemma на вычитке регулярно даёт 501–594 в
	// малых блоках и до 944 в general. Дневная проверка 100–500/300–900
	// браковала такие тексты, после чего включался fallback на 12B.
	horoscopeWeeklyGeneralMinLen = 350
	horoscopeWeeklyGeneralMaxLen = 1000
	horoscopeWeeklySectionMinLen = 150
	horoscopeWeeklySectionMaxLen = 650
)

// horoscopeLenLimits — допуски длины блоков для дневной или недельной проверки.
type horoscopeLenLimits struct {
	generalMin int
	generalMax int
	sectionMin int
	sectionMax int
}

func horoscopeDailyLenLimits() horoscopeLenLimits {
	return horoscopeLenLimits{
		generalMin: horoscopeGeneralMinLen,
		generalMax: horoscopeGeneralMaxLen,
		sectionMin: horoscopeSectionMinLen,
		sectionMax: horoscopeSectionMaxLen,
	}
}

func horoscopeWeeklyLenLimits() horoscopeLenLimits {
	return horoscopeLenLimits{
		generalMin: horoscopeWeeklyGeneralMinLen,
		generalMax: horoscopeWeeklyGeneralMaxLen,
		sectionMin: horoscopeWeeklySectionMinLen,
		sectionMax: horoscopeWeeklySectionMaxLen,
	}
}

// Разделы дневного прогноза знака.
type horoscopeSections struct {
	General string `json:"general"`
	Love    string `json:"love"`
	Work    string `json:"work"`
	Health  string `json:"health"`
}

func (s horoscopeSections) complete() bool {
	return strings.TrimSpace(s.General) != "" &&
		strings.TrimSpace(s.Love) != "" &&
		strings.TrimSpace(s.Work) != "" &&
		strings.TrimSpace(s.Health) != ""
}

// Основные поля для шаблона страницы (site-cloud).
type horoscopeDailyFacts struct {
	Weekday   string   `json:"weekday,omitempty"`
	MoonSign  int      `json:"moon_sign"`
	MoonHouse int      `json:"moon_house,omitempty"`
	MoonTheme string   `json:"moon_theme,omitempty"`
	LunarDay  int      `json:"lunar_day,omitempty"`
	Quarter   string   `json:"quarter,omitempty"`
	Summary   []string `json:"summary,omitempty"`
}

type horoscopeDailyFile struct {
	Schema      int               `json:"schema"`
	Date        string            `json:"date"`
	Sign        int               `json:"sign"`
	Slug        string            `json:"slug"`
	SignName    string            `json:"sign_name"`
	Lang        string            `json:"lang"`
	TZ          string            `json:"tz"`
	GeneratedAt string            `json:"generated_at"`
	Model       string            `json:"model,omitempty"`
	State       string            `json:"state"`
	Sections    horoscopeSections `json:"sections"`
}

var (
	horoscopeFailMu    sync.Mutex
	horoscopeFailUntil = map[string]time.Time{}

	// Тестовые подмены LLM/перевода.
	horoscopeChat      = chatCompleteLLMEx
	horoscopeModelList = resolveChatModels
	horoscopeTranslate = dailyGoogleTranslate
)

func horoscopeUnitKey(kind, date string, sign int, lang string) string {
	return fmt.Sprintf("horo|%s|%s|%d|%s", kind, date, sign, lang)
}

func horoscopeUnitCoolingKind(kind, date string, sign int, lang string) bool {
	horoscopeFailMu.Lock()
	defer horoscopeFailMu.Unlock()
	k := horoscopeUnitKey(kind, date, sign, lang)
	until, ok := horoscopeFailUntil[k]
	if !ok {
		return false
	}
	if time.Now().After(until) {
		delete(horoscopeFailUntil, k)
		return false
	}
	return true
}

func horoscopeMarkFailKind(kind, date string, sign int, lang string) {
	horoscopeFailMu.Lock()
	horoscopeFailUntil[horoscopeUnitKey(kind, date, sign, lang)] = time.Now().Add(horoscopeUnitCool)
	horoscopeFailMu.Unlock()
}

func horoscopeUnitCooling(date string, sign int, lang string) bool {
	return horoscopeUnitCoolingKind("d", date, sign, lang)
}

func horoscopeMarkFail(date string, sign int, lang string) {
	horoscopeMarkFailKind("d", date, sign, lang)
}

func horoscopeWeeklyUnitCooling(date string, sign int, lang string) bool {
	return horoscopeUnitCoolingKind("w", date, sign, lang)
}

func horoscopeWeeklyMarkFail(date string, sign int, lang string) {
	horoscopeMarkFailKind("w", date, sign, lang)
}

func horoscopeResetCooldowns() {
	horoscopeFailMu.Lock()
	horoscopeFailUntil = map[string]time.Time{}
	horoscopeFailMu.Unlock()
}

// horoscopeTaskConfig — параметры задачи из tasks.json (с дефолтами).
type horoscopeTaskConfig struct {
	Enabled      bool
	Past         int
	Future       int
	Langs        []string
	WeekLangs    []string
	MaxTok       int
	Temp         float64
	PromptRU     string
	PromptWeekRU string
}

func horoscopeParseTaskConfig(p map[string]any) horoscopeTaskConfig {
	cfg := horoscopeTaskConfig{
		Enabled:      dailyBool(p, "horoscope_enabled", true),
		Past:         dailyInt(p, "horoscope_past_days", horoscopePastDays),
		Future:       dailyInt(p, "horoscope_future_days", horoscopeFutureDays),
		MaxTok:       dailyInt(p, "horoscope_max_tokens", horoscopeDefaultMaxTok),
		Temp:         dailyFloat(p, "horoscope_temperature", horoscopeDefaultTemp),
		Langs:        horoscopeTaskLangs(p),
		WeekLangs:    horoscopeWeekTaskLangs(p),
		PromptRU:     dailyStr(p, "horoscope_prompt_file", "prompts/horoscope_daily.txt"),
		PromptWeekRU: dailyStr(p, "horoscope_weekly_prompt_file", "prompts/horoscope_weekly.txt"),
	}
	if cfg.Past < 0 {
		cfg.Past = horoscopePastDays
	}
	if cfg.Future < 0 {
		cfg.Future = horoscopeFutureDays
	}
	if cfg.MaxTok <= 0 {
		cfg.MaxTok = horoscopeDefaultMaxTok
	}
	if cfg.Temp <= 0 {
		cfg.Temp = horoscopeDefaultTemp
	}
	return cfg
}

// horoscopeTaskLangsKey — языки гороскопов из params[key].
// По умолчанию — все 7 языков сайта (ru первым, далее en и 5 переводных);
// неизвестные дубли отбрасываются, RU всегда первый.
func horoscopeTaskLangsKey(p map[string]any, key string) []string {
	var raw []string
	if p != nil {
		switch v := p[key].(type) {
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
	if len(raw) == 0 {
		out := make([]string, 0, len(dailyLangs))
		out = append(out, dailyLangs...)
		return out
	}
	seen := map[string]bool{"ru": true}
	out := []string{"ru"}
	for _, s := range raw {
		if l := dailyNormalizeLang(s); l != "" && !seen[l] {
			seen[l] = true
			out = append(out, l)
		}
	}
	return out
}

// horoscopeTaskLangs — языки дневных гороскопов (params.horoscope_languages).
func horoscopeTaskLangs(p map[string]any) []string {
	return horoscopeTaskLangsKey(p, "horoscope_languages")
}

// horoscopeWeekTaskLangs — языки недельных прогнозов
// (params.horoscope_weekly_languages); по умолчанию все 7, как у дневных.
func horoscopeWeekTaskLangs(p map[string]any) []string {
	return horoscopeTaskLangsKey(p, "horoscope_weekly_languages")
}

func horoscopeSupportedLang(lang string) string {
	lang = strings.ToLower(strings.TrimSpace(lang))
	if lang == "" {
		return "ru"
	}
	for _, l := range dailyLangs {
		if l == lang {
			return l
		}
	}
	return ""
}

// horoscopeWindowDates — даты окна в порядке приоритета: сегодня, будущие
// (ближайшие первыми), затем вчера (как dailyRollingDatePrio).
func horoscopeWindowDates(now time.Time, past, future int) ([]string, string) {
	loc := dailySignLoc(dailyZoneMoscow)
	today := now.In(loc).Format("2006-01-02")
	out := make([]string, 0, past+future+1)
	out = append(out, today)
	for d := 1; d <= future; d++ {
		out = append(out, now.In(loc).AddDate(0, 0, d).Format("2006-01-02"))
	}
	for d := 1; d <= past; d++ {
		out = append(out, now.In(loc).AddDate(0, 0, -d).Format("2006-01-02"))
	}
	return out, today
}

// horoscopePrune — удаляет каталоги дат вне окна [вчера, today+future].
func horoscopePrune(now time.Time, past, future int) {
	loc := dailySignLoc(dailyZoneMoscow)
	yesterday := now.In(loc).AddDate(0, 0, -past).Format("2006-01-02")
	last := now.In(loc).AddDate(0, 0, future).Format("2006-01-02")
	base := filepath.Join(horoscopeStoreDir(), horoscopeDailyDir)
	entries, err := os.ReadDir(base)
	if err != nil {
		return
	}
	for _, ent := range entries {
		if !ent.IsDir() {
			continue
		}
		name := ent.Name()
		if _, err := time.Parse("2006-01-02", name); err != nil {
			continue
		}
		if name < yesterday || name > last {
			if err := os.RemoveAll(filepath.Join(base, name)); err != nil {
				log.Printf("Гороскопы: очистка %s: %v", name, err)
			}
		}
	}
}

// horoscopeReadFile — читает файл дневного прогноза; ok=false, если файла нет
// или он неполный/битый.
func horoscopeReadFile(date, lang string, d horoscopeSignDef) (horoscopeDailyFile, bool) {
	var f horoscopeDailyFile
	data, err := os.ReadFile(horoscopeDailyPath(date, lang, d.Slug))
	if err != nil {
		return f, false
	}
	if json.Unmarshal(data, &f) != nil {
		return f, false
	}
	if f.Sign != d.Idx || f.Date != date || f.Lang != lang || !f.Sections.complete() {
		return f, false
	}
	return f, true
}

func horoscopeWriteFile(f horoscopeDailyFile) error {
	if f.Schema == 0 {
		f.Schema = horoscopeSchema
	}
	return forecastWriteJSON(horoscopeDailyPath(f.Date, f.Lang, f.Slug), f)
}

// horoscopeComputeDay — детерминированные факты дня для знака (то же ядро,
// что /api/daily/sign, но на один знак и один день).
func horoscopeComputeDay(date string, d horoscopeSignDef) (dailySignDay, error) {
	release, ok := heavy.tryAcquire()
	if !ok {
		return dailySignDay{}, errHoroscopeBusy
	}
	defer release()
	loc := dailySignLoc(dailyZoneMoscow)
	want := []string{date}
	all, byDay, err := dailyComputeCalendar(want, loc)
	if err != nil {
		return dailySignDay{}, err
	}
	moonSigns, bg, err := dailySignSky(want, d.Idx, loc, byDay)
	if err != nil {
		return dailySignDay{}, err
	}
	moonSign := -1
	if len(moonSigns) > 0 {
		moonSign = moonSigns[0]
	}
	return buildDailySignDay(date, d.Idx, moonSign, byDay[date], all, bg[date], loc), nil
}

var errHoroscopeBusy = fmt.Errorf("расчётчик занят")

func horoscopeFactsFromDay(day dailySignDay) horoscopeDailyFacts {
	return horoscopeDailyFacts{
		Weekday:   day.Weekday,
		MoonSign:  day.Moon.Sign,
		MoonHouse: day.Moon.House,
		MoonTheme: day.Moon.HouseTheme,
		LunarDay:  day.Moon.LunarDay,
		Quarter:   day.Moon.Quarter,
		Summary:   day.Summary,
	}
}

// horoscopeFactsPrompt — текстовое описание фактов дня для промпта модели.
func horoscopeFactsPrompt(day dailySignDay, d horoscopeSignDef) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Знак Зодиака: %s.\n", d.Ru)
	fmt.Fprintf(&b, "Дата: %s, %s (МСК).\n", day.Date, day.Weekday)
	if day.Moon.SignName != "" {
		fmt.Fprintf(&b, "Луна: в знаке %s; для этого знака это %d-й солнечный дом — %s.\n",
			day.Moon.SignName, day.Moon.House, day.Moon.HouseTheme)
	}
	if day.Moon.LunarDay > 0 {
		fmt.Fprintf(&b, "Лунный день: %d", day.Moon.LunarDay)
		if day.Moon.Quarter != "" {
			fmt.Fprintf(&b, "; четверть Луны: %s", day.Moon.Quarter)
		}
		b.WriteString(".\n")
	}
	if day.Moon.Ingress != "" {
		if t, err := time.Parse(time.RFC3339, day.Moon.Ingress); err == nil {
			fmt.Fprintf(&b, "Луна меняет знак в %s (МСК).\n", t.In(dailySignLoc(dailyZoneMoscow)).Format("15:04"))
		}
	}
	phaseRu := func(p string) string {
		switch p {
		case "applying":
			return "сходящийся"
		case "separating":
			return "расходящийся"
		case "exact":
			return "точный"
		}
		return p
	}
	if len(day.Exact) > 0 {
		b.WriteString("Точные события дня:\n")
		for _, ev := range day.Exact {
			hhmm := ""
			if len(ev.At) >= 16 {
				hhmm = ev.At[11:16] + " "
			}
			names := strings.Join(ev.Names, " ")
			if names == "" {
				names = strings.Join(ev.Planets, " ")
			}
			line := hhmm + names
			if ev.AspectName != "" {
				line += " " + ev.AspectName
			}
			if len(ev.Houses) >= 2 {
				line += fmt.Sprintf(" — %d-й и %d-й солнечные дома", ev.Houses[0], ev.Houses[1])
				if len(ev.HouseThemes) >= 2 {
					line += fmt.Sprintf(" (%s; %s)", ev.HouseThemes[0], ev.HouseThemes[1])
				}
			} else if len(ev.Houses) == 1 {
				line += fmt.Sprintf(" — %d-й солнечный дом", ev.Houses[0])
				if len(ev.HouseThemes) >= 1 {
					line += fmt.Sprintf(" (%s)", ev.HouseThemes[0])
				}
			}
			b.WriteString("- " + strings.TrimSpace(line) + ".\n")
		}
	}
	if len(day.Background) > 0 {
		b.WriteString("Фоновые аспекты (неточные, но активные):\n")
		for i, bg := range day.Background {
			if i >= 5 {
				break
			}
			names := strings.Join(bg.Names, " ")
			if names == "" {
				names = bg.P1 + " " + bg.P2
			}
			line := fmt.Sprintf("%s %s (орб %.1f°, %s)", names, bg.AspectName, bg.Orb, phaseRu(bg.Phase))
			if len(bg.Houses) >= 2 {
				line += fmt.Sprintf(" — %d-й и %d-й солнечные дома", bg.Houses[0], bg.Houses[1])
				if len(bg.HouseThemes) >= 2 {
					line += fmt.Sprintf(" (%s; %s)", bg.HouseThemes[0], bg.HouseThemes[1])
				}
			}
			b.WriteString("- " + line + ".\n")
		}
	}
	for _, v := range day.Moon.Void {
		start, end := v.Start, v.End
		if len(start) >= 16 && len(end) >= 16 {
			start = start[11:16]
			end = end[11:16]
			fmt.Fprintf(&b, "Луна без курса: %s–%s (МСК).\n", start, end)
		}
	}
	return b.String()
}

// horoscopeDailyPrompt — промпт RU-генерации: строгий JSON из 4 блоков.
func horoscopeDailyPrompt(day dailySignDay, d horoscopeSignDef, custom string) string {
	tmpl := horoscopeDefaultPromptRU
	if strings.TrimSpace(custom) != "" {
		if data, err := os.ReadFile(custom); err == nil && len(strings.TrimSpace(string(data))) > 0 {
			tmpl = string(data)
		}
	}
	out := strings.ReplaceAll(tmpl, "{{DATE}}", day.Date)
	out = strings.ReplaceAll(out, "{{SIGN}}", d.Ru)
	out = strings.ReplaceAll(out, "{{FACTS}}", horoscopeFactsPrompt(day, d))
	return out
}

const horoscopeDefaultPromptRU = `Ты — астролог. Составь персональный прогноз на {{DATE}} для знака Зодиака {{SIGN}}.
Ниже — астрологические данные дня, разложенные по солнечным домам этого знака (дома считаются от знака):
{{FACTS}}
Требования:
- Верни строго JSON-объект без markdown, без заголовков и без пояснений вокруг, с ключами: general, love, work, health.
- general — 450–650 символов; love, work, health — по 220–320 символов.
- Пиши только на русском языке: без иероглифов и других чужих письменностей, без английских фраз; названия планет и знаков — по-русски.
- Опирайся только на факты из списка: не выдумывай события, даты, аспекты, числа и обещания. Если событий мало, говори об общем фоне.
- general — главная тема дня; love — отношения и чувства; work — работа, дела и деньги; health — самочувствие и силы.
- Каждый блок — связный текст из 2–4 предложений, простым текстом без списков, markdown и эмодзи.
- Спокойный тон, без медицинских и финансовых рекомендаций. Не упоминай, что ты ИИ или модель.`

const horoscopeDefaultPromptPolish = `Rewrite the following horoscope for the zodiac sign {{SIGN}} for {{DATE}} in {{LANGUAGE}}.
Russian source (JSON):
{{RU}}
Translation draft (JSON):
{{DRAFT}}
Return a strict JSON object only, without markdown or explanations, with the same keys: general, love, work, health.
Keep the meaning and all facts of the source; do not add anything new. Use natural {{LANGUAGE}}, calm tone.
Lengths: general — 450–650 characters; love, work, health — 220–320 characters each. Each block is 2–4 connected sentences, no lists or emoji.`

// horoscopePolishPrompt собирает промпт вычитки на целевом языке.
func horoscopePolishPrompt(signEn, date, lang, ruJSON, draftJSON string) string {
	name := dailyLangNames[lang]
	if name == "" {
		name = lang
	}
	r := strings.NewReplacer(
		"{{SIGN}}", signEn,
		"{{DATE}}", date,
		"{{LANGUAGE}}", name,
		"{{RU}}", ruJSON,
		"{{DRAFT}}", draftJSON,
	)
	return r.Replace(horoscopeDefaultPromptPolish)
}

func horoscopeStripJSON(raw string) string {
	s := strings.TrimSpace(raw)
	if strings.HasPrefix(s, "```") {
		if i := strings.Index(s, "\n"); i >= 0 {
			s = s[i+1:]
		}
		if j := strings.LastIndex(s, "```"); j >= 0 {
			s = s[:j]
		}
	}
	i := strings.Index(s, "{")
	j := strings.LastIndex(s, "}")
	if i >= 0 && j > i {
		s = s[i : j+1]
	}
	return strings.TrimSpace(s)
}

func horoscopeParseSections(raw string) (horoscopeSections, error) {
	var sec horoscopeSections
	s := horoscopeStripJSON(raw)
	if err := json.Unmarshal([]byte(s), &sec); err != nil {
		return sec, fmt.Errorf("JSON: %w", err)
	}
	sec.General = strings.Join(strings.Fields(sec.General), " ")
	sec.Love = strings.Join(strings.Fields(sec.Love), " ")
	sec.Work = strings.Join(strings.Fields(sec.Work), " ")
	sec.Health = strings.Join(strings.Fields(sec.Health), " ")
	return sec, nil
}

// horoscopeValidateSectionsLimits — проверка текста: язык (тот же textcheck),
// объёмы по заданным допускам, отсутствие markdown-обрывков.
func horoscopeValidateSectionsLimits(sec horoscopeSections, lang string, lim horoscopeLenLimits) string {
	items := []struct {
		name string
		text string
		min  int
		max  int
	}{
		{"general", sec.General, lim.generalMin, lim.generalMax},
		{"love", sec.Love, lim.sectionMin, lim.sectionMax},
		{"work", sec.Work, lim.sectionMin, lim.sectionMax},
		{"health", sec.Health, lim.sectionMin, lim.sectionMax},
	}
	for _, it := range items {
		t := strings.TrimSpace(it.text)
		if t == "" {
			return "пустой блок " + it.name
		}
		if prob := dailyTextProblem(t, lang); prob != "" {
			return it.name + ": " + prob
		}
		if strings.Contains(t, "**") || strings.Contains(t, "```") || strings.HasPrefix(t, "#") || strings.HasPrefix(t, "- ") {
			return it.name + ": markdown в тексте"
		}
		n := len([]rune(t))
		if n < it.min || n > it.max {
			return fmt.Sprintf("%s: длина %d вне %d–%d", it.name, n, it.min, it.max)
		}
	}
	return ""
}

// horoscopeValidateSections — дневная проверка текста (допуски 300–900 / 100–500).
func horoscopeValidateSections(sec horoscopeSections, lang string) string {
	return horoscopeValidateSectionsLimits(sec, lang, horoscopeDailyLenLimits())
}

// horoscopeValidateWeeklySections — недельная проверка текста
// (допуски 350–1000 / 150–650).
func horoscopeValidateWeeklySections(sec horoscopeSections, lang string) string {
	return horoscopeValidateSectionsLimits(sec, lang, horoscopeWeeklyLenLimits())
}

// horoscopeCompleteJSON — вызов модели с парсингом/валидацией JSON и повторами.
func horoscopeCompleteJSON(prompt, lang, signName string, maxTok int, temp float64) (horoscopeSections, string, error) {
	hint := "\n\nВерни только валидный JSON с ключами general, love, work, health, без markdown. " +
		"Соблюди длины (general 450–650 символов, остальные 220–320) и язык (" + lang + ")."
	return horoscopeCompleteJSONWithHint(prompt, lang, signName, maxTok, temp, hint, horoscopeDailyLenLimits())
}

func horoscopeCompleteJSONWithHint(prompt, lang, signName string, maxTok int, temp float64, retryHint string, lim horoscopeLenLimits) (horoscopeSections, string, error) {
	models := horoscopeModelList()
	if len(models) == 0 {
		return horoscopeSections{}, "", fmt.Errorf("нет доступных моделей: задайте ai.default.model или daily.llm.models в bl_site_defaults")
	}
	var lastErr error
	for _, model := range models {
		q := prompt
		contentRejected := false
		for tries := 0; tries < 2; tries++ {
			reply, err := horoscopeChat(model, q, maxTok, temp)
			if err != nil {
				lastErr = fmt.Errorf("%s: %w", model, err)
				contentRejected = false
				break
			}
			// Пустой или обрезанный по max_tokens ответ — сбой вызова, а не
			// QA-брак: отдаём его запасной модели, как раньше.
			if strings.TrimSpace(reply.Text) == "" {
				lastErr = fmt.Errorf("%s: пустой ответ (finish=%s, reasoning=%d)", model, reply.FinishReason, reply.ReasoningTokens)
				contentRejected = false
				break
			}
			if reply.FinishReason == "length" {
				lastErr = fmt.Errorf("%s: ответ обрезан по лимиту (finish=length, reasoning=%d)", model, reply.ReasoningTokens)
				contentRejected = false
				break
			}
			sec, perr := horoscopeParseSections(reply.Text)
			if perr == nil {
				if prob := horoscopeValidateSectionsLimits(sec, lang, lim); prob == "" {
					return sec, model, nil
				} else {
					perr = fmt.Errorf("текст отбракован: %s", prob)
				}
			}
			lastErr = fmt.Errorf("%s: %w", model, perr)
			contentRejected = true
			log.Printf("Гороскопы: %s — %s, попытка %d: %v", signName, model, tries+1, perr)
			if tries == 0 {
				q = prompt + retryHint
			}
		}
		if contentRejected {
			// Брак JSON/длины/языка — не повод переключаться на запасную
			// модель: она слабее и с большой вероятностью провалит ту же
			// проверку, а на локальном сервере смена модели выгружает основную
			// (--models-max 1). Переключаемся только при ошибке вызова
			// (сеть/5xx/OOM/таймаут/пустой или обрезанный ответ).
			return horoscopeSections{}, "", lastErr
		}
	}
	if lastErr == nil {
		lastErr = fmt.Errorf("все модели недоступны")
	}
	return horoscopeSections{}, "", lastErr
}

// horoscopeProcessRU — RU-генерация для одной пары дата+знак.
func horoscopeProcessRU(cfg horoscopeTaskConfig, date string, d horoscopeSignDef) (string, error) {
	day, err := horoscopeComputeDay(date, d)
	if err != nil {
		return "", err
	}
	prompt := horoscopeDailyPrompt(day, d, cfg.PromptRU)
	sec, model, err := horoscopeCompleteJSON(prompt, "ru", d.Ru, cfg.MaxTok, cfg.Temp)
	if err != nil {
		return "", err
	}
	f := horoscopeDailyFile{
		Schema:      horoscopeSchema,
		Date:        date,
		Sign:        d.Idx,
		Slug:        d.Slug,
		SignName:    d.Ru,
		Lang:        "ru",
		TZ:          dailyDefaultTZ,
		GeneratedAt: time.Now().UTC().Format(time.RFC3339),
		Model:       model,
		State:       horoscopeStateGemma,
		Sections:    sec,
	}
	if err := horoscopeWriteFile(f); err != nil {
		return "", err
	}
	return model, nil
}

// horoscopeProcessDraft — Google-черновик для языка lang по готовому RU.
func horoscopeProcessDraft(date string, d horoscopeSignDef, lang string) error {
	ru, ok := horoscopeReadFile(date, "ru", d)
	if !ok {
		return fmt.Errorf("нет RU-прогноза %s %s", date, d.Slug)
	}
	var sec horoscopeSections
	var err error
	if sec.General, err = horoscopeTranslate(ru.Sections.General, lang); err != nil {
		return err
	}
	if sec.Love, err = horoscopeTranslate(ru.Sections.Love, lang); err != nil {
		return err
	}
	if sec.Work, err = horoscopeTranslate(ru.Sections.Work, lang); err != nil {
		return err
	}
	if sec.Health, err = horoscopeTranslate(ru.Sections.Health, lang); err != nil {
		return err
	}
	f := horoscopeDailyFile{
		Schema:      horoscopeSchema,
		Date:        date,
		Sign:        d.Idx,
		Slug:        d.Slug,
		SignName:    horoscopeSignName(d, lang),
		Lang:        lang,
		TZ:          dailyDefaultTZ,
		GeneratedAt: time.Now().UTC().Format(time.RFC3339),
		Model:       "google-translate",
		State:       horoscopeStateDraft,
		Sections:    sec,
	}
	return horoscopeWriteFile(f)
}

// horoscopeProcessPolish — вычитка черновика локальной Gemma.
func horoscopeProcessPolish(cfg horoscopeTaskConfig, date string, d horoscopeSignDef, lang string) (string, error) {
	ru, ok := horoscopeReadFile(date, "ru", d)
	if !ok {
		return "", fmt.Errorf("нет RU-прогноза %s %s", date, d.Slug)
	}
	draft, ok := horoscopeReadFile(date, lang, d)
	if !ok {
		return "", fmt.Errorf("нет черновика %s %s %s", date, d.Slug, lang)
	}
	ruJSON, _ := json.Marshal(ru.Sections)
	draftJSON, _ := json.Marshal(draft.Sections)
	prompt := horoscopePolishPrompt(d.En, date, lang, string(ruJSON), string(draftJSON))
	sec, model, err := horoscopeCompleteJSON(prompt, lang, d.Ru+" "+lang, cfg.MaxTok, cfg.Temp)
	if err != nil {
		return "", err
	}
	f := horoscopeDailyFile{
		Schema:      horoscopeSchema,
		Date:        date,
		Sign:        d.Idx,
		Slug:        d.Slug,
		SignName:    horoscopeSignName(d, lang),
		Lang:        lang,
		TZ:          dailyDefaultTZ,
		GeneratedAt: time.Now().UTC().Format(time.RFC3339),
		Model:       model,
		State:       horoscopeStatePolish,
		Sections:    sec,
	}
	if err := horoscopeWriteFile(f); err != nil {
		return "", err
	}
	return model, nil
}

// dailyRollingGeneralPending — есть ли ещё незавершённая работа по общим
// ежедневным прогнозам (тот же критерий, что «быстрая проверка» в
// processDailyRolling). Пока она есть, дневные гороскопы по знакам ждут.
func dailyRollingGeneralPending(t fileTask, now time.Time) bool {
	cfg := dailyRollingParseConfig(t.Params)
	p := t.Params
	city := dailyStr(p, "city", dailyDefaultCity)
	outPath := dailyStr(p, "out_file", dailyDefaultOut)
	langs := dailyTaskLangs(p)
	targets := dailyRollingTargets(outPath, cfg, now)
	for _, tg := range targets {
		dailyZoneFileMu.Lock()
		df := loadDailyFile(tg.path, city)
		byDate := map[string]dailyDay{}
		for _, d := range df.Days {
			dailyDayNormalizeLangs(&d)
			byDate[d.Date] = d
		}
		dailyZoneFileMu.Unlock()
		for _, d := range tg.want {
			dd, ok := byDate[d]
			if !ok || len(dd.Events) == 0 || strings.TrimSpace(dd.Texts["ru"]) == "" {
				return true
			}
			for _, lang := range langs {
				if strings.TrimSpace(dd.Texts[lang]) == "" {
					return true
				}
			}
			if strings.TrimSpace(dd.Interpretations["ru"]) == "" && !dailyUnitCooling(tg.off, d, "ru") {
				return true
			}
			for _, lang := range langs {
				if lang == "ru" || dailyUnitCooling(tg.off, d, lang) {
					continue
				}
				if strings.TrimSpace(dd.Interpretations[lang]) == "" || dd.InterpretationState[lang] != dailyStatePolished {
					return true
				}
			}
		}
	}
	return false
}

// horoscopeUnit — единица работы: дата (день или понедельник недели), знак,
// язык, режим и признак недельного прогноза.
type horoscopeUnit struct {
	date   string
	sign   horoscopeSignDef
	lang   string
	mode   string // ru | draft | polish
	weekly bool
}

// horoscopePendingUnits — очередь недостающих единиц в порядке приоритета:
// 1) RU по датам (сегодня, будущие, вчера);
// 2) Google-черновики для готового RU;
// 3) вычитка черновиков.
func horoscopePendingUnits(cfg horoscopeTaskConfig, now time.Time) []horoscopeUnit {
	dates, _ := horoscopeWindowDates(now, cfg.Past, cfg.Future)
	out := make([]horoscopeUnit, 0, len(dates)*len(horoscopeSigns))
	for _, date := range dates {
		// Внутри даты: сначала RU-генерация, затем Google-черновики, затем
		// вычитка — так ближайшие даты (сегодня, завтра) доходят до индекса
		// раньше, чем начнётся дальний горизонт.
		var ru, drafts, polish []horoscopeUnit
		for _, d := range horoscopeSigns {
			if _, ok := horoscopeReadFile(date, "ru", d); !ok {
				if !horoscopeUnitCooling(date, d.Idx, "ru") {
					ru = append(ru, horoscopeUnit{date: date, sign: d, lang: "ru", mode: "ru"})
				}
				continue
			}
			for _, lang := range cfg.Langs {
				if lang == "ru" {
					continue
				}
				f, ok := horoscopeReadFile(date, lang, d)
				if !ok {
					if !horoscopeUnitCooling(date, d.Idx, lang) {
						drafts = append(drafts, horoscopeUnit{date: date, sign: d, lang: lang, mode: "draft"})
					}
					continue
				}
				if f.State != horoscopeStatePolish && !horoscopeUnitCooling(date, d.Idx, lang) {
					polish = append(polish, horoscopeUnit{date: date, sign: d, lang: lang, mode: "polish"})
				}
			}
		}
		out = append(out, ru...)
		out = append(out, drafts...)
		out = append(out, polish...)
	}
	return out
}

// horoscopeWeeklyPendingUnits — очередь недельных прогнозов: текущая неделя и
// недели следующего месяца; внутри недели — RU, затем черновики, затем
// вычитка, как у дней.
func horoscopeWeeklyPendingUnits(cfg horoscopeTaskConfig, now time.Time) []horoscopeUnit {
	out := make([]horoscopeUnit, 0)
	for _, weekStart := range horoscopeWeekDates(now) {
		var ru, drafts, polish []horoscopeUnit
		for _, d := range horoscopeSigns {
			if _, ok := horoscopeWeeklyRead(weekStart, "ru", d); !ok {
				if !horoscopeWeeklyUnitCooling(weekStart, d.Idx, "ru") {
					ru = append(ru, horoscopeUnit{date: weekStart, sign: d, lang: "ru", mode: "ru", weekly: true})
				}
				continue
			}
			for _, lang := range cfg.WeekLangs {
				if lang == "ru" {
					continue
				}
				f, ok := horoscopeWeeklyRead(weekStart, lang, d)
				if !ok {
					if !horoscopeWeeklyUnitCooling(weekStart, d.Idx, lang) {
						drafts = append(drafts, horoscopeUnit{date: weekStart, sign: d, lang: lang, mode: "draft", weekly: true})
					}
					continue
				}
				if f.State != horoscopeStatePolish && !horoscopeWeeklyUnitCooling(weekStart, d.Idx, lang) {
					polish = append(polish, horoscopeUnit{date: weekStart, sign: d, lang: lang, mode: "polish", weekly: true})
				}
			}
		}
		out = append(out, ru...)
		out = append(out, drafts...)
		out = append(out, polish...)
	}
	return out
}

// processHoroscopeRolling — один цикл дневных гороскопов по знакам в текущем
// окне/приоритете. Вызывается после processDailyRolling; если общие ежедневные
// прогнозы ещё не закончены — не начинаем (второй приоритет среди ежедневных).
func processHoroscopeRolling(t fileTask, now time.Time) error {
	if strings.TrimSpace(os.Getenv("HOROSCOPE_DISABLED")) == "1" {
		return nil
	}
	cfg := horoscopeParseTaskConfig(t.Params)
	if !cfg.Enabled {
		return nil
	}
	dailyCfg := dailyRollingParseConfig(t.Params)
	if ok, _ := dailyRollingMode(dailyCfg, now); !ok {
		return nil
	}
	if dailyRollingGeneralPending(t, now) {
		return nil
	}
	horoscopePrune(now, cfg.Past, cfg.Future)
	horoscopePruneWeekly(now)

	units := horoscopePendingUnits(cfg, now)
	units = append(units, horoscopeWeeklyPendingUnits(cfg, now)...)
	if len(units) == 0 {
		return nil
	}
	var lastErr error      // сбои Gemma — повод считать таймер упавшим
	var lastDraftErr error // последний сбой Google-черновика
	draftOK, draftFail := 0, 0
	notified := false
	// result — итог цикла: ошибка Gemma важнее; единичный сбой Google-черновика
	// (после ретраев) не валит таймер, пока остальные черновики в этом тике
	// переводятся. Но если Google недоступен для всех — это ошибка.
	result := func() error {
		return horoscopeRollingResult(lastErr, lastDraftErr, draftOK, draftFail)
	}
	reportLLMErr := func(err error) {
		lastErr = err
		if !notified {
			notified = true
			dailyNotifyOwner("Гороскопы по знакам: Gemma недоступна", fmt.Sprintf("Локальная модель не ответила: %v. Генерация продолжится при следующей попытке.", err))
		}
	}

	for _, u := range units {
		if !dailyRollingWorkAllowed(dailyCfg, now) {
			return result()
		}
		if u.mode != "draft" {
			release, err := dailyLLMAcquire("daily")
			if err != nil {
				return err
			}
			if err := dailyGemmaProbe(); err != nil {
				if release != nil {
					release()
				}
				reportLLMErr(err)
				return err
			}
			var model string
			var gerr error
			switch u.mode {
			case "ru":
				if u.weekly {
					model, gerr = horoscopeProcessWeekRU(cfg, u.date, u.sign)
				} else {
					model, gerr = horoscopeProcessRU(cfg, u.date, u.sign)
				}
			case "polish":
				if u.weekly {
					model, gerr = horoscopeProcessWeekPolish(cfg, u.date, u.sign, u.lang)
				} else {
					model, gerr = horoscopeProcessPolish(cfg, u.date, u.sign, u.lang)
				}
			}
			if release != nil {
				release()
			}
			if gerr != nil {
				if gerr == errHoroscopeBusy {
					// Расчётчик занят живым запросом — просто ждём следующий тик.
					return result()
				}
				if u.weekly {
					log.Printf("Гороскопы: неделя %s %s %s (%s): %v", u.date, u.sign.Slug, u.lang, u.mode, gerr)
				} else {
					log.Printf("Гороскопы: %s %s %s (%s): %v", u.date, u.sign.Slug, u.lang, u.mode, gerr)
				}
				if perr := dailyGemmaProbe(); perr != nil {
					reportLLMErr(perr)
					return perr
				}
				if u.weekly {
					horoscopeWeeklyMarkFail(u.date, u.sign.Idx, u.lang)
				} else {
					horoscopeMarkFail(u.date, u.sign.Idx, u.lang)
				}
				lastErr = gerr
				continue
			}
			if u.weekly {
				log.Printf("Гороскопы: неделя %s %s %s (%s): %s", u.date, u.sign.Slug, u.lang, u.mode, model)
			} else {
				log.Printf("Гороскопы: %s %s %s (%s): %s", u.date, u.sign.Slug, u.lang, u.mode, model)
			}
			notified = false
			continue
		}
		// Черновик Google — быстро, без слота LLM.
		var derr error
		if u.weekly {
			derr = horoscopeProcessWeekDraft(u.date, u.sign, u.lang)
		} else {
			derr = horoscopeProcessDraft(u.date, u.sign, u.lang)
		}
		if derr != nil {
			log.Printf("Гороскопы: черновик %s %s %s: %v", u.date, u.sign.Slug, u.lang, derr)
			if u.weekly {
				horoscopeWeeklyMarkFail(u.date, u.sign.Idx, u.lang)
			} else {
				horoscopeMarkFail(u.date, u.sign.Idx, u.lang)
			}
			lastDraftErr = derr
			draftFail++
			continue
		}
		draftOK++
	}
	return result()
}

// horoscopeRollingResult — итог цикла processHoroscopeRolling: ошибка Gemma
// важнее; одиночный сбой Google-черновика не валит таймер, пока другие
// черновики в этом же тике перевелись; если не перевёлся ни один — ошибка.
func horoscopeRollingResult(lastErr, lastDraftErr error, draftOK, draftFail int) error {
	if lastErr != nil {
		return lastErr
	}
	if draftFail > 0 && draftOK == 0 {
		return lastDraftErr
	}
	return nil
}

// horoscopeDailyResponse — ответ внутреннего API для site-cloud.
type horoscopeDailyResponse struct {
	OK          bool                 `json:"ok"`
	Date        string               `json:"date"`
	Sign        int                  `json:"sign"`
	Slug        string               `json:"slug"`
	SignName    string               `json:"sign_name"`
	Lang        string               `json:"lang"`
	TZ          string               `json:"tz"`
	Ready       bool                 `json:"ready"`
	State       string               `json:"state,omitempty"`
	Model       string               `json:"model,omitempty"`
	GeneratedAt string               `json:"generated_at,omitempty"`
	Sections    *horoscopeSections   `json:"sections,omitempty"`
	Facts       *horoscopeDailyFacts `json:"facts,omitempty"`
}

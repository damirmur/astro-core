package main

// horoscope_weekly.go — недельные SEO-гороскопы по знакам Зодиака.
//
// Неделя — понедельник–воскресенье по Москве. Для текущей недели и всех
// недель следующего календарного месяца локальная Gemma пишет 4 блока
// (общее, любовь, работа, здоровье) по фактам каждого дня недели, разложенным
// по солнечным домам знака. Остальные языки (по умолчанию все 7, как у
// дневных) — Google-черновик + вычитка Gemma. Файлы:
//
//	html/data/horoscope/weekly/<YYYY-MM-DD>/<lang>/<slug>.json
//
// Всё вне окна «текущая неделя + недели следующего месяца» удаляется.

import (
	"encoding/json"
	"fmt"
	"log"
	"os"
	"sort"
	"strings"
	"time"
)

// horoscopeWeeklyFile — сохранённый недельный прогноз знака.
type horoscopeWeeklyFile struct {
	Schema      int               `json:"schema"`
	WeekStart   string            `json:"week_start"`
	WeekEnd     string            `json:"week_end"`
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

// horoscopeWeekStartDate — понедельник недели, содержащей t (МСК, полдень).
func horoscopeWeekStartDate(t time.Time) time.Time {
	loc := dailySignLoc(dailyZoneMoscow)
	lt := t.In(loc)
	day := time.Date(lt.Year(), lt.Month(), lt.Day(), 12, 0, 0, 0, loc)
	off := (int(day.Weekday()) + 6) % 7
	return day.AddDate(0, 0, -off)
}

func horoscopeWeekStartString(t time.Time) string {
	return horoscopeWeekStartDate(t).Format("2006-01-02")
}

func horoscopeWeekEndString(start time.Time) string {
	return start.AddDate(0, 0, 6).Format("2006-01-02")
}

// horoscopeParseWeekStart — понедельник недели из YYYY-MM-DD.
func horoscopeParseWeekStart(s string) (time.Time, bool) {
	loc := dailySignLoc(dailyZoneMoscow)
	t, err := time.ParseInLocation("2006-01-02", strings.TrimSpace(s), loc)
	if err != nil || t.Weekday() != time.Monday {
		return time.Time{}, false
	}
	return t, true
}

// horoscopeWeekDates — окно недель в порядке возрастания: текущая неделя и
// все недели, пересекающие следующий календарный месяц (МСК).
func horoscopeWeekDates(now time.Time) []string {
	loc := dailySignLoc(dailyZoneMoscow)
	lt := now.In(loc)
	set := map[string]bool{horoscopeWeekStartString(now): true}
	first := time.Date(lt.Year(), lt.Month()+1, 1, 12, 0, 0, 0, loc)
	last := first.AddDate(0, 1, -1)
	for ws := horoscopeWeekStartDate(first); !ws.After(last); ws = ws.AddDate(0, 0, 7) {
		if !ws.AddDate(0, 0, 6).Before(first) {
			set[ws.Format("2006-01-02")] = true
		}
	}
	out := make([]string, 0, len(set))
	for d := range set {
		out = append(out, d)
	}
	sort.Strings(out)
	return out
}

// horoscopePruneWeekly — удаляет каталоги недель вне окна.
func horoscopePruneWeekly(now time.Time) {
	allowed := map[string]bool{}
	for _, d := range horoscopeWeekDates(now) {
		allowed[d] = true
	}
	base := horoscopeWeeklyDirPath("")
	entries, err := os.ReadDir(base)
	if err != nil {
		return
	}
	for _, ent := range entries {
		if !ent.IsDir() {
			continue
		}
		name := ent.Name()
		if _, ok := horoscopeParseWeekStart(name); !ok {
			continue
		}
		if !allowed[name] {
			if err := os.RemoveAll(horoscopeWeeklyDirPath(name)); err != nil {
				log.Printf("Гороскопы: очистка недели %s: %v", name, err)
			}
		}
	}
}

// horoscopeWeeklyRead — читает недельный файл; ok=false, если файла нет или
// он неполный/битый/чужой недели.
func horoscopeWeeklyRead(weekStart, lang string, d horoscopeSignDef) (horoscopeWeeklyFile, bool) {
	var f horoscopeWeeklyFile
	start, ok := horoscopeParseWeekStart(weekStart)
	if !ok {
		return f, false
	}
	data, err := os.ReadFile(horoscopeWeeklyPath(weekStart, lang, d.Slug))
	if err != nil {
		return f, false
	}
	if json.Unmarshal(data, &f) != nil {
		return f, false
	}
	if f.Sign != d.Idx || f.WeekStart != weekStart || f.Lang != lang {
		return f, false
	}
	if f.WeekEnd != "" && f.WeekEnd != horoscopeWeekEndString(start) {
		return f, false
	}
	if !f.Sections.complete() {
		return f, false
	}
	return f, true
}

func horoscopeWeeklyWrite(f horoscopeWeeklyFile) error {
	if f.Schema == 0 {
		f.Schema = horoscopeSchema
	}
	if start, ok := horoscopeParseWeekStart(f.WeekStart); ok && f.WeekEnd == "" {
		f.WeekEnd = horoscopeWeekEndString(start)
	}
	return forecastWriteJSON(horoscopeWeeklyPath(f.WeekStart, f.Lang, f.Slug), f)
}

// horoscopeComputeWeek — детерминированные факты всех дней недели для знака
// (то же ядро, что /api/daily/sign, один тяжёлый слот на всю неделю).
func horoscopeComputeWeek(weekStart string, d horoscopeSignDef) ([]dailySignDay, error) {
	start, ok := horoscopeParseWeekStart(weekStart)
	if !ok {
		return nil, fmt.Errorf("некорректное начало недели %q", weekStart)
	}
	release, ok := heavy.tryAcquire()
	if !ok {
		return nil, errHoroscopeBusy
	}
	defer release()
	loc := dailySignLoc(dailyZoneMoscow)
	want := make([]string, 0, 7)
	for i := 0; i < 7; i++ {
		want = append(want, start.AddDate(0, 0, i).Format("2006-01-02"))
	}
	all, byDay, err := dailyComputeCalendar(want, loc)
	if err != nil {
		return nil, err
	}
	moonSigns, bg, err := dailySignSky(want, d.Idx, loc, byDay)
	if err != nil {
		return nil, err
	}
	out := make([]dailySignDay, 0, len(want))
	for i, date := range want {
		moonSign := -1
		if i < len(moonSigns) {
			moonSign = moonSigns[i]
		}
		out = append(out, buildDailySignDay(date, d.Idx, moonSign, byDay[date], all, bg[date], loc))
	}
	return out, nil
}

// horoscopeWeekFactsPrompt — факты недели для промпта модели (компактно,
// чтобы 7 дней поместились в контекст вместе с инструкциями).
func horoscopeWeekFactsPrompt(days []dailySignDay, d horoscopeSignDef, weekStart, weekEnd string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Знак Зодиака: %s.\n", d.Ru)
	fmt.Fprintf(&b, "Неделя: %s — %s (МСК).\n", weekStart, weekEnd)
	b.WriteString("Солнечные дома (считаются от знака): ")
	for i, th := range dailySignHouseThemes {
		if i > 0 {
			b.WriteString("; ")
		}
		fmt.Fprintf(&b, "%d — %s", i+1, th)
	}
	b.WriteString(".\n")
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
	for _, day := range days {
		fmt.Fprintf(&b, "\n%s, %s:\n", day.Date, day.Weekday)
		if day.Moon.SignName != "" {
			fmt.Fprintf(&b, "- Луна: в знаке %s; для этого знака это %d-й солнечный дом.\n",
				day.Moon.SignName, day.Moon.House)
		}
		if day.Moon.LunarDay > 0 {
			fmt.Fprintf(&b, "- Лунный день: %d", day.Moon.LunarDay)
			if day.Moon.Quarter != "" {
				fmt.Fprintf(&b, "; четверть Луны: %s", day.Moon.Quarter)
			}
			b.WriteString(".\n")
		}
		if day.Moon.Ingress != "" {
			if t, err := time.Parse(time.RFC3339, day.Moon.Ingress); err == nil {
				fmt.Fprintf(&b, "- Луна меняет знак в %s (МСК).\n", t.In(dailySignLoc(dailyZoneMoscow)).Format("15:04"))
			}
		}
		for _, v := range day.Moon.Void {
			start, end := v.Start, v.End
			if len(start) >= 16 && len(end) >= 16 {
				start = start[11:16]
				end = end[11:16]
				fmt.Fprintf(&b, "- Луна без курса: %s–%s (МСК).\n", start, end)
			}
		}
		if len(day.Exact) > 0 {
			b.WriteString("- Точные события:\n")
			for i, ev := range day.Exact {
				if i >= 8 {
					break
				}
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
				} else if len(ev.Houses) == 1 {
					line += fmt.Sprintf(" — %d-й солнечный дом", ev.Houses[0])
				}
				b.WriteString("  - " + strings.TrimSpace(line) + ".\n")
			}
		}
		if len(day.Background) > 0 {
			b.WriteString("- Фон:\n")
			for i, bg := range day.Background {
				if i >= 2 {
					break
				}
				names := strings.Join(bg.Names, " ")
				if names == "" {
					names = bg.P1 + " " + bg.P2
				}
				line := fmt.Sprintf("%s %s (орб %.1f°, %s)", names, bg.AspectName, bg.Orb, phaseRu(bg.Phase))
				if len(bg.Houses) >= 2 {
					line += fmt.Sprintf(" — %d-й и %d-й солнечные дома", bg.Houses[0], bg.Houses[1])
				}
				b.WriteString("  - " + line + ".\n")
			}
		}
	}
	return b.String()
}

const horoscopeDefaultPromptWeekRU = `Ты — астролог. Составь персональный прогноз на неделю {{START}} — {{END}} для знака Зодиака {{SIGN}}.
Ниже — астрологические данные каждого дня недели, разложенные по солнечным домам этого знака (дома считаются от знака):
{{FACTS}}
Требования:
- Верни строго JSON-объект без markdown, без заголовков и без пояснений вокруг, с ключами: general, love, work, health.
- general — 500–800 символов; love, work, health — по 240–380 символов.
- Пиши только на русском языке: без иероглифов и других чужих письменностей, без английских фраз; названия планет и знаков — по-русски.
- Опирайся только на факты недели: не выдумывай события, даты, аспекты, числа и обещания. Если событий мало, говори об общем фоне.
- general — главная тема недели; love — отношения и чувства; work — работа, дела и деньги; health — самочувствие и силы.
- Каждый блок — связный текст из 3–5 предложений, простым текстом без списков, markdown и эмодзи.
- Спокойный тон, без медицинских и финансовых рекомендаций. Не упоминай, что ты ИИ или модель.`

const horoscopeDefaultPromptWeekPolish = `Rewrite the following weekly horoscope for the zodiac sign {{SIGN}} for the week {{DATE}} in {{LANGUAGE}}.
Russian source (JSON):
{{RU}}
Translation draft (JSON):
{{DRAFT}}
Return a strict JSON object only, without markdown or explanations, with the same keys: general, love, work, health.
Keep the meaning and all facts of the source; do not add anything new. Use natural {{LANGUAGE}}, calm tone.
Lengths: general — 500–800 characters; love, work, health — 240–380 characters each. Each block is 3–5 connected sentences, no lists or emoji.`

func horoscopeWeeklyPrompt(days []dailySignDay, d horoscopeSignDef, weekStart, weekEnd, custom string) string {
	tmpl := horoscopeDefaultPromptWeekRU
	if strings.TrimSpace(custom) != "" {
		if data, err := os.ReadFile(custom); err == nil && len(strings.TrimSpace(string(data))) > 0 {
			tmpl = string(data)
		}
	}
	r := strings.NewReplacer(
		"{{SIGN}}", d.Ru,
		"{{START}}", weekStart,
		"{{END}}", weekEnd,
		"{{FACTS}}", horoscopeWeekFactsPrompt(days, d, weekStart, weekEnd),
	)
	return r.Replace(tmpl)
}

func horoscopeWeekPolishPrompt(signEn, weekStart, weekEnd, lang, ruJSON, draftJSON string) string {
	name := dailyLangNames[lang]
	if name == "" {
		name = lang
	}
	r := strings.NewReplacer(
		"{{SIGN}}", signEn,
		"{{DATE}}", weekStart+" — "+weekEnd,
		"{{LANGUAGE}}", name,
		"{{RU}}", ruJSON,
		"{{DRAFT}}", draftJSON,
	)
	return r.Replace(horoscopeDefaultPromptWeekPolish)
}

const horoscopeWeeklyRetryHint = "\n\nВерни только валидный JSON с ключами general, love, work, health, без markdown. " +
	"Соблюди длины (general 500–800 символов, остальные 240–380) и язык ("

// horoscopeProcessWeekRU — RU-генерация недельного прогноза для одного знака.
func horoscopeProcessWeekRU(cfg horoscopeTaskConfig, weekStart string, d horoscopeSignDef) (string, error) {
	start, ok := horoscopeParseWeekStart(weekStart)
	if !ok {
		return "", fmt.Errorf("некорректное начало недели %q", weekStart)
	}
	weekEnd := horoscopeWeekEndString(start)
	days, err := horoscopeComputeWeek(weekStart, d)
	if err != nil {
		return "", err
	}
	prompt := horoscopeWeeklyPrompt(days, d, weekStart, weekEnd, cfg.PromptWeekRU)
	sec, model, err := horoscopeCompleteJSONWithHint(prompt, "ru", d.Ru+" неделя "+weekStart, cfg.MaxTok, cfg.Temp,
		horoscopeWeeklyRetryHint+"ru).", horoscopeWeeklyLenLimits())
	if err != nil {
		return "", err
	}
	f := horoscopeWeeklyFile{
		Schema:      horoscopeSchema,
		WeekStart:   weekStart,
		WeekEnd:     weekEnd,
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
	if err := horoscopeWeeklyWrite(f); err != nil {
		return "", err
	}
	return model, nil
}

// horoscopeProcessWeekDraft — Google-черновик недели для языка lang по RU.
func horoscopeProcessWeekDraft(weekStart string, d horoscopeSignDef, lang string) error {
	start, ok := horoscopeParseWeekStart(weekStart)
	if !ok {
		return fmt.Errorf("некорректное начало недели %q", weekStart)
	}
	ru, ok := horoscopeWeeklyRead(weekStart, "ru", d)
	if !ok {
		return fmt.Errorf("нет RU-недели %s %s", weekStart, d.Slug)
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
	f := horoscopeWeeklyFile{
		Schema:      horoscopeSchema,
		WeekStart:   weekStart,
		WeekEnd:     horoscopeWeekEndString(start),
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
	return horoscopeWeeklyWrite(f)
}

// horoscopeProcessWeekPolish — вычитка недельного черновика локальной Gemma.
func horoscopeProcessWeekPolish(cfg horoscopeTaskConfig, weekStart string, d horoscopeSignDef, lang string) (string, error) {
	start, ok := horoscopeParseWeekStart(weekStart)
	if !ok {
		return "", fmt.Errorf("некорректное начало недели %q", weekStart)
	}
	ru, ok := horoscopeWeeklyRead(weekStart, "ru", d)
	if !ok {
		return "", fmt.Errorf("нет RU-недели %s %s", weekStart, d.Slug)
	}
	draft, ok := horoscopeWeeklyRead(weekStart, lang, d)
	if !ok {
		return "", fmt.Errorf("нет черновика недели %s %s %s", weekStart, d.Slug, lang)
	}
	ruJSON, _ := json.Marshal(ru.Sections)
	draftJSON, _ := json.Marshal(draft.Sections)
	prompt := horoscopeWeekPolishPrompt(d.En, weekStart, horoscopeWeekEndString(start), lang, string(ruJSON), string(draftJSON))
	sec, model, err := horoscopeCompleteJSONWithHint(prompt, lang, d.Ru+" неделя "+lang, cfg.MaxTok, cfg.Temp,
		horoscopeWeeklyRetryHint+lang+").", horoscopeWeeklyLenLimits())
	if err != nil {
		return "", err
	}
	f := horoscopeWeeklyFile{
		Schema:      horoscopeSchema,
		WeekStart:   weekStart,
		WeekEnd:     horoscopeWeekEndString(start),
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
	if err := horoscopeWeeklyWrite(f); err != nil {
		return "", err
	}
	return model, nil
}

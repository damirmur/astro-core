package main

// tasks_calendar.go — задача daily_calendar из tasks.go монолита (фаза 5).
// Пишет html/data/daily.json (окно [вчера,+7], Москва). LLM — напрямую у поставщика.
// Раннер стартует из main (startTaskRunner).

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/damirmur/swisseph_build/pkg/astro"
)

const (
	tasksStateFile    = "output_data/tasks_state.json"
	tasksFireWindow   = 10 * time.Minute
	tasksDefaultPoll  = 60 * time.Second
	dailyDefaultCity  = "Moscow"
	dailyDefaultTZ    = "Europe/Moscow"
	dailyPastDays     = 1
	dailyFutureDays   = 7
	dailyLLMTimeout   = 300 * time.Second
	dailyCalcTimeout  = 5 * time.Minute
	tasksRunnerEnvRun = "RUN_TASKS_ONCE"

	// Целые часовые пояса для мультизонного прогноза: -11…+12 покрывает
	// населённые зоны и всю Россию. +3 — Москва, её пишет daily.json,
	// отдельный файл для неё не нужен.
	dailyZoneMinOffset = -11
	dailyZoneMaxOffset = 12
	dailyZoneMoscow    = 3
	dailyZoneDirName   = "daily"
	// Потолок повтора при пустом ответе reasoning-модели (finish_reason=length).
	dailyLLMMaxTokensCap = 12000
)

// dailyTransit — точный аспект дня в машиночитаемом виде. events хранит все
// события календаря (лунный день, смены знака, станции, Луна без курса), а
// transits — только точные аспекты: их удобно отдавать в рассылку и чат.
type dailyTransit struct {
	At     string `json:"at"` // ISO-8601 со смещением: 2026-11-04T10:33:00+03:00
	P1     string `json:"p1"`
	P2     string `json:"p2"`
	Aspect int    `json:"aspect"`
	De     []int  `json:"de,omitempty"` // эклиптические долготы участников
}

type dailyDay struct {
	Date             string               `json:"date"` // YYYY-MM-DD по местному поясу дня
	TZ               string               `json:"tz,omitempty"`
	UTCOffset        float64              `json:"utc_offset"`
	Events           []astro.CompactEvent `json:"events"`
	Transits         []dailyTransit       `json:"transits,omitempty"`
	Context          []astro.CompactEvent `json:"context,omitempty"` // события прошлого дня, влияющие на утро
	Text             string               `json:"text,omitempty"`    // готовый текст дня (RU, как на главной)
	TextEN           string               `json:"text_en,omitempty"` // то же по-английски
	Interpretation   string               `json:"interpretation,omitempty"`
	InterpretationEN string               `json:"interpretation_en,omitempty"`
	Model            string               `json:"model,omitempty"`
	FetchedAt        string               `json:"fetched_at,omitempty"`

	// Мультиязычный формат: языки сайта ru/en/fr/de/es/pt-br/it.
	Texts               map[string]string `json:"texts,omitempty"`                // детерминированный текст дня по языкам
	Interpretations     map[string]string `json:"interpretations,omitempty"`      // интерпретация по языкам
	InterpretationState map[string]string `json:"interpretation_state,omitempty"` // gemma | google_draft | polished
}

// dailyDayNormalizeLangs подтягивает легаси-поля text/text_en/interpretation/
// interpretation_en в мультиязычные карты и обратно, чтобы старые файлы и
// потребители продолжали работать.
func dailyDayNormalizeLangs(dd *dailyDay) {
	if dd == nil {
		return
	}
	if dd.Texts == nil {
		dd.Texts = map[string]string{}
	}
	if dd.Interpretations == nil {
		dd.Interpretations = map[string]string{}
	}
	if dd.InterpretationState == nil {
		dd.InterpretationState = map[string]string{}
	}
	if dd.Text != "" && dd.Texts["ru"] == "" {
		dd.Texts["ru"] = dd.Text
	}
	if dd.TextEN != "" && dd.Texts["en"] == "" {
		dd.Texts["en"] = dd.TextEN
	}
	if dd.Interpretation != "" && dd.Interpretations["ru"] == "" {
		dd.Interpretations["ru"] = dd.Interpretation
	}
	if dd.InterpretationEN != "" && dd.Interpretations["en"] == "" {
		dd.Interpretations["en"] = dd.InterpretationEN
	}
	if dd.Interpretations["ru"] != "" && dd.InterpretationState["ru"] == "" {
		dd.InterpretationState["ru"] = dailyStateGemma
	}
	// Старый EN генерировался Gemma-промптом — считаем уже вычитанным.
	if dd.Interpretations["en"] != "" && dd.InterpretationState["en"] == "" {
		dd.InterpretationState["en"] = dailyStatePolished
	}
	if dd.Text == "" {
		dd.Text = dd.Texts["ru"]
	}
	if dd.TextEN == "" {
		dd.TextEN = dd.Texts["en"]
	}
	if dd.Interpretation == "" {
		dd.Interpretation = dd.Interpretations["ru"]
	}
	if dd.InterpretationEN == "" {
		dd.InterpretationEN = dd.Interpretations["en"]
	}
}

// dailyDayText — текст дня на языке (fallback RU).
func dailyDayText(dd dailyDay, lang string) string {
	lang = dailyLangOr(lang, "ru")
	if s := strings.TrimSpace(dd.Texts[lang]); s != "" {
		return s
	}
	if lang != "ru" {
		return strings.TrimSpace(dd.Texts["ru"])
	}
	return ""
}

// dailyDayInterpretation — интерпретация на языке (fallback RU).
func dailyDayInterpretation(dd dailyDay, lang string) string {
	lang = dailyLangOr(lang, "ru")
	if s := strings.TrimSpace(dd.Interpretations[lang]); s != "" {
		return s
	}
	if lang != "ru" {
		return strings.TrimSpace(dd.Interpretations["ru"])
	}
	return ""
}

type dailyFile struct {
	UpdatedAt    string     `json:"updated_at"`
	City         string     `json:"city"`
	TZ           string     `json:"tz"`
	UTCOffset    float64    `json:"utc_offset"`
	TimezoneStep int        `json:"timezone_step,omitempty"` // 1 — включены мультизонные файлы
	Zones        []int      `json:"zones,omitempty"`         // смещения, для которых есть файлы
	Days         []dailyDay `json:"days"`
}

func loadTaskState() map[string]string {
	out := map[string]string{}
	data, err := os.ReadFile(tasksStateFile)
	if err != nil {
		return out
	}
	_ = json.Unmarshal(data, &out)
	return out
}

func saveTaskState(st map[string]string) {
	data, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return
	}
	_ = os.MkdirAll(filepath.Dir(tasksStateFile), 0o755)
	_ = os.WriteFile(tasksStateFile, data, 0o644)
}

// taskShouldFire — ежедневное срабатывание HH:MM в timezone задачи (дефолт UTC)
// с окном догона tasksFireWindow. Повтор исключается через last_run из state.
func taskShouldFire(now time.Time, t fileTask) (bool, time.Time) {
	loc := time.UTC
	if t.Timezone != "" {
		if l, err := time.LoadLocation(t.Timezone); err == nil {
			loc = l
		}
	}
	hh, mm, err := parseTimeOfDay(t.Schedule)
	if err != nil {
		log.Printf("Задачи: %s — неверный schedule %q: %v", t.ID, t.Schedule, err)
		return false, time.Time{}
	}
	nowLoc := now.In(loc)
	target := time.Date(nowLoc.Year(), nowLoc.Month(), nowLoc.Day(), hh, mm, 0, 0, loc)
	if nowLoc.Before(target) || nowLoc.After(target.Add(tasksFireWindow)) {
		return false, target
	}
	if s := loadTaskState()[t.ID]; s != "" {
		if last, err := time.Parse(time.RFC3339, s); err == nil && !last.Before(target) {
			return false, target
		}
	}
	return true, target
}

func parseTimeOfDay(s string) (int, int, error) {
	parts := strings.Split(strings.TrimSpace(s), ":")
	if len(parts) != 2 {
		return 0, 0, fmt.Errorf("ожидается HH:MM, получено %q", s)
	}
	hh, err1 := strconv.Atoi(strings.TrimSpace(parts[0]))
	mm, err2 := strconv.Atoi(strings.TrimSpace(parts[1]))
	if err1 != nil || err2 != nil || hh < 0 || hh > 23 || mm < 0 || mm > 59 {
		return 0, 0, fmt.Errorf("неверное время %q", s)
	}
	return hh, mm, nil
}
func dailyInt(p map[string]any, key string, def int) int {
	if p == nil {
		return def
	}
	switch v := p[key].(type) {
	case float64:
		return int(v)
	case int:
		return v
	}
	return def
}

func dailyFloat(p map[string]any, key string, def float64) float64 {
	if p == nil {
		return def
	}
	switch v := p[key].(type) {
	case float64:
		return v
	case int:
		return float64(v)
	}
	return def
}

func dailyBool(p map[string]any, key string, def bool) bool {
	if p == nil {
		return def
	}
	if v, ok := p[key].(bool); ok {
		return v
	}
	return def
}

// dailyWindowDays — окно дат [today-past, today+future] в поясе loc.
func dailyWindowDays(now time.Time, loc *time.Location, past, future int) []string {
	if past < 0 {
		past = dailyPastDays
	}
	if future < 0 {
		future = dailyFutureDays
	}
	out := make([]string, 0, past+future+1)
	for d := -past; d <= future; d++ {
		out = append(out, now.In(loc).AddDate(0, 0, d).Format("2006-01-02"))
	}
	return out
}

// dailyLoadAndPrune — читает файл и оставляет только даты окна. Возвращает
// копии дней в map: указатели на элементы слайса нельзя держать, пока в
// слайс добавляются новые дни (append может переаллоцировать память).
func dailyLoadAndPrune(path, city string, want []string) (*dailyFile, map[string]dailyDay) {
	df := loadDailyFile(path, city)
	wantSet := make(map[string]bool, len(want))
	for _, d := range want {
		wantSet[d] = true
	}
	have := make(map[string]dailyDay, len(want))
	for _, d := range df.Days {
		if wantSet[d.Date] {
			have[d.Date] = d
		}
	}
	df.Days = nil
	return df, have
}

// dailyBuildDays — собирает дни в порядке окна (стабильный JSON и сортировка).
func dailyBuildDays(df *dailyFile, have map[string]dailyDay, want []string) {
	df.Days = df.Days[:0]
	for _, d := range want {
		if dd, ok := have[d]; ok {
			df.Days = append(df.Days, dd)
		}
	}
}

// dailyMissingDays — дни, которым нужен добор: нет дня, событий, текста или
// интерпретации хотя бы на одном языке.
func dailyMissingDays(have map[string]dailyDay, want []string) []string {
	var out []string
	for _, d := range want {
		dd, ok := have[d]
		if !ok || strings.TrimSpace(dd.Interpretation) == "" || strings.TrimSpace(dd.InterpretationEN) == "" || strings.TrimSpace(dd.Text) == "" || len(dd.Events) == 0 {
			out = append(out, d)
		}
	}
	return out
}

// dailyComputeCalendar — календарь одним вызовом на окно want в поясе loc.
// Начало расширено на 72 часа: длинная Луна без курса может начаться за
// двое суток до дня и всё ещё действовать утром.
func dailyComputeCalendar(want []string, loc *time.Location) ([]astro.CompactEvent, map[string][]astro.CompactEvent, error) {
	lo, err := time.ParseInLocation("2006-01-02 15:04", want[0]+" 00:00", loc)
	if err != nil {
		return nil, nil, err
	}
	hi, err := time.ParseInLocation("2006-01-02 15:04", want[len(want)-1]+" 23:59", loc)
	if err != nil {
		return nil, nil, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), dailyCalcTimeout)
	defer cancel()
	var res *astro.AstroResult
	func() {
		// Мьютекс держим и вокруг NewCalculator/Close: swe_set_ephe_path и
		// swe_close меняют глобальное состояние Swiss Ephemeris.
		dailyCalcMu.Lock()
		defer dailyCalcMu.Unlock()
		calc := astro.NewCalculator(GetEphePath())
		defer calc.Close()
		res, err = calc.ComputeCalendar(ctx, lo.Add(-72*time.Hour).UTC(), hi.Add(24*time.Hour).UTC(), loc)
	}()
	if err != nil {
		return nil, nil, err
	}
	all := astro.ToCompactEvents(res.Events)
	return all, groupEventsByDay(all, loc), nil
}

// implementDailyDay — заполняет детерминированные поля дня (события, текст,
// транзиты, контекст). ИИ сюда не входит.
func implementDailyDay(dd *dailyDay, date string, events, all []astro.CompactEvent, loc *time.Location, withContext bool) {
	dd.Date = date
	dd.Events = events
	dd.TZ = loc.String()
	dd.UTCOffset = dailyUTCOffset(date, loc)
	dd.Transits = dailyTransits(events, loc)
	if withContext {
		dd.Context = dailyContextFor(date, all, loc)
	} else {
		dd.Context = nil
	}
	dailyDayNormalizeLangs(dd)
	if dd.Texts == nil {
		dd.Texts = map[string]string{}
	}
	for _, lang := range dailyLangs {
		dd.Texts[lang] = dailyTextWithContextLang(date, events, dd.Context, loc, lang)
	}
	dd.Text = dd.Texts["ru"]
	dd.TextEN = dd.Texts["en"]
}

// processDailyCalendar — московский daily.json: окно [вчера, +7], prune,
// добор недостающих дней и ИИ-интерпретации. Мультизонные файлы пишет
// processDailyZones (когда в params включено timezones=whole).
func processDailyCalendar(t fileTask, now time.Time) error {
	p := t.Params
	var retErr error
	city := dailyStr(p, "city", dailyDefaultCity)
	outPath := dailyStr(p, "out_file", dailyDefaultOut)
	past := dailyInt(p, "past_days", dailyPastDays)
	future := dailyInt(p, "future_days", dailyFutureDays)

	msk, err := time.LoadLocation(dailyDefaultTZ)
	if err != nil {
		msk = time.FixedZone("MSK", 3*3600)
	}
	want := dailyWindowDays(now, msk, past, future)
	df, have := dailyLoadAndPrune(outPath, city, want)
	missing := dailyMissingDays(have, want)
	withContext := dailyBool(p, "context_prev", true)
	zonesEnabled := dailyStr(p, "timezones", "") == "whole"

	needAI := make(map[string]bool, len(missing))
	for _, d := range missing {
		needAI[d] = true
	}
	// Дни, где не хватает только нового поля context, обновляем без ИИ:
	// это старые daily.json, сгенерированные до появления carry-over.
	var work []string
	for _, d := range want {
		dd, ok := have[d]
		if needAI[d] || (withContext && ok && strings.TrimSpace(dd.Text) != "" && len(dd.Context) == 0) {
			work = append(work, d)
		}
	}
	if len(work) == 0 {
		log.Printf("Задачи: %s — окно %s…%s полное, пропуск", t.ID, want[0], want[len(want)-1])
	} else {
		all, byDay, err := dailyComputeCalendar(want, msk)
		if err != nil {
			log.Printf("Задачи: %s — ошибка календаря: %v", t.ID, err)
			retErr = fmt.Errorf("календарь: %w", err)
		} else {
			for _, d := range work {
				events := byDay[d]
				dd := dailyDay{}
				if old, ok := have[d]; ok {
					dd = old
				}
				implementDailyDay(&dd, d, events, all, msk, withContext)
				if needAI[d] {
					dd.FetchedAt = now.UTC().Format(time.RFC3339)
					if strings.TrimSpace(dd.Interpretation) == "" {
						text, model, err := interpretDay(t, d, events, dd.Context, msk)
						if err != nil {
							log.Printf("Задачи: %s — день %s: календарь %d событий, ИИ недоступен: %v", t.ID, d, len(events), err)
							if retErr == nil {
								retErr = fmt.Errorf("ИИ %s: %w", d, err)
							}
						} else {
							dd.Interpretation = text
							dd.Model = model
							log.Printf("Задачи: %s — день %s: %d событий, интерпретация %s", t.ID, d, len(events), model)
						}
					}
					if strings.TrimSpace(dd.InterpretationEN) == "" {
						textEn, modelEn, err := interpretDayEn(t, d, events, dd.Context, msk)
						if err != nil {
							log.Printf("Задачи: %s — день %s: EN-интерпретация недоступна: %v", t.ID, d, err)
							if retErr == nil {
								retErr = fmt.Errorf("EN-интерпретация %s: %w", d, err)
							}
						} else {
							dd.InterpretationEN = textEn
							log.Printf("Задачи: %s — день %s: EN-интерпретация %s", t.ID, d, modelEn)
						}
					}
				}
				have[d] = dd
			}
		}
	}

	dailyBuildDays(df, have, want)
	df.UpdatedAt = now.UTC().Format(time.RFC3339)
	df.City = city
	df.TZ = dailyDefaultTZ
	df.UTCOffset = float64(dailyZoneMoscow)
	if zonesEnabled {
		df.TimezoneStep = 1
		df.Zones = dailyZoneOffsets()
	} else {
		df.TimezoneStep = 0
		df.Zones = nil
	}
	saveDailyFile(outPath, df)

	if zonesEnabled {
		processDailyZones(t, now)
	} else {
		pruneDailyZoneFiles(outPath, now, past, future)
	}
	return retErr
}

// ─── Мультизонные файлы ─────────────────────────────────────────────────────
//
// daily.json остаётся московским (обратная совместимость). Для остальных
// целых смещений пишется html/data/daily/utc_p06.json и т.п.; +3 не дублируем.
// Календарь считается один раз в UTC, затем события сдвигаются в пояс зоны —
// CGO-расчёт не гоняем 24 раза.

func dailyZoneOffsets() []int {
	out := make([]int, 0, dailyZoneMaxOffset-dailyZoneMinOffset)
	for off := dailyZoneMinOffset; off <= dailyZoneMaxOffset; off++ {
		if off == dailyZoneMoscow {
			continue
		}
		out = append(out, off)
	}
	return out
}

func dailyZoneLoc(off int) *time.Location {
	return time.FixedZone(fmt.Sprintf("UTC%+03d:00", off), off*3600)
}

func dailyZoneFileName(off int) string {
	if off == 0 {
		return "utc_00.json"
	}
	sign := "p"
	if off < 0 {
		sign = "m"
		off = -off
	}
	return fmt.Sprintf("utc_%s%02d.json", sign, off)
}

func dailyZonePath(outPath string, off int) string {
	return filepath.Join(filepath.Dir(outPath), dailyZoneDirName, dailyZoneFileName(off))
}

func shiftEventTime(s string, from, to *time.Location) string {
	t, err := time.ParseInLocation("2006-01-02T15:04", strings.TrimSpace(s), from)
	if err != nil {
		return s
	}
	return t.In(to).Format("2006-01-02T15:04")
}

// shiftCompactEvents — переводит строки времени событий из пояса from в to.
func shiftCompactEvents(events []astro.CompactEvent, from, to *time.Location) []astro.CompactEvent {
	out := make([]astro.CompactEvent, len(events))
	copy(out, events)
	for i := range out {
		out[i].Date = shiftEventTime(out[i].Date, from, to)
		if out[i].ChangeSign != "" {
			out[i].ChangeSign = shiftEventTime(out[i].ChangeSign, from, to)
		}
		if out[i].VoidEnd != "" {
			out[i].VoidEnd = shiftEventTime(out[i].VoidEnd, from, to)
		}
	}
	return out
}

// groupEventsByDay — события по местной дате начала (YYYY-MM-DD).
func groupEventsByDay(events []astro.CompactEvent, loc *time.Location) map[string][]astro.CompactEvent {
	out := map[string][]astro.CompactEvent{}
	for _, e := range events {
		t, err := time.ParseInLocation("2006-01-02T15:04", e.Date, loc)
		if err != nil {
			continue
		}
		day := t.Format("2006-01-02")
		out[day] = append(out[day], e)
	}
	for d := range out {
		sort.Slice(out[d], func(i, j int) bool { return out[d][i].Date < out[d][j].Date })
	}
	return out
}

// dailyContextFor — хвост предыдущих 24 часов, влияющий на день:
//   - Луна без курса, начавшаяся раньше и действующая на начало дня;
//   - станции и смены знака за предыдущие сутки (фон вечера и утра);
//   - последний лунный день, если сегодня своего lunD ещё нет.
func dailyContextFor(day string, events []astro.CompactEvent, loc *time.Location) []astro.CompactEvent {
	dayStart, err := time.ParseInLocation("2006-01-02 15:04", day+" 00:00", loc)
	if err != nil {
		return nil
	}
	dayEnd := dayStart.Add(24 * time.Hour)
	prevStart := dayStart.AddDate(0, 0, -1)
	var out []astro.CompactEvent
	var lastLunar *astro.CompactEvent
	hasLunarToday := false
	for i := range events {
		e := events[i]
		switch e.Type {
		case "noC":
			start, err := time.ParseInLocation("2006-01-02T15:04", e.Date, loc)
			if err != nil {
				continue
			}
			endStr := e.VoidEnd
			if endStr == "" {
				endStr = e.ChangeSign
			}
			if endStr == "" {
				continue
			}
			end, err := time.ParseInLocation("2006-01-02T15:04", endStr, loc)
			if err != nil {
				continue
			}
			if start.Before(dayStart) && end.After(dayStart) {
				out = append(out, e)
			}
		case "r", "chS":
			t, err := time.ParseInLocation("2006-01-02T15:04", e.Date, loc)
			if err != nil {
				continue
			}
			if !t.Before(prevStart) && t.Before(dayStart) {
				out = append(out, e)
			}
		case "lunD":
			t, err := time.ParseInLocation("2006-01-02T15:04", e.Date, loc)
			if err != nil {
				continue
			}
			if !t.Before(dayStart) && t.Before(dayEnd) {
				hasLunarToday = true
			}
			if t.Before(dayStart) && (lastLunar == nil || e.Date > lastLunar.Date) {
				cp := e
				lastLunar = &cp
			}
		}
	}
	if !hasLunarToday && lastLunar != nil {
		out = append(out, *lastLunar)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Date < out[j].Date })
	return out
}

// dailyContextPrompt — человекочитаемый контекст для промпта. Даты сдвига
// предыдущего дня показываем явно: модель не должна выдавать их за сегодня.
func dailyContextPrompt(ctx []astro.CompactEvent, loc *time.Location, lunarDay int, en bool) string {
	if len(ctx) == 0 {
		if en {
			return "none"
		}
		return "нет"
	}
	var b strings.Builder
	for _, e := range ctx {
		line := dailyEventLine(e, loc, lunarDay, en)
		if line == "" {
			continue
		}
		if len(e.Date) >= 10 {
			if d, err := time.ParseInLocation("2006-01-02", e.Date[:10], loc); err == nil {
				b.WriteString("- " + d.Format("02.01") + " " + line + "\n")
				continue
			}
		}
		b.WriteString("- " + line + "\n")
	}
	if b.Len() == 0 {
		if en {
			return "none"
		}
		return "нет"
	}
	return strings.TrimRight(b.String(), "\n")
}

func dailyLunarDay(events []astro.CompactEvent) int {
	for _, e := range events {
		if e.Type == "lunD" && e.Sign != nil {
			return *e.Sign
		}
	}
	return 0
}

// runZoneJob — один день одной зоны: детерминированные поля + недостающие
// интерпретации. Результат возвращается значением, запись в файл — после
// завершения всех горутин (без гонок).
func runZoneJob(t fileTask, job zoneJob, loc *time.Location, now time.Time, withContext bool) dailyDay {
	dd := job.old
	implementDailyDay(&dd, job.date, job.events, job.all, loc, withContext)
	if job.needRU || job.needEN || dd.FetchedAt == "" {
		dd.FetchedAt = now.UTC().Format(time.RFC3339)
	}
	if job.needRU {
		text, model, err := interpretDay(t, job.date, job.events, dd.Context, loc)
		if err != nil {
			log.Printf("Задачи: %s — зона %s, день %s: ИИ недоступен: %v", t.ID, dailyZoneFileName(job.off), job.date, err)
		} else {
			dd.Interpretation = text
			dd.Model = model
			log.Printf("Задачи: %s — зона %s, день %s: %d событий, интерпретация %s", t.ID, dailyZoneFileName(job.off), job.date, len(job.events), model)
		}
	}
	if job.needEN {
		textEn, modelEn, err := interpretDayEn(t, job.date, job.events, dd.Context, loc)
		if err != nil {
			log.Printf("Задачи: %s — зона %s, день %s: EN-интерпретация недоступна: %v", t.ID, dailyZoneFileName(job.off), job.date, err)
		} else {
			dd.InterpretationEN = textEn
			log.Printf("Задачи: %s — зона %s, день %s: EN-интерпретация %s", t.ID, dailyZoneFileName(job.off), job.date, modelEn)
		}
	}
	return dd
}

// runZoneJobSafe — паника в одной зоне/дне не должна ронять весь astro-core.
func runZoneJobSafe(t fileTask, job zoneJob, loc *time.Location, now time.Time, withContext bool) (dd dailyDay) {
	defer func() {
		if r := recover(); r != nil {
			log.Printf("Задачи: %s — зона %s, день %s: паника: %v", t.ID, dailyZoneFileName(job.off), job.date, r)
		}
	}()
	return runZoneJob(t, job, loc, now, withContext)
}

type zoneJob struct {
	zi     int
	off    int
	date   string
	events []astro.CompactEvent
	all    []astro.CompactEvent // события зоны (для контекста)
	old    dailyDay
	needRU bool
	needEN bool
	prio   int
}

// processDailyZones — 23 целых смещения (кроме Москвы) × окно дней.
// Календарь считается один раз в UTC; ИИ-вызовы идут пулом.
func processDailyZones(t fileTask, now time.Time) {
	p := t.Params
	city := dailyStr(p, "city", dailyDefaultCity)
	outPath := dailyStr(p, "out_file", dailyDefaultOut)
	past := dailyInt(p, "past_days", dailyPastDays)
	future := dailyInt(p, "future_days", dailyFutureDays)
	conc := dailyInt(p, "llm_concurrency", 4)
	withContext := dailyBool(p, "context_prev", true)
	if conc < 1 {
		conc = 1
	}
	if conc > 8 {
		conc = 8
	}

	type zoneDef struct {
		off   int
		loc   *time.Location
		want  []string
		today string
	}
	offsets := dailyZoneOffsets()
	zones := make([]zoneDef, 0, len(offsets))
	unionStart, unionEnd := "", ""
	for _, off := range offsets {
		loc := dailyZoneLoc(off)
		want := dailyWindowDays(now, loc, past, future)
		if unionStart == "" || want[0] < unionStart {
			unionStart = want[0]
		}
		if unionEnd == "" || want[len(want)-1] > unionEnd {
			unionEnd = want[len(want)-1]
		}
		zones = append(zones, zoneDef{off: off, loc: loc, want: want, today: now.In(loc).Format("2006-01-02")})
	}
	if len(zones) == 0 || unionStart == "" {
		return
	}
	allUTC, _, err := dailyComputeCalendar([]string{unionStart, unionEnd}, time.UTC)
	if err != nil {
		log.Printf("Задачи: %s — ошибка календаря для зон: %v", t.ID, err)
		return
	}

	files := make([]*dailyFile, len(zones))
	haves := make([]map[string]dailyDay, len(zones))
	jobsByZone := make([][]zoneJob, len(zones))
	for i, z := range zones {
		path := dailyZonePath(outPath, z.off)
		dailyZoneFileMu.Lock()
		df, have := dailyLoadAndPrune(path, city, z.want)
		dailyZoneFileMu.Unlock()
		files[i], haves[i] = df, have
		shifted := shiftCompactEvents(allUTC, time.UTC, z.loc)
		byDay := groupEventsByDay(shifted, z.loc)
		for _, d := range z.want {
			dd, ok := have[d]
			needRU := !ok || strings.TrimSpace(dd.Interpretation) == ""
			needEN := !ok || strings.TrimSpace(dd.InterpretationEN) == ""
			needText := !ok || strings.TrimSpace(dd.Text) == "" || len(dd.Events) == 0
			if !needRU && !needEN && !needText {
				continue
			}
			prio := 1
			if d == z.today {
				prio = 0
			} else if d < z.today {
				prio = 2
			}
			jobsByZone[i] = append(jobsByZone[i], zoneJob{
				zi: i, off: z.off, date: d,
				events: byDay[d], all: shifted,
				old: dd, needRU: needRU, needEN: needEN, prio: prio,
			})
		}
		sort.SliceStable(jobsByZone[i], func(a, b int) bool {
			if jobsByZone[i][a].prio != jobsByZone[i][b].prio {
				return jobsByZone[i][a].prio < jobsByZone[i][b].prio
			}
			return jobsByZone[i][a].date < jobsByZone[i][b].date
		})
	}
	totalJobs := 0
	for i := range jobsByZone {
		totalJobs += len(jobsByZone[i])
	}
	if totalJobs == 0 {
		log.Printf("Задачи: %s — мультизонные файлы полные, пропуск", t.ID)
		return
	}

	// Пул общий на все зоны, но файл зоны сохраняется сразу после её группы:
	// долгий первый прогон не теряет готовые зоны при перезапуске.
	sem := make(chan struct{}, conc)
	var zoneWG sync.WaitGroup
	failed := int32(0)
	for i := range zones {
		group := jobsByZone[i]
		if len(group) == 0 {
			continue
		}
		zoneWG.Add(1)
		go func(i int, group []zoneJob) {
			defer zoneWG.Done()
			defer func() {
				if r := recover(); r != nil {
					log.Printf("Задачи: %s — зона %s: паника при сборке: %v", t.ID, dailyZoneFileName(zones[i].off), r)
				}
			}()
			results := make([]dailyDay, len(group))
			var wg sync.WaitGroup
			for j := range group {
				wg.Add(1)
				go func(j int) {
					defer wg.Done()
					sem <- struct{}{}
					defer func() { <-sem }()
					results[j] = runZoneJobSafe(t, group[j], zones[i].loc, now, withContext)
					if group[j].needRU && strings.TrimSpace(results[j].Interpretation) == "" {
						atomic.AddInt32(&failed, 1)
					}
				}(j)
			}
			wg.Wait()
			for j, job := range group {
				haves[i][job.date] = results[j]
			}
			z := zones[i]
			dailyBuildDays(files[i], haves[i], z.want)
			if len(files[i].Days) == 0 {
				return
			}
			// Слияние с тем, что могло появиться на диске, пока шёл расчёт
			// (ленивая генерация дня из /api/daily?offset=… пишет те же файлы
			// под dailyZoneFileMu): не теряем свежий день и второй язык.
			path := dailyZonePath(outPath, z.off)
			dailyZoneFileMu.Lock()
			df, diskHave := dailyLoadAndPrune(path, city, z.want)
			for _, d := range z.want {
				gen, ok := haves[i][d]
				if !ok {
					continue
				}
				if cur, exists := diskHave[d]; exists {
					diskHave[d] = dailyMergeDay(cur, gen)
				} else {
					diskHave[d] = gen
				}
			}
			dailyBuildDays(df, diskHave, z.want)
			if len(df.Days) == 0 {
				dailyZoneFileMu.Unlock()
				return
			}
			df.UpdatedAt = now.UTC().Format(time.RFC3339)
			df.City = city
			df.TZ = z.loc.String()
			df.UTCOffset = float64(z.off)
			saveDailyFile(path, df)
			n := len(df.Days)
			dailyZoneFileMu.Unlock()
			log.Printf("Задачи: %s — зона %s: сохранено дней %d", t.ID, dailyZoneFileName(z.off), n)
		}(i, group)
	}
	zoneWG.Wait()
	log.Printf("Задачи: %s — мультизонные файлы: дней к генерации %d, ошибок RU %d", t.ID, totalJobs, failed)
}

func loadDailyFile(path, city string) *dailyFile {
	df := &dailyFile{City: city, TZ: dailyDefaultTZ, Days: []dailyDay{}}
	data, err := os.ReadFile(path)
	if err != nil {
		return df
	}
	var parsed dailyFile
	if err := json.Unmarshal(data, &parsed); err != nil || parsed.Days == nil {
		return df
	}
	for i := range parsed.Days {
		dailyDayNormalizeLangs(&parsed.Days[i])
	}
	return &parsed
}

func saveDailyFile(path string, df *dailyFile) {
	_ = os.MkdirAll(filepath.Dir(path), 0o755)
	for i := range df.Days {
		dailyDayNormalizeLangs(&df.Days[i])
	}
	data, err := json.MarshalIndent(df, "", "  ")
	if err != nil {
		log.Printf("Задачи: ошибка сериализации %s: %v", path, err)
		return
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		log.Printf("Задачи: ошибка записи %s: %v", tmp, err)
		return
	}
	if err := os.Rename(tmp, path); err != nil {
		log.Printf("Задачи: ошибка публикации %s: %v", path, err)
	}
}

// --- Готовый текст дня для daily.json ---------------------------------------
//
// Тот же вид, что на главной: число, день недели, лунный день/четверть,
// события с временами и подпись «Время (мск)». Собирается кодом, а не ИИ:
// текст детерминирован, не зависит от модели и не тратит токены. Номера домов
// сюда не попадают: daily.json — общий файл, Asc/натальной карты у него нет.

var dailyWeekdaysRu = [...]string{
	"Воскресенье", "Понедельник", "Вторник", "Среда", "Четверг", "Пятница", "Суббота",
}

var dailySignGlyphs = [...]string{
	"♈\uFE0E", "♉\uFE0E", "♊\uFE0E", "♋\uFE0E", "♌\uFE0E", "♍\uFE0E",
	"♎\uFE0E", "♏\uFE0E", "♐\uFE0E", "♑\uFE0E", "♒\uFE0E", "♓\uFE0E",
}

var dailyAspectGlyphs = map[string]string{
	"0": "☌", "30": "⚺", "45": "∠", "60": "⚹", "72": "⬠",
	"90": "☐", "120": "∆", "135": "⚼", "150": "⚻", "180": "☍",
}

var dailyPlanetGlyphs = map[int]string{
	0: "☉", 2: "☿", 3: "♀", 4: "♂", 5: "♃", 6: "♄", 7: "♅",
	8: "♆", 9: "♇", 10: "☊", 11: "☋", 12: "⚸", 14: "♁", 15: "⚷",
	17: "⚳", 18: "⚴", 19: "⚵", 20: "⚶",
}

func dailyMoonGlyph(lunarDay int) string {
	if lunarDay > 15 {
		return "☾"
	}
	return "☽"
}

func dailyPlanetGlyph(id string, lunarDay int) string {
	n, err := strconv.Atoi(strings.TrimSpace(id))
	if err != nil {
		return id
	}
	if n == 1 { // Луна: как на главной, растущая/убывающая
		return dailyMoonGlyph(lunarDay)
	}
	if g, ok := dailyPlanetGlyphs[n]; ok {
		return g
	}
	return id
}

func dailySignGlyph(sign int) string {
	if sign >= 0 && sign < len(dailySignGlyphs) {
		return dailySignGlyphs[sign]
	}
	return ""
}

// dailyZodText — «(12♍︎)»: градус внутри знака + глиф знака.
func dailyZodText(lon int) string {
	lon = ((lon % 360) + 360) % 360
	return fmt.Sprintf("(%d%s)", lon%30, dailySignGlyph(lon/30))
}

func dailyAspectGlyph(a string) string {
	if g, ok := dailyAspectGlyphs[strings.TrimSpace(a)]; ok {
		return g
	}
	return strings.TrimSpace(a) + "°"
}

func dailyQuarterName(lunarDay int, en bool) string {
	if en {
		return dailyQuarterNameLang(lunarDay, "en")
	}
	return dailyQuarterNameLang(lunarDay, "ru")
}

func dailyEventTime(s string, loc *time.Location) (time.Time, bool) {
	t, err := time.ParseInLocation("2006-01-02T15:04", strings.TrimSpace(s), loc)
	if err != nil {
		return time.Time{}, false
	}
	return t, true
}

func dailyEventLine(e astro.CompactEvent, loc *time.Location, lunarDay int, en bool) string {
	if en {
		return dailyEventLineLang(e, loc, lunarDay, "en")
	}
	return dailyEventLineLang(e, loc, lunarDay, "ru")
}

// dailyEventLineLang — строка события дня на языке lang (ru/en/fr/de/es/pt-br/it).
func dailyEventLineLang(e astro.CompactEvent, loc *time.Location, lunarDay int, lang string) string {
	lang = dailyLangOr(lang, "ru")
	t, ok := dailyEventTime(e.Date, loc)
	if !ok {
		return ""
	}
	hhmm := t.Format("15:04")
	switch e.Type {
	case "lunD":
		if e.Sign != nil {
			return fmt.Sprintf("%s → %d %s", hhmm, *e.Sign, dailyLunarUnit(lang))
		}
	case "exA":
		if len(e.Planets) >= 2 && len(e.Degrees) >= 2 {
			return fmt.Sprintf("%s ⬤%s%s %s %s%s", hhmm,
				dailyPlanetGlyph(e.Planets[0], lunarDay), dailyZodText(e.Degrees[0]),
				dailyAspectGlyph(e.Aspect),
				dailyPlanetGlyph(e.Planets[1], lunarDay), dailyZodText(e.Degrees[1]))
		}
	case "chS":
		if len(e.Planets) >= 1 && e.Sign != nil {
			return fmt.Sprintf("%s %s → %s", hhmm,
				dailyPlanetGlyph(e.Planets[0], lunarDay), dailySignGlyph(*e.Sign))
		}
	case "noC":
		end := strings.TrimSpace(e.VoidEnd)
		if end == "" {
			end = strings.TrimSpace(e.ChangeSign)
		}
		if end != "" {
			et, ok := dailyEventTime(end, loc)
			if ok {
				s := fmt.Sprintf("%s -%s %s", hhmm, dailyMoonGlyph(lunarDay), et.Format("15:04"))
				if et.Format("2006-01-02") != t.Format("2006-01-02") {
					s += " " + et.Format("02.01")
				}
				return s
			}
		}
	case "r":
		if len(e.Planets) >= 1 {
			dir := "D"
			if e.Retro != nil && *e.Retro == 1 {
				dir = "R"
			}
			return fmt.Sprintf("%s %s %s", hhmm, dailyPlanetGlyph(e.Planets[0], lunarDay), dir)
		}
	case "eclS", "eclL":
		kind := dailyEclipseKindLang(e.Aspect, lang)
		body := dailyEclipseBodyByLang[lang][0]
		if e.Type == "eclL" {
			body = dailyEclipseBodyByLang[lang][1]
		}
		if lang == "en" {
			return fmt.Sprintf("%s %s (%s)", hhmm, body, kind)
		}
		if lang == "ru" {
			return fmt.Sprintf("%s %s затмение (%s)", hhmm, body, kind)
		}
		return fmt.Sprintf("%s %s (%s)", hhmm, body, kind)
	}
	return ""
}

// dailyEclipseKindRu — вид затмения из поля Aspect события eclS/eclL.
func dailyEclipseKindRu(kind string, en bool) string {
	if en {
		return dailyEclipseKindLang(kind, "en")
	}
	return dailyEclipseKindLang(kind, "ru")
}

// dailyTextZoneLabel — подпись пояса в готовом тексте дня: «мск» для Москвы,
// «UTC+6» для мультизонных файлов. Часы целые (смещения -11…+12).
func dailyTextZoneLabel(loc *time.Location, en bool) string {
	if en {
		return dailyTextZoneLabelLang(loc, "en")
	}
	return dailyTextZoneLabelLang(loc, "ru")
}

// dailyHumanZone — пояс для инструкции промпта: «московское» / «UTC+6».
func dailyHumanZone(loc *time.Location, en bool) string {
	if loc == nil {
		return "UTC"
	}
	if loc.String() == dailyDefaultTZ {
		if en {
			return "Moscow"
		}
		return "московское"
	}
	_, off := time.Now().In(loc).Zone()
	return fmt.Sprintf("UTC%+d", off/3600)
}

// dailyText — готовый текст дня. date — YYYY-MM-DD, events — уже в loc.
func dailyText(date string, events []astro.CompactEvent, loc *time.Location, en bool) string {
	return dailyTextWithContext(date, events, nil, loc, en)
}

// dailyTextWithContext — то же, но берёт лунный день из контекста, если он
// начался вчера и в событиях сегодняшнего дня своего lunD ещё нет.
func dailyTextWithContext(date string, events, context []astro.CompactEvent, loc *time.Location, en bool) string {
	if en {
		return dailyTextWithContextLang(date, events, context, loc, "en")
	}
	return dailyTextWithContextLang(date, events, context, loc, "ru")
}

// dailyTextWithContextLang — детерминированный текст дня на языке lang.
// RU/EN сохраняют прежний формат байт-в-байт.
func dailyTextWithContextLang(date string, events, context []astro.CompactEvent, loc *time.Location, lang string) string {
	lang = dailyLangOr(lang, "ru")
	t, err := time.ParseInLocation("2006-01-02", date, loc)
	if err != nil {
		return ""
	}
	lines := []string{t.Format("2")}
	lines = append(lines, dailyWeekdayLang(t, lang))
	lunarDay := dailyLunarDay(events)
	if lunarDay == 0 {
		for _, e := range context {
			if e.Type == "lunD" && e.Sign != nil {
				lunarDay = *e.Sign
			}
		}
	}
	if lunarDay > 0 {
		unit := dailyLunarUnit(lang)
		if lang == "ru" || lang == "en" {
			lines = append(lines, fmt.Sprintf("%d %s, %s %s", lunarDay, unit, dailyQuarterNameLang(lunarDay, lang), dailyMoonGlyph(lunarDay)))
		} else {
			lines = append(lines, fmt.Sprintf("%d %s, %s %s", lunarDay, unit, dailyQuarterNameLang(lunarDay, lang), dailyMoonGlyph(lunarDay)))
		}
	}
	for _, e := range events {
		if line := dailyEventLineLang(e, loc, lunarDay, lang); line != "" {
			lines = append(lines, line)
		}
	}
	lines = append(lines, dailyTimeWord(lang)+" ("+dailyTextZoneLabelLang(loc, lang)+")")
	return strings.Join(lines, "\n")
}

// dailyTransits — только точные аспекты дня, с явным смещением времени.
func dailyTransits(events []astro.CompactEvent, loc *time.Location) []dailyTransit {
	out := make([]dailyTransit, 0, len(events))
	for _, e := range events {
		if e.Type != "exA" || len(e.Planets) < 2 {
			continue
		}
		t, ok := dailyEventTime(e.Date, loc)
		if !ok {
			continue
		}
		angle, _ := strconv.Atoi(strings.TrimSpace(e.Aspect))
		tr := dailyTransit{At: t.Format(time.RFC3339), P1: e.Planets[0], P2: e.Planets[1], Aspect: angle}
		if len(e.Degrees) >= 2 {
			tr.De = []int{e.Degrees[0], e.Degrees[1]}
		}
		out = append(out, tr)
	}
	return out
}

func dailyUTCOffset(date string, loc *time.Location) float64 {
	t, err := time.ParseInLocation("2006-01-02", date, loc)
	if err != nil {
		return 0
	}
	_, off := t.Add(12 * time.Hour).Zone()
	return float64(off) / 3600
}

// Дефолтный промпт, если нет prompts/daily.txt. Плейсхолдеры {{DATE}}, {{ZONE}},
// {{LEGEND}}, {{EVENTS}} и {{CONTEXT}}.
const dailyDefaultPrompt = `Ты — астролог. Дай краткую интерпретацию астрологических событий дня {{DATE}} (время {{ZONE}}) для широкой аудитории, на русском.
Справочник кодов (используй ТОЛЬКО эти русские названия, не выдумывай соответствия):
{{LEGEND}}
События дня (компактный JSON, d — дата/время, t — тип события, p — коды планет, a — угол аспекта в градусах, s — код знака Зодиака или номер лунного дня, de — эклиптические долготы участников в градусах, r — направление: 0 прямое, 1 ретроградное):
{{EVENTS}}
Контекст с прошлого дня (местное время; может быть пустым):
{{CONTEXT}}
Требования: 700–1000 символов, 2–3 абзаца связного текста. Пиши только на русском языке: без иероглифов (китайских, японских, корейских), других чужих письменностей и английских фраз; общепринятые обозначения и названия планет/знаков — по-русски. Пиши простым текстом без markdown: без заголовков, без #, *, -, списков. Не повторяй дату в заголовке — начинай сразу с описания утра. Опиши ход дня по порядку (утро, день, вечер) только по событиям из списка, ничего не выдумывай. Если в контексте есть действующая Луна без курса, обязательно скажи, до какого времени она сохраняется. Пиши за один проход, не перезапускай текст заново. Спокойный тон, без медицинских и финансовых рекомендаций. Последнее предложение начни с «Вывод дня:».`

func dailyPrompt(p map[string]any, date string, events, context []astro.CompactEvent, loc *time.Location) string {
	tmpl := dailyDefaultPrompt
	if f := dailyStr(p, "prompt_file", "prompts/daily.txt"); f != "" {
		if data, err := os.ReadFile(f); err == nil && len(bytes.TrimSpace(data)) > 0 {
			tmpl = string(data)
		}
	}
	evJSON, _ := json.Marshal(events)
	out := strings.ReplaceAll(tmpl, "{{DATE}}", date)
	out = strings.ReplaceAll(out, "{{ZONE}}", dailyHumanZone(loc, false))
	out = strings.ReplaceAll(out, "{{LEGEND}}", dailyLegend())
	out = strings.ReplaceAll(out, "{{EVENTS}}", string(evJSON))
	ctxText := dailyContextPrompt(context, loc, dailyLunarDay(events), false)
	if strings.Contains(tmpl, "{{CONTEXT}}") {
		return strings.ReplaceAll(out, "{{CONTEXT}}", ctxText)
	}
	if ctxText != "нет" {
		out += "\nКонтекст с прошлого дня (местное время):\n" + ctxText
	}
	return out
}

// dailyLegend — русские названия кодов календаря (планеты, знаки, аспекты, типы).
func dailyLegend() string {
	var b strings.Builder
	b.WriteString("Планеты (p): ")
	for i := 0; i <= 12; i++ {
		if i > 0 {
			b.WriteString(", ")
		}
		fmt.Fprintf(&b, "%d=%s", i, astro.GetPlanetRu(strconv.Itoa(i)))
	}
	b.WriteString("\nЗнаки Зодиака (s): ")
	for i := 0; i < 12; i++ {
		if i > 0 {
			b.WriteString(", ")
		}
		fmt.Fprintf(&b, "%d=%s", i, astro.GetSignRu(i))
	}
	b.WriteString("\nАспекты (a, градусы): ")
	angles := []string{"0", "30", "60", "72", "90", "120", "135", "180"}
	for i, a := range angles {
		if i > 0 {
			b.WriteString(", ")
		}
		fmt.Fprintf(&b, "%s=%s", a, dailyAspectRu(a))
	}
	b.WriteString("\nТипы событий (t): exA=точный аспект, lunD=лунный день (s=номер дня), chS=смена знака (s=новый знак), noC=Луна без курса, r=смена направления (r: 0 прямое, 1 ретроградное), eclS=солнечное затмение, eclL=лунное затмение (a: total/annular/hybrid/partial/penumbral)")
	return b.String()
}

// dailyDefaultPromptEn — запасной текст, если нет prompts/daily_en.txt (основной
// источник — файл prompts/daily_en.txt, синхронизирован с ним; см.
// docs/agents/prompts.md). Плейсхолдеры те же, что у RU-промпта.
const dailyDefaultPromptEn = `You are an astrologer. Give a brief interpretation of the day's astrological events for {{DATE}} ({{ZONE}} time) for a general audience, in English.
Code legend (use ONLY these English names, do not invent mappings):
{{LEGEND}}
Day events (compact JSON, d — date/time, t — event type, p — planet codes, a — aspect angle in degrees, s — Zodiac sign code or lunar day number, de — ecliptic longitudes of participants in degrees, r — direction: 0 direct, 1 retrograde):
{{EVENTS}}
Context from the previous day (local time; may be empty):
{{CONTEXT}}
Requirements: 500–800 characters, 2–3 paragraphs of continuous text. Write only in English: no Chinese/Japanese/Korean characters, no other non-Latin scripts and no Russian sentences; use the English names from the legend. Write in plain text without markdown: no headings, no #, *, -, lists. Do not repeat the date as a heading — start directly with the morning description. Describe the day in order (morning, afternoon, evening) using only the listed events, do not invent anything. If the context contains an active void-of-course Moon, say when it ends. Write in a single pass, do not restart the text. Calm tone, no medical or financial advice. Start the last sentence with "Takeaway:".`

func dailyPromptEn(p map[string]any, date string, events, context []astro.CompactEvent, loc *time.Location) string {
	tmpl := dailyDefaultPromptEn
	if f := dailyStr(p, "prompt_file_en", "prompts/daily_en.txt"); f != "" {
		if data, err := os.ReadFile(f); err == nil && len(bytes.TrimSpace(data)) > 0 {
			tmpl = string(data)
		}
	}
	evJSON, _ := json.Marshal(events)
	out := strings.ReplaceAll(tmpl, "{{DATE}}", date)
	out = strings.ReplaceAll(out, "{{ZONE}}", dailyHumanZone(loc, true))
	out = strings.ReplaceAll(out, "{{LEGEND}}", dailyLegendEn())
	out = strings.ReplaceAll(out, "{{EVENTS}}", string(evJSON))
	ctxText := dailyContextPrompt(context, loc, dailyLunarDay(events), true)
	if strings.Contains(tmpl, "{{CONTEXT}}") {
		return strings.ReplaceAll(out, "{{CONTEXT}}", ctxText)
	}
	if ctxText != "none" {
		out += "\nContext from the previous day (local time):\n" + ctxText
	}
	return out
}

// dailyLegendEn — английские названия кодов календаря (зеркало dailyLegend,
// swisseph_build не трогаем: английская каноника — из meta API).
func dailyLegendEn() string {
	planets := []string{"Sun", "Moon", "Mercury", "Venus", "Mars", "Jupiter", "Saturn",
		"Uranus", "Neptune", "Pluto", "Mean Node", "North Node", "Lilith"}
	signs := []string{"Aries", "Taurus", "Gemini", "Cancer", "Leo", "Virgo",
		"Libra", "Scorpio", "Sagittarius", "Capricorn", "Aquarius", "Pisces"}
	aspects := [][2]string{
		{"0", "Conjunction (0°)"}, {"30", "Semi-sextile (30°)"},
		{"60", "Sextile (60°)"}, {"72", "Quintile (72°)"},
		{"90", "Square (90°)"}, {"120", "Trine (120°)"},
		{"135", "Sesquiquadrate (135°)"}, {"180", "Opposition (180°)"},
	}
	var b strings.Builder
	b.WriteString("Planets (p): ")
	for i, name := range planets {
		if i > 0 {
			b.WriteString(", ")
		}
		fmt.Fprintf(&b, "%d=%s", i, name)
	}
	b.WriteString("\nZodiac signs (s): ")
	for i, name := range signs {
		if i > 0 {
			b.WriteString(", ")
		}
		fmt.Fprintf(&b, "%d=%s", i, name)
	}
	b.WriteString("\nAspects (a, degrees): ")
	for i, a := range aspects {
		if i > 0 {
			b.WriteString(", ")
		}
		fmt.Fprintf(&b, "%s=%s", a[0], a[1])
	}
	b.WriteString("\nEvent types (t): exA=exact aspect, lunD=lunar day (s=day number), chS=sign ingress (s=new sign), noC=void-of-course Moon, r=station change (r: 0 direct, 1 retrograde), eclS=solar eclipse, eclL=lunar eclipse (a: total/annular/hybrid/partial/penumbral)")
	return b.String()
}

// dailyAspectRu — GetAspectRu плюс углы, которых нет в базовом словаре.
func dailyAspectRu(a string) string {
	if ru := astro.GetAspectRu(a); ru != a {
		return ru
	}
	switch a {
	case "30":
		return "Полусекстиль (30°)"
	case "72":
		return "Квинтиль (72°)"
	case "135":
		return "Сесквиквадрат (135°)"
	}
	return a
}

func interpretDay(t fileTask, date string, events, context []astro.CompactEvent, loc *time.Location) (string, string, error) {
	return interpretWithPromptLang(t.Params, dailyPrompt(t.Params, date, events, context, loc), "ru")
}

// interpretDayEn — английская интерпретация дня (для interpretation_en).
// Та же логика выбора моделей, но английский промпт и легенда.
func interpretDayEn(t fileTask, date string, events, context []astro.CompactEvent, loc *time.Location) (string, string, error) {
	return interpretWithPromptLang(t.Params, dailyPromptEn(t.Params, date, events, context, loc), "en")
}

// ─── Раннер daily_calendar (в монолите — runTasksOnce; здесь только календарь) ─

var tasksRunning sync.Mutex

// dailyCalcMu сериализует CGO-расчёт календаря: on-demand может прийти
// несколько запросов сразу, а Swiss Ephemeris не любит параллельный расчёт.
var dailyCalcMu sync.Mutex

// dailyZoneFileMu защищает чтение/слияние/запись файлов зон.
var dailyZoneFileMu sync.Mutex

// startTaskRunner — тик по tasks.json; RUN_TASKS_ONCE=1 — один прогон и выход.
func startTaskRunner() {
	go func() {
		time.Sleep(2 * time.Second)
		log.Println("astro: планировщик daily_calendar запущен (tasks.json).")
		if os.Getenv(tasksRunnerEnvRun) == "1" {
			runCalendarOnce()
			return
		}
		runCalendarOnce()
		ticker := time.NewTicker(tasksPollInterval())
		defer ticker.Stop()
		for range ticker.C {
			runCalendarOnce()
		}
	}()
}

func tasksPollInterval() time.Duration {
	if tf, err := loadTaskFile(); err == nil && tf.PollIntervalSec > 0 {
		return time.Duration(tf.PollIntervalSec) * time.Second
	}
	return tasksDefaultPoll
}

func runCalendarOnce() {
	if !tasksRunning.TryLock() {
		return
	}
	defer tasksRunning.Unlock()
	tf, err := loadTaskFile()
	if err != nil {
		if !os.IsNotExist(err) {
			log.Printf("astro: ошибка чтения %s: %v", tasksFileName, err)
		}
		msg := err.Error()
		if os.IsNotExist(err) {
			msg = "tasks.json не найден"
		}
		timerReport("daily_calendar", false, msg)
		return
	}
	now := time.Now()
	st := loadTaskState()
	changed := false
	processed := 0
	var lastErr error
	for _, t := range tf.Tasks {
		if !t.Enabled || t.Type != "daily_calendar" {
			continue
		}
		if dailyRollingEnabled(t) {
			// Непрерывный режим: окно 01:00–04:00, приоритеты, добор.
			if err := processDailyRolling(t, now); err != nil {
				lastErr = err
			}
			// Дневные гороскопы по знакам — второй приоритет среди ежедневных:
			// запускаются, когда общие ежедневные прогнозы уже закрыты.
			if err := processHoroscopeRolling(t, now); err != nil {
				lastErr = err
			}
			processed++
			st[t.ID] = now.UTC().Format(time.RFC3339)
			changed = true
			continue
		}
		if os.Getenv(tasksRunnerEnvRun) != "1" {
			if fire, _ := taskShouldFire(now, t); !fire {
				continue
			}
		}
		if err := processDailyCalendar(t, now); err != nil {
			lastErr = err
		}
		processed++
		st[t.ID] = now.UTC().Format(time.RFC3339)
		changed = true
	}
	if changed {
		saveTaskState(st)
	}
	if processed == 0 {
		timerReport("daily_calendar", true, "задач к выполнению нет")
		return
	}
	if lastErr != nil {
		timerReport("daily_calendar", false, lastErr.Error())
		return
	}
	timerReport("daily_calendar", true, fmt.Sprintf("выполнено задач: %d", processed))
}

// ─── Прямой вызов LLM для ежедневного прогноза (llm_direct.go) ───────────────

// resolveChatModels — модели только из bl_site_defaults (daily.llm.models,
// иначе общая ai.default.model) через site-cloud. Фолбэков env/params/автопоиска
// нет: без настроек задача не вызывает ИИ и пишет понятную ошибку.
func resolveChatModels() []string {
	_, models := dailyLLMConfig()
	return models
}

// resolveForecastModels — модели годового прогноза: routerai (ai.default.*)
// по умолчанию или local (daily.llm.*, Gemma) при явном engine=local.
func resolveForecastModels(engine string) []string {
	e, _ := llmEngineOf(engine)
	if e == llmEngineLocal {
		_, models := localLLMConfig()
		return models
	}
	_, models := routeraiLLMConfig()
	return models
}

// resolveForecastModelsCtx — как resolveForecastModels, но явный override
// контекста (локальная модель admin) подменяет профиль и модели.
func resolveForecastModelsCtx(ctx context.Context, engine string) []string {
	if o := forecastLLMOverrideOf(ctx); o != nil {
		return o.Models
	}
	return resolveForecastModels(engine)
}

// llmReply — ответ chat/completions с метаданными: finish_reason и число
// reasoning-токенов нужны, чтобы отличить настоящий ответ от пустого,
// в котором reasoning-модель съела весь max_tokens.
type llmReply struct {
	Text             string
	FinishReason     string
	ReasoningTokens  int
	PromptTokens     int
	CompletionTokens int
	CachedTokens     int
}

// chatCompleteLLM — POST chat/completions напрямую у поставщика (без стрима).
// Оставлен строковым для тестов и простых вызовов; interpretWithPrompt
// использует chatCompleteLLMEx и видит finish_reason.
func chatCompleteLLM(model, prompt string, maxTokens int, temp float64) (string, error) {
	reply, err := chatCompleteLLMEx(model, prompt, maxTokens, temp)
	return reply.Text, err
}

func chatCompleteLLMEx(model, prompt string, maxTokens int, temp float64) (llmReply, error) {
	return chatCompleteLLMExCtx(context.Background(), model, prompt, maxTokens, temp)
}

// chatCompleteLLMExCtx — вызов ежедневного контура (Gemma): daily.llm.* и
// dailyKey() (DAILY_LLM_API_KEY/LOCAL_LLM_API_KEY). Здесь ничего не меняется.
func chatCompleteLLMExCtx(ctx context.Context, model, prompt string, maxTokens int, temp float64) (llmReply, error) {
	baseURL, _ := dailyLLMConfig()
	return chatCompleteLLMOpts(ctx, baseURL, dailyKey(), model, prompt, maxTokens, temp, nil)
}

// chatCompleteLLMOpts — вызов chat/completions с явными адресом/ключом и
// необязательным response_format (JSON Schema, llama-server).
func chatCompleteLLMOpts(ctx context.Context, baseURL, key, model, prompt string, maxTokens int, temp float64, responseFormat any) (llmReply, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if key == "" {
		return llmReply{}, fmt.Errorf("не задан DAILY_LLM_API_KEY")
	}
	if strings.TrimSpace(baseURL) == "" {
		return llmReply{}, fmt.Errorf("не задан адрес ИИ в bl_site_defaults (daily.llm.base_url / ai.default.base_url)")
	}
	if strings.TrimSpace(model) == "" {
		return llmReply{}, fmt.Errorf("не задана модель в bl_site_defaults (daily.llm.models / ai.default.model)")
	}
	payload := map[string]any{
		"model":       model,
		"messages":    []map[string]string{{"role": "user", "content": prompt}},
		"max_tokens":  maxTokens,
		"temperature": temp,
		"stream":      false,
	}
	if responseFormat != nil {
		payload["response_format"] = responseFormat
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return llmReply{}, fmt.Errorf("%s: не удалось собрать запрос: %v", model, err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, llmURL(baseURL, "/chat/completions"), bytes.NewReader(body))
	if err != nil {
		return llmReply{}, err
	}
	req.Header.Set("Authorization", "Bearer "+key)
	req.Header.Set("Content-Type", "application/json")
	// Локальные вызовы (прогноз, ежедневный календарь, гороскопы, админские
	// генерации) сериализуем общим слотом; таймаут HTTP стартует после него.
	if llmIsLocalBase(baseURL) {
		release, werr := llmWaitLocalSlot(ctx)
		if werr != nil {
			return llmReply{}, werr
		}
		defer release()
	}
	client := &http.Client{Timeout: dailyLLMTimeout}
	resp, err := client.Do(req)
	if err != nil {
		return llmReply{}, err
	}
	defer resp.Body.Close()
	respBody, _ := io.ReadAll(io.LimitReader(resp.Body, 4*1024*1024))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return llmReply{}, fmt.Errorf("%s: HTTP %d", model, resp.StatusCode)
	}
	var parsed struct {
		Choices []struct {
			FinishReason string `json:"finish_reason"`
			Message      struct {
				Content string `json:"content"`
			} `json:"message"`
		} `json:"choices"`
		Usage struct {
			PromptTokens        int `json:"prompt_tokens"`
			CompletionTokens    int `json:"completion_tokens"`
			PromptTokensDetails struct {
				CachedTokens int `json:"cached_tokens"`
			} `json:"prompt_tokens_details"`
			CompletionTokensDetails struct {
				ReasoningTokens int `json:"reasoning_tokens"`
			} `json:"completion_tokens_details"`
		} `json:"usage"`
	}
	if err := json.Unmarshal(respBody, &parsed); err != nil {
		return llmReply{}, fmt.Errorf("%s: плохой JSON ответа: %v", model, err)
	}
	if len(parsed.Choices) == 0 {
		return llmReply{}, fmt.Errorf("%s: пустые choices", model)
	}
	return llmReply{
		Text:             parsed.Choices[0].Message.Content,
		FinishReason:     parsed.Choices[0].FinishReason,
		ReasoningTokens:  parsed.Usage.CompletionTokensDetails.ReasoningTokens,
		PromptTokens:     parsed.Usage.PromptTokens,
		CompletionTokens: parsed.Usage.CompletionTokens,
		CachedTokens:     parsed.Usage.PromptTokensDetails.CachedTokens,
	}, nil
}

// chatCompleteLLMEngineCtx — chat/completions движка годовых прогнозов.
// routerai (по умолчанию) — ai.default.base_url/model + ROUTERAI_API_KEY;
// local — daily.llm.* (Gemma) + LOCAL_LLM_API_KEY. Профили и ключи не смешиваются.
func chatCompleteLLMEngineCtx(ctx context.Context, engine, model, prompt string, maxTokens int, temp float64) (llmReply, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if o := forecastLLMOverrideOf(ctx); o != nil {
		key := strings.TrimSpace(o.Key)
		if key == "" {
			key = localKey()
		}
		if key == "" {
			return llmReply{}, fmt.Errorf("не задан LOCAL_LLM_API_KEY")
		}
		if strings.TrimSpace(o.BaseURL) == "" {
			return llmReply{}, fmt.Errorf("не задан адрес локальной модели в bl_site_defaults (articles.llm.base_url)")
		}
		if strings.TrimSpace(model) == "" {
			return llmReply{}, fmt.Errorf("не задана модель локальной Gemma в bl_site_defaults (articles.llm.model / daily.llm.models)")
		}
		return chatCompleteLLMOpts(ctx, o.BaseURL, key, model, prompt, maxTokens, temp, nil)
	}
	e, ok := llmEngineOf(engine)
	if !ok {
		return llmReply{}, fmt.Errorf("неизвестный движок ИИ: %q", engine)
	}
	var key, baseURL, baseErr, keyErr, modelErr string
	if e == llmEngineLocal {
		key = localKey()
		keyErr = "не задан LOCAL_LLM_API_KEY"
		baseURL, _ = localLLMConfig()
		baseErr = "не задан адрес локальной модели в bl_site_defaults (articles.llm.base_url / daily.llm.base_url)"
		modelErr = "не задана модель локальной Gemma в bl_site_defaults (articles.llm.model / daily.llm.models)"
	} else {
		key = routeraiKey()
		keyErr = "не задан ROUTERAI_API_KEY (или AI_DEFAULT_KEY)"
		baseURL, _ = routeraiLLMConfig()
		baseErr = "не задан адрес RouterAI в bl_site_defaults (ai.default.base_url)"
		modelErr = "не задана модель RouterAI в bl_site_defaults (ai.default.model)"
	}
	if key == "" {
		return llmReply{}, fmt.Errorf("%s", keyErr)
	}
	if strings.TrimSpace(baseURL) == "" {
		return llmReply{}, fmt.Errorf("%s", baseErr)
	}
	if e == llmEngineLocal && !dailyLocalLLMBase(baseURL) {
		// site-cloud отдаёт daily.llm.* с фолбэком на ai.default.*, если
		// daily.llm не задан: не отправляем локальный ключ на RouterAI.
		return llmReply{}, fmt.Errorf("движок local: daily.llm.base_url должен быть локальным или приватным (%s)", baseURL)
	}
	if strings.TrimSpace(model) == "" {
		return llmReply{}, fmt.Errorf("%s", modelErr)
	}
	return chatCompleteLLMOpts(ctx, baseURL, key, model, prompt, maxTokens, temp, nil)
}

func interpretWithPrompt(p map[string]any, prompt string) (string, string, error) {
	return interpretWithPromptLang(p, prompt, "ru")
}

// interpretWithPromptLang — выбор модели с проверкой текста: битый UTF-8,
// U+FFFD, иероглифы и чужой язык не попадают в daily.json. При отбраковке
// та же модель получает повтор с усиленным требованием языка, затем берётся
// следующая модель из цепочки.
func interpretWithPromptLang(p map[string]any, prompt, lang string) (string, string, error) {
	maxTokens := dailyInt(p, "max_tokens", 4000)
	temp := dailyFloat(p, "temperature", 0.7)
	cands := resolveChatModels()
	if len(cands) == 0 {
		return "", "", fmt.Errorf("нет доступных моделей: задайте ai.default.model или daily.llm.models в bl_site_defaults")
	}
	var lastErr error
	for _, model := range cands {
		limit := maxTokens
		q := prompt
		langRetried := false
		for tries := 0; tries < 4; tries++ {
			reply, err := chatCompleteLLMEx(model, q, limit, temp)
			if err != nil {
				lastErr = err
				break
			}
			text := strings.TrimSpace(reply.Text)
			if text == "" {
				lastErr = fmt.Errorf("%s: пустой ответ (finish=%s, reasoning=%d)", model, reply.FinishReason, reply.ReasoningTokens)
				// Reasoning-модель исчерпала лимит на размышления — повторяем
				// с удвоенным max_tokens, иначе день останется без текста.
				if reply.FinishReason != "length" || limit >= dailyLLMMaxTokensCap {
					break
				}
				next := limit * 2
				if next > dailyLLMMaxTokensCap {
					next = dailyLLMMaxTokensCap
				}
				log.Printf("Задачи: %s: пустой ответ (reasoning=%d), повтор с max_tokens=%d", model, reply.ReasoningTokens, next)
				limit = next
				q = prompt
				continue
			}
			if prob := dailyTextProblem(text, lang); prob != "" {
				lastErr = fmt.Errorf("%s: текст отбракован: %s", model, prob)
				log.Printf("Задачи: %s", lastErr)
				// Один повтор той же модели с усиленным требованием языка,
				// затем переходим к следующей модели из цепочки.
				if langRetried {
					break
				}
				langRetried = true
				limit = maxTokens
				q = prompt + dailyLangRetryNote(lang, prob)
				continue
			}
			return text, model, nil
		}
	}
	if lastErr == nil {
		lastErr = fmt.Errorf("все модели недоступны")
	}
	return "", "", lastErr
}

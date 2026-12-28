package main

// daily_text_api.go — детерминированный текст дня для окна дат и всех
// целых часовых поясов (−11…+12), без вызова ИИ.
//
// Зачем: рассылка заранее рисует PNG всего текста дня (число, день недели,
// лунный день/четверть, события, «Время (…)») для каждого пояса и языка.
// Текст дня не зависит от LLM — он собирается из событий календаря, поэтому
// его можно отдать пачкой через GET /api/daily/text?days=15 без расхода
// токенов и без ожидания генерации интерпретаций.

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"
)

const (
	dailyTextDefaultDays = 15
	dailyTextMaxDays     = 31
)

type dailyTextView struct {
	Date   string            `json:"date"`
	Text   string            `json:"text"`
	TextEN string            `json:"text_en"`
	Texts  map[string]string `json:"texts,omitempty"`
}

type dailyTextZone struct {
	Offset int             `json:"offset"`
	Days   []dailyTextView `json:"days"`
}

type dailyTextResponse struct {
	OK    bool            `json:"ok"`
	Days  int             `json:"days"`
	Start string          `json:"start,omitempty"`
	Zones []dailyTextZone `json:"zones"`
}

// dailyTextZoneLoc — пояс для текста дня: Москва (+3) остаётся
// Europe/Moscow (подпись «мск»/«MSK», как в daily.json), остальные —
// фиксированные смещения UTC±N (подпись «UTC+6» и т.п.).
func dailyTextZoneLoc(off int) *time.Location {
	if off == dailyZoneMoscow {
		if loc, err := time.LoadLocation(dailyDefaultTZ); err == nil {
			return loc
		}
	}
	return dailyZoneLoc(off)
}

// dailyTextOffsets — все 24 целых пояса, включая Москву (+3).
func dailyTextOffsets() []int {
	out := make([]int, 0, dailyZoneMaxOffset-dailyZoneMinOffset+1)
	for off := dailyZoneMinOffset; off <= dailyZoneMaxOffset; off++ {
		out = append(out, off)
	}
	return out
}

// buildDailyTexts — текст дня RU/EN для каждого пояса и дня окна.
// start пустой — для каждого пояса окно начинается с его локального
// «сегодня» (now.In(loc)); start=YYYY-MM-DD — одинаковая дата начала для
// всех поясов (удобно для тестов и ручной проверки).
func buildDailyTexts(start string, days int, now time.Time) ([]dailyTextZone, error) {
	if days <= 0 {
		days = dailyTextDefaultDays
	}
	if days > dailyTextMaxDays {
		days = dailyTextMaxDays
	}
	if now.IsZero() {
		now = time.Now()
	}
	var startDate time.Time
	if s := strings.TrimSpace(start); s != "" {
		parsed, err := time.Parse("2006-01-02", s)
		if err != nil {
			return nil, fmt.Errorf("start должна быть датой YYYY-MM-DD")
		}
		startDate = parsed
	}

	type zoneDef struct {
		off   int
		loc   *time.Location
		dates []string
	}
	offsets := dailyTextOffsets()
	zones := make([]zoneDef, 0, len(offsets))
	unionStart, unionEnd := "", ""
	for _, off := range offsets {
		loc := dailyTextZoneLoc(off)
		base := startDate
		if base.IsZero() {
			y, m, d := now.In(loc).Date()
			base = time.Date(y, m, d, 0, 0, 0, 0, loc)
		}
		dates := make([]string, 0, days)
		for i := 0; i < days; i++ {
			dates = append(dates, base.AddDate(0, 0, i).Format("2006-01-02"))
		}
		if unionStart == "" || dates[0] < unionStart {
			unionStart = dates[0]
		}
		if unionEnd == "" || dates[len(dates)-1] > unionEnd {
			unionEnd = dates[len(dates)-1]
		}
		zones = append(zones, zoneDef{off: off, loc: loc, dates: dates})
	}

	// Календарь считаем один раз в UTC на объединённое окно, затем события
	// сдвигаются в пояс каждой зоны — как в processDailyZones.
	first, err := time.Parse("2006-01-02", unionStart)
	if err != nil {
		return nil, err
	}
	last, err := time.Parse("2006-01-02", unionEnd)
	if err != nil {
		return nil, err
	}
	unionDates := make([]string, 0, int(last.Sub(first).Hours()/24)+1)
	for d := first; !d.After(last); d = d.AddDate(0, 0, 1) {
		unionDates = append(unionDates, d.Format("2006-01-02"))
	}
	allUTC, _, err := dailyComputeCalendar(unionDates, time.UTC)
	if err != nil {
		return nil, fmt.Errorf("календарь: %w", err)
	}

	out := make([]dailyTextZone, 0, len(zones))
	for _, z := range zones {
		shifted := shiftCompactEvents(allUTC, time.UTC, z.loc)
		byDay := groupEventsByDay(shifted, z.loc)
		view := dailyTextZone{Offset: z.off, Days: make([]dailyTextView, 0, len(z.dates))}
		for _, date := range z.dates {
			events := byDay[date]
			ctx := dailyContextFor(date, shifted, z.loc)
			texts := make(map[string]string, len(dailyLangs))
			for _, lang := range dailyLangs {
				texts[lang] = dailyTextWithContextLang(date, events, ctx, z.loc, lang)
			}
			view.Days = append(view.Days, dailyTextView{
				Date:   date,
				Text:   texts["ru"],
				TextEN: texts["en"],
				Texts:  texts,
			})
		}
		out = append(out, view)
	}
	return out, nil
}

// handleDailyText — GET /api/daily/text?days=15&start=YYYY-MM-DD.
func handleDailyText(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		writeDailyJSON(w, http.StatusMethodNotAllowed, map[string]any{
			"ok": false, "error": "Method not allowed",
		})
		return
	}
	q := r.URL.Query()
	days := dailyTextDefaultDays
	if s := strings.TrimSpace(q.Get("days")); s != "" {
		n, err := strconv.Atoi(s)
		if err != nil || n < 1 || n > dailyTextMaxDays {
			writeDailyJSON(w, http.StatusBadRequest, map[string]any{
				"ok": false, "error": fmt.Sprintf("days должно быть целым 1…%d", dailyTextMaxDays),
			})
			return
		}
		days = n
	}
	start := strings.TrimSpace(q.Get("start"))
	if start != "" {
		if _, err := time.Parse("2006-01-02", start); err != nil {
			writeDailyJSON(w, http.StatusBadRequest, map[string]any{
				"ok": false, "error": "start должна быть датой YYYY-MM-DD",
			})
			return
		}
	}
	// Кэш на 5 минут: текст детерминирован, ключ зависит от дня/часа при
	// пустом start (окно «сегодня» меняется в полночь поясов).
	ck := fmt.Sprintf("daily-text|%s|%d|%s", start, days, time.Now().UTC().Format("2006-01-02-15"))
	if cached, ok := cache.Get(ck); ok {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "public, max-age=60")
		w.Header().Set("X-Cache", "HIT")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(cached)
		return
	}
	// Тяжёлый CGO-расчёт 24 поясов: тот же семафор, что у /api/daily/sign.
	release, ok := heavy.acquire(w)
	if !ok {
		return
	}
	defer release()
	zones, err := buildDailyTexts(start, days, time.Now())
	if err != nil {
		writeDailyJSON(w, http.StatusInternalServerError, map[string]any{
			"ok": false, "error": err.Error(),
		})
		return
	}
	resp := dailyTextResponse{OK: true, Days: days, Start: start, Zones: zones}
	data, _ := json.Marshal(resp)
	if len(data) > 0 {
		cache.Set(ck, data, 5*time.Minute)
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "public, max-age=60")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(data)
		return
	}
	writeDailyJSON(w, http.StatusOK, resp)
}

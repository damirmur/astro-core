package main

// daily_zone_api.go — ленивая генерация мультизонного прогноза по требованию.
//
// Фоновая задача больше не обязана генерировать все 23 пояса: при
// timezones=on_demand зоны создаются только по запросу главной/рассылки,
// результат кэшируется в html/data/daily/utc_*.json. Повторный запрос того же
// дня/языка отдаётся с диска без вызова ИИ.

import (
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"os"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

const dailyOnDemandFailTTL = 90 * time.Second

var (
	dailyZonePendingMu sync.Mutex
	dailyZonePending   = map[string]bool{}
	dailyZoneFailed    = map[string]time.Time{}
	dailyOnDemandSem   = make(chan struct{}, 3)

	dailyOnDemandLimitMu  sync.Mutex
	dailyOnDemandLimitDay string
	dailyOnDemandLimitN   int
)

// dailyOnDemandAllow — суточный предохранитель от разорения: даже если API
// дёргают все пояса/даты/языки, платных генераций не больше max за UTC-сутки.
func dailyOnDemandAllow(max int) bool {
	if max <= 0 {
		max = 120
	}
	day := time.Now().UTC().Format("2006-01-02")
	dailyOnDemandLimitMu.Lock()
	defer dailyOnDemandLimitMu.Unlock()
	if dailyOnDemandLimitDay != day {
		dailyOnDemandLimitDay = day
		dailyOnDemandLimitN = 0
	}
	if dailyOnDemandLimitN >= max {
		return false
	}
	dailyOnDemandLimitN++
	return true
}

func dailyZoneKey(off int, date, lang string) string {
	return fmt.Sprintf("%d|%s|%s", off, date, lang)
}

// dailyTaskParams — параметры задачи daily_calendar (город, промпты, модели).
func dailyTaskParams() fileTask {
	if tf, err := loadTaskFile(); err == nil {
		for _, t := range tf.Tasks {
			if t.Type == "daily_calendar" && t.Enabled {
				return t
			}
		}
	}
	return fileTask{ID: "daily_calendar_on_demand", Params: map[string]any{}}
}

func dailyZoneHasLang(d dailyDay, lang string) bool {
	dailyDayNormalizeLangs(&d)
	lang = dailyLangOr(lang, "ru")
	return strings.TrimSpace(d.Interpretations[lang]) != ""
}

func dailyZoneFindDay(df *dailyFile, date string) (dailyDay, bool) {
	for _, d := range df.Days {
		if d.Date == date {
			return d, true
		}
	}
	return dailyDay{}, false
}

// dailyZoneWindowDate — on-demand разрешаем вчера/сегодня/завтра пояса:
// главной нужен сегодняшний день, рассылке — сегодняшний; запасные даты
// закрывают переходы через полночь. Так нельзя заказать всё окно 5 дней.
func dailyZoneWindowDate(off int, date string) bool {
	loc := dailyZoneLoc(off)
	today := time.Now().In(loc)
	for _, delta := range []int{-1, 0, 1} {
		if today.AddDate(0, 0, delta).Format("2006-01-02") == date {
			return true
		}
	}
	return false
}

func writeDailyJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	if code == http.StatusOK {
		w.Header().Set("Cache-Control", "public, max-age=60")
	} else {
		w.Header().Set("Cache-Control", "no-store")
	}
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

// handleDailyZone — GET /api/daily?offset=6&date=2026-12-13&lang=ru
// 200 — день уже в кэше, 202 — генерация запущена (повторить через 2 с),
// 503 — недавняя ошибка или пояс вне диапазона.
func handleDailyZone(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	off, err := strconv.Atoi(strings.TrimSpace(q.Get("offset")))
	if err != nil || off < dailyZoneMinOffset || off > dailyZoneMaxOffset || off == dailyZoneMoscow {
		writeDailyJSON(w, http.StatusBadRequest, map[string]any{
			"ok": false, "error": "offset должен быть целым -11…+12, кроме +3",
		})
		return
	}
	lang := strings.ToLower(strings.TrimSpace(q.Get("lang")))
	if lang = dailyNormalizeLang(lang); lang == "" {
		lang = "ru"
	}
	loc := dailyZoneLoc(off)
	date := strings.TrimSpace(q.Get("date"))
	if date == "" {
		date = time.Now().In(loc).Format("2006-01-02")
	}
	if _, err := time.Parse("2006-01-02", date); err != nil {
		writeDailyJSON(w, http.StatusBadRequest, map[string]any{
			"ok": false, "error": "date должна быть датой YYYY-MM-DD",
		})
		return
	}

	path := dailyZonePath(dailyOutPath(), off)
	dailyZoneFileMu.Lock()
	day, ok := dailyZoneFindDay(loadDailyFile(path, dailyDefaultCity), date)
	dailyZoneFileMu.Unlock()
	if ok {
		dailyDayNormalizeLangs(&day)
		// В ответе для запрошенного языка дублируем в легаси-поля; если
		// перевода ещё нет — fallback на ru (требование показа при отсутствии
		// вычитки/перевода), без лишней генерации.
		day.Interpretation = dailyDayInterpretation(day, lang)
		day.Text = dailyDayText(day, lang)
		if lang == "en" {
			day.InterpretationEN = day.Interpretation
			day.TextEN = day.Text
		}
		writeDailyJSON(w, http.StatusOK, map[string]any{"ok": true, "days": []dailyDay{day}})
		return
	}
	if !dailyZoneWindowDate(off, date) {
		writeDailyJSON(w, http.StatusBadRequest, map[string]any{
			"ok": false, "error": "date должна быть вчера/сегодня/завтра в поясе",
		})
		return
	}

	started, genErr := ensureDailyZoneDay(off, date, lang)
	if genErr != nil {
		writeDailyJSON(w, http.StatusServiceUnavailable, map[string]any{
			"ok": false, "error": genErr.Error(), "retry_after": 30,
		})
		return
	}
	if started {
		w.Header().Set("Retry-After", "2")
		writeDailyJSON(w, http.StatusAccepted, map[string]any{
			"ok": false, "status": "pending", "retry_after": 2,
		})
		return
	}
	writeDailyJSON(w, http.StatusServiceUnavailable, map[string]any{
		"ok": false, "error": "генерация не запущена",
	})
}

// ensureDailyZoneDay — singleflight: один ключ (пояс|дата|язык) генерируется
// один раз. Повторный запрос видит pending и не плодит вызовы ИИ.
func ensureDailyZoneDay(off int, date, lang string) (bool, error) {
	key := dailyZoneKey(off, date, lang)
	dailyZonePendingMu.Lock()
	if dailyZonePending[key] {
		dailyZonePendingMu.Unlock()
		return true, nil
	}
	if failedAt, ok := dailyZoneFailed[key]; ok && time.Since(failedAt) < dailyOnDemandFailTTL {
		dailyZonePendingMu.Unlock()
		return false, fmt.Errorf("недавняя ошибка генерации, повтор через %s", dailyOnDemandFailTTL)
	}
	dailyZonePendingMu.Unlock()
	maxGen := dailyInt(dailyTaskParams().Params, "on_demand_max", 120)
	dailyZonePendingMu.Lock()
	if dailyZonePending[key] {
		dailyZonePendingMu.Unlock()
		return true, nil
	}
	if !dailyOnDemandAllow(maxGen) {
		dailyZonePendingMu.Unlock()
		return false, fmt.Errorf("суточный лимит генераций исчерпан")
	}
	dailyZonePending[key] = true
	dailyZonePendingMu.Unlock()

	go func() {
		defer func() {
			if r := recover(); r != nil {
				log.Printf("Задачи: зона %s, день %s, %s: паника: %v", dailyZoneFileName(off), date, lang, r)
				dailyZonePendingMu.Lock()
				dailyZoneFailed[key] = time.Now()
				dailyZonePendingMu.Unlock()
			}
			dailyZonePendingMu.Lock()
			delete(dailyZonePending, key)
			dailyZonePendingMu.Unlock()
		}()
		dailyOnDemandSem <- struct{}{}
		defer func() { <-dailyOnDemandSem }()
		if err := generateDailyZoneDay(off, date, lang); err != nil {
			log.Printf("Задачи: зона %s, день %s, %s: генерация по требованию не удалась: %v",
				dailyZoneFileName(off), date, lang, err)
			dailyZonePendingMu.Lock()
			dailyZoneFailed[key] = time.Now()
			dailyZonePendingMu.Unlock()
			return
		}
		dailyZonePendingMu.Lock()
		delete(dailyZoneFailed, key)
		dailyZonePendingMu.Unlock()
		log.Printf("Задачи: зона %s, день %s, %s: сгенерировано по требованию",
			dailyZoneFileName(off), date, lang)
	}()
	return true, nil
}

// generateDailyZoneDay — один день одного пояса: календарь, детерминированный
// текст, контекст и один вызов ИИ (только запрошенный язык).
func generateDailyZoneDay(off int, date, lang string) error {
	loc := dailyZoneLoc(off)
	all, byDay, err := dailyComputeCalendar([]string{date}, loc)
	if err != nil {
		return err
	}
	t := dailyTaskParams()
	city := dailyStr(t.Params, "city", dailyDefaultCity)
	withContext := dailyBool(t.Params, "context_prev", true)
	outPath := dailyOutPath()
	path := dailyZonePath(outPath, off)

	dailyZoneFileMu.Lock()
	old, ok := dailyZoneFindDay(loadDailyFile(path, city), date)
	dailyZoneFileMu.Unlock()
	dd := dailyDay{}
	if ok {
		dd = old
	}
	dailyDayNormalizeLangs(&dd)
	implementDailyDay(&dd, date, byDay[date], all, loc, withContext)
	lang = dailyLangOr(lang, "ru")
	if lang == "ru" {
		text, model, err := interpretDay(t, date, byDay[date], dd.Context, loc)
		if err != nil {
			return err
		}
		dd.Interpretations["ru"] = text
		dd.InterpretationState["ru"] = dailyStateGemma
		dd.Interpretation = text
		dd.Model = model
	} else {
		if strings.TrimSpace(dd.Interpretations["ru"]) == "" {
			text, model, err := interpretDay(t, date, byDay[date], dd.Context, loc)
			if err != nil {
				return err
			}
			dd.Interpretations["ru"] = text
			dd.InterpretationState["ru"] = dailyStateGemma
			dd.Interpretation = text
			dd.Model = model
		}
		text, err := dailyGoogleTranslate(dd.Interpretations["ru"], lang)
		if err != nil {
			return err
		}
		dd.Interpretations[lang] = text
		dd.InterpretationState[lang] = dailyStateDraft
		if lang == "en" {
			dd.InterpretationEN = text
		}
	}
	dd.FetchedAt = time.Now().UTC().Format(time.RFC3339)

	dailyZoneFileMu.Lock()
	defer dailyZoneFileMu.Unlock()
	df := loadDailyFile(path, city)
	// Пока шёл ИИ, мог сгенерироваться второй язык или более свежий день
	// фоновой мультизонкой — сливаем по дню, не теряя ни то, ни другое.
	if cur, ok := dailyZoneFindDay(df, date); ok {
		dd = dailyMergeDay(cur, dd)
	}
	replaced := false
	for i := range df.Days {
		if df.Days[i].Date == date {
			df.Days[i] = dd
			replaced = true
			break
		}
	}
	if !replaced {
		df.Days = append(df.Days, dd)
	}
	past := dailyInt(t.Params, "past_days", dailyPastDays)
	future := dailyInt(t.Params, "future_days", dailyFutureDays)
	want := dailyWindowDays(time.Now(), loc, past, future)
	wantSet := make(map[string]bool, len(want)+1)
	for _, d := range want {
		wantSet[d] = true
	}
	if !wantSet[date] {
		want = append(want, date)
		wantSet[date] = true
	}
	kept := df.Days[:0]
	for _, d := range df.Days {
		if wantSet[d.Date] {
			kept = append(kept, d)
		}
	}
	df.Days = kept
	sort.Slice(df.Days, func(i, j int) bool { return df.Days[i].Date < df.Days[j].Date })
	df.UpdatedAt = time.Now().UTC().Format(time.RFC3339)
	df.City = city
	df.TZ = loc.String()
	df.UTCOffset = float64(off)
	saveDailyFile(path, df)
	return nil
}

// dailyFetchedAfter — запись gen свежее cur по fetched_at (RFC3339).
func dailyFetchedAfter(gen, cur string) bool {
	gen, cur = strings.TrimSpace(gen), strings.TrimSpace(cur)
	if gen == "" {
		return false
	}
	if cur == "" {
		return true
	}
	tg, eg := time.Parse(time.RFC3339, gen)
	tc, ec := time.Parse(time.RFC3339, cur)
	if eg == nil && ec == nil {
		return tg.After(tc)
	}
	return gen > cur
}

// dailyMergeDay объединяет две записи дня одного пояса: база — более свежая
// по fetched_at, пустые поля (второй язык, текст, события) добираются из
// другой. Нужно, чтобы фоновая мультизонка и ленивая генерация по запросу
// не затирали результаты друг друга.
func dailyMergeDay(cur, gen dailyDay) dailyDay {
	dailyDayNormalizeLangs(&cur)
	dailyDayNormalizeLangs(&gen)
	base, other := cur, gen
	if dailyFetchedAfter(gen.FetchedAt, cur.FetchedAt) {
		base, other = gen, cur
	}
	if base.Interpretations == nil {
		base.Interpretations = map[string]string{}
	}
	if base.InterpretationState == nil {
		base.InterpretationState = map[string]string{}
	}
	if base.Texts == nil {
		base.Texts = map[string]string{}
	}
	for k, v := range other.Interpretations {
		if strings.TrimSpace(base.Interpretations[k]) == "" && strings.TrimSpace(v) != "" {
			base.Interpretations[k] = v
			if st := other.InterpretationState[k]; st != "" {
				base.InterpretationState[k] = st
			}
		}
	}
	for k, v := range other.Texts {
		if strings.TrimSpace(base.Texts[k]) == "" && strings.TrimSpace(v) != "" {
			base.Texts[k] = v
		}
	}
	for k, st := range other.InterpretationState {
		if base.InterpretationState[k] == "" && st != "" && strings.TrimSpace(base.Interpretations[k]) != "" {
			base.InterpretationState[k] = st
		}
	}
	if strings.TrimSpace(base.Interpretation) == "" {
		base.Interpretation = base.Interpretations["ru"]
		if base.Model == "" {
			base.Model = other.Model
		}
	}
	if strings.TrimSpace(base.InterpretationEN) == "" {
		base.InterpretationEN = base.Interpretations["en"]
	}
	if strings.TrimSpace(base.Text) == "" {
		base.Text = base.Texts["ru"]
	}
	if strings.TrimSpace(base.TextEN) == "" {
		base.TextEN = base.Texts["en"]
	}
	if len(base.Events) == 0 && len(other.Events) > 0 {
		base.Events = other.Events
	}
	if len(base.Context) == 0 && len(other.Context) > 0 {
		base.Context = other.Context
	}
	if len(base.Transits) == 0 && len(other.Transits) > 0 {
		base.Transits = other.Transits
	}
	return base
}

// pruneDailyZoneFiles — при выключенной фоновой мультизонке чистит старые дни
// в уже существующих файлах, чтобы они не росли бесконечно.
func pruneDailyZoneFiles(outPath string, now time.Time, past, future int) {
	for _, off := range dailyZoneOffsets() {
		path := dailyZonePath(outPath, off)
		if _, err := os.Stat(path); err != nil {
			continue
		}
		dailyZoneFileMu.Lock()
		df := loadDailyFile(path, dailyDefaultCity)
		want := dailyWindowDays(now, dailyZoneLoc(off), past, future)
		wantSet := make(map[string]bool, len(want))
		for _, d := range want {
			wantSet[d] = true
		}
		kept := df.Days[:0]
		for _, d := range df.Days {
			if wantSet[d.Date] {
				kept = append(kept, d)
			}
		}
		changed := len(kept) != len(df.Days)
		df.Days = kept
		if changed {
			df.UpdatedAt = now.UTC().Format(time.RFC3339)
			saveDailyFile(path, df)
		}
		dailyZoneFileMu.Unlock()
	}
}

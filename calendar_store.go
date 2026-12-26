package main

// calendar_store.go — годовое хранилище событий календаря.
//
// Календарь считается тяжело: месяц ~0,7 с, год ~2,6 с CPU. Набор событий
// от города не зависит (loc в pkg/astro/calendar.go используется только для
// форматирования дат), поэтому храним сырые события в UTC по годам и на
// чтении фильтруем по диапазону, применяем фильтры и форматируем в поясе
// запроса. Один файл обслуживает все города.
//
// Файл: html/data/calendar/<year>.json (gitignored), атомарная запись.
// Заполнение: при старте и раз в сутки — текущий и следующий год; 1 января
// следующий год появляется сам. Остальные годы считаются по запросу (fallback).
//
// ВАЖНО: calendarStoreVersion менять при правках pkg/astro/calendar*.go или
// обновлении Swiss Ephemeris — иначе старые минуты событий останутся в файлах.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/damirmur/swisseph_build/pkg/astro"
)

// v2: добавлены солнечные и лунные затмения (eclS/eclL).
const calendarStoreVersion = "calendar/v2;se=2.10.03"

var errCalendarBusy = errors.New("calendar store: расчёт занят")

// calendarYearFile — один год сырых событий в UTC.
type calendarYearFile struct {
	Year       int                   `json:"year"`
	Version    string                `json:"version"`
	ComputedAt string                `json:"computed_at"`
	From       string                `json:"from"` // UTC, YYYY-MM-DDTHH:MM
	To         string                `json:"to"`
	Events     []astro.CalendarEvent `json:"events"`
}

func calendarStoreDir() string {
	if v := strings.TrimSpace(os.Getenv("CALENDAR_STORE_DIR")); v != "" {
		return v
	}
	return filepath.Join("html", "data", "calendar")
}

func calendarYearPath(year int) string {
	return filepath.Join(calendarStoreDir(), fmt.Sprintf("%d.json", year))
}

// loadCalendarYear читает год; ошибка — файла нет или версия устарела.
func loadCalendarYear(year int) (*calendarYearFile, error) {
	data, err := os.ReadFile(calendarYearPath(year))
	if err != nil {
		return nil, err
	}
	var f calendarYearFile
	if err := json.Unmarshal(data, &f); err != nil {
		return nil, fmt.Errorf("календарь %d: битый JSON: %w", year, err)
	}
	if f.Year != year {
		return nil, fmt.Errorf("календарь %d: внутри год %d", year, f.Year)
	}
	if f.Version != calendarStoreVersion {
		return nil, fmt.Errorf("календарь %d: версия %q, нужна %q", year, f.Version, calendarStoreVersion)
	}
	if len(f.Events) == 0 {
		return nil, fmt.Errorf("календарь %d: пустой набор", year)
	}
	return &f, nil
}

// saveCalendarYear пишет атомарно: tmp + rename, чтобы читатель не увидел
// половину файла.
func saveCalendarYear(f *calendarYearFile) error {
	dir := calendarStoreDir()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	data, err := json.Marshal(f)
	if err != nil {
		return err
	}
	final := calendarYearPath(f.Year)
	tmp := final + ".tmp"
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		return err
	}
	if err := os.Rename(tmp, final); err != nil {
		return err
	}
	return updateCalendarIndex()
}

// calendarIndex — маленький манифест для клиента: какие годы уже посчитаны.
// Лежит рядом (html/data/calendar/index.json), отдаётся статикой; клиент по нему
// решает: год есть — API (быстро из файла), нет — считаем в браузере.
type calendarIndex struct {
	Version   string `json:"version"`
	Years     []int  `json:"years"`
	UpdatedAt string `json:"updated_at"`
}

func updateCalendarIndex() error {
	dir := calendarStoreDir()
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	years := make([]int, 0, len(entries))
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || name == "index.json" || !strings.HasSuffix(name, ".json") {
			continue
		}
		y, err := strconv.Atoi(strings.TrimSuffix(name, ".json"))
		if err == nil {
			years = append(years, y)
		}
	}
	sort.Ints(years)
	idx := calendarIndex{
		Version:   calendarStoreVersion,
		Years:     years,
		UpdatedAt: time.Now().UTC().Format(time.RFC3339),
	}
	data, err := json.Marshal(idx)
	if err != nil {
		return err
	}
	final := filepath.Join(dir, "index.json")
	tmp := final + ".tmp"
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, final)
}

// computeCalendarYear считает весь год в UTC (те же границы, что у запроса
// month=0: Jan 1 −24 ч … Dec 31 23:59 +24 ч).
func computeCalendarYear(ctx context.Context, year int) (*calendarYearFile, error) {
	tStart := time.Date(year, 1, 1, 0, 0, 0, 0, time.UTC)
	tEnd := time.Date(year, 12, 31, 23, 59, 0, 0, time.UTC)
	calcStart := tStart.Add(-24 * time.Hour)
	calcEnd := tEnd.Add(24 * time.Hour)

	calc := astro.NewCalculator(GetEphePath())
	defer calc.Close()
	res, err := calc.ComputeCalendar(ctx, calcStart, calcEnd, time.UTC)
	if err != nil {
		return nil, err
	}
	return &calendarYearFile{
		Year:       year,
		Version:    calendarStoreVersion,
		ComputedAt: time.Now().UTC().Format(time.RFC3339),
		From:       calcStart.Format("2006-01-02T15:04"),
		To:         calcEnd.Format("2006-01-02T15:04"),
		Events:     res.Events,
	}, nil
}

// ensureCalendarYear проверяет файл и при необходимости пересчитывает.
// Тяжёлый слот берём без ожидания: фоновый предрасчёт не должен выбивать
// 503 у живых запросов, лучше повторим позже.
func ensureCalendarYear(ctx context.Context, year int) error {
	if _, err := loadCalendarYear(year); err == nil {
		return nil
	}
	release, ok := heavy.tryAcquire()
	if !ok {
		return errCalendarBusy
	}
	defer release()

	f, err := computeCalendarYear(ctx, year)
	if err != nil {
		return err
	}
	if err := saveCalendarYear(f); err != nil {
		return err
	}
	log.Printf("calendar store: %d — %d событий, %.1f КБ", year, len(f.Events), fileSizeKB(calendarYearPath(year)))
	return nil
}

func fileSizeKB(path string) float64 {
	if st, err := os.Stat(path); err == nil {
		return float64(st.Size()) / 1024
	}
	return 0
}

// Фоновое достраивание года после месячного fallback.
//
// Месяц для года вне хранилища считается на месте (~130 мс), но каждый
// следующий месяц того же года — снова расчёт. Год целиком стоит ~2,6 с CPU
// один раз и 190 КБ на диске, после чего все месяцы отдаются из файла за ~11 мс.
// Поэтому после первого же fallback-месяца год достраивается в фоне.
//
// Ограничения, чтобы фон не съел живой трафик:
//   - один год строится не более одного раза одновременно (карта warming);
//   - старт отложен на warmCalendarDelay, чтобы пик запросов прошёл раньше;
//   - слот тяжёлого расчёта берётся без ожидания (tryAcquire), при занятости —
//     несколько повторов, затем сдаёмся до следующего запроса.
var (
	calendarWarmMu sync.Mutex
	calendarWarm   = map[int]bool{}
	// Один фоновый год за раз: даже два слота гейта не должны занимать
	// фоновые расчёты, иначе живые period/natal-period получат 503.
	calendarWarmOne = make(chan struct{}, 1)
)

const (
	warmCalendarDelay   = 3 * time.Second
	warmCalendarTries   = 5
	warmCalendarRetry   = 2 * time.Second
	warmCalendarTimeout = 3 * time.Minute
)

// warmCalendarYearInBackground ставит год в очередь на фоновый расчёт.
// Повторные вызовы для того же года игнорируются.
func warmCalendarYearInBackground(year int) {
	calendarWarmMu.Lock()
	if calendarWarm[year] {
		calendarWarmMu.Unlock()
		return
	}
	calendarWarm[year] = true
	calendarWarmMu.Unlock()

	go func() {
		defer func() {
			calendarWarmMu.Lock()
			delete(calendarWarm, year)
			calendarWarmMu.Unlock()
		}()

		time.Sleep(warmCalendarDelay)
		if _, err := loadCalendarYear(year); err == nil {
			return // успели посчитать (например, параллельный запрос)
		}
		// Другой год уже строится — не занимаем очередь, повторим на следующем
		// запросе к этому году.
		select {
		case calendarWarmOne <- struct{}{}:
		default:
			return
		}
		defer func() { <-calendarWarmOne }()
		// Таймаут: зависший расчёт не должен навсегда занять семафор и слот
		// гейта — иначе фоновое достраивание выключится до перезапуска.
		ctx, cancel := context.WithTimeout(context.Background(), warmCalendarTimeout)
		defer cancel()
		for attempt := 0; attempt < warmCalendarTries; attempt++ {
			err := ensureCalendarYear(ctx, year)
			if err == nil {
				return
			}
			if !errors.Is(err, errCalendarBusy) {
				log.Printf("calendar store: фон %d: %v", year, err)
				return
			}
			time.Sleep(warmCalendarRetry)
		}
		log.Printf("calendar store: фон %d: расчётник занят, отложено", year)
	}()
}

// startCalendarStore — фон: при старте и раз в сутки держим текущий и
// следующий год. Если слот занят, повторяем через 10 минут.
func startCalendarStore() {
	go func() {
		indexErr := ""
		if err := updateCalendarIndex(); err != nil {
			log.Printf("calendar store: index: %v", err)
			indexErr = fmt.Sprintf("индекс: %v", err)
		}
		for {
			now := time.Now()
			busy := false
			errMsg := indexErr
			for _, year := range []int{now.Year(), now.Year() + 1} {
				err := ensureCalendarYear(context.Background(), year)
				switch {
				case err == nil:
				case errors.Is(err, errCalendarBusy):
					busy = true
				default:
					log.Printf("calendar store: %d: %v", year, err)
					if errMsg == "" {
						errMsg = fmt.Sprintf("%d: %v", year, err)
					}
				}
			}
			msg := "календарь обновлён"
			switch {
			case errMsg != "":
				msg = errMsg
			case busy:
				msg = "расчётник занят, повтор через 10 мин"
			}
			timerReport("calendar_store", errMsg == "", msg)
			if busy {
				time.Sleep(10 * time.Minute)
			} else {
				time.Sleep(24 * time.Hour)
			}
		}
	}()
}

// yearsBetween — годы, которые покрывает диапазон (для окна на стыке лет).
func yearsBetween(from, to time.Time) []int {
	y1, y2 := from.UTC().Year(), to.UTC().Year()
	if y2 < y1 {
		y1, y2 = y2, y1
	}
	out := make([]int, 0, y2-y1+1)
	for y := y1; y <= y2; y++ {
		out = append(out, y)
	}
	return out
}

// calendarEventsForRange достаёт события за диапазон [from, to] из годовых
// файлов. Ошибка — хотя бы одного года нет или версия устарела (тогда
// вызывающий считает на месте).
func calendarEventsForRange(years []int, from, to time.Time) ([]astro.CalendarEvent, error) {
	from, to = from.UTC(), to.UTC()
	var out []astro.CalendarEvent
	seen := make(map[string]bool)
	for _, year := range years {
		f, err := loadCalendarYear(year)
		if err != nil {
			return nil, err
		}
		for _, e := range f.Events {
			t, err := time.ParseInLocation("2006-01-02T15:04", e.Date, time.UTC)
			if err != nil {
				continue
			}
			if t.Before(from) || t.After(to) {
				continue
			}
			key := calendarEventKey(e)
			if seen[key] {
				continue
			}
			seen[key] = true
			out = append(out, e)
		}
	}
	return out, nil
}

func calendarEventKey(e astro.CalendarEvent) string {
	return strings.Join([]string{
		e.Date, e.Type, strings.Join(e.Planets, ","), e.Aspect,
		fmt.Sprint(e.Degrees), fmt.Sprint(e.Sign), e.ChangeSign, e.VoidEnd,
	}, "|")
}

// formatCalendarEvents переводит UTC-строки в пояс запроса. Даты в файле
// с точностью до минуты — как их и отдаёт API.
func formatCalendarEvents(events []astro.CalendarEvent, loc *time.Location) {
	for i := range events {
		events[i].Date = formatStoreTime(events[i].Date, loc)
		events[i].ChangeSign = formatStoreTime(events[i].ChangeSign, loc)
		events[i].VoidEnd = formatStoreTime(events[i].VoidEnd, loc)
	}
}

func formatStoreTime(s string, loc *time.Location) string {
	if s == "" {
		return s
	}
	if loc == nil {
		loc = time.UTC
	}
	t, err := time.ParseInLocation("2006-01-02T15:04", s, time.UTC)
	if err != nil {
		return s
	}
	return t.In(loc).Format("2006-01-02T15:04")
}

package main

// horoscope_api.go — внутренний API дневных гороскопов по знакам для
// site-cloud (SSR-страницы /horoscope/{sign}/{today|tomorrow|yesterday}/).
//
// GET /api/v1/horoscope/daily?sign=scorpio&date=2026-12-29&lang=ru
//
// Возвращает сохранённый текст (если готов) и детерминированные факты дня.
// Если расчётчик занят живым запросом, факты не считаются (facts=null), но
// страница всё равно получает text/ready — шаблон покажет то, что есть.

import (
	"net/http"
	"strings"
	"time"
)

func handleHoroscopeDaily(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		writeDailyJSON(w, http.StatusMethodNotAllowed, map[string]any{
			"ok": false, "error": "Method not allowed",
		})
		return
	}
	q := r.URL.Query()
	d, ok := horoscopeSignBySlug(q.Get("sign"))
	if !ok {
		writeDailyJSON(w, http.StatusBadRequest, map[string]any{
			"ok": false, "error": "sign должен быть слюгом знака (например, scorpio) или числом 0–11",
		})
		return
	}
	lang := horoscopeSupportedLang(q.Get("lang"))
	if lang == "" {
		writeDailyJSON(w, http.StatusBadRequest, map[string]any{
			"ok": false, "error": "lang: неподдерживаемый язык",
		})
		return
	}
	loc := dailySignLoc(dailyZoneMoscow)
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

	resp := horoscopeDailyResponse{
		OK:       true,
		Date:     date,
		Sign:     d.Idx,
		Slug:     d.Slug,
		SignName: horoscopeSignName(d, lang),
		Lang:     lang,
		TZ:       dailyDefaultTZ,
	}
	if f, ok := horoscopeReadFile(date, lang, d); ok {
		sec := f.Sections
		resp.Ready = true
		resp.State = f.State
		resp.Model = f.Model
		resp.GeneratedAt = f.GeneratedAt
		resp.Sections = &sec
	}
	if day, err := horoscopeComputeDay(date, d); err == nil {
		facts := horoscopeFactsFromDay(day)
		resp.Facts = &facts
	}
	writeDailyJSON(w, http.StatusOK, resp)
}

// handleHoroscopeReady — список знаков, для которых дневной прогноз на дату
// уже готов (для sitemap site-cloud). Только чтение файлов, без CGO.
//
// GET /api/v1/horoscope/ready?date=2026-12-29&lang=ru
func handleHoroscopeReady(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		writeDailyJSON(w, http.StatusMethodNotAllowed, map[string]any{"ok": false, "error": "Method not allowed"})
		return
	}
	q := r.URL.Query()
	lang := horoscopeSupportedLang(q.Get("lang"))
	if lang == "" {
		writeDailyJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "lang: неподдерживаемый язык"})
		return
	}
	// period=week — готовность недельных прогнозов (week=понедельник или
	// текущая неделя по Москве); без него — дневные, как раньше.
	if strings.EqualFold(strings.TrimSpace(q.Get("period")), "week") || strings.TrimSpace(q.Get("week")) != "" {
		week := strings.TrimSpace(q.Get("week"))
		if week == "" {
			week = horoscopeWeekStartString(time.Now())
		}
		start, ok := horoscopeParseWeekStart(week)
		if !ok {
			writeDailyJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "week должна быть датой понедельника YYYY-MM-DD"})
			return
		}
		weekStart := start.Format("2006-01-02")
		signs := make([]string, 0, len(horoscopeSigns))
		for _, d := range horoscopeSigns {
			f, ok := horoscopeWeeklyRead(weekStart, lang, d)
			if !ok {
				continue
			}
			if lang != "ru" && f.State != horoscopeStatePolish {
				continue
			}
			signs = append(signs, d.Slug)
		}
		writeDailyJSON(w, http.StatusOK, map[string]any{
			"ok": true, "period": "week", "week_start": weekStart,
			"week_end": horoscopeWeekEndString(start), "lang": lang, "signs": signs,
		})
		return
	}
	loc := dailySignLoc(dailyZoneMoscow)
	date := strings.TrimSpace(q.Get("date"))
	if date == "" {
		date = time.Now().In(loc).Format("2006-01-02")
	}
	if _, err := time.Parse("2006-01-02", date); err != nil {
		writeDailyJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "date должна быть датой YYYY-MM-DD"})
		return
	}
	signs := make([]string, 0, len(horoscopeSigns))
	for _, d := range horoscopeSigns {
		f, ok := horoscopeReadFile(date, lang, d)
		if !ok {
			continue
		}
		// В sitemap попадают только индексируемые страницы: для не-RU это
		// вычитанный Gemma текст, а не сырой Google-черновик.
		if lang != "ru" && f.State != horoscopeStatePolish {
			continue
		}
		signs = append(signs, d.Slug)
	}
	writeDailyJSON(w, http.StatusOK, map[string]any{
		"ok": true, "date": date, "lang": lang, "signs": signs,
	})
}

package main

// horoscope_weekly_api.go — внутренний API недельных гороскопов для
// site-cloud.
//
// GET /api/v1/horoscope/weekly?sign=scorpio&week=2026-12-28&lang=ru
//
// week — понедельник недели (YYYY-MM-DD); пусто — текущая неделя по Москве.

import (
	"net/http"
	"strings"
	"time"
)

type horoscopeWeeklyResponse struct {
	OK          bool               `json:"ok"`
	WeekStart   string             `json:"week_start"`
	WeekEnd     string             `json:"week_end"`
	Sign        int                `json:"sign"`
	Slug        string             `json:"slug"`
	SignName    string             `json:"sign_name"`
	Lang        string             `json:"lang"`
	TZ          string             `json:"tz"`
	Ready       bool               `json:"ready"`
	State       string             `json:"state,omitempty"`
	Model       string             `json:"model,omitempty"`
	GeneratedAt string             `json:"generated_at,omitempty"`
	Sections    *horoscopeSections `json:"sections,omitempty"`
}

func handleHoroscopeWeekly(w http.ResponseWriter, r *http.Request) {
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
	week := strings.TrimSpace(q.Get("week"))
	if week == "" {
		week = horoscopeWeekStartString(time.Now())
	}
	start, ok := horoscopeParseWeekStart(week)
	if !ok {
		writeDailyJSON(w, http.StatusBadRequest, map[string]any{
			"ok": false, "error": "week должна быть датой понедельника YYYY-MM-DD",
		})
		return
	}
	weekStart := start.Format("2006-01-02")
	resp := horoscopeWeeklyResponse{
		OK:        true,
		WeekStart: weekStart,
		WeekEnd:   horoscopeWeekEndString(start),
		Sign:      d.Idx,
		Slug:      d.Slug,
		SignName:  horoscopeSignName(d, lang),
		Lang:      lang,
		TZ:        dailyDefaultTZ,
	}
	if f, ok := horoscopeWeeklyRead(weekStart, lang, d); ok {
		sec := f.Sections
		resp.Ready = true
		resp.State = f.State
		resp.Model = f.Model
		resp.GeneratedAt = f.GeneratedAt
		resp.Sections = &sec
	}
	writeDailyJSON(w, http.StatusOK, resp)
}

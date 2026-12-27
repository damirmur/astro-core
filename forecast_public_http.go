package main

// forecast_public_http.go — публичные тексты годового прогноза по запросу:
// статус варианта, список готовых вариантов, чтение файла и запуск полной
// генерации (169 RU-юнитов + EN-перевод). Доступ — только внутренний
// (site-cloud по loopback), как и остальные /api/v1/* под apiGuard.

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/damirmur/swisseph_build/pkg/astro"
)

var forecastPublicTextsRe = regexp.MustCompile(`^texts\.(?:([a-z0-9_]+)\.([a-z0-9_]+)\.)?(ru|en)\.json$`)

var forecastPublicGenMu sync.Map // key -> struct{}{}

type forecastPublicStatus struct {
	OK      bool   `json:"ok"`
	Exists  bool   `json:"exists"`
	Running bool   `json:"running"`
	Stage   string `json:"stage,omitempty"`
	Done    int    `json:"done"`
	Total   int    `json:"total"`
	Year    int    `json:"year"`
	Style   string `json:"style"`
	School  string `json:"school"`
	Lang    string `json:"lang,omitempty"`
}

func forecastParseYearParam(r *http.Request) (int, error) {
	y := time.Now().Year()
	if raw := strings.TrimSpace(r.URL.Query().Get("year")); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 2020 || n > 2100 {
			return 0, fmt.Errorf("некорректный год: %q", raw)
		}
		y = n
	}
	return y, nil
}

func handleForecastPublicStatus(w http.ResponseWriter, r *http.Request) {
	year, err := forecastParseYearParam(r)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	q := r.URL.Query()
	variant := forecastNormalizeVariant(q.Get("style"), q.Get("school"))
	lang := strings.ToLower(strings.TrimSpace(q.Get("lang")))
	if lang != "en" {
		lang = "ru"
	}
	key := forecastPublicKey(year, variant)
	if pv, ok := forecastRunningJobs.Load(key); ok {
		p := pv.(*forecastProgress)
		stage, done, total := p.snapshot()
		forecastHTTPJSON(w, http.StatusOK, forecastPublicStatus{
			OK: true, Exists: false, Running: true, Stage: stage, Done: done, Total: total,
			Year: year, Style: variant.Style, School: variant.School, Lang: lang,
		})
		return
	}
	existsRU := forecastFileHasCompleteVariant(year, "ru", variant)
	existsEN := forecastFileHasCompleteVariant(year, "en", variant)
	forecastHTTPJSON(w, http.StatusOK, forecastPublicStatus{
		OK: true, Exists: existsRU && existsEN, Running: false,
		Year: year, Style: variant.Style, School: variant.School, Lang: lang,
	})
}

type forecastPublicListEntry struct {
	Style    string   `json:"style"`
	School   string   `json:"school"`
	Langs    []string `json:"langs"`
	Complete bool     `json:"complete"`
}

func handleForecastPublicList(w http.ResponseWriter, r *http.Request) {
	year, err := forecastParseYearParam(r)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	dir := forecastYearDir(year)
	entries, _ := os.ReadDir(dir)
	type acc struct {
		langs map[string]bool
	}
	byKey := map[string]*acc{}
	order := []string{}
	for _, ent := range entries {
		if ent.IsDir() {
			continue
		}
		m := forecastPublicTextsRe.FindStringSubmatch(ent.Name())
		if m == nil {
			continue
		}
		style, school := m[1], m[2]
		if style == "" {
			style, school = "astro", "free"
		}
		v := forecastNormalizeVariant(style, school)
		key := v.Style + "/" + v.School
		a := byKey[key]
		if a == nil {
			a = &acc{langs: map[string]bool{}}
			byKey[key] = a
			order = append(order, key)
		}
		a.langs[m[3]] = true
	}
	sort.Strings(order)
	out := make([]forecastPublicListEntry, 0, len(order))
	for _, key := range order {
		v := ForecastVariant{Style: strings.Split(key, "/")[0], School: strings.Split(key, "/")[1]}
		langs := make([]string, 0, 2)
		if byKey[key].langs["ru"] {
			langs = append(langs, "ru")
		}
		if byKey[key].langs["en"] {
			langs = append(langs, "en")
		}
		out = append(out, forecastPublicListEntry{
			Style: v.Style, School: v.School, Langs: langs,
			Complete: forecastFileHasCompleteVariant(year, "ru", v) && forecastFileHasCompleteVariant(year, "en", v),
		})
	}
	forecastHTTPJSON(w, http.StatusOK, map[string]any{"ok": true, "year": year, "variants": out})
}

func handleForecastPublicTexts(w http.ResponseWriter, r *http.Request) {
	year, err := forecastParseYearParam(r)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	q := r.URL.Query()
	variant := forecastNormalizeVariant(q.Get("style"), q.Get("school"))
	lang := strings.ToLower(strings.TrimSpace(q.Get("lang")))
	if lang != "en" {
		lang = "ru"
	}
	path := forecastTextsPathVariant(year, lang, variant)
	data, err := os.ReadFile(path)
	if err != nil {
		writeJSONError(w, http.StatusNotFound, "тексты варианта не найдены")
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(data)
}

type forecastPublicGenerateReq struct {
	Year    int    `json:"year"`
	Style   string `json:"style"`
	School  string `json:"school"`
	Persona string `json:"persona"`
}

func forecastReadPublicGenReq(r *http.Request) forecastPublicGenerateReq {
	var req forecastPublicGenerateReq
	if r.Method == http.MethodPost {
		body, _ := io.ReadAll(io.LimitReader(r.Body, 64*1024))
		if len(strings.TrimSpace(string(body))) > 0 {
			_ = json.Unmarshal(body, &req)
		}
	}
	q := r.URL.Query()
	if req.Year == 0 {
		if n, err := strconv.Atoi(strings.TrimSpace(q.Get("year"))); err == nil {
			req.Year = n
		}
	}
	if req.Style == "" {
		req.Style = q.Get("style")
	}
	if req.School == "" {
		req.School = q.Get("school")
	}
	if req.Persona == "" {
		req.Persona = q.Get("persona")
	}
	return req
}

// handleForecastPublicGenerate — догенерирует недостающие юниты варианта
// (весь год: 169 RU-юнитов и EN-перевод) и возвращает расход токенов.
func handleForecastPublicGenerate(w http.ResponseWriter, r *http.Request) {
	if rc := http.NewResponseController(w); rc != nil {
		_ = rc.SetWriteDeadline(time.Now().Add(2 * time.Hour))
	}
	req := forecastReadPublicGenReq(r)
	year := req.Year
	if year < 2020 || year > 2100 {
		year = time.Now().Year()
	}
	variant := forecastNormalizeVariant(req.Style, req.School)
	key := forecastPublicKey(year, variant)
	if _, busy := forecastPublicGenMu.LoadOrStore(key, struct{}{}); busy {
		forecastHTTPJSON(w, http.StatusOK, map[string]any{"ok": true, "already_running": true, "year": year,
			"style": variant.Style, "school": variant.School})
		return
	}
	defer forecastPublicGenMu.Delete(key)

	progress := &forecastProgress{}
	forecastRunningJobs.Store(key, progress)
	defer forecastRunningJobs.Delete(key)
	progress.set("facts", 0, 0)

	calc := astro.NewCalculator(GetEphePath())
	defer calc.Close()
	if err := forecastEnsureFacts(r.Context(), calc, year, false); err != nil {
		writeJSONError(w, http.StatusInternalServerError, fmt.Sprintf("факты года: %v", err))
		return
	}
	opts := ForecastPromptOptions{Variant: variant, PersonaPrompt: strings.TrimSpace(req.Persona)}
	progress.set("ru", 0, 169)
	ctx := forecastWithProgress(r.Context(), progress)
	n, usage, err := forecastGenerateTextsEx(ctx, year, variant, opts)
	if err != nil {
		writeJSONError(w, http.StatusBadGateway, fmt.Sprintf("генерация текстов: %v", err))
		return
	}
	stage, done, total := progress.snapshot()
	if stage == "" {
		stage = "done"
	}
	progress.set("done", done, total)
	forecastHTTPJSON(w, http.StatusOK, map[string]any{
		"ok": true, "year": year, "style": variant.Style, "school": variant.School,
		"changed": n, "complete": forecastFileHasCompleteVariant(year, "ru", variant) &&
			forecastFileHasCompleteVariant(year, "en", variant),
		"usage": usage.Map(),
	})
}

func forecastHTTPJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

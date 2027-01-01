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

var forecastPublicTextsRe = regexp.MustCompile(`^texts\.(?:([a-z0-9_]+)\.([a-z0-9_]+)\.)?(?:(detailed)\.)?(ru|en|fr|de|es|pt-br|it)\.json$`)

// forecastPublicLangs — языки, для которых можно хранить/отдавать тексты
// годового прогноза. ru/en генерирует раннер и публичная генерация; остальные
// получаются переводом существующего файла по кнопке «Перевести».
var forecastPublicLangs = []string{"ru", "en", "fr", "de", "es", "pt-br", "it"}

// forecastPublicLang — канонический код языка публичных текстов.
// Неизвестный/пустой — ru (совместимость со старым API).
func forecastPublicLang(raw string) string {
	s := strings.ToLower(strings.TrimSpace(raw))
	s = strings.ReplaceAll(s, "_", "-")
	if s == "pt" || strings.HasPrefix(s, "pt-") {
		return "pt-br"
	}
	if i := strings.Index(s, "-"); i > 0 {
		s = s[:i]
	}
	for _, l := range forecastPublicLangs {
		if l == s {
			return l
		}
	}
	return "ru"
}

var forecastPublicGenMu sync.Map // key -> struct{}{}

// forecastTranslateJobs — активные переводы текстов варианта по ключу
// year|style|school|lang -> *forecastProgress.
var forecastTranslateJobs sync.Map

type forecastPublicStatus struct {
	OK         bool   `json:"ok"`
	Exists     bool   `json:"exists"`
	Running    bool   `json:"running"`
	Stage      string `json:"stage,omitempty"`
	Done       int    `json:"done"`
	Total      int    `json:"total"`
	Year       int    `json:"year"`
	Style      string `json:"style"`
	School     string `json:"school"`
	Detail     string `json:"detail,omitempty"`
	Lang       string `json:"lang,omitempty"`
	LangExists bool   `json:"lang_exists"`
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

// forecastPublicRunningProgress — активная публичная генерация варианта:
// облачная (год|стиль|школа) или локальная (|local).
func forecastPublicRunningProgress(year int, variant ForecastVariant) (*forecastProgress, bool) {
	base := forecastPublicKey(year, variant)
	for _, k := range []string{base, base + "|local"} {
		if pv, ok := forecastRunningJobs.Load(k); ok {
			if p, ok := pv.(*forecastProgress); ok {
				return p, true
			}
		}
	}
	return nil, false
}

func handleForecastPublicStatus(w http.ResponseWriter, r *http.Request) {
	year, err := forecastParseYearParam(r)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	q := r.URL.Query()
	variant := forecastNormalizeVariantDetail(q.Get("style"), q.Get("school"), q.Get("detail"))
	lang := forecastPublicLang(q.Get("lang"))
	if lang == "ru" || lang == "en" {
		if p, ok := forecastPublicRunningProgress(year, variant); ok {
			stage, done, total := p.snapshot()
			forecastHTTPJSON(w, http.StatusOK, forecastPublicStatus{
				OK: true, Exists: false, Running: true, Stage: stage, Done: done, Total: total,
				Year: year, Style: variant.Style, School: variant.School, Detail: variant.DetailKey(), Lang: lang,
			})
			return
		}
	}
	if pv, ok := forecastTranslateJobs.Load(forecastTranslateKey(year, variant, lang)); ok {
		p := pv.(*forecastProgress)
		stage, done, total := p.snapshot()
		forecastHTTPJSON(w, http.StatusOK, forecastPublicStatus{
			OK: true, Exists: false, Running: true, Stage: stage, Done: done, Total: total,
			Year: year, Style: variant.Style, School: variant.School, Detail: variant.DetailKey(), Lang: lang,
		})
		return
	}
	existsRU := forecastFileHasCompleteVariant(year, "ru", variant)
	existsEN := forecastFileHasCompleteVariant(year, "en", variant)
	langExists := forecastFileHasCompleteVariant(year, lang, variant)
	forecastHTTPJSON(w, http.StatusOK, forecastPublicStatus{
		OK: true, Exists: existsRU && existsEN, LangExists: langExists, Running: false,
		Year: year, Style: variant.Style, School: variant.School, Detail: variant.DetailKey(), Lang: lang,
	})
}

type forecastPublicListEntry struct {
	Style    string   `json:"style"`
	School   string   `json:"school"`
	Detail   string   `json:"detail,omitempty"`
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
		style, school, detail := m[1], m[2], m[3]
		if style == "" {
			style, school = "astro", "free"
		}
		v := forecastNormalizeVariantDetail(style, school, detail)
		key := v.Key()
		a := byKey[key]
		if a == nil {
			a = &acc{langs: map[string]bool{}}
			byKey[key] = a
			order = append(order, key)
		}
		lang := forecastPublicLang(m[4])
		// Неполный/битый файл (например, идущий перевод) в списке не светим.
		if forecastFileHasCompleteVariant(year, lang, v) {
			a.langs[lang] = true
		}
	}
	sort.Strings(order)
	out := make([]forecastPublicListEntry, 0, len(order))
	variants := map[string]ForecastVariant{}
	for _, ent := range entries {
		if ent.IsDir() {
			continue
		}
		if m := forecastPublicTextsRe.FindStringSubmatch(ent.Name()); m != nil {
			style, school := m[1], m[2]
			if style == "" {
				style, school = "astro", "free"
			}
			v := forecastNormalizeVariantDetail(style, school, m[3])
			variants[v.Key()] = v
		}
	}
	for _, key := range order {
		v := variants[key]
		langs := make([]string, 0, len(forecastPublicLangs))
		for _, code := range forecastPublicLangs {
			if byKey[key].langs[code] {
				langs = append(langs, code)
			}
		}
		out = append(out, forecastPublicListEntry{
			Style: v.Style, School: v.School, Detail: v.DetailKey(), Langs: langs,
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
	variant := forecastNormalizeVariantDetail(q.Get("style"), q.Get("school"), q.Get("detail"))
	lang := forecastPublicLang(q.Get("lang"))
	path := forecastTextsPathVariant(year, lang, variant)
	data, err := os.ReadFile(path)
	if err != nil {
		writeJSONError(w, http.StatusNotFound, "тексты варианта не найдены")
		return
	}
	var f ForecastTextsFile
	if json.Unmarshal(data, &f) != nil || f.Year != year || f.Lang != lang ||
		!forecastTextVersionOK(f.Version) || !forecastVariantComplete(&f) {
		writeJSONError(w, http.StatusNotFound, "тексты варианта не готовы")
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
	Detail  string `json:"detail"`
	Persona string `json:"persona"`
	Lang    string `json:"lang"`
	Local   bool   `json:"local"`
	Engine  string `json:"engine"`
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
	if req.Detail == "" {
		req.Detail = q.Get("detail")
	}
	if req.Persona == "" {
		req.Persona = q.Get("persona")
	}
	if !req.Local {
		switch strings.ToLower(strings.TrimSpace(q.Get("local"))) {
		case "1", "true", "yes":
			req.Local = true
		}
	}
	if !req.Local && strings.EqualFold(strings.TrimSpace(req.Engine), llmEngineLocal) {
		req.Local = true
	}
	if !req.Local {
		e := strings.TrimSpace(q.Get("engine"))
		if strings.EqualFold(e, llmEngineLocal) {
			req.Local = true
		} else if e != "" {
			if _, ok := llmEngineOf(e); !ok {
				req.Local = false
			}
		}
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
	variant := forecastNormalizeVariantDetail(req.Style, req.School, req.Detail)
	baseKey := forecastPublicKey(year, variant)
	key := baseKey
	if req.Local {
		key = baseKey + "|local"
		// Локальная генерация не должна присоединяться к облачной и
		// получить её результат как «локальный» (и наоборот).
		if _, busy := forecastPublicGenMu.Load(baseKey); busy {
			writeJSONError(w, http.StatusConflict, "Идёт облачная генерация этого прогноза; повторите позже")
			return
		}
	} else if _, busy := forecastPublicGenMu.Load(baseKey + "|local"); busy {
		writeJSONError(w, http.StatusConflict, "Идёт локальная генерация этого прогноза; повторите позже")
		return
	}
	if _, busy := forecastPublicGenMu.LoadOrStore(key, struct{}{}); busy {
		if req.Local {
			writeJSONError(w, http.StatusConflict, "Локальная генерация этого прогноза уже выполняется")
			return
		}
		forecastHTTPJSON(w, http.StatusOK, map[string]any{"ok": true, "already_running": true, "year": year,
			"style": variant.Style, "school": variant.School, "detail": variant.DetailKey()})
		return
	}
	defer forecastPublicGenMu.Delete(key)

	progress := &forecastProgress{}
	forecastRunningJobs.Store(key, progress)
	defer forecastRunningJobs.Delete(key)
	progress.set("facts", 0, 0)

	// local=1 — генерация локальной моделью из articles.llm.* (bl_site_defaults),
	// без фолбэка на облачный API; для admin (проверяется в site-cloud).
	genCtx := r.Context()
	if req.Local {
		base, models, cfgErr := forecastLocalModelConfig()
		if cfgErr != nil {
			writeJSONError(w, http.StatusServiceUnavailable, cfgErr.Error())
			return
		}
		genCtx = withForecastLLMOverride(genCtx, &forecastLLMOverride{
			BaseURL: base, Models: models, Key: localKey(),
		})
	}

	calc := astro.NewCalculator(GetEphePath())
	defer calc.Close()
	if err := forecastEnsureFacts(genCtx, calc, year, false); err != nil {
		writeJSONError(w, http.StatusInternalServerError, fmt.Sprintf("факты года: %v", err))
		return
	}
	opts := ForecastPromptOptions{Variant: variant, PersonaPrompt: strings.TrimSpace(req.Persona)}
	progress.set("ru", 0, 169)
	ctx := forecastWithProgress(genCtx, progress)
	n, usage, err := forecastGenerateTextsEx(ctx, year, variant, opts)
	if err != nil {
		// Частичный результат уже сохранён на диск (по юниту): отдаём понятную
		// ошибку со списком упавших единиц и признаком partial; EN-этап в этом
		// случае не запускался, повторный запрос догенерирует только недостающее.
		stage, done, total := progress.snapshot()
		forecastHTTPJSON(w, http.StatusBadGateway, map[string]any{
			"ok":       false,
			"error":    fmt.Sprintf("генерация текстов прервана: %v", err),
			"partial":  true,
			"changed":  n,
			"complete": false,
			"stage":    stage,
			"done":     done,
			"total":    total,
			"usage":    usage.Map(),
		})
		return
	}
	stage, done, total := progress.snapshot()
	if stage == "" {
		stage = "done"
	}
	progress.set("done", done, total)
	forecastHTTPJSON(w, http.StatusOK, map[string]any{
		"ok": true, "year": year, "style": variant.Style, "school": variant.School, "detail": variant.DetailKey(),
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

package main

// forecast_translate_public.go — перевод готовых публичных текстов годового
// прогноза на дополнительные языки (fr/de/es/pt-br/it) по кнопке «Перевести».
//
// Источник — уже полный файл ru (или en, если ru нет). Каждый недостающий
// юнит переводится через forecastTranslateFn и атомарно сохраняется, поэтому
// прерванный перевод продолжается с места остановки. Отдельный файл
// texts.<variant>.<lang>.json отдаётся статикой (/data/forecast/<год>/), а
// прогресс виден в /api/v1/forecast/public/status?lang=...

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

var forecastTranslateVariantBusy sync.Map // publicKey -> struct{}{}

func forecastTranslateKey(year int, v ForecastVariant, lang string) string {
	return forecastPublicKey(year, v) + "|" + forecastPublicLang(lang)
}

// forecastParseTranslateBatch — разобрать ответ clients5.google.com на
// несколько q: массив строк или вложенных массивов (одиночный q).
func forecastParseTranslateBatch(raw []byte, want int) ([]string, error) {
	var arr []any
	if err := json.Unmarshal(raw, &arr); err != nil {
		return nil, fmt.Errorf("translate: ответ не JSON: %w", err)
	}
	if want == 1 && len(arr) == 1 {
		if inner, ok := arr[0].([]any); ok {
			arr = inner
		}
	}
	if len(arr) != want {
		return nil, fmt.Errorf("translate: получено %d из %d", len(arr), want)
	}
	out := make([]string, 0, want)
	for _, v := range arr {
		switch t := v.(type) {
		case string:
			out = append(out, t)
		case []any:
			if len(t) == 0 {
				out = append(out, "")
				continue
			}
			first, _ := t[0].(string)
			out = append(out, first)
		default:
			return nil, fmt.Errorf("translate: неожиданный формат ответа")
		}
	}
	return out, nil
}

// forecastTranslateTextsBatch — перевести несколько строк за один POST
// (повторяющийся q в form-urlencoded). Большие пачки режутся по длине.
func forecastTranslateTextsBatch(texts []string, from, to string) ([]string, error) {
	out := make([]string, len(texts))
	for i, text := range texts {
		if strings.TrimSpace(text) == "" {
			out[i] = text
		}
	}
	idx := make([]int, 0, len(texts))
	for i, text := range texts {
		if strings.TrimSpace(text) != "" {
			idx = append(idx, i)
		}
	}
	if len(idx) == 0 {
		return out, nil
	}
	endpoint := fmt.Sprintf("%s?client=dict-chrome-ex&sl=%s&tl=%s",
		forecastTranslateEndpoint, url.QueryEscape(from), url.QueryEscape(to))
	client := &http.Client{Timeout: 30 * time.Second}
	const maxBatchBytes = 12000
	const maxBatchItems = 24
	for start := 0; start < len(idx); {
		form := url.Values{}
		size, count := 0, 0
		end := start
		for end < len(idx) && count < maxBatchItems {
			pre := forecastPreTranslate(texts[idx[end]], from, to)
			add := len(url.QueryEscape(pre)) + 2
			if count > 0 && size+add > maxBatchBytes {
				break
			}
			form.Add("q", pre)
			size += add
			count++
			end++
		}
		req, err := http.NewRequest(http.MethodPost, endpoint, strings.NewReader(form.Encode()))
		if err != nil {
			return nil, err
		}
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		resp, err := client.Do(req)
		if err != nil {
			return nil, err
		}
		raw, rerr := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
		resp.Body.Close()
		if rerr != nil {
			return nil, rerr
		}
		if resp.StatusCode != http.StatusOK {
			return nil, fmt.Errorf("translate: HTTP %d", resp.StatusCode)
		}
		chunk, err := forecastParseTranslateBatch(raw, count)
		if err != nil {
			return nil, err
		}
		for j, tr := range chunk {
			out[idx[start+j]] = tr
		}
		start = end
	}
	return out, nil
}

// forecastTranslateUnitBatched — перевод всех полей юнита одной-двумя
// пачками запросов вместо отдельного вызова на каждую строку. При сбое
// батча — фолбэк на построчный forecastTranslateUnit.
func forecastTranslateUnitBatched(unit ForecastTextUnit, from, to string) (ForecastTextUnit, error) {
	var texts []string
	add := func(s string) int {
		texts = append(texts, s)
		return len(texts) - 1
	}
	type slot struct {
		kind string
		key  string
		i    int
	}
	var slots []slot
	if unit.Summary != "" {
		slots = append(slots, slot{kind: "summary", i: add(unit.Summary)})
	}
	if unit.Advice != "" {
		slots = append(slots, slot{kind: "advice", i: add(unit.Advice)})
	}
	if len(unit.Spheres) > 0 {
		keys := make([]string, 0, len(unit.Spheres))
		for k := range unit.Spheres {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			slots = append(slots, slot{kind: "sphere", key: k, i: add(unit.Spheres[k])})
		}
	}
	for hi, h := range unit.Highlights {
		slots = append(slots, slot{kind: "highlight", key: fmt.Sprintf("%d", hi), i: add(h.Text)})
	}
	if len(slots) == 0 {
		return ForecastTextUnit{}, nil
	}
	tr, err := forecastTranslateTextsBatch(texts, from, to)
	if err != nil {
		return forecastTranslateUnit(unit, from, to)
	}
	out := ForecastTextUnit{}
	for _, sl := range slots {
		v := tr[sl.i]
		switch sl.kind {
		case "summary":
			out.Summary = v
		case "advice":
			out.Advice = v
		case "sphere":
			if out.Spheres == nil {
				out.Spheres = map[string]string{}
			}
			out.Spheres[sl.key] = v
		case "highlight":
			var hi int
			_, _ = fmt.Sscanf(sl.key, "%d", &hi)
			h := unit.Highlights[hi]
			out.Highlights = append(out.Highlights, ForecastHighlight{Date: h.Date, Fact: h.Fact, Text: v})
		}
	}
	return out, nil
}

// forecastTranslateConcurrency — параллельные юниты при переводе. Батч
// шлёт один-два POST на юнит, поэтому 8 потоков безопасны для Google Translate;
// переопределяется FORECAST_TRANSLATE_CONCURRENCY (1..16).
func forecastTranslateConcurrency() int {
	if v := strings.TrimSpace(os.Getenv("FORECAST_TRANSLATE_CONCURRENCY")); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n >= 1 && n <= 16 {
			return n
		}
	}
	return 8
}

// forecastTranslateMissing — переводит все недостающие юниты src в dst и
// сохраняет файл после каждого юнита. Возвращает число переведённых.
func forecastTranslateMissing(ctx context.Context, year int, variant ForecastVariant, from, to string, src, dst *ForecastTextsFile, progress *forecastProgress) (int, error) {
	type job struct {
		label string
		unit  ForecastTextUnit
		apply func(ForecastTextUnit) error
	}
	var jobs []job
	add := func(label string, u ForecastTextUnit, dstUnit *ForecastTextUnit, set func(ForecastTextUnit)) {
		if forecastUnitComplete(*dstUnit) || !forecastUnitComplete(u) {
			return
		}
		jobs = append(jobs, job{
			label: label, unit: u,
			apply: func(tr ForecastTextUnit) error { set(tr); return nil },
		})
	}
	if dst.General.Months == nil {
		dst.General.Months = map[string]ForecastTextUnit{}
	}
	if dst.Signs == nil {
		dst.Signs = map[string]ForecastTextBlock{}
	}
	// Общий год и 12 месяцев.
	{
		du := dst.General.Year
		add(fmt.Sprintf("перевод общего года %d %s", year, variant.Key()), src.General.Year, &du, func(u ForecastTextUnit) {
			dst.General.Year = u
		})
	}
	for m := 1; m <= 12; m++ {
		key := fmt.Sprintf("%d", m)
		du := dst.General.Months[key]
		add(fmt.Sprintf("перевод общего месяца %d.%d %s", year, m, variant.Key()), src.General.Months[key], &du, func(u ForecastTextUnit) {
			dst.General.Months[key] = u
		})
	}
	// Знаки: год и 12 месяцев.
	for s := 0; s < 12; s++ {
		skey := fmt.Sprintf("%d", s)
		sblock := src.Signs[skey]
		dblock := dst.Signs[skey]
		if dblock.Months == nil {
			dblock.Months = map[string]ForecastTextUnit{}
		}
		du := dblock.Year
		add(fmt.Sprintf("перевод знака %d год %d %s", s, year, variant.Key()), sblock.Year, &du, func(u ForecastTextUnit) {
			b := dst.Signs[skey]
			if b.Months == nil {
				b.Months = map[string]ForecastTextUnit{}
			}
			b.Year = u
			dst.Signs[skey] = b
		})
		for m := 1; m <= 12; m++ {
			mkey := fmt.Sprintf("%d", m)
			du := dblock.Months[mkey]
			add(fmt.Sprintf("перевод знака %d месяца %d.%d %s", s, year, m, variant.Key()), sblock.Months[mkey], &du, func(u ForecastTextUnit) {
				b := dst.Signs[skey]
				if b.Months == nil {
					b.Months = map[string]ForecastTextUnit{}
				}
				b.Months[mkey] = u
				dst.Signs[skey] = b
			})
		}
	}
	done := 0
	// Поле new_moon переводим отдельно от юнитов (только недостающие месяцы).
	nmDst, nmN, nmErr := forecastTranslateNewMoon(src.NewMoon, dst.NewMoon, from, to)
	if nmErr != nil {
		return 0, nmErr
	}
	if nmN > 0 {
		dst.NewMoon = nmDst
		dst.Model = ""
		dst.GeneratedAt = time.Now().UTC().Format(time.RFC3339)
		if err := forecastSaveTextsVariant(year, dst, variant); err != nil {
			return 0, err
		}
		done += nmN
		if progress != nil {
			for i := 0; i < nmN; i++ {
				progress.inc("translate")
			}
		}
	}
	if len(jobs) == 0 {
		return done, nil
	}
	if progress != nil {
		progress.set("translate", done, done+len(jobs))
	}
	sem := make(chan struct{}, forecastTranslateConcurrency())
	var mu sync.Mutex
	var wg sync.WaitGroup
	var firstErr error
	for _, j := range jobs {
		wg.Add(1)
		go func(j job) {
			defer wg.Done()
			select {
			case sem <- struct{}{}:
			case <-ctx.Done():
				mu.Lock()
				if firstErr == nil {
					firstErr = ctx.Err()
				}
				mu.Unlock()
				return
			}
			defer func() { <-sem }()
			tr, err := forecastTranslateFn(j.unit, from, to)
			if err == nil && !forecastUnitComplete(tr) {
				err = fmt.Errorf("пустой перевод")
			}
			mu.Lock()
			defer mu.Unlock()
			if err != nil {
				if firstErr == nil {
					firstErr = fmt.Errorf("%s: %w", j.label, err)
				}
				return
			}
			if err := j.apply(tr); err != nil {
				if firstErr == nil {
					firstErr = fmt.Errorf("%s: %w", j.label, err)
				}
				return
			}
			dst.Model = ""
			dst.GeneratedAt = time.Now().UTC().Format(time.RFC3339)
			if err := forecastSaveTextsVariant(year, dst, variant); err != nil {
				if firstErr == nil {
					firstErr = fmt.Errorf("%s: сохранение: %w", j.label, err)
				}
				return
			}
			done++
			if progress != nil {
				progress.inc("translate")
			}
		}(j)
	}
	wg.Wait()
	return done, firstErr
}

// handleForecastPublicTranslate — POST /api/v1/forecast/public/translate.
// Синхронно переводит существующий полный файл варианта на lang и пишет
// texts.<variant>.<lang>.json. Вызывается site-cloud в фоне (таймаут 2 ч).
func handleForecastPublicTranslate(w http.ResponseWriter, r *http.Request) {
	if rc := http.NewResponseController(w); rc != nil {
		_ = rc.SetWriteDeadline(time.Now().Add(2 * time.Hour))
	}
	req := forecastReadPublicGenReq(r)
	year := req.Year
	if year < 2020 || year > 2100 {
		year = time.Now().Year()
	}
	variant := forecastNormalizeVariantDetail(req.Style, req.School, req.Detail)
	if strings.TrimSpace(req.Lang) == "" {
		req.Lang = r.URL.Query().Get("lang")
	}
	lang := forecastPublicLang(req.Lang)
	if lang == "ru" {
		writeJSONError(w, http.StatusBadRequest, "нельзя переводить на исходный русский")
		return
	}
	if forecastFileHasCompleteVariant(year, lang, variant) && forecastVariantNewMoonDone(year, lang, variant) {
		forecastHTTPJSON(w, http.StatusOK, map[string]any{
			"ok": true, "year": year, "style": variant.Style, "school": variant.School, "detail": variant.DetailKey(),
			"lang": lang, "exists": true, "cached": true, "changed": 0, "complete": true,
		})
		return
	}
	// Один перевод на вариант за раз: иначе запрос на другой язык встанет
	// в очередь на forecastLockVariant на всё время чужого перевода.
	pubKey := forecastPublicKey(year, variant)
	if _, running := forecastPublicRunningProgress(year, variant); running {
		writeJSONError(w, http.StatusConflict, "тексты этого варианта сейчас генерируются")
		return
	}
	if _, busy := forecastTranslateVariantBusy.LoadOrStore(pubKey, struct{}{}); busy {
		writeJSONError(w, http.StatusConflict, "перевод этого варианта уже выполняется")
		return
	}
	defer forecastTranslateVariantBusy.Delete(pubKey)
	key := forecastTranslateKey(year, variant, lang)
	progress := &forecastProgress{}
	if _, busy := forecastTranslateJobs.LoadOrStore(key, progress); busy {
		forecastHTTPJSON(w, http.StatusOK, map[string]any{
			"ok": true, "already_running": true, "year": year, "style": variant.Style,
			"school": variant.School, "lang": lang,
		})
		return
	}
	defer forecastTranslateJobs.Delete(key)
	progress.set("translate", 0, 0)

	unlock := forecastLockVariant(year, variant)
	defer unlock()
	if forecastFileHasCompleteVariant(year, lang, variant) && forecastVariantNewMoonDone(year, lang, variant) {
		forecastHTTPJSON(w, http.StatusOK, map[string]any{
			"ok": true, "year": year, "style": variant.Style, "school": variant.School, "detail": variant.DetailKey(),
			"lang": lang, "exists": true, "cached": true, "changed": 0, "complete": true,
		})
		return
	}
	srcLang := "ru"
	if !forecastFileHasCompleteVariant(year, "ru", variant) {
		if forecastFileHasCompleteVariant(year, "en", variant) {
			srcLang = "en"
		} else {
			writeJSONError(w, http.StatusNotFound, "нет полного файла текстов для перевода")
			return
		}
	}
	src := forecastLoadTextsVariant(year, srcLang, variant)
	if !forecastVariantComplete(src) {
		writeJSONError(w, http.StatusBadRequest, "исходный файл текстов неполный")
		return
	}
	dst := forecastLoadTextsVariant(year, lang, variant)
	dst.Lang = lang
	dst.Style = variant.Style
	dst.School = variant.School
	dst.Version = forecastFactsVersion
	dst.GeneratedAt = time.Now().UTC().Format(time.RFC3339)
	dst.Model = ""
	// Сразу создаём/обновляем файл с правильными метаданными, чтобы частичный
	// перевод не читался как чужой язык.
	if err := forecastSaveTextsVariant(year, dst, variant); err != nil {
		writeJSONError(w, http.StatusInternalServerError, "сохранение текстов: "+err.Error())
		return
	}
	n, err := forecastTranslateMissing(r.Context(), year, variant, srcLang, lang, src, dst, progress)
	if err != nil {
		writeJSONError(w, http.StatusBadGateway, fmt.Sprintf("перевод текстов: %v", err))
		return
	}
	forecastHTTPJSON(w, http.StatusOK, map[string]any{
		"ok": true, "year": year, "style": variant.Style, "school": variant.School,
		"lang": lang, "exists": forecastFileHasCompleteVariant(year, lang, variant),
		"complete": forecastFileHasCompleteVariant(year, lang, variant),
		"changed":  n, "source": srcLang,
	})
}

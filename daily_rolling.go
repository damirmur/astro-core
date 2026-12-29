package main

// daily_rolling.go — непрерывная генерация ежедневных прогнозов на 2 недели:
//   - 24 пояса (Москва + все целые смещения −11…+12);
//   - 7 языков: RU генерирует локальная Gemma, 6 остальных — Google-черновик,
//     затем вычитка локальной Gemma мелкими единицами день×язык×пояс;
//   - окно 01:00–04:00 МСК: 01–03 daily, 03–04 резерв для статей/Вики;
//     днём — при свободной Gemma (приоритет статей/Вики, см. internal-слот);
//   - недоделанное добирается следующей ночью; Google-черновик показывается,
//     если к публикации дня вычитка не успела.

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/damirmur/swisseph_build/pkg/astro"
)

const (
	dailyRollingWindowStart = "01:00"
	dailyRollingReserveAt   = "03:00"
	dailyRollingWindowEnd   = "04:00"
	dailyRollingFutureDays  = 14
	dailyRollingPastDays    = 1

	dailyGoogleTimeout = 30 * time.Second
)

// Ретраи бесплатного Google Translate: эндпоинт периодически отдаёт 200 с
// пустым переводом ([null]/[""]) или битым JSON — одна неудачная попытка не
// должна ронять черновик и час держать единицу в кулдауне.
var (
	dailyGoogleAttempts   = 3
	dailyGoogleRetryDelay = 400 * time.Millisecond
)

// dailyGoogleEndpoint — база неофициального бесплатного Google Translate
// (подменяется в тестах).
var dailyGoogleEndpoint = "https://clients5.google.com/translate_a/t?client=dict-chrome-ex"

var (
	dailyGemmaHTTP = &http.Client{Timeout: 10 * time.Second}
	dailyNotifyMu  sync.Mutex
	dailyNotifyMap = map[string]time.Time{}

	// Кулдаун упавших единиц день×язык×пояс: одна «ядовитая» единица (например,
	// черновик не прошёл текстовую проверку) не должна блокировать весь горизонт.
	dailyUnitFailMu    sync.Mutex
	dailyUnitFailUntil = map[string]time.Time{}
)

const dailyUnitFailCooldown = time.Hour

func dailyUnitKey(off int, date, lang string) string {
	return fmt.Sprintf("%d|%s|%s", off, date, lang)
}

func dailyUnitCooling(off int, date, lang string) bool {
	dailyUnitFailMu.Lock()
	defer dailyUnitFailMu.Unlock()
	k := dailyUnitKey(off, date, lang)
	until, ok := dailyUnitFailUntil[k]
	if !ok {
		return false
	}
	if time.Now().Before(until) {
		return true
	}
	delete(dailyUnitFailUntil, k)
	return false
}

func dailyMarkUnitFail(off int, date, lang string) {
	dailyUnitFailMu.Lock()
	dailyUnitFailUntil[dailyUnitKey(off, date, lang)] = time.Now().Add(dailyUnitFailCooldown)
	dailyUnitFailMu.Unlock()
}

func dailyRollingEnabled(t fileTask) bool {
	return dailyBool(t.Params, "rolling", false)
}

// dailyRollingConfig — параметры окна и горизонта из tasks.json.
type dailyRollingConfig struct {
	loc                *time.Location
	startH, startM     int
	reserveH, reserveM int
	endH, endM         int
	past, future       int
}

func dailyRollingParseConfig(p map[string]any) dailyRollingConfig {
	loc := time.FixedZone("MSK", 3*3600)
	if l, err := time.LoadLocation(dailyDefaultTZ); err == nil {
		loc = l
	}
	if tz := dailyStr(p, "window_timezone", ""); tz != "" {
		if l, err := time.LoadLocation(tz); err == nil {
			loc = l
		}
	}
	cfg := dailyRollingConfig{
		loc:    loc,
		past:   dailyInt(p, "past_days", dailyRollingPastDays),
		future: dailyInt(p, "future_days", dailyRollingFutureDays),
	}
	parse := func(key, def string) (int, int) {
		hh, mm, err := parseTimeOfDay(dailyStr(p, key, def))
		if err != nil {
			hh, mm, _ = parseTimeOfDay(def)
		}
		return hh, mm
	}
	cfg.startH, cfg.startM = parse("window_start", dailyRollingWindowStart)
	cfg.reserveH, cfg.reserveM = parse("reserve_start", dailyRollingReserveAt)
	cfg.endH, cfg.endM = parse("window_end", dailyRollingWindowEnd)
	return cfg
}

// dailyRollingMode — можно ли сейчас работать daily и до какого времени.
// ok=false — слот занят статьями/Вики или окно отдано им.
func dailyRollingMode(cfg dailyRollingConfig, now time.Time) (ok bool, deadline time.Time) {
	local := now.In(cfg.loc)
	base := time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, cfg.loc)
	start := base.Add(time.Duration(cfg.startH*60+cfg.startM) * time.Minute)
	reserve := base.Add(time.Duration(cfg.reserveH*60+cfg.reserveM) * time.Minute)
	end := base.Add(time.Duration(cfg.endH*60+cfg.endM) * time.Minute)

	if !local.Before(start) && local.Before(reserve) {
		// 01:00–03:00 — daily имеет приоритет, статьи/Вики ждут.
		return true, reserve
	}
	// 03:00–04:00 — резерв под статьи/Вики, если они есть; иначе daily до 04:00.
	if !local.Before(reserve) && local.Before(end) {
		if dailyOthersPending() {
			return false, reserve
		}
		return true, end
	}
	// Днём/вне окна — только если статьи/Вики не ждут (у них приоритет).
	if dailyOthersPending() {
		return false, time.Time{}
	}
	return true, time.Time{}
}

// dailyOthersPending — есть ли активные/ожидающие задачи статей или Вики в
// site-cloud (у них приоритет днём и в резервном часе 03:00–04:00). При
// недоступности site-cloud считаем слот свободным (standalone/dev/тесты).
func dailyOthersPending() bool {
	key := strings.TrimSpace(os.Getenv("NOTIFY_KEY"))
	req, err := http.NewRequest(http.MethodGet, siteCloudURL()+"/internal/llm-pending?owner=daily", nil)
	if err != nil {
		return false
	}
	if key != "" {
		req.Header.Set("X-Internal-Key", key)
	}
	resp, err := dailyGemmaHTTP.Do(req)
	if err != nil {
		return false
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return false
	}
	var out struct {
		Pending bool `json:"pending"`
		Busy    bool `json:"busy"`
	}
	if json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&out) != nil {
		return false
	}
	return out.Pending || out.Busy
}

// dailyLLMAcquire — взять общий слот локальной модели у site-cloud (если
// эндпоинт есть). 409 — слот занят статьями/Вики/другим daily-вызовом.
func dailyLLMAcquire(owner string) (release func(), err error) {
	key := strings.TrimSpace(os.Getenv("NOTIFY_KEY"))
	body, _ := json.Marshal(map[string]string{"owner": owner})
	req, err := http.NewRequest(http.MethodPost, siteCloudURL()+"/internal/llm-slot/acquire", bytes.NewReader(body))
	if err != nil {
		return func() {}, nil
	}
	req.Header.Set("Content-Type", "application/json")
	if key != "" {
		req.Header.Set("X-Internal-Key", key)
	}
	resp, err := dailyGemmaHTTP.Do(req)
	if err != nil {
		return func() {}, nil // site-cloud недоступен — работаем без координации
	}
	io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
	resp.Body.Close()
	if resp.StatusCode == http.StatusConflict {
		return nil, errDailySlotBusy
	}
	if resp.StatusCode == http.StatusNotFound {
		return func() {}, nil // старая версия site-cloud без слота
	}
	if resp.StatusCode != http.StatusOK {
		msg := fmt.Sprintf("site-cloud /internal/llm-slot/acquire: HTTP %d", resp.StatusCode)
		log.Printf("Задачи: daily: %s", msg)
		dailyNotifyOwner("Ежедневные прогнозы: слот LLM недоступен", msg+" (проверьте NOTIFY_KEY и версию site-cloud)")
		return nil, fmt.Errorf("%s", msg)
	}
	slotID := resp.Header.Get("X-LLM-Slot")
	return func() {
		b, _ := json.Marshal(map[string]string{"owner": owner, "slot": slotID})
		r, e := http.NewRequest(http.MethodPost, siteCloudURL()+"/internal/llm-slot/release", bytes.NewReader(b))
		if e == nil {
			r.Header.Set("Content-Type", "application/json")
			if key != "" {
				r.Header.Set("X-Internal-Key", key)
			}
			if rr, e := dailyGemmaHTTP.Do(r); e == nil {
				io.Copy(io.Discard, io.LimitReader(rr.Body, 1024))
				rr.Body.Close()
			}
		}
	}, nil
}

var errDailySlotBusy = fmt.Errorf("слот локальной модели занят")

// dailyGemmaProbe — health-probe локального сервера: аутентифицированный
// /v1/models (liveness /health без ключа не проверяет ключ и модель).
func dailyGemmaProbe() error {
	base, _ := dailyLLMConfig()
	if strings.TrimSpace(base) == "" {
		return fmt.Errorf("не задан адрес ИИ в bl_site_defaults (daily.llm.base_url / ai.default.base_url)")
	}
	key := dailyKey()
	if key == "" {
		return fmt.Errorf("не задан DAILY_LLM_API_KEY")
	}
	if !dailyLocalLLMBase(base) {
		return fmt.Errorf("rolling-режим разрешает только локальную/приватную Gemma, а не внешний платный API (%s)", base)
	}
	u := llmURL(base, "/models")
	req, err := http.NewRequest(http.MethodGet, u, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+key)
	resp, err := dailyGemmaHTTP.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("/models: HTTP %d", resp.StatusCode)
	}
	low := strings.ToLower(string(body))
	if strings.Contains(low, `"loading"`) || strings.Contains(low, `"sleeping"`) {
		// Модель спит/грузится — первый рабочий вызов разбудит её (8–40 с);
		// не считаем это ошибкой.
		return nil
	}
	return nil
}

// dailyLocalLLMBase — локальный/приватный адрес (llama-server в VPN или
// loopback); внешние платные API в rolling-режиме запрещены.
func dailyLocalLLMBase(baseURL string) bool {
	u, err := url.Parse(strings.TrimSpace(baseURL))
	if err != nil {
		return false
	}
	host := u.Hostname()
	if host == "" {
		return false
	}
	if hosts := os.Getenv("DAILY_LLM_LOCAL_HOSTS"); hosts != "" {
		for _, h := range strings.Split(hosts, ",") {
			if strings.EqualFold(strings.TrimSpace(h), host) {
				return true
			}
		}
	}
	if strings.EqualFold(host, "localhost") || strings.HasSuffix(strings.ToLower(host), ".local") {
		return true
	}
	if ip := net.ParseIP(host); ip != nil {
		return ip.IsLoopback() || ip.IsPrivate()
	}
	return false
}

// dailyNotifyOwner — уведомление владельцу: e-mail support@astro3d.ru + TG
// (через site-cloud /internal/notify). Троттлинг одинаковых тем — раз в час.
func dailyNotifyOwner(subject, message string) {
	now := time.Now()
	dailyNotifyMu.Lock()
	if last, ok := dailyNotifyMap[subject]; ok && now.Sub(last) < time.Hour {
		dailyNotifyMu.Unlock()
		return
	}
	dailyNotifyMap[subject] = now
	dailyNotifyMu.Unlock()

	key := strings.TrimSpace(os.Getenv("NOTIFY_KEY"))
	if key == "" {
		log.Printf("daily: %s: %s", subject, message)
		return
	}
	body, _ := json.Marshal(map[string]string{"subject": subject, "message": message, "source": "astro-core"})
	req, err := http.NewRequest(http.MethodPost, siteCloudURL()+"/internal/notify", bytes.NewReader(body))
	if err != nil {
		return
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Internal-Key", key)
	go func() {
		resp, err := dailyGemmaHTTP.Do(req)
		if err != nil {
			log.Printf("daily: уведомление не отправлено: %v", err)
			return
		}
		io.Copy(io.Discard, io.LimitReader(resp.Body, 1024))
		resp.Body.Close()
	}()
}

// dailyGoogleTranslate — бесплатный Google Translate RU → lang (черновик).
func dailyGoogleTranslate(text, lang string) (string, error) {
	text = strings.TrimSpace(text)
	if text == "" {
		return "", nil
	}
	to := dailyGoogleLang(lang)
	// 600 рун кириллицы ≈ 3,6 КБ URL-encoded — безопасно для GET Google.
	chunks := dailyTextChunks(text, 600)
	out := make([]string, 0, len(chunks))
	client := &http.Client{Timeout: dailyGoogleTimeout}
	for _, ch := range chunks {
		tr, err := dailyGoogleTranslateChunk(client, ch, to)
		if err != nil {
			return "", err
		}
		out = append(out, tr)
	}
	return strings.Join(out, "\n\n"), nil
}

// dailyGoogleTranslateChunk переводит один кусок с ретраями на транзиентные
// сбои (сеть, 429/5xx, битый JSON, пустой перевод). Общий дедлайн на все
// попытки — dailyGoogleTimeout, чтобы зависший Google не блокировал тик.
func dailyGoogleTranslateChunk(client *http.Client, chunk, to string) (string, error) {
	u := fmt.Sprintf("%s&sl=ru&tl=%s&q=%s",
		dailyGoogleEndpoint, url.QueryEscape(to), url.QueryEscape(chunk))
	ctx, cancel := context.WithTimeout(context.Background(), dailyGoogleTimeout)
	defer cancel()
	attempts := dailyGoogleAttempts
	if attempts < 1 {
		attempts = 1
	}
	var lastErr error
	for attempt := 1; attempt <= attempts; attempt++ {
		tr, retry, err := dailyGoogleTranslateOnce(ctx, client, u)
		if err == nil {
			return tr, nil
		}
		lastErr = err
		if !retry || attempt == attempts || ctx.Err() != nil {
			break
		}
		timer := time.NewTimer(dailyGoogleRetryDelay * time.Duration(attempt))
		select {
		case <-ctx.Done():
			timer.Stop()
			return "", lastErr
		case <-timer.C:
		}
	}
	return "", lastErr
}

func dailyGoogleTranslateOnce(ctx context.Context, client *http.Client, u string) (string, bool, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return "", false, fmt.Errorf("google translate: %w", err)
	}
	resp, err := client.Do(req)
	if err != nil {
		return "", ctx.Err() == nil, fmt.Errorf("google translate: %w", err)
	}
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		retry := resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode >= 500
		return "", retry, fmt.Errorf("google translate: HTTP %d", resp.StatusCode)
	}
	var arr []any
	if err := json.Unmarshal(raw, &arr); err != nil || len(arr) == 0 {
		return "", true, fmt.Errorf("google translate: плохой ответ (%s)", dailyGoogleBodySnippet(raw))
	}
	var tr string
	switch v := arr[0].(type) {
	case string:
		tr = v
	case []any:
		if len(v) > 0 {
			if s, ok := v[0].(string); ok {
				tr = s
			}
		}
	}
	if strings.TrimSpace(tr) == "" {
		return "", true, fmt.Errorf("google translate: пустой перевод (%s)", dailyGoogleBodySnippet(raw))
	}
	return tr, false, nil
}

func dailyGoogleBodySnippet(raw []byte) string {
	s := strings.TrimSpace(string(raw))
	r := []rune(s)
	if len(r) > 120 {
		s = string(r[:120]) + "…"
	}
	return fmt.Sprintf("%q", s)
}

// dailyTextChunks режет текст по абзацам/предложениям на куски не длиннее max
// рун (ограничение URL Google Translate). Слишком длинные предложения без
// знаков препинания дробятся жёстко по рунам.
func dailyTextChunks(text string, max int) []string {
	if max < 50 {
		max = 50
	}
	if utf8.RuneCountInString(text) <= max {
		return []string{text}
	}
	paras := strings.Split(text, "\n\n")
	var out []string
	var cur strings.Builder
	curRunes := 0
	flush := func() {
		if s := strings.TrimSpace(cur.String()); s != "" {
			out = append(out, s)
		}
		cur.Reset()
		curRunes = 0
	}
	appendPiece := func(piece string, sep string) {
		n := utf8.RuneCountInString(piece)
		if curRunes > 0 && curRunes+n+utf8.RuneCountInString(sep) > max {
			flush()
		}
		if curRunes > 0 {
			cur.WriteString(sep)
			curRunes += utf8.RuneCountInString(sep)
		}
		cur.WriteString(piece)
		curRunes += n
	}
	for _, p := range paras {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		if utf8.RuneCountInString(p) <= max {
			appendPiece(p, "\n\n")
			continue
		}
		// Длинный абзац — по предложениям, длинное предложение — по рунам.
		for _, sent := range splitSentences(p) {
			if utf8.RuneCountInString(sent) <= max {
				appendPiece(sent, " ")
				continue
			}
			runes := []rune(sent)
			for len(runes) > 0 {
				n := max
				if len(runes) < n {
					n = len(runes)
				}
				appendPiece(string(runes[:n]), " ")
				runes = runes[n:]
			}
		}
	}
	flush()
	if len(out) == 0 {
		return []string{text}
	}
	return out
}

func splitSentences(s string) []string {
	var out []string
	var cur strings.Builder
	for _, r := range s {
		cur.WriteRune(r)
		if r == '.' || r == '!' || r == '?' || r == '…' {
			if t := strings.TrimSpace(cur.String()); t != "" {
				out = append(out, t)
			}
			cur.Reset()
		}
	}
	if t := strings.TrimSpace(cur.String()); t != "" {
		out = append(out, t)
	}
	return out
}

var dailyLangNames = map[string]string{
	"en": "English", "fr": "French", "de": "German",
	"es": "Spanish", "pt-br": "Brazilian Portuguese", "it": "Italian",
}

// dailyPolishPrompt — вычитка Google-черновика локальной Gemma: исходник RU,
// черновик, требования к языку и формату.
func dailyPolishPrompt(ru, draft, lang string) string {
	name := dailyLangNames[lang]
	if name == "" {
		name = lang
	}
	return fmt.Sprintf(`You are a professional astrologer and literary editor. Below are a Russian daily astrological forecast and a machine translation into %s. Rewrite the %s translation into a polished, natural %s text: fix grammar, word order and style, use consistent astrological terminology, keep the meaning and all facts, keep 2–3 paragraphs and approximately the same length (700–1000 characters). Do not add facts, do not shorten the forecast. Plain text only: no markdown, no headings, no bullet lists. Write ONLY in %s (Latin script), without Russian or Chinese/Japanese/Korean characters.

RUSSIAN SOURCE:
%s

MACHINE TRANSLATION:
%s

Return only the polished %s text.`, name, name, name, name, ru, draft, name)
}

func dailyPolishDraft(t fileTask, ru, draft, lang string) (string, string, error) {
	return interpretWithPromptLang(t.Params, dailyPolishPrompt(ru, draft, lang), lang)
}

// dailyRollingTarget — один файл пояса (Москва + 23 зоны).
type dailyRollingTarget struct {
	off      int
	loc      *time.Location
	path     string
	isMoscow bool
	want     []string
	today    string
}

func dailyRollingTargets(outPath string, cfg dailyRollingConfig, now time.Time) []dailyRollingTarget {
	msk, err := time.LoadLocation(dailyDefaultTZ)
	if err != nil {
		msk = time.FixedZone("MSK", 3*3600)
	}
	targets := []dailyRollingTarget{{
		off: dailyZoneMoscow, loc: msk, path: outPath, isMoscow: true,
		want:  dailyWindowDays(now, msk, cfg.past, cfg.future),
		today: now.In(msk).Format("2006-01-02"),
	}}
	for _, off := range dailyZoneOffsets() {
		loc := dailyZoneLoc(off)
		targets = append(targets, dailyRollingTarget{
			off: off, loc: loc, path: dailyZonePath(outPath, off),
			want:  dailyWindowDays(now, loc, cfg.past, cfg.future),
			today: now.In(loc).Format("2006-01-02"),
		})
	}
	return targets
}

// dailyRollingCal — календарь одного пояса на весь горизонт (в памяти).
type dailyRollingCal struct {
	all   []astro.CompactEvent
	byDay map[string][]astro.CompactEvent
	loc   *time.Location
}

// dailyRollingCalendar — считает календарь один раз в UTC и сдвигает его в
// пояс каждого target.
func dailyRollingCalendar(targets []dailyRollingTarget) (map[int]*dailyRollingCal, error) {
	unionStart, unionEnd := "", ""
	for _, tg := range targets {
		if len(tg.want) == 0 {
			continue
		}
		if unionStart == "" || tg.want[0] < unionStart {
			unionStart = tg.want[0]
		}
		if unionEnd == "" || tg.want[len(tg.want)-1] > unionEnd {
			unionEnd = tg.want[len(tg.want)-1]
		}
	}
	if unionStart == "" {
		return map[int]*dailyRollingCal{}, nil
	}
	allUTC, _, err := dailyComputeCalendar([]string{unionStart, unionEnd}, time.UTC)
	if err != nil {
		return nil, err
	}
	out := make(map[int]*dailyRollingCal, len(targets))
	for _, tg := range targets {
		shifted := shiftCompactEvents(allUTC, time.UTC, tg.loc)
		out[tg.off] = &dailyRollingCal{
			all:   shifted,
			byDay: groupEventsByDay(shifted, tg.loc),
			loc:   tg.loc,
		}
	}
	return out, nil
}

// dailyRollingEnsure — подтягивает детерминированные поля (события, текст на
// всех 7 языках) для всех дней горизонта. Возвращает true, если были правки.
func dailyRollingEnsure(t fileTask, targets []dailyRollingTarget, cals map[int]*dailyRollingCal, city string, withContext bool, now time.Time) bool {
	changedAny := false
	for _, tg := range targets {
		cal := cals[tg.off]
		if cal == nil {
			continue
		}
		if func() (changed bool) {
			dailyZoneFileMu.Lock()
			defer dailyZoneFileMu.Unlock()
			df, have := dailyLoadAndPrune(tg.path, city, tg.want)
			dirty := false
			for _, d := range tg.want {
				dd, ok := have[d]
				if !ok {
					dd = dailyDay{Date: d}
				}
				dailyDayNormalizeLangs(&dd)
				missingText := false
				for _, lang := range dailyLangs {
					if strings.TrimSpace(dd.Texts[lang]) == "" {
						missingText = true
						break
					}
				}
				if !ok || len(dd.Events) == 0 || missingText || (withContext && len(dd.Context) == 0 && len(cal.byDay[d]) > 0) {
					implementDailyDay(&dd, d, cal.byDay[d], cal.all, tg.loc, withContext)
					have[d] = dd
					dirty = true
				}
			}
			if !dirty {
				return false
			}
			dailyBuildDays(df, have, tg.want)
			df.UpdatedAt = now.UTC().Format(time.RFC3339)
			df.City = city
			if tg.isMoscow {
				df.TZ = dailyDefaultTZ
				df.UTCOffset = float64(dailyZoneMoscow)
				df.TimezoneStep = 1
				df.Zones = dailyZoneOffsets()
			} else {
				df.TZ = tg.loc.String()
				df.UTCOffset = float64(tg.off)
			}
			saveDailyFile(tg.path, df)
			return true
		}() {
			changedAny = true
		}
	}
	return changedAny
}

type dailyRollingUnit struct {
	tg   dailyRollingTarget
	date string
	prio int // 0 сегодня, 1 будущие, 2 прошлые
	lang string
}

func dailyRollingDatePrio(today, date string) int {
	if date == today {
		return 0
	}
	if date > today {
		return 1
	}
	return 2
}

// dailyRollingReadDay — копия дня из файла (под мьютексом).
func dailyRollingReadDay(path, date, city string) (dailyDay, bool) {
	dailyZoneFileMu.Lock()
	defer dailyZoneFileMu.Unlock()
	df := loadDailyFile(path, city)
	for _, d := range df.Days {
		if d.Date == date {
			dailyDayNormalizeLangs(&d)
			return d, true
		}
	}
	return dailyDay{}, false
}

// dailyRollingUpdateDay — читает файл, применяет fn к дню, сохраняет.
func dailyRollingUpdateDay(tg dailyRollingTarget, date, city string, fn func(*dailyDay)) error {
	dailyZoneFileMu.Lock()
	defer dailyZoneFileMu.Unlock()
	df := loadDailyFile(tg.path, city)
	found := false
	for i := range df.Days {
		if df.Days[i].Date == date {
			fn(&df.Days[i])
			dailyDayNormalizeLangs(&df.Days[i])
			found = true
			break
		}
	}
	if !found {
		dd := dailyDay{Date: date, TZ: tg.loc.String(), UTCOffset: dailyUTCOffset(date, tg.loc)}
		fn(&dd)
		dailyDayNormalizeLangs(&dd)
		df.Days = append(df.Days, dd)
		sort.Slice(df.Days, func(i, j int) bool { return df.Days[i].Date < df.Days[j].Date })
	}
	df.UpdatedAt = time.Now().UTC().Format(time.RFC3339)
	df.City = city
	if tg.isMoscow {
		df.TZ = dailyDefaultTZ
		df.UTCOffset = float64(dailyZoneMoscow)
		df.TimezoneStep = 1
		df.Zones = dailyZoneOffsets()
	} else {
		df.TZ = tg.loc.String()
		df.UTCOffset = float64(tg.off)
	}
	saveDailyFile(tg.path, df)
	return nil
}

// dailyRollingRUUnits — все недостающие RU-единицы, отсортированные по
// приоритету ближайших дат.
func dailyRollingRUUnits(targets []dailyRollingTarget, city string) []dailyRollingUnit {
	var units []dailyRollingUnit
	for _, tg := range targets {
		dailyZoneFileMu.Lock()
		df := loadDailyFile(tg.path, city)
		byDate := map[string]dailyDay{}
		for _, d := range df.Days {
			dailyDayNormalizeLangs(&d)
			byDate[d.Date] = d
		}
		dailyZoneFileMu.Unlock()
		for _, d := range tg.want {
			dd, ok := byDate[d]
			if !ok || strings.TrimSpace(dd.Interpretations["ru"]) == "" || len(dd.Events) == 0 || strings.TrimSpace(dd.Texts["ru"]) == "" {
				units = append(units, dailyRollingUnit{tg: tg, date: d, prio: dailyRollingDatePrio(tg.today, d)})
			}
		}
	}
	sort.SliceStable(units, func(i, j int) bool {
		if units[i].prio != units[j].prio {
			return units[i].prio < units[j].prio
		}
		if units[i].date != units[j].date {
			return units[i].date < units[j].date
		}
		return units[i].tg.off < units[j].tg.off
	})
	return units
}

// dailyRollingNextRU — ближайшая недостающая RU-единица.
func dailyRollingNextRU(targets []dailyRollingTarget, city string) (dailyRollingUnit, bool) {
	units := dailyRollingRUUnits(targets, city)
	if len(units) == 0 {
		return dailyRollingUnit{}, false
	}
	return units[0], true
}

// dailyRollingMissingDrafts — несделанные Google-черновики для готового RU.
func dailyRollingMissingDrafts(targets []dailyRollingTarget, city string, langs []string) []dailyRollingUnit {
	var units []dailyRollingUnit
	for _, tg := range targets {
		dailyZoneFileMu.Lock()
		df := loadDailyFile(tg.path, city)
		byDate := map[string]dailyDay{}
		for _, d := range df.Days {
			dailyDayNormalizeLangs(&d)
			byDate[d.Date] = d
		}
		dailyZoneFileMu.Unlock()
		for _, d := range tg.want {
			dd, ok := byDate[d]
			if !ok || strings.TrimSpace(dd.Interpretations["ru"]) == "" {
				continue
			}
			for _, lang := range langs {
				if lang == "ru" || dailyUnitCooling(tg.off, d, lang) {
					continue
				}
				if strings.TrimSpace(dd.Interpretations[lang]) == "" {
					units = append(units, dailyRollingUnit{tg: tg, date: d, prio: dailyRollingDatePrio(tg.today, d), lang: lang})
				}
			}
		}
	}
	sort.SliceStable(units, func(i, j int) bool {
		if units[i].prio != units[j].prio {
			return units[i].prio < units[j].prio
		}
		if units[i].date != units[j].date {
			return units[i].date < units[j].date
		}
		if units[i].tg.off != units[j].tg.off {
			return units[i].tg.off < units[j].tg.off
		}
		return units[i].lang < units[j].lang
	})
	return units
}

// dailyRollingPolishUnits — все единицы с черновиком, ожидающим вычитки
// Gemma, отсортированные по приоритету ближайших дат.
func dailyRollingPolishUnits(targets []dailyRollingTarget, city string, langs []string) []dailyRollingUnit {
	var units []dailyRollingUnit
	for _, tg := range targets {
		dailyZoneFileMu.Lock()
		df := loadDailyFile(tg.path, city)
		byDate := map[string]dailyDay{}
		for _, d := range df.Days {
			dailyDayNormalizeLangs(&d)
			byDate[d.Date] = d
		}
		dailyZoneFileMu.Unlock()
		for _, d := range tg.want {
			dd, ok := byDate[d]
			if !ok || strings.TrimSpace(dd.Interpretations["ru"]) == "" {
				continue
			}
			for _, lang := range langs {
				if lang == "ru" {
					continue
				}
				if strings.TrimSpace(dd.Interpretations[lang]) == "" {
					continue // сначала Google-черновик
				}
				if dd.InterpretationState[lang] == dailyStatePolished {
					continue
				}
				units = append(units, dailyRollingUnit{tg: tg, date: d, prio: dailyRollingDatePrio(tg.today, d), lang: lang})
			}
		}
	}
	sort.SliceStable(units, func(i, j int) bool {
		if units[i].prio != units[j].prio {
			return units[i].prio < units[j].prio
		}
		if units[i].date != units[j].date {
			return units[i].date < units[j].date
		}
		if units[i].tg.off != units[j].tg.off {
			return units[i].tg.off < units[j].tg.off
		}
		return units[i].lang < units[j].lang
	})
	return units
}

// dailyRollingNextPolish — ближайшая единица с черновиком.
func dailyRollingNextPolish(targets []dailyRollingTarget, city string, langs []string) (dailyRollingUnit, bool) {
	units := dailyRollingPolishUnits(targets, city, langs)
	if len(units) == 0 {
		return dailyRollingUnit{}, false
	}
	return units[0], true
}

// dailyRollingUnitStillNeeds — перепроверка единицы перед вызовом модели
// (файл мог измениться ленивой генерацией или предыдущим шагом).
func dailyRollingUnitStillNeeds(targets []dailyRollingTarget, city string, u dailyRollingUnit, mode string) bool {
	var tg *dailyRollingTarget
	for i := range targets {
		if targets[i].off == u.tg.off {
			tg = &targets[i]
			break
		}
	}
	if tg == nil {
		return false
	}
	dd, ok := dailyRollingReadDay(tg.path, u.date, city)
	if !ok {
		return mode == "ru"
	}
	switch mode {
	case "ru":
		return strings.TrimSpace(dd.Interpretations["ru"]) == ""
	case "polish":
		return strings.TrimSpace(dd.Interpretations[u.lang]) != "" &&
			dd.InterpretationState[u.lang] != dailyStatePolished
	}
	return false
}

// dailyRollingProcessRU — одна RU-генерация Gemma.
func dailyRollingProcessRU(t fileTask, unit dailyRollingUnit, cals map[int]*dailyRollingCal, city string, withContext bool) (string, error) {
	cal := cals[unit.tg.off]
	if cal == nil {
		return "", fmt.Errorf("нет календаря для пояса %d", unit.tg.off)
	}
	events := cal.byDay[unit.date]
	ctx := dailyContextFor(unit.date, cal.all, unit.tg.loc)
	text, model, err := interpretDay(t, unit.date, events, ctx, unit.tg.loc)
	if err != nil {
		return "", err
	}
	err = dailyRollingUpdateDay(unit.tg, unit.date, city, func(dd *dailyDay) {
		dailyDayNormalizeLangs(dd)
		implementDailyDay(dd, unit.date, events, cal.all, unit.tg.loc, withContext)
		dd.Interpretations["ru"] = text
		dd.InterpretationState["ru"] = dailyStateGemma
		dd.Interpretation = text
		dd.Model = model
		dd.FetchedAt = time.Now().UTC().Format(time.RFC3339)
	})
	if err != nil {
		return "", err
	}
	return model, nil
}

// dailyRollingProcessDraft — Google-черновик для одной единицы.
func dailyRollingProcessDraft(unit dailyRollingUnit, city string) error {
	dd, ok := dailyRollingReadDay(unit.tg.path, unit.date, city)
	if !ok {
		return fmt.Errorf("день %s не найден", unit.date)
	}
	ru := strings.TrimSpace(dd.Interpretations["ru"])
	if ru == "" {
		return fmt.Errorf("нет RU для перевода")
	}
	tr, err := dailyGoogleTranslate(ru, unit.lang)
	if err != nil {
		return err
	}
	return dailyRollingUpdateDay(unit.tg, unit.date, city, func(d *dailyDay) {
		dailyDayNormalizeLangs(d)
		d.Interpretations[unit.lang] = tr
		d.InterpretationState[unit.lang] = dailyStateDraft
		if unit.lang == "en" {
			d.InterpretationEN = tr
		}
		d.FetchedAt = time.Now().UTC().Format(time.RFC3339)
	})
}

// dailyRollingProcessPolish — вычитка черновика локальной Gemma.
func dailyRollingProcessPolish(t fileTask, unit dailyRollingUnit, city string) (string, error) {
	dd, ok := dailyRollingReadDay(unit.tg.path, unit.date, city)
	if !ok {
		return "", fmt.Errorf("день %s не найден", unit.date)
	}
	ru := strings.TrimSpace(dd.Interpretations["ru"])
	draft := strings.TrimSpace(dd.Interpretations[unit.lang])
	if ru == "" || draft == "" {
		return "", fmt.Errorf("нет исходника/черновика")
	}
	text, model, err := dailyPolishDraft(t, ru, draft, unit.lang)
	if err != nil {
		return "", err
	}
	if prob := dailyTextProblem(text, unit.lang); prob != "" {
		return "", fmt.Errorf("вычитка отбракована: %s", prob)
	}
	err = dailyRollingUpdateDay(unit.tg, unit.date, city, func(d *dailyDay) {
		dailyDayNormalizeLangs(d)
		d.Interpretations[unit.lang] = text
		d.InterpretationState[unit.lang] = dailyStatePolished
		if unit.lang == "en" {
			d.InterpretationEN = text
		}
		d.FetchedAt = time.Now().UTC().Format(time.RFC3339)
	})
	if err != nil {
		return "", err
	}
	return model, nil
}

// dailyRollingWorkAllowed — можно ли продолжать работу прямо сейчас.
// Окно и приоритеты пересчитываются на каждом шаге: в 03:00 при отсутствии
// статей/Вики daily продолжает работать в резервном часе, а не встаёт.
func dailyRollingWorkAllowed(cfg dailyRollingConfig, _ time.Time) bool {
	ok, _ := dailyRollingMode(cfg, time.Now())
	return ok
}

// processDailyRolling — один цикл непрерывной работы в пределах текущего
// окна/приоритета. Возвращает ошибку последнего сбоя Gemma (для таймера/лога).
func processDailyRolling(t fileTask, now time.Time) error {
	cfg := dailyRollingParseConfig(t.Params)
	ok, _ := dailyRollingMode(cfg, now)
	if !ok {
		return nil
	}
	p := t.Params
	city := dailyStr(p, "city", dailyDefaultCity)
	outPath := dailyStr(p, "out_file", dailyDefaultOut)
	withContext := dailyBool(p, "context_prev", true)
	langs := dailyTaskLangs(p)

	targets := dailyRollingTargets(outPath, cfg, now)

	// Быстрая проверка: есть ли вообще работа. Если всё заполнено — выходим
	// без пересчёта календаря.
	needCal := false
	for _, tg := range targets {
		dailyZoneFileMu.Lock()
		df := loadDailyFile(tg.path, city)
		byDate := map[string]dailyDay{}
		for _, d := range df.Days {
			dailyDayNormalizeLangs(&d)
			byDate[d.Date] = d
		}
		dailyZoneFileMu.Unlock()
		for _, d := range tg.want {
			dd, ok := byDate[d]
			if !ok || len(dd.Events) == 0 || strings.TrimSpace(dd.Texts["ru"]) == "" {
				needCal = true
				break
			}
			for _, lang := range langs {
				if strings.TrimSpace(dd.Texts[lang]) == "" {
					needCal = true
					break
				}
			}
			if strings.TrimSpace(dd.Interpretations["ru"]) == "" && !dailyUnitCooling(tg.off, d, "ru") {
				needCal = true
				break
			}
			for _, lang := range langs {
				if lang == "ru" || dailyUnitCooling(tg.off, d, lang) {
					continue
				}
				if strings.TrimSpace(dd.Interpretations[lang]) == "" || dd.InterpretationState[lang] != dailyStatePolished {
					needCal = true
					break
				}
			}
			if needCal {
				break
			}
		}
		if needCal {
			break
		}
	}
	if !needCal {
		return nil
	}

	cals, err := dailyRollingCalendar(targets)
	if err != nil {
		log.Printf("Задачи: %s — календарь для rolling: %v", t.ID, err)
		return fmt.Errorf("календарь: %w", err)
	}
	dailyRollingEnsure(t, targets, cals, city, withContext, now)

	notified := false
	lastErr := error(nil)
	reportLLMErr := func(err error) {
		lastErr = err
		if !notified {
			notified = true
			dailyNotifyOwner("Ежедневные прогнозы: Gemma недоступна", fmt.Sprintf("Локальная модель не ответила: %v. Генерация/вычитка продолжится при следующей попытке.", err))
		}
	}

	// 1. RU на весь горизонт: приоритет ближайших дат.
	ruUnits := dailyRollingRUUnits(targets, city)
	for _, unit := range ruUnits {
		if !dailyRollingWorkAllowed(cfg, now) {
			return lastErr
		}
		if !dailyRollingUnitStillNeeds(targets, city, unit, "ru") || dailyUnitCooling(unit.tg.off, unit.date, "ru") {
			continue
		}
		release, err := dailyLLMAcquire("daily")
		if err != nil {
			return err
		}
		if err := dailyGemmaProbe(); err != nil {
			if release != nil {
				release()
			}
			reportLLMErr(err)
			return err
		}
		model, err := dailyRollingProcessRU(t, unit, cals, city, withContext)
		if release != nil {
			release()
		}
		if err != nil {
			log.Printf("Задачи: %s — RU %s off=%d: %v", t.ID, unit.date, unit.tg.off, err)
			if perr := dailyGemmaProbe(); perr != nil {
				reportLLMErr(perr)
				return perr
			}
			// Модель жива, но конкретная единица не прошла проверку/ответ —
			// не застреваем на ней: кулдаун 1 час, идём к следующей.
			dailyMarkUnitFail(unit.tg.off, unit.date, "ru")
			lastErr = err
			continue
		}
		log.Printf("Задачи: %s — RU %s UTC%+d: %s", t.ID, unit.date, unit.tg.off, model)
		notified = false
		// Сразу делаем Google-черновики для готового дня (быстро).
		for _, lang := range langs {
			if lang == "ru" {
				continue
			}
			_ = dailyRollingProcessDraft(dailyRollingUnit{tg: unit.tg, date: unit.date, lang: lang}, city)
		}
	}

	// 2. Добираем Google-черновики на весь готовый RU-горизонт.
	for pass := 0; pass < 3; pass++ {
		units := dailyRollingMissingDrafts(targets, city, langs)
		if len(units) == 0 {
			break
		}
		progress := false
		for _, unit := range units {
			if !dailyRollingWorkAllowed(cfg, now) {
				return lastErr
			}
			if err := dailyRollingProcessDraft(unit, city); err != nil {
				log.Printf("Задачи: %s — Google-черновик %s %s UTC%+d: %v", t.ID, unit.lang, unit.date, unit.tg.off, err)
				dailyMarkUnitFail(unit.tg.off, unit.date, unit.lang)
				continue
			}
			progress = true
		}
		if !progress {
			break
		}
	}

	// 3. Gemma-вычитка черновиков: день×язык×пояс, ближайшие даты первыми.
	polishUnits := dailyRollingPolishUnits(targets, city, langs)
	for _, unit := range polishUnits {
		if !dailyRollingWorkAllowed(cfg, now) {
			return lastErr
		}
		if !dailyRollingUnitStillNeeds(targets, city, unit, "polish") || dailyUnitCooling(unit.tg.off, unit.date, unit.lang) {
			continue
		}
		release, err := dailyLLMAcquire("daily")
		if err != nil {
			return err
		}
		if err := dailyGemmaProbe(); err != nil {
			if release != nil {
				release()
			}
			reportLLMErr(err)
			return err
		}
		model, err := dailyRollingProcessPolish(t, unit, city)
		if release != nil {
			release()
		}
		if err != nil {
			log.Printf("Задачи: %s — вычитка %s %s UTC%+d: %v", t.ID, unit.lang, unit.date, unit.tg.off, err)
			if perr := dailyGemmaProbe(); perr != nil {
				reportLLMErr(perr)
				return perr
			}
			dailyMarkUnitFail(unit.tg.off, unit.date, unit.lang)
			lastErr = err
			continue
		}
		log.Printf("Задачи: %s — вычитка %s %s UTC%+d: %s", t.ID, unit.lang, unit.date, unit.tg.off, model)
		notified = false
	}
	return lastErr
}

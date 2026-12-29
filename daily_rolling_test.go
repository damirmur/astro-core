package main

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/damirmur/swisseph_build/pkg/astro"
)

func TestDailyTextWithContextLangAll(t *testing.T) {
	loc, _ := time.LoadLocation(dailyDefaultTZ)
	ld := 10
	events := []astro.CompactEvent{{Date: "2026-12-28T10:00", Type: "lunD", Sign: &ld}}
	wantWeekday := map[string]string{
		"ru": "Понедельник", "en": "Monday", "fr": "Lundi", "de": "Montag",
		"es": "Lunes", "pt-br": "Segunda-feira", "it": "Lunedì",
	}
	wantTime := map[string]string{
		"ru": "Время (мск)", "en": "Time (MSK)", "fr": "Heure (MSK)",
		"de": "Zeit (MSK)", "es": "Hora (MSK)", "pt-br": "Hora (MSK)", "it": "Ora (MSK)",
	}
	for _, lang := range dailyLangs {
		text := dailyTextWithContextLang("2026-12-28", events, nil, loc, lang)
		lines := strings.Split(text, "\n")
		if len(lines) < 2 || lines[1] != wantWeekday[lang] {
			t.Fatalf("%s: день недели %q, текст:\n%s", lang, lines, text)
		}
		if !strings.Contains(text, wantTime[lang]) {
			t.Fatalf("%s: нет подписи времени %q:\n%s", lang, wantTime[lang], text)
		}
		if !strings.Contains(text, dailyLunarUnit(lang)) {
			t.Fatalf("%s: нет единицы лунного дня: %s", lang, text)
		}
	}
	// RU/EN сохраняют прежний формат.
	if got := dailyTextWithContextLang("2026-12-28", events, nil, loc, "ru"); !strings.Contains(got, "10 л.д., II четверть") {
		t.Fatalf("RU-формат изменился: %q", got)
	}
	if got := dailyTextWithContextLang("2026-12-28", events, nil, loc, "en"); !strings.Contains(got, "10 l.d., second quarter") {
		t.Fatalf("EN-формат изменился: %q", got)
	}
}

func TestDailyTaskLangs(t *testing.T) {
	got := dailyTaskLangs(nil)
	if strings.Join(got, ",") != "ru,en,fr,de,es,pt-br,it" {
		t.Fatalf("по умолчанию: %v", got)
	}
	got = dailyTaskLangs(map[string]any{"languages": []any{"fr", "ru", "fr", "xx", "de"}})
	if strings.Join(got, ",") != "ru,fr,de" {
		t.Fatalf("custom: %v", got)
	}
	if dailyGoogleLang("pt-br") != "pt" || dailyGoogleLang("fr") != "fr" {
		t.Fatal("код Google для pt-br")
	}
}

func TestDailyDayNormalizeAndMerge(t *testing.T) {
	d := dailyDay{Interpretation: "ру", InterpretationEN: "en", Text: "т", TextEN: "t"}
	dailyDayNormalizeLangs(&d)
	if d.Interpretations["ru"] != "ру" || d.Interpretations["en"] != "en" {
		t.Fatalf("карта интерпретаций: %+v", d.Interpretations)
	}
	if d.InterpretationState["ru"] != dailyStateGemma || d.InterpretationState["en"] != dailyStatePolished {
		t.Fatalf("статусы: %+v", d.InterpretationState)
	}
	if d.Texts["ru"] != "т" || d.Texts["en"] != "t" {
		t.Fatalf("тексты: %+v", d.Texts)
	}
	cur := dailyDay{FetchedAt: "2026-12-28T01:00:00Z", Interpretations: map[string]string{"ru": "ру"}}
	gen := dailyDay{FetchedAt: "2026-12-28T01:01:00Z", Interpretations: map[string]string{"fr": "fr"},
		InterpretationState: map[string]string{"fr": dailyStateDraft}}
	m := dailyMergeDay(cur, gen)
	if m.Interpretations["ru"] != "ру" || m.Interpretations["fr"] != "fr" || m.InterpretationState["fr"] != dailyStateDraft {
		t.Fatalf("слияние языков: %+v %+v", m.Interpretations, m.InterpretationState)
	}
}

func TestDailyRollingMode(t *testing.T) {
	pending := false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/internal/llm-pending" {
			_ = json.NewEncoder(w).Encode(map[string]any{"pending": pending, "busy": false})
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	defer srv.Close()
	t.Setenv("SITE_CLOUD_URL", srv.URL)
	t.Setenv("NOTIFY_KEY", "k")

	msk, _ := time.LoadLocation(dailyDefaultTZ)
	cfg := dailyRollingParseConfig(nil)
	at := func(h, m int) time.Time { return time.Date(2026, 12, 28, h, m, 0, 0, msk) }

	ok, dl := dailyRollingMode(cfg, at(1, 30))
	if !ok || !dl.Equal(at(3, 0)) {
		t.Fatalf("01:30: ok=%v deadline=%v", ok, dl)
	}
	// 03:30: при ожидающих статьях/Вики — слот им; иначе daily до 04:00.
	pending = true
	if ok, _ := dailyRollingMode(cfg, at(3, 30)); ok {
		t.Fatal("03:30 при pending=true daily не должен работать")
	}
	pending = false
	if ok, dl := dailyRollingMode(cfg, at(3, 30)); !ok || !dl.Equal(at(4, 0)) {
		t.Fatalf("03:30 при pending=false: ok=%v deadline=%v", ok, dl)
	}
	// Днём — только при отсутствии ожидающих статей/Вики.
	pending = true
	if ok, _ := dailyRollingMode(cfg, at(12, 0)); ok {
		t.Fatal("12:00 при pending=true daily не должен работать")
	}
	pending = false
	if ok, dl := dailyRollingMode(cfg, at(12, 0)); !ok || !dl.IsZero() {
		t.Fatalf("12:00 при pending=false: ok=%v deadline=%v", ok, dl)
	}
}

func TestDailyGoogleTranslateMock(t *testing.T) {
	calls := 0
	var gotTL string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		gotTL = r.URL.Query().Get("tl")
		q := r.URL.Query().Get("q")
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode([]any{"FR:" + q})
	}))
	defer srv.Close()
	old := dailyGoogleEndpoint
	dailyGoogleEndpoint = srv.URL + "?client=dict-chrome-ex"
	defer func() { dailyGoogleEndpoint = old }()

	got, err := dailyGoogleTranslate("Прогноз дня", "fr")
	if err != nil || got != "FR:Прогноз дня" || gotTL != "fr" {
		t.Fatalf("перевод %q err=%v tl=%q", got, err, gotTL)
	}
	_, err = dailyGoogleTranslate("Прогноз дня", "pt-br")
	if err != nil || gotTL != "pt" {
		t.Fatalf("pt-br должен идти как pt: tl=%q err=%v", gotTL, err)
	}
	// Длинный текст режется на чанки, каждый переводится отдельно.
	calls = 0
	long := strings.Repeat("Предложение для проверки. ", 100)
	if _, err := dailyGoogleTranslate(long, "de"); err != nil || calls < 2 {
		t.Fatalf("чанки: calls=%d err=%v", calls, err)
	}
}

func TestDailyGoogleTranslateRetry(t *testing.T) {
	oldEndpoint, oldAttempts, oldDelay := dailyGoogleEndpoint, dailyGoogleAttempts, dailyGoogleRetryDelay
	t.Cleanup(func() {
		dailyGoogleEndpoint, dailyGoogleAttempts, dailyGoogleRetryDelay = oldEndpoint, oldAttempts, oldDelay
	})
	dailyGoogleRetryDelay = 0

	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		switch calls {
		case 1:
			w.WriteHeader(http.StatusServiceUnavailable)
		case 2:
			w.Write([]byte(`[""]`))
		default:
			w.Write([]byte(`["Перевод"]`))
		}
	}))
	defer srv.Close()
	dailyGoogleEndpoint = srv.URL + "?client=dict-chrome-ex"

	got, err := dailyGoogleTranslate("Исходник", "fr")
	if err != nil || got != "Перевод" || calls != 3 {
		t.Fatalf("ретраи: got=%q err=%v calls=%d", got, err, calls)
	}

	// Пустой перевод на всех попытках — понятная ошибка с телом ответа.
	calls = 0
	empty := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		w.Write([]byte(`[null]`))
	}))
	defer empty.Close()
	dailyGoogleEndpoint = empty.URL + "?client=dict-chrome-ex"
	_, err = dailyGoogleTranslate("Исходник", "fr")
	if err == nil || !strings.Contains(err.Error(), "пустой перевод") || calls != dailyGoogleAttempts {
		t.Fatalf("постоянный пустой ответ: err=%v calls=%d", err, calls)
	}

	// Битый JSON ретраится.
	calls = 0
	badJSON := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if calls == 1 {
			w.Write([]byte(`<html>bad gateway</html>`))
			return
		}
		w.Write([]byte(`["Перевод"]`))
	}))
	defer badJSON.Close()
	dailyGoogleEndpoint = badJSON.URL + "?client=dict-chrome-ex"
	if got, err := dailyGoogleTranslate("Исходник", "de"); err != nil || got != "Перевод" || calls != 2 {
		t.Fatalf("битый JSON: got=%q err=%v calls=%d", got, err, calls)
	}

	// 400 (не 429) — постоянная ошибка, без ретраев.
	calls = 0
	badReq := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		w.WriteHeader(http.StatusBadRequest)
	}))
	defer badReq.Close()
	dailyGoogleEndpoint = badReq.URL + "?client=dict-chrome-ex"
	_, err = dailyGoogleTranslate("Исходник", "it")
	if err == nil || !strings.Contains(err.Error(), "HTTP 400") || calls != 1 {
		t.Fatalf("HTTP 400: err=%v calls=%d", err, calls)
	}
}

func TestDailyPolishPrompt(t *testing.T) {
	p := dailyPolishPrompt("Русский исходник.", "English draft.", "fr")
	for _, want := range []string{"French", "Русский исходник.", "English draft.", "Return only the polished French text"} {
		if !strings.Contains(p, want) {
			t.Fatalf("в промпте нет %q:\n%s", want, p)
		}
	}
}

func TestDailyTextProblemOtherLangs(t *testing.T) {
	frGood := "La journee sera calme et propice aux rencontres. Le matin, la Lune est en Verseau et vous pourrez avancer dans vos projets avec confiance. Le soir, prenez le temps de vous reposer et de reflechir a vos objectifs. Takeaway: gardez votre equilibre."
	if prob := dailyTextProblem(frGood, "fr"); prob != "" {
		t.Fatalf("годный французский текст отбракован: %s", prob)
	}
	frRu := "День будет спокойным и подходящим для встреч. Утром Луна в Водолее, можно двигаться к целям. Вечером отдохните и подведите итоги."
	if prob := dailyTextProblem(frRu, "fr"); prob == "" {
		t.Fatal("русский текст на fr должен быть отбракован")
	}
	deGood := "Der Tag wird ruhig und gut für Begegnungen sein. Am Morgen steht der Mond im Wassermann und Sie können Ihre Pläne mit Vertrauen voranbringen. Am Abend nehmen Sie sich Zeit für Ruhe und Gedanken. Fazit: bleiben Sie im Gleichgewicht."
	if prob := dailyTextProblem(deGood, "de"); prob != "" {
		t.Fatalf("годный немецкий текст отбракован: %s", prob)
	}
	deRu := "День будет спокойным. Утром Луна в Водолее, можно двигаться к целям. Вечером отдохните и подведите итоги."
	if prob := dailyTextProblem(deRu, "de"); prob == "" {
		t.Fatal("русский текст на de должен быть отбракован")
	}
	note := dailyLangRetryNote("fr", "кириллица")
	if !strings.Contains(note, "French") || strings.Contains(note, "только на русском") {
		t.Fatalf("retry-note для fr неверный: %s", note)
	}
}

func TestDailyTextChunksHardSplit(t *testing.T) {
	long := strings.Repeat("слово", 400) // без знаков препинания
	chunks := dailyTextChunks(long, 600)
	if len(chunks) < 2 {
		t.Fatalf("длинное предложение не разбито: %d", len(chunks))
	}
	for i, ch := range chunks {
		if n := len([]rune(ch)); n > 600 {
			t.Fatalf("чанк %d длиннее 600 рун: %d", i, n)
		}
	}
}

func TestDailyNotifyOwnerPost(t *testing.T) {
	var gotPath, gotKey string
	var body map[string]string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		gotKey = r.Header.Get("X-Internal-Key")
		raw, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(raw, &body)
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()
	t.Setenv("SITE_CLOUD_URL", srv.URL)
	t.Setenv("NOTIFY_KEY", "nk")
	dailyNotifyMu.Lock()
	dailyNotifyMap = map[string]time.Time{}
	dailyNotifyMu.Unlock()
	dailyNotifyOwner("Тема", "Текст")
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) && gotPath == "" {
		time.Sleep(10 * time.Millisecond)
	}
	if gotPath != "/internal/notify" || gotKey != "nk" || body["subject"] != "Тема" {
		t.Fatalf("path=%q key=%q body=%v", gotPath, gotKey, body)
	}
}

package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestHoroscopeSignBySlug(t *testing.T) {
	cases := map[string]struct {
		idx int
		ok  bool
	}{
		"scorpio":    {7, true},
		" Скорпион ": {7, true},
		"7":          {7, true},
		"aries":      {0, true},
		"pisces":     {11, true},
		"12":         {0, false},
		"":           {0, false},
		"мусор":      {0, false},
	}
	for in, want := range cases {
		d, ok := horoscopeSignBySlug(in)
		if ok != want.ok || (ok && d.Idx != want.idx) {
			t.Errorf("horoscopeSignBySlug(%q) = %d,%v; ожидалось %d,%v", in, d.Idx, ok, want.idx, want.ok)
		}
	}
}

func TestHoroscopeParseAndValidateSections(t *testing.T) {
	long := strings.Repeat("Спокойный день располагает к внимательным решениям. ", 12)
	short := strings.Repeat("Спокойный день. ", 20)
	sec := horoscopeSections{General: long, Love: short, Work: short, Health: short}
	if prob := horoscopeValidateSections(sec, "ru"); prob != "" {
		t.Fatalf("валидный текст отбракован: %s", prob)
	}
	sec.Work = "коротко"
	if prob := horoscopeValidateSections(sec, "ru"); !strings.Contains(prob, "work") {
		t.Fatalf("короткий блок не отловлен: %q", prob)
	}
	sec.Work = short
	sec.Love = "This is an English sentence with too many English stop words in a Russian forecast text for today"
	if prob := horoscopeValidateSections(sec, "ru"); prob == "" {
		t.Fatalf("английский текст в RU-блоке не отловлен")
	}
	raw := "```json\n" + `{"general":"a","love":"b","work":"c","health":"d"}` + "\n```"
	got, err := horoscopeParseSections(raw)
	if err != nil || got.General != "a" || got.Health != "d" {
		t.Fatalf("parse: %+v %v", got, err)
	}
}

func TestHoroscopeWindowDatesPriority(t *testing.T) {
	loc := dailySignLoc(dailyZoneMoscow)
	now := time.Date(2026, 12, 29, 10, 0, 0, 0, loc)
	dates, today := horoscopeWindowDates(now, 1, 2)
	if today != "2026-12-29" {
		t.Fatalf("today=%s", today)
	}
	want := []string{"2026-12-29", "2026-12-30", "2026-12-31", "2026-12-28"}
	if strings.Join(dates, ",") != strings.Join(want, ",") {
		t.Fatalf("порядок дат: %v, ожидалось %v", dates, want)
	}
}

func TestHoroscopePrune(t *testing.T) {
	t.Setenv("HOROSCOPE_STORE_DIR", t.TempDir())
	loc := dailySignLoc(dailyZoneMoscow)
	now := time.Date(2026, 12, 29, 10, 0, 0, 0, loc)
	for _, d := range []string{"2026-12-27", "2026-12-28", "2026-12-29", "2027-01-05", "2027-01-06"} {
		if err := os.MkdirAll(horoscopeDailyDirPath(d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	horoscopePrune(now, 1, 7)
	for _, d := range []string{"2026-12-27", "2027-01-06"} {
		if _, err := os.Stat(horoscopeDailyDirPath(d)); !os.IsNotExist(err) {
			t.Errorf("каталог %s не удалён", d)
		}
	}
	for _, d := range []string{"2026-12-28", "2026-12-29", "2027-01-05"} {
		if _, err := os.Stat(horoscopeDailyDirPath(d)); err != nil {
			t.Errorf("каталог %s пропал: %v", d, err)
		}
	}
}

func TestHoroscopeReadWriteFile(t *testing.T) {
	t.Setenv("HOROSCOPE_STORE_DIR", t.TempDir())
	d := horoscopeSigns[7]
	long := strings.Repeat("Спокойный день располагает к внимательным решениям. ", 12)
	short := strings.Repeat("Спокойный день. ", 20)
	f := horoscopeDailyFile{
		Date: "2026-12-29", Sign: d.Idx, Slug: d.Slug, SignName: d.Ru, Lang: "ru",
		State: horoscopeStateGemma, GeneratedAt: time.Now().UTC().Format(time.RFC3339),
		Sections: horoscopeSections{General: long, Love: short, Work: short, Health: short},
	}
	if err := horoscopeWriteFile(f); err != nil {
		t.Fatal(err)
	}
	got, ok := horoscopeReadFile("2026-12-29", "ru", d)
	if !ok || got.Sections.General != f.Sections.General || got.Slug != "scorpio" {
		t.Fatalf("чтение: %+v ok=%v", got, ok)
	}
	if _, ok := horoscopeReadFile("2026-12-29", "en", d); ok {
		t.Fatalf("EN-файл не должен читаться как готовый")
	}
	if _, ok := horoscopeReadFile("2026-12-30", "ru", d); ok {
		t.Fatalf("чужой даты быть не должно")
	}
}

func TestHandleHoroscopeDaily(t *testing.T) {
	t.Setenv("HOROSCOPE_STORE_DIR", t.TempDir())
	d := horoscopeSigns[7]
	long := strings.Repeat("Спокойный день располагает к внимательным решениям. ", 12)
	short := strings.Repeat("Спокойный день. ", 20)
	f := horoscopeDailyFile{
		Date: "2026-12-29", Sign: d.Idx, Slug: d.Slug, SignName: d.Ru, Lang: "ru",
		State: horoscopeStateGemma, Model: "test-model", GeneratedAt: "2026-12-29T03:00:00Z",
		Sections: horoscopeSections{General: long, Love: short, Work: short, Health: short},
	}
	if err := horoscopeWriteFile(f); err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodGet, "/api/v1/horoscope/daily?sign=scorpio&date=2026-12-29&lang=ru", nil)
	rec := httptest.NewRecorder()
	handleHoroscopeDaily(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("код %d: %s", rec.Code, rec.Body.String())
	}
	var resp horoscopeDailyResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if !resp.OK || !resp.Ready || resp.Sections == nil || resp.Sections.General != f.Sections.General {
		t.Fatalf("ответ: %+v", resp)
	}
	if resp.Facts == nil || resp.Facts.MoonSign < 0 || resp.Facts.MoonSign > 11 {
		t.Fatalf("факты дня: %+v", resp.Facts)
	}

	// EN-файла нет: страница получит ready=false, но факты всё равно есть.
	req = httptest.NewRequest(http.MethodGet, "/api/v1/horoscope/daily?sign=scorpio&date=2026-12-29&lang=en", nil)
	rec = httptest.NewRecorder()
	handleHoroscopeDaily(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("EN код %d", rec.Code)
	}
	resp = horoscopeDailyResponse{}
	_ = json.Unmarshal(rec.Body.Bytes(), &resp)
	if !resp.OK || resp.Ready || resp.SignName != "Scorpio" {
		t.Fatalf("EN ответ: %+v", resp)
	}

	for _, u := range []string{
		"/api/v1/horoscope/daily?sign=unknown&date=2026-12-29&lang=ru",
		"/api/v1/horoscope/daily?sign=scorpio&date=2026-13-40&lang=ru",
		"/api/v1/horoscope/daily?sign=scorpio&date=2026-12-29&lang=xx",
	} {
		rec = httptest.NewRecorder()
		handleHoroscopeDaily(rec, httptest.NewRequest(http.MethodGet, u, nil))
		if rec.Code != http.StatusBadRequest {
			t.Errorf("%s: код %d, ожидалось 400", u, rec.Code)
		}
	}
}

func TestHoroscopePendingUnitsOrder(t *testing.T) {
	t.Setenv("HOROSCOPE_STORE_DIR", t.TempDir())
	loc := dailySignLoc(dailyZoneMoscow)
	now := time.Date(2026, 12, 29, 10, 0, 0, 0, loc)
	cfg := horoscopeTaskConfig{Enabled: true, Past: 0, Future: 1, Langs: []string{"ru", "en"}}
	// Готов RU только для Скорпиона на сегодня: первой единицей должен идти
	// RU другого знака на сегодня, а не EN-черновик.
	d := horoscopeSigns[7]
	long := strings.Repeat("Спокойный день располагает к внимательным решениям. ", 12)
	short := strings.Repeat("Спокойный день. ", 20)
	f := horoscopeDailyFile{Date: "2026-12-29", Sign: d.Idx, Slug: d.Slug, SignName: d.Ru, Lang: "ru",
		State: horoscopeStateGemma, Sections: horoscopeSections{General: long, Love: short, Work: short, Health: short}}
	if err := horoscopeWriteFile(f); err != nil {
		t.Fatal(err)
	}
	units := horoscopePendingUnits(cfg, now)
	if len(units) == 0 {
		t.Fatal("очередь пуста")
	}
	if units[0].mode != "ru" {
		t.Fatalf("первая единица %+v, ожидалась RU", units[0])
	}
	foundDraft := false
	for _, u := range units {
		if u.mode == "draft" {
			foundDraft = true
			if u.sign.Idx != 7 || u.date != "2026-12-29" || u.lang != "en" {
				t.Fatalf("черновик не той единицы: %+v", u)
			}
			break
		}
	}
	if !foundDraft {
		t.Fatal("нет черновика для готового RU")
	}
}

// лёгкая проверка, что файл лежит по ожидаемому пути рядом с forecast
func TestHoroscopeStorePathShape(t *testing.T) {
	t.Setenv("HOROSCOPE_STORE_DIR", "")
	got := horoscopeDailyPath("2026-12-29", "ru", "scorpio")
	want := filepath.Join("html", "data", "horoscope", "daily", "2026-12-29", "ru", "scorpio.json")
	if got != want {
		t.Fatalf("путь %s, ожидалось %s", got, want)
	}
}

func TestHoroscopeProcessRUAndPolish(t *testing.T) {
	t.Setenv("HOROSCOPE_STORE_DIR", t.TempDir())
	horoscopeResetCooldowns()
	oldChat, oldModels, oldTr := horoscopeChat, horoscopeModelList, horoscopeTranslate
	t.Cleanup(func() { horoscopeChat, horoscopeModelList, horoscopeTranslate = oldChat, oldModels, oldTr })

	ruGeneral := strings.Repeat("Спокойный день располагает к внимательным решениям. ", 8)
	ruShort := strings.Repeat("Спокойный день. ", 12)
	enGeneral := strings.Repeat("A calm day supports careful decisions. ", 10)
	enShort := strings.Repeat("A calm day. ", 12)
	horoscopeModelList = func() []string { return []string{"test-model"} }
	horoscopeChat = func(model, prompt string, maxTokens int, temp float64) (llmReply, error) {
		if strings.Contains(prompt, "Rewrite the following horoscope") {
			b, _ := json.Marshal(map[string]string{
				"general": enGeneral, "love": enShort, "work": enShort, "health": enShort,
			})
			return llmReply{Text: string(b)}, nil
		}
		b, _ := json.Marshal(map[string]string{
			"general": ruGeneral, "love": ruShort, "work": ruShort, "health": ruShort,
		})
		return llmReply{Text: "```json\n" + string(b) + "\n```"}, nil
	}
	horoscopeTranslate = func(text, lang string) (string, error) {
		return strings.Repeat("A calm day. ", 20), nil
	}

	cfg := horoscopeTaskConfig{Enabled: true, Past: 1, Future: 7, Langs: []string{"ru", "en"}, MaxTok: 4000, Temp: 0.6}
	d := horoscopeSigns[7]
	if _, err := horoscopeProcessRU(cfg, "2026-12-29", d); err != nil {
		t.Fatalf("RU: %v", err)
	}
	ru, ok := horoscopeReadFile("2026-12-29", "ru", d)
	if !ok || ru.State != horoscopeStateGemma || ru.Model != "test-model" {
		t.Fatalf("RU-файл: %+v ok=%v", ru, ok)
	}
	if err := horoscopeProcessDraft("2026-12-29", d, "en"); err != nil {
		t.Fatalf("draft: %v", err)
	}
	draft, ok := horoscopeReadFile("2026-12-29", "en", d)
	if !ok || draft.State != horoscopeStateDraft {
		t.Fatalf("EN-черновик: %+v ok=%v", draft, ok)
	}
	if _, err := horoscopeProcessPolish(cfg, "2026-12-29", d, "en"); err != nil {
		t.Fatalf("polish: %v", err)
	}
	en, ok := horoscopeReadFile("2026-12-29", "en", d)
	if !ok || en.State != horoscopeStatePolish {
		t.Fatalf("EN-вычитка: %+v ok=%v", en, ok)
	}
}

func TestHandleHoroscopeReady(t *testing.T) {
	t.Setenv("HOROSCOPE_STORE_DIR", t.TempDir())
	d := horoscopeSigns[7]
	long := strings.Repeat("Спокойный день располагает к внимательным решениям. ", 12)
	short := strings.Repeat("Спокойный день. ", 20)
	f := horoscopeDailyFile{Date: "2026-12-29", Sign: d.Idx, Slug: d.Slug, SignName: d.Ru, Lang: "ru",
		State: horoscopeStateGemma, Sections: horoscopeSections{General: long, Love: short, Work: short, Health: short}}
	if err := horoscopeWriteFile(f); err != nil {
		t.Fatal(err)
	}
	rec := httptest.NewRecorder()
	handleHoroscopeReady(rec, httptest.NewRequest(http.MethodGet, "/api/v1/horoscope/ready?date=2026-12-29&lang=ru", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("код %d", rec.Code)
	}
	var out struct {
		OK    bool     `json:"ok"`
		Signs []string `json:"signs"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &out)
	if !out.OK || len(out.Signs) != 1 || out.Signs[0] != "scorpio" {
		t.Fatalf("готовые знаки: %+v", out)
	}
	rec = httptest.NewRecorder()
	handleHoroscopeReady(rec, httptest.NewRequest(http.MethodGet, "/api/v1/horoscope/ready?date=2026-12-29&lang=en", nil))
	out = struct {
		OK    bool     `json:"ok"`
		Signs []string `json:"signs"`
	}{}
	_ = json.Unmarshal(rec.Body.Bytes(), &out)
	if len(out.Signs) != 0 {
		t.Fatalf("EN без файлов должен быть пуст: %+v", out.Signs)
	}
	// EN-черновик Google в sitemap-готовность не попадает, вычитанный — попадает.
	draft := f
	draft.Lang, draft.SignName, draft.State = "en", d.En, horoscopeStateDraft
	if err := horoscopeWriteFile(draft); err != nil {
		t.Fatal(err)
	}
	rec = httptest.NewRecorder()
	handleHoroscopeReady(rec, httptest.NewRequest(http.MethodGet, "/api/v1/horoscope/ready?date=2026-12-29&lang=en", nil))
	_ = json.Unmarshal(rec.Body.Bytes(), &out)
	if len(out.Signs) != 0 {
		t.Fatalf("EN-черновик не должен попадать в ready: %+v", out.Signs)
	}
	draft.State = horoscopeStatePolish
	if err := horoscopeWriteFile(draft); err != nil {
		t.Fatal(err)
	}
	rec = httptest.NewRecorder()
	handleHoroscopeReady(rec, httptest.NewRequest(http.MethodGet, "/api/v1/horoscope/ready?date=2026-12-29&lang=en", nil))
	_ = json.Unmarshal(rec.Body.Bytes(), &out)
	if len(out.Signs) != 1 || out.Signs[0] != "scorpio" {
		t.Fatalf("вычитанный EN должен быть в ready: %+v", out.Signs)
	}
}

func TestHoroscopeRollingResult(t *testing.T) {
	gemma := fmt.Errorf("gemma: таймаут")
	draft := fmt.Errorf("google translate: пустой перевод")
	if got := horoscopeRollingResult(gemma, draft, 5, 1); got != gemma {
		t.Fatalf("ошибка Gemma должна побеждать: %v", got)
	}
	if got := horoscopeRollingResult(nil, draft, 5, 1); got != nil {
		t.Fatalf("единичный сбой черновика при успешных других не валит таймер: %v", got)
	}
	if got := horoscopeRollingResult(nil, draft, 0, 3); got != draft {
		t.Fatalf("все черновики упали — ошибка: %v", got)
	}
	if got := horoscopeRollingResult(nil, nil, 3, 0); got != nil {
		t.Fatalf("без ошибок: %v", got)
	}
}

func TestHoroscopePolishPromptLanguages(t *testing.T) {
	p := horoscopePolishPrompt("Scorpio", "2026-12-29", "fr", `{"general":"x"}`, `{"general":"y"}`)
	for _, want := range []string{"in French", "Scorpio", "2026-12-29", `{"general":"x"}`, `{"general":"y"}`} {
		if !strings.Contains(p, want) {
			t.Errorf("промпт: нет %q", want)
		}
	}
	if strings.Contains(p, "{{") {
		t.Error("в промпте остались незаполненные плейсхолдеры")
	}
	if got := horoscopeTaskLangs(nil); len(got) != 7 || got[0] != "ru" || got[4] != "es" {
		t.Errorf("языки по умолчанию: %v", got)
	}
}

func TestHoroscopeDraftPolishGerman(t *testing.T) {
	t.Setenv("HOROSCOPE_STORE_DIR", t.TempDir())
	horoscopeResetCooldowns()
	oldChat, oldModels, oldTr := horoscopeChat, horoscopeModelList, horoscopeTranslate
	t.Cleanup(func() { horoscopeChat, horoscopeModelList, horoscopeTranslate = oldChat, oldModels, oldTr })

	deGeneral := strings.Repeat("Der Tag ist ruhig und die Entscheidungen sind klar. ", 10)
	deShort := strings.Repeat("Der Tag ist ruhig. ", 12)
	horoscopeModelList = func() []string { return []string{"test-model"} }
	horoscopeChat = func(model, prompt string, maxTokens int, temp float64) (llmReply, error) {
		if !strings.Contains(prompt, "in German") {
			return llmReply{}, fmt.Errorf("ожидался немецкий промпт: %s", prompt[:120])
		}
		b, _ := json.Marshal(map[string]string{
			"general": deGeneral, "love": deShort, "work": deShort, "health": deShort,
		})
		return llmReply{Text: string(b)}, nil
	}
	horoscopeTranslate = func(text, lang string) (string, error) {
		if lang != "de" {
			return "", fmt.Errorf("ожидался de, получено %s", lang)
		}
		return deShort, nil
	}
	d := horoscopeSigns[7]
	long := strings.Repeat("Спокойный день располагает к внимательным решениям. ", 12)
	short := strings.Repeat("Спокойный день. ", 20)
	if err := horoscopeWriteFile(horoscopeDailyFile{
		Date: "2026-12-29", Sign: d.Idx, Slug: d.Slug, SignName: d.Ru, Lang: "ru",
		State: horoscopeStateGemma, Sections: horoscopeSections{General: long, Love: short, Work: short, Health: short},
	}); err != nil {
		t.Fatal(err)
	}
	if err := horoscopeProcessDraft("2026-12-29", d, "de"); err != nil {
		t.Fatalf("draft de: %v", err)
	}
	cfg := horoscopeTaskConfig{Langs: []string{"ru", "de"}, MaxTok: 4000, Temp: 0.6}
	if _, err := horoscopeProcessPolish(cfg, "2026-12-29", d, "de"); err != nil {
		t.Fatalf("polish de: %v", err)
	}
	f, ok := horoscopeReadFile("2026-12-29", "de", d)
	if !ok || f.State != horoscopeStatePolish || f.SignName != "Skorpion" {
		t.Fatalf("de-файл: %+v ok=%v", f, ok)
	}
}

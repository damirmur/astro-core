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

func TestHoroscopeWeeklySectionLimits(t *testing.T) {
	// Регрессия 29.12.2026: недельная вычитка Gemma давала love/work/health
	// 501–594 и general до 944; дневные допуски 100–500/300–900 браковали
	// такие тексты и запускали fallback на 12B.
	section540 := strings.Repeat("Спокойная неделя располагает к внимательным решениям. ", 10)
	general918 := strings.Repeat("Спокойная неделя располагает к внимательным решениям. ", 17)
	sec := horoscopeSections{General: section540, Love: section540, Work: section540, Health: section540}
	if prob := horoscopeValidateWeeklySections(sec, "ru"); prob != "" {
		t.Fatalf("недельный текст 540 символов должен приниматься: %s", prob)
	}
	if prob := horoscopeValidateSections(sec, "ru"); !strings.Contains(prob, "love") {
		t.Fatalf("дневной допуск должен браковать 540-символьный love: %q", prob)
	}
	sec.General = general918
	if prob := horoscopeValidateWeeklySections(sec, "ru"); prob != "" {
		t.Fatalf("недельный general 918 символов должен приниматься: %s", prob)
	}
	sec.Love = strings.Repeat("Спокойная неделя располагает к внимательным решениям. ", 13)
	if prob := horoscopeValidateWeeklySections(sec, "ru"); !strings.Contains(prob, "love") {
		t.Fatalf("слишком длинный недельный love не отловлен: %q", prob)
	}
	sec.Love = section540
	sec.General = strings.Repeat("Спокойная неделя располагает к внимательным решениям. ", 19)
	if prob := horoscopeValidateWeeklySections(sec, "ru"); !strings.Contains(prob, "general") {
		t.Fatalf("слишком длинный недельный general не отловлен: %q", prob)
	}
}

func TestHoroscopeNoFallbackOnContentReject(t *testing.T) {
	good := strings.Repeat("Спокойная неделя располагает к внимательным решениям. ", 10)
	bad := strings.Repeat("Спокойная неделя располагает к внимательным решениям. ", 13)
	mk := func(sec horoscopeSections) llmReply {
		b, _ := json.Marshal(sec)
		return llmReply{Text: string(b)}
	}
	oldChat, oldModels := horoscopeChat, horoscopeModelList
	t.Cleanup(func() { horoscopeChat, horoscopeModelList = oldChat, oldModels })
	var calls []string
	horoscopeModelList = func() []string { return []string{"main-model", "fallback-model"} }
	horoscopeChat = func(model, prompt string, maxTokens int, temp float64) (llmReply, error) {
		calls = append(calls, model)
		if model == "main-model" {
			return mk(horoscopeSections{General: good, Love: bad, Work: good, Health: good}), nil
		}
		return mk(horoscopeSections{General: good, Love: good, Work: good, Health: good}), nil
	}
	if _, _, err := horoscopeCompleteJSONWithHint("prompt", "ru", "Скорпион", 4000, 0.6, " hint (", horoscopeWeeklyLenLimits()); err == nil {
		t.Fatal("ожидалась ошибка после двух отбраковок основной модели")
	}
	if len(calls) != 2 || calls[0] != "main-model" || calls[1] != "main-model" {
		t.Fatalf("при браке текста модель не должна переключаться, вызовы: %v", calls)
	}
}

func TestHoroscopeFallbackOnCallError(t *testing.T) {
	good := strings.Repeat("Спокойная неделя располагает к внимательным решениям. ", 10)
	mk := func(sec horoscopeSections) llmReply {
		b, _ := json.Marshal(sec)
		return llmReply{Text: string(b)}
	}
	oldChat, oldModels := horoscopeChat, horoscopeModelList
	t.Cleanup(func() { horoscopeChat, horoscopeModelList = oldChat, oldModels })
	horoscopeModelList = func() []string { return []string{"main-model", "fallback-model"} }
	cases := []struct {
		name string
		main func() (llmReply, error)
	}{
		{"ошибка вызова", func() (llmReply, error) { return llmReply{}, fmt.Errorf("HTTP 503: модель недоступна") }},
		{"пустой ответ", func() (llmReply, error) {
			return llmReply{Text: "  \n", FinishReason: "stop"}, nil
		}},
		{"ответ обрезан", func() (llmReply, error) { return llmReply{Text: `{"general":"x"`, FinishReason: "length"}, nil }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var calls []string
			horoscopeChat = func(model, prompt string, maxTokens int, temp float64) (llmReply, error) {
				calls = append(calls, model)
				if model == "main-model" {
					return tc.main()
				}
				return mk(horoscopeSections{General: good, Love: good, Work: good, Health: good}), nil
			}
			sec, model, err := horoscopeCompleteJSONWithHint("prompt", "ru", "Скорпион", 4000, 0.6, " hint.", horoscopeWeeklyLenLimits())
			if err != nil || model != "fallback-model" || sec.General != strings.TrimSpace(good) {
				t.Fatalf("ожидался fallback: model=%q err=%v", model, err)
			}
			if strings.Join(calls, ",") != "main-model,fallback-model" {
				t.Fatalf("вызовы моделей: %v", calls)
			}
		})
	}
}

func TestHoroscopeHintNotLeakedOnFallback(t *testing.T) {
	good := strings.Repeat("Спокойная неделя располагает к внимательным решениям. ", 10)
	bad := strings.Repeat("Спокойная неделя располагает к внимательным решениям. ", 13)
	b, _ := json.Marshal(horoscopeSections{General: good, Love: bad, Work: good, Health: good})
	goodJSON, _ := json.Marshal(horoscopeSections{General: good, Love: good, Work: good, Health: good})
	oldChat, oldModels := horoscopeChat, horoscopeModelList
	t.Cleanup(func() { horoscopeChat, horoscopeModelList = oldChat, oldModels })
	horoscopeModelList = func() []string { return []string{"main-model", "fallback-model"} }
	const prompt, hint = "исходный промпт", " ПОВТОР."
	var calls, fallbackPrompts []string
	horoscopeChat = func(model, p string, maxTokens int, temp float64) (llmReply, error) {
		calls = append(calls, model)
		if model == "main-model" {
			if len(calls) == 1 {
				return llmReply{Text: string(b), FinishReason: "stop"}, nil
			}
			return llmReply{}, fmt.Errorf("HTTP 503: модель недоступна")
		}
		fallbackPrompts = append(fallbackPrompts, p)
		return llmReply{Text: string(goodJSON), FinishReason: "stop"}, nil
	}
	sec, model, err := horoscopeCompleteJSONWithHint(prompt, "ru", "Скорпион", 4000, 0.6, hint, horoscopeWeeklyLenLimits())
	if err != nil || model != "fallback-model" || sec.General != strings.TrimSpace(good) {
		t.Fatalf("ожидался fallback после брака и ошибки вызова: model=%q err=%v", model, err)
	}
	if len(calls) != 3 || calls[0] != "main-model" || calls[1] != "main-model" || calls[2] != "fallback-model" {
		t.Fatalf("вызовы моделей: %v", calls)
	}
	if len(fallbackPrompts) != 1 || fallbackPrompts[0] != prompt {
		t.Fatalf("хинт повтора не должен утекать в запасную модель: %q", fallbackPrompts)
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

func TestHoroscopeWeekDatesWindow(t *testing.T) {
	loc := dailySignLoc(dailyZoneMoscow)
	// Вт 29.12.2026: текущая неделя 28.12 + недели января 2027 (пересекают
	// январь); понедельник 01.02 уже не пересекает январь.
	now := time.Date(2026, 12, 29, 10, 0, 0, 0, loc)
	got := horoscopeWeekDates(now)
	want := []string{"2026-12-28", "2027-01-04", "2027-01-11", "2027-01-18", "2027-01-25"}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("недели на 29.12.2026: %v, ожидалось %v", got, want)
	}
	// Середина месяца: текущая неделя + все недели следующего месяца.
	now = time.Date(2027, 1, 15, 10, 0, 0, 0, loc)
	got = horoscopeWeekDates(now)
	want = []string{"2027-01-11", "2027-02-01", "2027-02-08", "2027-02-15", "2027-02-22"}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("недели на 15.01.2027: %v, ожидалось %v", got, want)
	}
	// Воскресенье относится к неделе с понедельника.
	sun := time.Date(2027, 1, 3, 23, 0, 0, 0, loc)
	if s := horoscopeWeekStartString(sun); s != "2026-12-28" {
		t.Fatalf("воскресенье 03.01 -> %s, ожидалось 2026-12-28", s)
	}
	if _, ok := horoscopeParseWeekStart("2026-12-29"); ok {
		t.Fatal("вторник не должен приниматься за начало недели")
	}
}

func TestHoroscopePruneWeekly(t *testing.T) {
	t.Setenv("HOROSCOPE_STORE_DIR", t.TempDir())
	loc := dailySignLoc(dailyZoneMoscow)
	now := time.Date(2026, 12, 29, 10, 0, 0, 0, loc)
	for _, d := range []string{"2026-12-21", "2026-12-28", "2027-01-04", "2027-01-25", "2027-02-01"} {
		if err := os.MkdirAll(horoscopeWeeklyDirPath(d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	horoscopePruneWeekly(now)
	for _, d := range []string{"2026-12-21", "2027-02-01"} {
		if _, err := os.Stat(horoscopeWeeklyDirPath(d)); !os.IsNotExist(err) {
			t.Errorf("каталог недели %s не удалён", d)
		}
	}
	for _, d := range []string{"2026-12-28", "2027-01-04", "2027-01-25"} {
		if _, err := os.Stat(horoscopeWeeklyDirPath(d)); err != nil {
			t.Errorf("каталог недели %s пропал: %v", d, err)
		}
	}
}

func TestHoroscopeWeeklyReadWriteAndAPI(t *testing.T) {
	t.Setenv("HOROSCOPE_STORE_DIR", t.TempDir())
	d := horoscopeSigns[7]
	long := strings.Repeat("Спокойная неделя располагает к внимательным решениям. ", 12)
	short := strings.Repeat("Спокойная неделя. ", 20)
	f := horoscopeWeeklyFile{
		WeekStart: "2026-12-28", WeekEnd: "2027-01-03",
		Sign: d.Idx, Slug: d.Slug, SignName: d.Ru, Lang: "ru",
		State: horoscopeStateGemma, GeneratedAt: "2026-12-29T03:00:00Z",
		Sections: horoscopeSections{General: long, Love: short, Work: short, Health: short},
	}
	if err := horoscopeWeeklyWrite(f); err != nil {
		t.Fatal(err)
	}
	got, ok := horoscopeWeeklyRead("2026-12-28", "ru", d)
	if !ok || got.Sections.General != f.Sections.General || got.WeekEnd != "2027-01-03" {
		t.Fatalf("чтение недели: %+v ok=%v", got, ok)
	}
	if _, ok := horoscopeWeeklyRead("2027-01-04", "ru", d); ok {
		t.Fatal("чужой недели быть не должно")
	}
	rec := httptest.NewRecorder()
	handleHoroscopeWeekly(rec, httptest.NewRequest(http.MethodGet, "/api/v1/horoscope/weekly?sign=scorpio&week=2026-12-28&lang=ru", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("код %d: %s", rec.Code, rec.Body.String())
	}
	var resp horoscopeWeeklyResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if !resp.OK || !resp.Ready || resp.Sections == nil || resp.WeekEnd != "2027-01-03" || resp.Sections.General != f.Sections.General {
		t.Fatalf("ответ weekly: %+v", resp)
	}
	// EN-черновик не попадает в готовность для sitemap.
	draft := f
	draft.Lang, draft.SignName, draft.State = "en", d.En, horoscopeStateDraft
	if err := horoscopeWeeklyWrite(draft); err != nil {
		t.Fatal(err)
	}
	readReady := func(lang string) []string {
		rec := httptest.NewRecorder()
		handleHoroscopeReady(rec, httptest.NewRequest(http.MethodGet, "/api/v1/horoscope/ready?period=week&week=2026-12-28&lang="+lang, nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("ready %s: код %d", lang, rec.Code)
		}
		var out struct {
			OK    bool     `json:"ok"`
			Signs []string `json:"signs"`
		}
		_ = json.Unmarshal(rec.Body.Bytes(), &out)
		if !out.OK {
			t.Fatalf("ready %s: ok=false", lang)
		}
		return out.Signs
	}
	if got := readReady("ru"); len(got) != 1 || got[0] != "scorpio" {
		t.Fatalf("ready ru: %v", got)
	}
	if got := readReady("en"); len(got) != 0 {
		t.Fatalf("EN-черновик не должен попадать в ready: %v", got)
	}
	draft.State = horoscopeStatePolish
	if err := horoscopeWeeklyWrite(draft); err != nil {
		t.Fatal(err)
	}
	if got := readReady("en"); len(got) != 1 || got[0] != "scorpio" {
		t.Fatalf("ready en polished: %v", got)
	}
	for _, u := range []string{
		"/api/v1/horoscope/weekly?sign=unknown&week=2026-12-28&lang=ru",
		"/api/v1/horoscope/weekly?sign=scorpio&week=2026-12-29&lang=ru",
		"/api/v1/horoscope/weekly?sign=scorpio&week=2026-12-28&lang=xx",
	} {
		rec = httptest.NewRecorder()
		handleHoroscopeWeekly(rec, httptest.NewRequest(http.MethodGet, u, nil))
		if rec.Code != http.StatusBadRequest {
			t.Errorf("%s: код %d, ожидалось 400", u, rec.Code)
		}
	}
}

func TestHoroscopeWeekTaskLangsAndPending(t *testing.T) {
	gotLangs := horoscopeWeekTaskLangs(nil)
	if len(gotLangs) != 7 || gotLangs[0] != "ru" || gotLangs[1] != "en" || gotLangs[6] != "it" {
		t.Fatalf("языки недель по умолчанию: %v", gotLangs)
	}
	if got := horoscopeWeekTaskLangs(map[string]any{"horoscope_weekly_languages": []any{"en", "fr", "de"}}); len(got) != 4 || got[0] != "ru" || got[1] != "en" || got[2] != "fr" || got[3] != "de" {
		t.Fatalf("языки недель из параметра: %v", got)
	}
	if got := horoscopeWeekTaskLangs(map[string]any{"horoscope_weekly_languages": []any{"fr", "ru", "fr", "xx", "de"}}); strings.Join(got, ",") != "ru,fr,de" {
		t.Fatalf("нормализация языков недель: %v", got)
	}
	t.Setenv("HOROSCOPE_STORE_DIR", t.TempDir())
	horoscopeResetCooldowns()
	loc := dailySignLoc(dailyZoneMoscow)
	now := time.Date(2026, 12, 29, 10, 0, 0, 0, loc)
	cfg := horoscopeParseTaskConfig(nil)
	// Без файлов первыми идут RU-единицы недель, затем черновики.
	units := horoscopeWeeklyPendingUnits(cfg, now)
	if len(units) == 0 || !units[0].weekly || units[0].lang != "ru" || units[0].mode != "ru" {
		t.Fatalf("первая единица недель: %+v", units[0])
	}
	// Готовое RU за 28.12 даёт черновики на все 6 остальных языков.
	d := horoscopeSigns[7]
	long := strings.Repeat("Спокойная неделя располагает к внимательным решениям. ", 12)
	short := strings.Repeat("Спокойная неделя. ", 20)
	if err := horoscopeWeeklyWrite(horoscopeWeeklyFile{
		WeekStart: "2026-12-28", WeekEnd: "2027-01-03", Sign: d.Idx, Slug: d.Slug, SignName: d.Ru, Lang: "ru",
		State: horoscopeStateGemma, Sections: horoscopeSections{General: long, Love: short, Work: short, Health: short},
	}); err != nil {
		t.Fatal(err)
	}
	units = horoscopeWeeklyPendingUnits(cfg, now)
	foundDraft := map[string]bool{}
	for _, u := range units {
		if u.date == "2026-12-28" && u.sign.Idx == 7 && u.mode == "draft" {
			foundDraft[u.lang] = true
		}
	}
	for _, lang := range []string{"en", "fr", "de", "es", "pt-br", "it"} {
		if !foundDraft[lang] {
			t.Fatalf("нет черновика %s для готового RU недели: %v", lang, foundDraft)
		}
	}
}

func TestHoroscopeProcessWeekRUAndPolish(t *testing.T) {
	t.Setenv("HOROSCOPE_STORE_DIR", t.TempDir())
	horoscopeResetCooldowns()
	oldChat, oldModels, oldTr := horoscopeChat, horoscopeModelList, horoscopeTranslate
	t.Cleanup(func() { horoscopeChat, horoscopeModelList, horoscopeTranslate = oldChat, oldModels, oldTr })

	// Длины выше дневных допусков (500/900), но в недельных (650/1000):
	// так тест проверяет, что недельный путь использует именно недельные лимиты.
	ruGeneral := strings.Repeat("Спокойная неделя располагает к внимательным решениям. ", 17)
	ruShort := strings.Repeat("Спокойная неделя располагает к внимательным решениям. ", 10)
	enGeneral := strings.Repeat("A calm week supports careful decisions. ", 23)
	enShort := strings.Repeat("A calm week supports careful decisions. ", 14)
	horoscopeModelList = func() []string { return []string{"test-model"} }
	horoscopeChat = func(model, prompt string, maxTokens int, temp float64) (llmReply, error) {
		if strings.Contains(prompt, "weekly horoscope") {
			if !strings.Contains(prompt, "2026-12-28") || !strings.Contains(prompt, "Scorpio") {
				return llmReply{}, fmt.Errorf("кривой недельный промпт вычитки")
			}
			b, _ := json.Marshal(map[string]string{
				"general": enGeneral, "love": enShort, "work": enShort, "health": enShort,
			})
			return llmReply{Text: string(b)}, nil
		}
		if !strings.Contains(prompt, "Неделя: 2026-12-28 — 2027-01-03") || !strings.Contains(prompt, "2026-12-28, Понедельник") {
			return llmReply{}, fmt.Errorf("в недельном промпте нет фактов недели")
		}
		b, _ := json.Marshal(map[string]string{
			"general": ruGeneral, "love": ruShort, "work": ruShort, "health": ruShort,
		})
		return llmReply{Text: string(b)}, nil
	}
	var translated []string
	horoscopeTranslate = func(text, lang string) (string, error) {
		translated = append(translated, lang)
		return strings.Repeat("A calm week. ", 20), nil
	}
	cfg := horoscopeTaskConfig{Enabled: true, WeekLangs: []string{"ru", "en"}, MaxTok: 4000, Temp: 0.6}
	d := horoscopeSigns[7]
	if _, err := horoscopeProcessWeekRU(cfg, "2026-12-28", d); err != nil {
		t.Fatalf("RU неделя: %v", err)
	}
	ru, ok := horoscopeWeeklyRead("2026-12-28", "ru", d)
	if !ok || ru.State != horoscopeStateGemma || ru.WeekEnd != "2027-01-03" || ru.Model != "test-model" {
		t.Fatalf("RU-файл недели: %+v ok=%v", ru, ok)
	}
	if err := horoscopeProcessWeekDraft("2026-12-28", d, "en"); err != nil {
		t.Fatalf("EN-черновик недели: %v", err)
	}
	if len(translated) != 4 || translated[0] != "en" {
		t.Fatalf("переводы: %v", translated)
	}
	draft, ok := horoscopeWeeklyRead("2026-12-28", "en", d)
	if !ok || draft.State != horoscopeStateDraft {
		t.Fatalf("EN-черновик недели: %+v ok=%v", draft, ok)
	}
	if _, err := horoscopeProcessWeekPolish(cfg, "2026-12-28", d, "en"); err != nil {
		t.Fatalf("EN-вычитка недели: %v", err)
	}
	en, ok := horoscopeWeeklyRead("2026-12-28", "en", d)
	if !ok || en.State != horoscopeStatePolish || en.SignName != "Scorpio" {
		t.Fatalf("EN-вычитка недели: %+v ok=%v", en, ok)
	}
}

func TestHoroscopeWeeklyCooldownIsolated(t *testing.T) {
	horoscopeResetCooldowns()
	horoscopeMarkFail("2026-12-29", 7, "en")
	if horoscopeWeeklyUnitCooling("2026-12-29", 7, "en") {
		t.Fatal("дневной кулдаун не должен блокировать недельную единицу")
	}
	if !horoscopeUnitCooling("2026-12-29", 7, "en") {
		t.Fatal("дневной кулдаун должен действовать на дневную единицу")
	}
	horoscopeWeeklyMarkFail("2026-12-28", 7, "en")
	if horoscopeUnitCooling("2026-12-28", 7, "en") {
		t.Fatal("недельный кулдаун не должен блокировать дневную единицу")
	}
	if !horoscopeWeeklyUnitCooling("2026-12-28", 7, "en") {
		t.Fatal("недельный кулдаун должен действовать на недельную единицу")
	}
	horoscopeResetCooldowns()
}

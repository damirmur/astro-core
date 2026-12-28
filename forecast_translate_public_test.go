package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
)

func testCompleteTexts(year int, lang string) *ForecastTextsFile {
	f := forecastNewTextsFile(year, lang)
	mk := func(n string) ForecastTextUnit {
		return ForecastTextUnit{
			Summary:    "Тема периода " + n,
			Highlights: []ForecastHighlight{{Date: "2027-01-01", Text: "Событие периода"}},
			Spheres:    map[string]string{"career": "Работа"},
			Advice:     "Совет",
		}
	}
	f.General.Year = mk("общий год")
	for m := 1; m <= 12; m++ {
		u := mk(fmt.Sprintf("месяц %d", m))
		u.Spheres = nil
		u.Advice = ""
		f.General.Months[fmt.Sprintf("%d", m)] = u
	}
	for s := 0; s < 12; s++ {
		skey := fmt.Sprintf("%d", s)
		b := ForecastTextBlock{Year: mk("знак " + skey), Months: map[string]ForecastTextUnit{}}
		for m := 1; m <= 12; m++ {
			u := mk(fmt.Sprintf("знак %d месяц %d", s, m))
			u.Spheres = nil
			u.Advice = ""
			b.Months[fmt.Sprintf("%d", m)] = u
		}
		f.Signs[skey] = b
	}
	return f
}

func TestForecastTranslateMissingAndResume(t *testing.T) {
	t.Setenv("FORECAST_STORE_DIR", t.TempDir())
	v := ForecastVariant{Style: "astro", School: "free"}
	src := testCompleteTexts(2027, "ru")
	if err := forecastSaveTextsVariant(2027, src, v); err != nil {
		t.Fatal(err)
	}
	oldTr := forecastTranslateFn
	defer func() { forecastTranslateFn = oldTr }()
	var calls atomic.Int32
	forecastTranslateFn = func(u ForecastTextUnit, from, to string) (ForecastTextUnit, error) {
		calls.Add(1)
		if from != "ru" || to != "fr" {
			t.Errorf("языки перевода: %s→%s", from, to)
		}
		out := u
		out.Summary = "FR: " + u.Summary
		out.Advice = "FR: " + u.Advice
		if u.Spheres != nil {
			out.Spheres = map[string]string{}
			for k, val := range u.Spheres {
				out.Spheres[k] = "FR: " + val
			}
		}
		for i := range out.Highlights {
			out.Highlights[i].Text = "FR: " + out.Highlights[i].Text
		}
		return out, nil
	}
	dst := forecastLoadTextsVariant(2027, "fr", v)
	n, err := forecastTranslateMissing(context.Background(), 2027, v, "ru", "fr", src, dst, nil)
	if err != nil {
		t.Fatalf("перевод: %v", err)
	}
	if n != 169 || calls.Load() != 169 {
		t.Fatalf("переведено %d, вызовов %d, ожидалось 169", n, calls.Load())
	}
	if !forecastFileHasCompleteVariant(2027, "fr", v) {
		t.Fatal("fr-файл неполный после перевода")
	}
	fr := forecastLoadTextsVariant(2027, "fr", v)
	if fr.Lang != "fr" || !strings.HasPrefix(fr.General.Year.Summary, "FR: ") {
		t.Errorf("fr-файл: lang=%q summary=%q", fr.Lang, fr.General.Year.Summary)
	}
	// Повторный запуск ничего не переводит.
	before := calls.Load()
	n, err = forecastTranslateMissing(context.Background(), 2027, v, "ru", "fr", src, fr, nil)
	if err != nil || n != 0 || calls.Load() != before {
		t.Fatalf("повтор: n=%d err=%v calls=%d", n, err, calls.Load())
	}
}

func TestForecastParseTranslateBatch(t *testing.T) {
	got, err := forecastParseTranslateBatch([]byte(`["Bonjour","Monde"]`), 2)
	if err != nil || len(got) != 2 || got[0] != "Bonjour" || got[1] != "Monde" {
		t.Fatalf("массив: %v %v", got, err)
	}
	got, err = forecastParseTranslateBatch([]byte(`[["Bonjour"]]`), 1)
	if err != nil || len(got) != 1 || got[0] != "Bonjour" {
		t.Fatalf("вложенный: %v %v", got, err)
	}
	if _, err := forecastParseTranslateBatch([]byte(`["one"]`), 2); err == nil {
		t.Fatal("несовпадение количества должно быть ошибкой")
	}
}

func TestForecastPublicStatusAndTranslate(t *testing.T) {
	t.Setenv("FORECAST_STORE_DIR", t.TempDir())
	v := ForecastVariant{Style: "astro", School: "free"}
	if err := forecastSaveTextsVariant(2027, testCompleteTexts(2027, "ru"), v); err != nil {
		t.Fatal(err)
	}
	// Status: запрошенный lang_exists отражает наличие перевода, Exists — полноту ru+en.
	req := httptest.NewRequest(http.MethodGet, "/api/v1/forecast/public/status?year=2027&lang=fr", nil)
	w := httptest.NewRecorder()
	handleForecastPublicStatus(w, req)
	var st forecastPublicStatus
	if err := json.Unmarshal(w.Body.Bytes(), &st); err != nil {
		t.Fatal(err)
	}
	if !st.OK || st.Exists || st.LangExists || st.Lang != "fr" {
		t.Fatalf("status до перевода: %+v", st)
	}
	if err := forecastSaveTextsVariant(2027, testCompleteTexts(2027, "pt-br"), ForecastVariant{Style: "astro", School: "free"}); err != nil {
		t.Fatal(err)
	}
	req = httptest.NewRequest(http.MethodGet, "/api/v1/forecast/public/status?year=2027&lang=PT-BR", nil)
	w = httptest.NewRecorder()
	handleForecastPublicStatus(w, req)
	st = forecastPublicStatus{}
	_ = json.Unmarshal(w.Body.Bytes(), &st)
	if !st.LangExists || st.Lang != "pt-br" {
		t.Fatalf("status pt-br: %+v", st)
	}

	// Кэшированный перевод: handler отвечает cached без запуска модели.
	req = httptest.NewRequest(http.MethodPost, "/api/v1/forecast/public/translate",
		strings.NewReader(`{"year":2027,"style":"astro","school":"free","lang":"it"}`))
	req.Header.Set("Content-Type", "application/json")
	if err := forecastSaveTextsVariant(2027, testCompleteTexts(2027, "it"), v); err != nil {
		t.Fatal(err)
	}
	w = httptest.NewRecorder()
	handleForecastPublicTranslate(w, req)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"cached":true`) {
		t.Fatalf("cached перевод: %d %s", w.Code, w.Body.String())
	}
	// Список вариантов показывает все языки, а не только ru/en.
	req = httptest.NewRequest(http.MethodGet, "/api/v1/forecast/public/list?year=2027", nil)
	w = httptest.NewRecorder()
	handleForecastPublicList(w, req)
	if !strings.Contains(w.Body.String(), `"pt-br"`) || !strings.Contains(w.Body.String(), `"it"`) {
		t.Fatalf("list языков: %s", w.Body.String())
	}
}

func TestForecastTranslateBatched(t *testing.T) {
	var mu sync.Mutex
	var postCalls int
	var maxQ int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodPost:
			_ = r.ParseForm()
			qs := r.Form["q"]
			mu.Lock()
			postCalls++
			if len(qs) > maxQ {
				maxQ = len(qs)
			}
			mu.Unlock()
			out := make([]string, len(qs))
			for i, q := range qs {
				out[i] = "FR:" + q
			}
			_ = json.NewEncoder(w).Encode(out)
		case http.MethodGet:
			q := r.URL.Query().Get("q")
			_ = json.NewEncoder(w).Encode([]string{"GET:" + q})
		default:
			http.Error(w, "method", http.StatusMethodNotAllowed)
		}
	}))
	defer srv.Close()
	oldEP := forecastTranslateEndpoint
	forecastTranslateEndpoint = srv.URL
	defer func() { forecastTranslateEndpoint = oldEP }()

	// 30 строк (больше лимита 24 в одной пачке), с пустыми.
	in := make([]string, 31)
	for i := range in {
		if i == 5 || i == 17 {
			in[i] = ""
		} else {
			in[i] = fmt.Sprintf("строка %d", i)
		}
	}
	got, err := forecastTranslateTextsBatch(in, "ru", "fr")
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != len(in) {
		t.Fatalf("длина: %d", len(got))
	}
	for i, s := range in {
		if s == "" {
			if got[i] != "" {
				t.Errorf("пустая строка %d переведена: %q", i, got[i])
			}
		} else if got[i] != "FR:"+s {
			t.Errorf("строка %d: %q", i, got[i])
		}
	}
	mu.Lock()
	calls, mq := postCalls, maxQ
	mu.Unlock()
	if calls < 2 || mq > 24 {
		t.Errorf("пачки: вызовов=%d, максимум q=%d", calls, mq)
	}

	unit := ForecastTextUnit{
		Summary: "Тема года", Advice: "Совет",
		Spheres:    map[string]string{"career": "Карьера", "love": "Любовь"},
		Highlights: []ForecastHighlight{{Date: "2027-01-01", Fact: "f1", Text: "Событие"}},
	}
	tr, err := forecastTranslateUnitBatched(unit, "ru", "fr")
	if err != nil {
		t.Fatal(err)
	}
	if tr.Summary != "FR:Тема года" || tr.Advice != "FR:Совет" ||
		tr.Spheres["career"] != "FR:Карьера" || tr.Spheres["love"] != "FR:Любовь" ||
		len(tr.Highlights) != 1 || tr.Highlights[0].Text != "FR:Событие" ||
		tr.Highlights[0].Date != "2027-01-01" || tr.Highlights[0].Fact != "f1" {
		t.Errorf("перевод юнита: %+v", tr)
	}

	// Сбой батча → фолбэк на построчный перевод (GET).
	fail := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			http.Error(w, "fail", http.StatusBadGateway)
			return
		}
		_ = json.NewEncoder(w).Encode([]string{"GET:" + r.URL.Query().Get("q")})
	}))
	defer fail.Close()
	forecastTranslateEndpoint = fail.URL
	tr, err = forecastTranslateUnitBatched(ForecastTextUnit{Summary: "Тема"}, "ru", "fr")
	if err != nil || tr.Summary != "GET:Тема" {
		t.Fatalf("фолбэк: %+v %v", tr, err)
	}
}

func TestForecastPartialFileNotReadyAndResume(t *testing.T) {
	t.Setenv("FORECAST_STORE_DIR", t.TempDir())
	v := ForecastVariant{Style: "astro", School: "free"}
	if err := forecastSaveTextsVariant(2027, testCompleteTexts(2027, "ru"), v); err != nil {
		t.Fatal(err)
	}
	// Частичный файл перевода: только общий год (как после первого юнита).
	partial := forecastNewTextsFile(2027, "fr")
	partial.General.Year = ForecastTextUnit{Summary: "Déjà traduit"}
	if err := forecastWriteJSON(forecastTextsPathVariant(2027, "fr", v), partial); err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodGet, "/api/v1/forecast/public/status?year=2027&lang=fr", nil)
	w := httptest.NewRecorder()
	handleForecastPublicStatus(w, req)
	var st forecastPublicStatus
	_ = json.Unmarshal(w.Body.Bytes(), &st)
	if st.LangExists || st.Running {
		t.Fatalf("частичный файл не должен быть готов: %+v", st)
	}
	req = httptest.NewRequest(http.MethodGet, "/api/v1/forecast/public/texts?year=2027&lang=fr", nil)
	w = httptest.NewRecorder()
	handleForecastPublicTexts(w, req)
	if w.Code != http.StatusNotFound {
		t.Fatalf("частичный файл отдан как готовый: %d", w.Code)
	}
	req = httptest.NewRequest(http.MethodGet, "/api/v1/forecast/public/list?year=2027", nil)
	w = httptest.NewRecorder()
	handleForecastPublicList(w, req)
	if strings.Contains(w.Body.String(), `"fr"`) {
		t.Fatalf("частичный fr в списке языков: %s", w.Body.String())
	}
	// Хендлер дозапускает перевод с места остановки и пишет полный файл.
	oldTr := forecastTranslateFn
	defer func() { forecastTranslateFn = oldTr }()
	var calls atomic.Int32
	forecastTranslateFn = func(u ForecastTextUnit, from, to string) (ForecastTextUnit, error) {
		calls.Add(1)
		out := u
		out.Summary = "FR: " + u.Summary
		return out, nil
	}
	req = httptest.NewRequest(http.MethodPost, "/api/v1/forecast/public/translate",
		strings.NewReader(`{"year":2027,"style":"astro","school":"free","lang":"fr"}`))
	req.Header.Set("Content-Type", "application/json")
	w = httptest.NewRecorder()
	handleForecastPublicTranslate(w, req)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"complete":true`) {
		t.Fatalf("дозапуск: %d %s", w.Code, w.Body.String())
	}
	if calls.Load() != 168 {
		t.Fatalf("переведено %d, ожидалось 168 (общий год уже был)", calls.Load())
	}
	if !forecastFileHasCompleteVariant(2027, "fr", v) {
		t.Fatal("fr не стал полным")
	}
	req = httptest.NewRequest(http.MethodGet, "/api/v1/forecast/public/texts?year=2027&lang=fr", nil)
	w = httptest.NewRecorder()
	handleForecastPublicTexts(w, req)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "Déjà traduit") {
		t.Fatalf("полный fr не отдан: %d", w.Code)
	}
}

func TestForecastTranslateVariantBusy(t *testing.T) {
	t.Setenv("FORECAST_STORE_DIR", t.TempDir())
	v := ForecastVariant{Style: "astro", School: "free"}
	if err := forecastSaveTextsVariant(2027, testCompleteTexts(2027, "ru"), v); err != nil {
		t.Fatal(err)
	}
	pubKey := forecastPublicKey(2027, v)
	forecastTranslateVariantBusy.Store(pubKey, struct{}{})
	defer forecastTranslateVariantBusy.Delete(pubKey)
	req := httptest.NewRequest(http.MethodPost, "/api/v1/forecast/public/translate",
		strings.NewReader(`{"year":2027,"style":"astro","school":"free","lang":"it"}`))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	handleForecastPublicTranslate(w, req)
	if w.Code != http.StatusConflict {
		t.Fatalf("занятый вариант: %d %s", w.Code, w.Body.String())
	}
}

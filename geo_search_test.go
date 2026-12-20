package main

import (
	"encoding/json"
	"github.com/damirmur/swisseph_build/pkg/interactive"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func stubGeoNoLocal(t *testing.T) {
	t.Helper()
	oldLocal := geoLocalSearchFn
	geoLocalSearchFn = nil
	geoNetDownUntil = time.Time{}
	t.Cleanup(func() {
		geoLocalSearchFn = oldLocal
		geoNetDownUntil = time.Time{}
	})
}

func TestGeoSearchCandidates(t *testing.T) {
	stubGeoNoLocal(t)
	var calls int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&calls, 1)
		switch r.URL.Path {
		case "/search":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`[
				{"lat":"51.5496259","lon":"39.6637962","display_name":"Городище, Воронежская область, Россия",
				 "address":{"locality":"Городище","state":"Воронежская область","country":"Россия","country_code":"ru"}},
				{"lat":"51.7","lon":"39.1","display_name":"улица Ленина, Воронеж, Россия",
				 "address":{"road":"улица Ленина","state":"Воронежская область","country":"Россия","country_code":"ru"}}
			]`))
		case "/reverse":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"lat":"43.1112","lon":"132.3502","display_name":"Большой Камень, Приморский край, Россия",
				"address":{"city":"Большой Камень","state":"Приморский край","country":"Россия","country_code":"ru"}}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	old := geoNominatimBase
	geoNominatimBase = srv.URL
	geoRateLast = time.Time{}
	geoCache = map[string]geoCacheEntry{}
	defer func() { geoNominatimBase = old; geoRateLast = time.Time{}; geoCache = map[string]geoCacheEntry{} }()

	w := httptest.NewRecorder()
	handleGeoSearch(w, httptest.NewRequest(http.MethodGet, "/api/v1/geo/search?q=%D0%93%D0%BE%D1%80%D0%BE%D0%B4%D0%B8%D1%89%D0%B5", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("код %d, тело %q", w.Code, w.Body.String())
	}
	var got struct {
		OK         bool             `json:"ok"`
		Candidates []map[string]any `json:"candidates"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatalf("JSON: %v, тело %q", err, w.Body.String())
	}
	if !got.OK || len(got.Candidates) != 1 {
		t.Fatalf("кандидатов %d, ожидался один: %s", len(got.Candidates), w.Body.String())
	}
	c := got.Candidates[0]
	if c["city"] != "Городище" || c["region"] != "Воронежская область" || c["country"] != "Россия" {
		t.Errorf("кандидат: %+v", c)
	}

	// Повторный запрос — из кэша, без нового обращения к Nominatim.
	w = httptest.NewRecorder()
	handleGeoSearch(w, httptest.NewRequest(http.MethodGet, "/api/v1/geo/search?q=%D0%93%D0%BE%D1%80%D0%BE%D0%B4%D0%B8%D1%89%D0%B5", nil))
	if w.Code != http.StatusOK || atomic.LoadInt32(&calls) != 1 {
		t.Errorf("кэш не сработал: код %d, запросов %d", w.Code, calls)
	}
}

func TestGeoReverseCandidate(t *testing.T) {
	stubGeoNoLocal(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasPrefix(r.URL.Path, "/reverse") {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"lat":"43.1112","lon":"132.3502","display_name":"Большой Камень, Приморский край, Россия",
			"address":{"city":"Большой Камень","state":"Приморский край","country":"Россия","country_code":"ru"}}`))
	}))
	defer srv.Close()
	old := geoNominatimBase
	geoNominatimBase = srv.URL
	geoRateLast = time.Time{}
	geoCache = map[string]geoCacheEntry{}
	defer func() { geoNominatimBase = old; geoRateLast = time.Time{}; geoCache = map[string]geoCacheEntry{} }()

	w := httptest.NewRecorder()
	handleGeoReverse(w, httptest.NewRequest(http.MethodGet, "/api/v1/geo/reverse?lat=43.1112&lon=132.3502", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("код %d, тело %q", w.Code, w.Body.String())
	}
	var got struct {
		OK        bool           `json:"ok"`
		Candidate map[string]any `json:"candidate"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatalf("JSON: %v", err)
	}
	if !got.OK || got.Candidate["city"] != "Большой Камень" || got.Candidate["region"] != "Приморский край" {
		t.Errorf("кандидат: %+v", got.Candidate)
	}
}

func TestGeoSearchBadRequest(t *testing.T) {
	w := httptest.NewRecorder()
	handleGeoSearch(w, httptest.NewRequest(http.MethodGet, "/api/v1/geo/search", nil))
	if w.Code != http.StatusBadRequest {
		t.Errorf("код %d, ожидался 400", w.Code)
	}
	w = httptest.NewRecorder()
	handleGeoReverse(w, httptest.NewRequest(http.MethodGet, "/api/v1/geo/reverse?lat=999&lon=0", nil))
	if w.Code != http.StatusBadRequest {
		t.Errorf("код %d, ожидался 400", w.Code)
	}
}

func TestGeoSearchEmptyIsOK(t *testing.T) {
	stubGeoNoLocal(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`[]`))
	}))
	defer srv.Close()
	old := geoNominatimBase
	geoNominatimBase = srv.URL
	geoRateLast = time.Time{}
	geoCache = map[string]geoCacheEntry{}
	defer func() { geoNominatimBase = old; geoRateLast = time.Time{}; geoCache = map[string]geoCacheEntry{} }()

	// Через handleGeo: проверяет и диспетчер ?q= → handleGeoSearch.
	w := httptest.NewRecorder()
	handleGeo(w, httptest.NewRequest(http.MethodGet, "/api/v1/geo?q=%D0%A3%D0%BB%D1%8C&limit=7", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("код %d, ожидался 200 для пустого поиска (тело %q)", w.Code, w.Body.String())
	}
	var got struct {
		OK         bool             `json:"ok"`
		Candidates []map[string]any `json:"candidates"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatalf("JSON: %v, тело %q", err, w.Body.String())
	}
	if !got.OK || got.Candidates == nil || len(got.Candidates) != 0 {
		t.Fatalf("ожидалось ok:true и пустой массив candidates: %s", w.Body.String())
	}
	// Пустой ответ кэшируется и отдаётся без нового запроса к апстриму.
	w = httptest.NewRecorder()
	handleGeo(w, httptest.NewRequest(http.MethodGet, "/api/v1/geo?q=%D0%A3%D0%BB%D1%8C&limit=7", nil))
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"cached":true`) {
		t.Fatalf("пустой ответ не закэширован: код %d, тело %q", w.Code, w.Body.String())
	}
}

func TestGeoSearchUpstreamErrorIsBadGateway(t *testing.T) {
	stubGeoNoLocal(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "boom", http.StatusInternalServerError)
	}))
	defer srv.Close()
	old := geoNominatimBase
	geoNominatimBase = srv.URL
	geoRateLast = time.Time{}
	geoCache = map[string]geoCacheEntry{}
	defer func() { geoNominatimBase = old; geoRateLast = time.Time{}; geoCache = map[string]geoCacheEntry{} }()

	w := httptest.NewRecorder()
	handleGeo(w, httptest.NewRequest(http.MethodGet, "/api/v1/geo?q=%D0%97%D0%B7%D0%B7%D0%B7%D1%8A%D1%8A%D1%8A", nil))
	if w.Code != http.StatusBadGateway {
		t.Fatalf("код %d, ожидался 502 при недоступном Nominatim (тело %q)", w.Code, w.Body.String())
	}
}

func TestGeoSearchLocalFallbackWhenUpstreamFails(t *testing.T) {
	stubGeoNoLocal(t)
	geoLocalSearchFn = func(q string, limit int) []geoCandidate {
		return []geoCandidate{{City: "Ульяновск", Lat: 54.33, Lon: 48.4, Timezone: "Europe/Ulyanovsk", CountryCode: "RU", Source: "local"}}
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(400 * time.Millisecond)
		http.Error(w, "boom", http.StatusInternalServerError)
	}))
	defer srv.Close()
	old := geoNominatimBase
	geoNominatimBase = srv.URL
	geoRateLast = time.Time{}
	geoCache = map[string]geoCacheEntry{}
	defer func() { geoNominatimBase = old; geoRateLast = time.Time{}; geoCache = map[string]geoCacheEntry{} }()

	start := time.Now()
	w := httptest.NewRecorder()
	handleGeoSearch(w, httptest.NewRequest(http.MethodGet, "/api/v1/geo/search?q=%D0%A3%D0%BB%D1%8C", nil))
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "Ульяновск") || !strings.Contains(w.Body.String(), `"source":"local"`) {
		t.Fatalf("локальный фолбэк при ошибке: код %d, %s", w.Code, w.Body.String())
	}
	if time.Since(start) > 2*time.Second {
		t.Fatalf("ответ слишком долгий: %v", time.Since(start))
	}
	// После ошибки circuit breaker отдаёт локальные подсказки сразу, без сети.
	start = time.Now()
	w = httptest.NewRecorder()
	handleGeoSearch(w, httptest.NewRequest(http.MethodGet, "/api/v1/geo/search?q=%D0%A3%D0%BB%D1%8C%D1%8F", nil))
	if w.Code != http.StatusOK || time.Since(start) > 500*time.Millisecond {
		t.Fatalf("cooldown не ускорил локальный ответ: код %d, %v", w.Code, time.Since(start))
	}
}

func TestGeoSearchLocalWhenNominatimEmpty(t *testing.T) {
	stubGeoNoLocal(t)
	geoLocalSearchFn = func(q string, limit int) []geoCandidate {
		return []geoCandidate{{City: "Ульяновск", Lat: 54.33, Lon: 48.4, Timezone: "Europe/Ulyanovsk", CountryCode: "RU", Source: "local"}}
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`[]`))
	}))
	defer srv.Close()
	old := geoNominatimBase
	geoNominatimBase = srv.URL
	geoRateLast = time.Time{}
	geoCache = map[string]geoCacheEntry{}
	defer func() { geoNominatimBase = old; geoRateLast = time.Time{}; geoCache = map[string]geoCacheEntry{} }()

	w := httptest.NewRecorder()
	handleGeoSearch(w, httptest.NewRequest(http.MethodGet, "/api/v1/geo/search?q=%D0%A3%D0%BB%D1%8C", nil))
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "Ульяновск") {
		t.Fatalf("локальные подсказки при пустом Nominatim: код %d, %s", w.Code, w.Body.String())
	}
}

func TestGeoLocalFromIndexReal(t *testing.T) {
	if !interactive.LocalGeoAvailable() {
		t.Skip("локальный индекс GeoNames недоступен")
	}
	got := geoLocalFromIndex("Моск", 5)
	if len(got) == 0 || got[0].City == "" || got[0].Timezone != "Europe/Moscow" {
		t.Fatalf("локальный поиск «Моск»: %+v", got)
	}
}

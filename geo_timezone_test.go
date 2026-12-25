package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func resetGeoTimeZoneCache() {
	geoTimeZoneCacheMu.Lock()
	geoTimeZoneCache = map[string]geoTimeZoneCacheEntry{}
	geoTimeZoneCacheMu.Unlock()
}

func TestGeoTimeZoneSuccessAndCache(t *testing.T) {
	resetGeoTimeZoneCache()
	t.Cleanup(resetGeoTimeZoneCache)
	t.Setenv("TIMEZONEDB_API_KEY", "secret-test-key")

	var calls int32
	var gotTime atomic.Value
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&calls, 1)
		if r.URL.Path != "/v2.1/get-time-zone" {
			http.NotFound(w, r)
			return
		}
		q := r.URL.Query()
		gotTime.Store(q.Get("time"))
		if q.Get("key") != "secret-test-key" || q.Get("by") != "position" ||
			q.Get("lat") != "55.750000" || q.Get("lng") != "37.620000" {
			t.Errorf("параметры апстрима: %s", r.URL.RawQuery)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"status":"OK","message":"","countryCode":"RU","countryName":"Russia",
			"zoneName":"Europe/Moscow","abbr":"MSK","gmtOffset":10800,"dst":"0","cityName":"Moscow"}`))
	}))
	defer srv.Close()
	t.Setenv("TIMEZONEDB_URL", srv.URL)

	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/v1/geo?tz=1&lat=55.75&lon=37.62&time=1700000000", nil)
	handleGeo(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("код %d, тело %q", w.Code, w.Body.String())
	}
	if gotTime.Load() != "1700000000" {
		t.Fatalf("в апстрим ушло time=%v", gotTime.Load())
	}
	var got geoTimeZoneResult
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatalf("JSON: %v, тело %q", err, w.Body.String())
	}
	want := geoTimeZoneResult{Timezone: "Europe/Moscow", Country: "RU", TzMin: -180, City: "Moscow"}
	if got != want {
		t.Errorf("ответ %+v, ожидался %+v", got, want)
	}

	// Тот же запрос — из кэша, без нового обращения к TimeZoneDB.
	w = httptest.NewRecorder()
	handleGeo(w, httptest.NewRequest(http.MethodGet, "/api/v1/geo?tz=1&lat=55.75&lon=37.62&time=1700000000", nil))
	if w.Code != http.StatusOK || atomic.LoadInt32(&calls) != 1 {
		t.Fatalf("кэш не сработал: код %d, вызовов %d", w.Code, calls)
	}

	// Другое время — другой ключ кэша (DST/исторические даты).
	w = httptest.NewRecorder()
	handleGeo(w, httptest.NewRequest(http.MethodGet, "/api/v1/geo?tz=1&lat=55.75&lon=37.62&time=1710000000", nil))
	if w.Code != http.StatusOK || atomic.LoadInt32(&calls) != 2 || gotTime.Load() != "1710000000" {
		t.Fatalf("время не учтено в ключе кэша: код %d, вызовов %d, time=%v", w.Code, calls, gotTime.Load())
	}
}

func TestGeoTimeZoneNoKeyIs503(t *testing.T) {
	resetGeoTimeZoneCache()
	t.Cleanup(resetGeoTimeZoneCache)
	t.Setenv("TIMEZONEDB_API_KEY", "")
	t.Setenv("TIMEZONEDB_URL", "")

	w := httptest.NewRecorder()
	handleGeo(w, httptest.NewRequest(http.MethodGet, "/api/v1/geo?tz=1&lat=55.75&lon=37.62&time=1700000000", nil))
	if w.Code != http.StatusServiceUnavailable {
		t.Fatalf("код %d, ожидался 503 (тело %q)", w.Code, w.Body.String())
	}
}

func TestGeoTimeZoneBadParamsIs400(t *testing.T) {
	resetGeoTimeZoneCache()
	t.Cleanup(resetGeoTimeZoneCache)
	t.Setenv("TIMEZONEDB_API_KEY", "secret-test-key")

	cases := []string{
		"/api/v1/geo?tz=1",
		"/api/v1/geo?tz=1&lat=55.75",
		"/api/v1/geo?tz=1&lon=37.62",
		"/api/v1/geo?tz=1&lat=abc&lon=37.62",
		"/api/v1/geo?tz=1&lat=91&lon=37.62",
		"/api/v1/geo?tz=1&lat=55.75&lon=-181",
		"/api/v1/geo?tz=1&lat=NaN&lon=37.62",
		"/api/v1/geo?tz=1&lat=55.75&lon=37.62&time=abc",
		"/api/v1/geo?tz=1&lat=55.75&lon=37.62&time=9999999999999999",
		"/api/v1/geo?tz=1&lat=55.75&lon=37.62&time=-9999999999999999",
	}
	for _, u := range cases {
		w := httptest.NewRecorder()
		handleGeo(w, httptest.NewRequest(http.MethodGet, u, nil))
		if w.Code != http.StatusBadRequest {
			t.Errorf("%s: код %d, ожидался 400 (тело %q)", u, w.Code, w.Body.String())
		}
	}
}

func TestGeoTimeZoneUpstreamErrorIs502(t *testing.T) {
	resetGeoTimeZoneCache()
	t.Cleanup(resetGeoTimeZoneCache)
	t.Setenv("TIMEZONEDB_API_KEY", "secret-test-key")

	for _, tc := range []struct {
		name string
		code int
		body string
	}{
		{"http500", http.StatusInternalServerError, "boom"},
		{"failed", http.StatusOK, `{"status":"FAILED","message":"Invalid API key"}`},
		{"badjson", http.StatusOK, `{`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(tc.code)
				_, _ = w.Write([]byte(tc.body))
			}))
			defer srv.Close()
			t.Setenv("TIMEZONEDB_URL", srv.URL)

			w := httptest.NewRecorder()
			handleGeo(w, httptest.NewRequest(http.MethodGet, "/api/v1/geo?tz=1&lat=55.75&lon=37.62&time=1700000000", nil))
			if w.Code != http.StatusBadGateway {
				t.Fatalf("код %d, ожидался 502 (тело %q)", w.Code, w.Body.String())
			}
		})
	}
}

func TestGeoTimeZoneMethodNotAllowed(t *testing.T) {
	w := httptest.NewRecorder()
	handleGeo(w, httptest.NewRequest(http.MethodPost, "/api/v1/geo?tz=1&lat=55.75&lon=37.62", nil))
	if w.Code != http.StatusMethodNotAllowed {
		t.Fatalf("код %d, ожидался 405", w.Code)
	}
	w = httptest.NewRecorder()
	handleGeoTimeZone(w, httptest.NewRequest(http.MethodPost, "/api/v1/geo?tz=1&lat=55.75&lon=37.62", nil))
	if w.Code != http.StatusMethodNotAllowed {
		t.Fatalf("код %d, ожидался 405", w.Code)
	}
}

func TestParseGeoTimeZoneUnixMillisAndDefault(t *testing.T) {
	now := time.Unix(1700000000, 0)
	cases := []struct {
		in   string
		want int64
		bad  bool
	}{
		{"1700000000000", 1700000000, false},
		{"1700000000", 1700000000, false},
		{"-631152000", -631152000, false},    // 1950-01-01, секунды
		{"-631152000000", -631152000, false}, // 1950-01-01, миллисекунды
		{"0", 0, false},
		{"", now.Unix(), false},
		{"-9999999999999999", 0, true},
		{"abc", 0, true},
	}
	for _, c := range cases {
		got, err := parseGeoTimeZoneUnix(c.in, now)
		if c.bad {
			if err == nil {
				t.Errorf("%q: ожидалась ошибка, получено %d", c.in, got)
			}
			continue
		}
		if err != nil || got != c.want {
			t.Errorf("%q: %d, %v (ожидалось %d)", c.in, got, err, c.want)
		}
	}
}

func TestGeoTimeZoneTimeoutIs502(t *testing.T) {
	resetGeoTimeZoneCache()
	t.Cleanup(resetGeoTimeZoneCache)
	t.Setenv("TIMEZONEDB_API_KEY", "secret-test-key")
	oldTimeout := geoTimeZoneTimeout
	geoTimeZoneTimeout = 20 * time.Millisecond
	t.Cleanup(func() { geoTimeZoneTimeout = oldTimeout })

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(150 * time.Millisecond)
		_, _ = w.Write([]byte(`{"status":"OK","zoneName":"UTC","countryCode":"US","gmtOffset":0,"cityName":"UTC"}`))
	}))
	defer srv.Close()
	t.Setenv("TIMEZONEDB_URL", srv.URL)

	w := httptest.NewRecorder()
	handleGeo(w, httptest.NewRequest(http.MethodGet, "/api/v1/geo?tz=1&lat=55.75&lon=37.62&time=1700000000", nil))
	if w.Code != http.StatusBadGateway {
		t.Fatalf("код %d, ожидался 502 при таймауте (тело %q)", w.Code, w.Body.String())
	}
}

func TestGeoTimeZoneDefaultTimeCached(t *testing.T) {
	resetGeoTimeZoneCache()
	t.Cleanup(resetGeoTimeZoneCache)
	t.Setenv("TIMEZONEDB_API_KEY", "secret-test-key")
	var calls int32
	var gotTime string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&calls, 1)
		gotTime = r.URL.Query().Get("time")
		_, _ = w.Write([]byte(`{"status":"OK","zoneName":"Europe/Moscow","countryCode":"RU","gmtOffset":10800,"cityName":"Moscow"}`))
	}))
	defer srv.Close()
	t.Setenv("TIMEZONEDB_URL", srv.URL)

	for i := 0; i < 2; i++ {
		w := httptest.NewRecorder()
		handleGeo(w, httptest.NewRequest(http.MethodGet, "/api/v1/geo?tz=1&lat=55.75&lon=37.62", nil))
		if w.Code != http.StatusOK {
			t.Fatalf("код %d, тело %q", w.Code, w.Body.String())
		}
	}
	if atomic.LoadInt32(&calls) != 1 {
		t.Fatalf("запрос без time не закэширован: вызовов %d", calls)
	}
	if gotTime == "" {
		t.Fatalf("в апстрим не ушло time по умолчанию")
	}
}

func TestGeoTimeZoneCacheTTLAndLRU(t *testing.T) {
	resetGeoTimeZoneCache()
	t.Cleanup(resetGeoTimeZoneCache)
	now := time.Now()

	geoTimeZoneCacheMu.Lock()
	geoTimeZoneCache["expired"] = geoTimeZoneCacheEntry{
		fetchedAt: now.Add(-geoTimeZoneCacheTTL - time.Second),
		usedAt:    now,
		val:       geoTimeZoneResult{Timezone: "Old"},
	}
	for i := 0; i < geoTimeZoneCacheMax; i++ {
		geoTimeZoneCache[fmt.Sprintf("k%03d", i)] = geoTimeZoneCacheEntry{
			fetchedAt: now,
			usedAt:    now.Add(-time.Hour + time.Duration(i)*time.Second),
			val:       geoTimeZoneResult{Timezone: "Europe/Moscow", City: fmt.Sprintf("city%d", i)},
		}
	}
	geoTimeZoneCacheMu.Unlock()

	if _, ok := geoTimeZoneCacheGet("expired"); ok {
		t.Fatalf("истёкшая запись TTL отдана из кэша")
	}
	// Обращение к k000 делает её свежей: вытесняться должна k001.
	if _, ok := geoTimeZoneCacheGet("k000"); !ok {
		t.Fatalf("k000 пропала из кэша")
	}
	geoTimeZoneCachePut("new", geoTimeZoneResult{Timezone: "UTC"})

	geoTimeZoneCacheMu.Lock()
	_, hasNew := geoTimeZoneCache["new"]
	_, hasK000 := geoTimeZoneCache["k000"]
	_, hasK001 := geoTimeZoneCache["k001"]
	_, hasLast := geoTimeZoneCache["k499"]
	geoTimeZoneCacheMu.Unlock()
	if !hasNew || !hasK000 || hasK001 || !hasLast {
		t.Fatalf("LRU-вытеснение: new=%v k000=%v k001=%v k499=%v", hasNew, hasK000, hasK001, hasLast)
	}
}

// Ошибка апстрима не должна возвращать/логировать ключ клиенту.
func TestGeoTimeZoneDoesNotLeakKey(t *testing.T) {
	resetGeoTimeZoneCache()
	t.Cleanup(resetGeoTimeZoneCache)
	t.Setenv("TIMEZONEDB_API_KEY", "secret-test-key")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer srv.Close()
	t.Setenv("TIMEZONEDB_URL", srv.URL)

	w := httptest.NewRecorder()
	handleGeo(w, httptest.NewRequest(http.MethodGet, "/api/v1/geo?tz=1&lat=55.75&lon=37.62&time=1700000000", nil))
	if w.Code != http.StatusBadGateway {
		t.Fatalf("код %d, ожидался 502", w.Code)
	}
	if body := w.Body.String(); strings.Contains(body, "secret-test-key") {
		t.Fatalf("ключ утёк в ответ: %s", body)
	}

	// Сетевая ошибка: url.Error печатает URL с key — проверяем лог.
	dead := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	deadURL := dead.URL
	dead.Close()
	t.Setenv("TIMEZONEDB_URL", deadURL)
	var logs bytes.Buffer
	oldOut, oldFlags := log.Writer(), log.Flags()
	log.SetOutput(&logs)
	t.Cleanup(func() {
		log.SetOutput(oldOut)
		log.SetFlags(oldFlags)
	})
	w = httptest.NewRecorder()
	handleGeo(w, httptest.NewRequest(http.MethodGet, "/api/v1/geo?tz=1&lat=55.75&lon=37.62&time=1700000001", nil))
	if w.Code != http.StatusBadGateway {
		t.Fatalf("код %d, ожидался 502", w.Code)
	}
	if strings.Contains(logs.String(), "secret-test-key") ||
		strings.Contains(w.Body.String(), "secret-test-key") {
		t.Fatalf("ключ утёк в лог/ответ: %q / %s", logs.String(), w.Body.String())
	}
}

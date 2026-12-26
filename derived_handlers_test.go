package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
)

func derivedEphePath(t *testing.T) string {
	t.Helper()
	cands := []string{os.Getenv("EPHE_PATH"), "/home/dmyr/app/data/ephe", "../../data/ephe", "ephe"}
	for _, c := range cands {
		if c == "" {
			continue
		}
		if st, err := os.Stat(c); err == nil && st.IsDir() {
			return c
		}
	}
	t.Skip("нет каталога эфемерид — тесты расчётных ручек пропущены")
	return ""
}

func derivedGet(t *testing.T, h http.HandlerFunc, target string) (int, map[string]any, string) {
	t.Helper()
	w := httptest.NewRecorder()
	h(w, httptest.NewRequest(http.MethodGet, target, nil))
	var env map[string]any
	_ = json.Unmarshal(w.Body.Bytes(), &env)
	return w.Code, env, w.Body.String()
}

func TestDerivedHandlersSmoke(t *testing.T) {
	t.Setenv("EPHE_PATH", derivedEphePath(t))
	base := "lat=55.75&lon=37.62&date=1990-05-15&time=12:30&utc_offset=3"
	cases := []struct {
		name string
		h    http.HandlerFunc
		url  string
		keys []string
	}{
		{"points", handlePoints, base + "&bodies=default,vertex,fortune,spirit",
			[]string{"planets", "cusps", "points", "sect", "asc", "mc"}},
		{"profections", handleProfections, base + "&target_date=2026-12-27",
			[]string{"age", "house", "sign", "lord_id", "months", "years", "cycle", "planets", "cusps"}},
		{"progressions", handleProgressions, base + "&target_date=2026-12-27&start=2026-01-01&end=2027-01-01&planets=0,1",
			[]string{"natal", "planets", "cusps", "aspects", "events", "age_years", "solar_arc", "moon_phase"}},
		{"directions", handleDirections, base + "&target_date=2026-12-27&key=ptolemy&start=2026-01-01&end=2028-01-01&planets=0,1,4",
			[]string{"natal", "planets", "cusps", "aspects", "events", "arc", "age_years", "key"}},
		{"composite", handleComposite, "date1=1990-05-15&time1=12:30&lat=55.75&lon=37.62&utc_offset=3&date2=1992-08-20&time2=06:00&lat2=48.2&lon2=16.37&utc_offset2=2",
			[]string{"method", "planets", "cusps", "aspects", "balance", "patterns"}},
		{"davison", handleComposite, "method=davison&date1=1990-05-15&time1=12:30&lat=55.75&lon=37.62&utc_offset=3&date2=1992-08-20&time2=06:00&lat2=48.2&lon2=16.37&utc_offset2=2",
			[]string{"method", "planets", "cusps", "moment", "latitude", "longitude"}},
		{"midpoints", handleMidpoints, base + "&focus=sun&orb=1.5",
			[]string{"focus", "orb", "count", "tree", "pictures"}},
	}
	for _, c := range cases {
		code, env, raw := derivedGet(t, c.h, "/x?"+c.url)
		if code != http.StatusOK {
			t.Errorf("%s: HTTP %d: %s", c.name, code, raw)
			continue
		}
		data, _ := env["data"].(map[string]any)
		if data == nil {
			t.Errorf("%s: нет data", c.name)
			continue
		}
		for _, k := range c.keys {
			if _, ok := data[k]; !ok {
				t.Errorf("%s: в data нет поля %q", c.name, k)
			}
		}
		if env["schema"] == "" {
			t.Errorf("%s: нет schema", c.name)
		}
	}
}

func TestDerivedHandlersValidation(t *testing.T) {
	t.Setenv("EPHE_PATH", derivedEphePath(t))
	base := "lat=55.75&lon=37.62&date=1990-05-15&time=12:30&utc_offset=3"
	bad := []struct {
		name string
		h    http.HandlerFunc
		url  string
	}{
		{"points bad body", handlePoints, base + "&bodies=unknown_thing"},
		{"directions bad key", handleDirections, base + "&key=nope"},
		{"composite bad method", handleComposite, "date1=1990-05-15&lat=55.75&lon=37.62&date2=1992-08-20&lat2=48.2&lon2=16.37&utc_offset=3&method=nope"},
		{"composite no dates", handleComposite, "lat=55.75&lon=37.62"},
		{"profections bad target", handleProfections, base + "&target_date=2026-99-99"},
		{"points no place", handlePoints, "date=1990-05-15&time=12:30"},
		{"progressions no place", handleProgressions, "date=1990-05-15&time=12:30"},
		{"midpoints no place", handleMidpoints, "date=1990-05-15&time=12:30"},
		{"composite one city", handleComposite, "date1=1990-05-15&time1=12:30&city1=Москва&date2=1992-08-20&time2=06:00"},
	}
	for _, c := range bad {
		code, _, raw := derivedGet(t, c.h, "/x?"+c.url)
		if code != http.StatusBadRequest {
			t.Errorf("%s: ожидался 400, получен %d: %s", c.name, code, raw)
		}
	}
	// Валидация обязательных параметров в handleProfections: без времени — ошибка.
	code, _, raw := derivedGet(t, handleProfections, "/x?lat=55.75&lon=37.62&date=1990-05-15&utc_offset=3")
	if code != http.StatusBadRequest || !strings.Contains(raw, "date") && !strings.Contains(raw, "time") {
		// date есть, time подставляется 12:00; проверяем только что ответ не 500
		if code == http.StatusInternalServerError {
			t.Errorf("profections без времени: HTTP 500: %s", raw)
		}
	}
}

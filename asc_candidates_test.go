package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
)

func TestAscCandidates(t *testing.T) {
	withGeo := map[string]string{"city": "Москва"}
	_ = withGeo
	u := "/api/v1/asc-candidates?lat=55.75&lon=37.61&utc_offset=3&date=1990-05-15&step=30"
	w := httptest.NewRecorder()
	handleAscCandidates(w, httptest.NewRequest(http.MethodGet, u, nil))
	if w.Code != http.StatusOK {
		t.Fatalf("код %d: %s", w.Code, w.Body.String())
	}
	var out struct {
		OK         bool `json:"ok"`
		Candidates []struct {
			Sign int    `json:"sign"`
			Name string `json:"name"`
			From string `json:"from"`
			To   string `json:"to"`
		} `json:"candidates"`
		Meta map[string]any `json:"meta"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
		t.Fatalf("json: %v", err)
	}
	if !out.OK || len(out.Candidates) < 10 {
		t.Fatalf("мало кандидатов: %+v", out)
	}
	seen := map[string]bool{}
	for _, c := range out.Candidates {
		if c.Name == "" || c.From == "" || c.To == "" || c.From >= c.To {
			t.Errorf("битый интервал: %+v", c)
		}
		if c.Sign < 0 || c.Sign > 11 || ascSignNamesRU[c.Sign] != c.Name {
			t.Errorf("знак вне 0..11: %+v", c)
		}
		seen[c.Name] = true
	}
	if len(seen) < 10 {
		t.Errorf("за сутки должно подниматься большинство знаков, увидели %d", len(seen))
	}
	if out.Candidates[0].From != "00:00" || out.Candidates[len(out.Candidates)-1].To != "24:00" {
		t.Errorf("сутки не покрыты: first=%+v last=%+v", out.Candidates[0], out.Candidates[len(out.Candidates)-1])
	}
	// Повтор отдаётся из кэша.
	w2 := httptest.NewRecorder()
	handleAscCandidates(w2, httptest.NewRequest(http.MethodGet, u, nil))
	if w2.Header().Get("X-Cache") != "HIT" {
		t.Errorf("повтор не из кэша: %q", w2.Header().Get("X-Cache"))
	}
}

func TestAscCandidatesErrors(t *testing.T) {
	for _, u := range []string{
		"/api/v1/asc-candidates?lat=55.75&lon=37.61",
		"/api/v1/asc-candidates?lat=55.75&lon=37.61&date=1990-13-45",
		"/api/v1/asc-candidates?lat=999&lon=37.61&date=1990-05-15",
		"/api/v1/asc-candidates?lat=55.75&lon=37.61&date=1990-05-15&step=1",
		"/api/v1/asc-candidates?lat=55.75&lon=37.61&date=1990-05-15&utc_offset=99",
	} {
		w := httptest.NewRecorder()
		handleAscCandidates(w, httptest.NewRequest(http.MethodGet, u, nil))
		if w.Code != http.StatusBadRequest {
			t.Errorf("%s: код %d, ожидался 400 (%s)", u, w.Code, w.Body.String())
		}
	}
	w := httptest.NewRecorder()
	handleAscCandidates(w, httptest.NewRequest(http.MethodPost, "/api/v1/asc-candidates", nil))
	if w.Code != http.StatusMethodNotAllowed {
		t.Errorf("POST: код %d, ожидался 405", w.Code)
	}
}

func TestAscCandidatesCity(t *testing.T) {
	q := url.Values{}
	q.Set("city", "Москва")
	q.Set("date", "1990-05-15")
	q.Set("step", "60")
	w := httptest.NewRecorder()
	handleAscCandidates(w, httptest.NewRequest(http.MethodGet, "/api/v1/asc-candidates?"+q.Encode(), nil))
	if w.Code != http.StatusOK {
		t.Fatalf("код %d: %s", w.Code, w.Body.String())
	}
	if w.Header().Get("X-Cache") == "HIT" {
		t.Fatal("неожиданный HIT для города")
	}
}

package main

import (
	"context"
	"encoding/json"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/damirmur/swisseph_build/pkg/astro"
)

func TestForecastFieldResonanceMath(t *testing.T) {
	unit := &PersonalFieldUnit{Emphasis: []PersonalFieldHouse{{House: 10, Score: 10}, {House: 6, Score: 5}}}
	same := [12]float64{}
	same[9] = 10
	same[5] = 5
	fr := forecastFieldResonance(unit, same)
	if fr == nil || fr.Score != 100 || fr.Band != "support" {
		t.Fatalf("одинаковые векторы: %+v", fr)
	}
	if len(fr.SharedHouses) != 2 || fr.SharedHouses[0] != 6 || fr.SharedHouses[1] != 10 {
		t.Fatalf("общие дома: %v", fr.SharedHouses)
	}
	disjoint := [12]float64{}
	disjoint[0] = 1
	fr2 := forecastFieldResonance(unit, disjoint)
	if fr2 == nil || fr2.Score != 0 || fr2.Band != "conflict" {
		t.Fatalf("непересекающиеся векторы: %+v", fr2)
	}
	if len(fr2.FieldOnlyHouses) != 2 || len(fr2.PersonalOnlyHouses) != 1 || fr2.PersonalOnlyHouses[0] != 1 {
		t.Fatalf("раздельные дома: %+v", fr2)
	}
	var empty [12]float64
	fr3 := forecastFieldResonance(unit, empty)
	if fr3 == nil || fr3.Score != 0 || fr3.Band != "weak" {
		t.Fatalf("нет личного контакта: %+v", fr3)
	}
	if forecastFieldResonance(nil, same) != nil || forecastFieldResonance(&PersonalFieldUnit{}, same) != nil {
		t.Fatal("пустое поле должно давать nil")
	}
}

func TestForecastCosine12ClampsAndNormalizes(t *testing.T) {
	a := [12]float64{}
	b := [12]float64{}
	a[0], b[0] = 2, 9
	if got := forecastCosine12(a, b); math.Abs(got-1) > 1e-9 {
		t.Fatalf("косинус сонаправленных: %v", got)
	}
	if got := forecastCosine12(a, [12]float64{}); got != 0 {
		t.Fatalf("косинус с нулевым: %v", got)
	}
}

func TestForecastBuildSignFieldAndPick(t *testing.T) {
	signs := &ForecastSignsFacts{Signs: map[string]ForecastSignFacts{
		"2": {
			Sign: 2, Name: "Близнецы",
			Year: ForecastUnitFacts{
				Emphasis: []ForecastEmphasis{{House: 10, Score: 7}},
				Rulers:   []ForecastRuler{{Planet: "2", Sign: 2, House: 1, Weight: 2}},
				Events:   []ForecastFact{{Date: "2027-01-01T00:00:00Z", Type: "ingress", Planet: "4", Houses: []int{10}}},
			},
			Months: map[string]ForecastUnitFacts{
				"1": {Emphasis: []ForecastEmphasis{{House: 6, Score: 3}}, Events: []ForecastFact{{Date: "2027-01-02T00:00:00Z", Type: "lunation_new", Houses: []int{6}}}},
			},
		},
	}}
	sf := forecastPickSignFacts(signs, 2)
	if sf == nil || sf.Name != "Близнецы" {
		t.Fatalf("знак не выбран: %+v", sf)
	}
	if forecastPickSignFacts(signs, 5) != nil {
		t.Fatal("несуществующий знак должен давать nil")
	}
	field := forecastBuildSignField(sf, 2)
	if field == nil || field.Sign != 2 || field.Name != "Близнецы" || field.SourceVersion == "" {
		t.Fatalf("поле: %+v", field)
	}
	if len(field.Year.Emphasis) != 1 || len(field.Year.Rulers) != 1 || len(field.Year.Events) != 1 || field.Year.Events[0].Houses[0] != 10 {
		t.Fatalf("поле года: %+v", field.Year)
	}
	if u := forecastFieldUnitForMonth(field, 1); u == nil || len(u.Emphasis) != 1 || u.Emphasis[0].House != 6 {
		t.Fatalf("поле месяца: %+v", u)
	}
	if forecastFieldUnitForMonth(field, 7) != nil {
		t.Fatal("отсутствующий месяц должен давать nil")
	}
	if field2 := forecastBuildSignField(nil, 2); field2 != nil {
		t.Fatal("nil-факты должны давать nil")
	}
}

func TestForecastFieldEventsLimitAndHouse(t *testing.T) {
	in := []ForecastFact{
		{Date: "2027-01-01", Type: "a", Houses: []int{1, 2}},
		{Date: "2027-01-02", Type: "b", House: 4},
		{Date: "2027-01-03", Type: "c"},
	}
	out := forecastFieldEvents(in, 2)
	if len(out) != 2 || len(out[0].Houses) != 2 || out[1].Houses[0] != 4 {
		t.Fatalf("компактные события: %+v", out)
	}
}

func TestForecastPersonalHitsHouseVector(t *testing.T) {
	points := []PersonalPoint{{Key: "sun", House: 10}, {Key: "moon", House: 6}, {Key: "asc", House: 1}}
	windows := []ForecastResonanceWindow{{Hits: []ForecastResonanceHit{
		{Target: "sun", Score: 5}, {Target: "moon", Score: 2}, {Target: "unknown", Score: 9},
	}}}
	v := forecastPersonalHitsHouseVector(windows, points)
	if v[9] != 5 || v[5] != 2 || v[0] != 0 {
		t.Fatalf("вектор натальных домов: %v", v)
	}
}

func TestForecastApplyFieldResonanceServerAuthoritative(t *testing.T) {
	u := PersonalTextUnit{Semantic: &ForecastSemanticResonance{Score: 99, Band: "support", Note: "пояснение"}}
	fr := &PersonalFieldResonance{Score: 42, Band: "conflict"}
	forecastApplyFieldResonance(&u, fr)
	if u.Semantic.Score != 42 || u.Semantic.Band != "conflict" || u.Semantic.Note != "пояснение" {
		t.Fatalf("семантика: %+v", u.Semantic)
	}
	empty := PersonalTextUnit{}
	forecastApplyFieldResonance(&empty, fr)
	if empty.Semantic == nil || empty.Semantic.Score != 42 {
		t.Fatalf("semantic не создан: %+v", empty.Semantic)
	}
	forecastApplyFieldResonance(nil, fr)
	forecastApplyFieldResonance(&empty, nil)
}

func TestForecastPersonalAnchorIsSun(t *testing.T) {
	f := &PersonalForecastFacts{AscSign: 5, SunSign: 2}
	if got := forecastPersonalAnchorSign(f); got != 2 {
		t.Fatalf("якорь %d, ожидалось Солнце 2 (Asc 5 игнорируется)", got)
	}
	f.SunSign = -1
	if got := forecastPersonalAnchorSign(f); got != -1 {
		t.Fatalf("без Солнца якорь %d, ожидалось -1", got)
	}
	if forecastSignForecastPrompt(f, 0) != nil {
		t.Fatal("без знака Солнца sign_forecast должен быть nil")
	}
}

func TestForecastPersonalPromptHasField(t *testing.T) {
	f := &PersonalForecastFacts{
		Year: 2027, SunSign: 2, AscSign: 5,
		Field: &PersonalSignField{
			Sign: 2, Name: "Близнецы",
			Year:   PersonalFieldUnit{Emphasis: []PersonalFieldHouse{{House: 10, Score: 7}}},
			Months: map[string]PersonalFieldUnit{"1": {Emphasis: []PersonalFieldHouse{{House: 6, Score: 3}}}},
		},
		Annual: PersonalUnitFacts{FieldResonance: &PersonalFieldResonance{Score: 70, Band: "support"}},
		Months: map[string]PersonalUnitFacts{"1": {FieldResonance: &PersonalFieldResonance{Score: 50, Band: "neutral"}}},
	}
	for _, p := range []string{forecastPersonalYearPrompt(f), forecastPersonalMonthPrompt(f, 1)} {
		if !strings.Contains(p, `"sign_field"`) || !strings.Contains(p, `"field_resonance"`) {
			t.Fatalf("в промпте нет поля/резонанса: %.300s", p)
		}
		if !strings.Contains(p, "поле знака натального Солнца") {
			t.Fatalf("в промпте нет модели поля: %.300s", p)
		}
	}
}

func TestForecastSignFieldHTTPBadArgs(t *testing.T) {
	for _, q := range []string{
		"/api/v1/forecast/sign-field?sun_sign=99",
		"/api/v1/forecast/sign-field?sun_sign=x",
		"/api/v1/forecast/sign-field?year=1800&sun_sign=2",
		"/api/v1/forecast/sign-field?month=13&sun_sign=2",
		"/api/v1/forecast/sign-field",
	} {
		req := httptest.NewRequest(http.MethodGet, q, nil)
		w := httptest.NewRecorder()
		handleForecastSignField(w, req)
		if w.Code != http.StatusBadRequest {
			t.Fatalf("%s: код %d, ожидался 400 (%s)", q, w.Code, w.Body.String())
		}
	}
}

func TestForecastSignFieldHTTPBySunSign(t *testing.T) {
	if GetEphePath() == "" {
		t.Skip("нет каталога эфемерид")
	}
	t.Setenv("FORECAST_STORE_DIR", t.TempDir())
	calc := astro.NewCalculator(GetEphePath())
	defer calc.Close()
	if err := forecastEnsureFacts(context.Background(), calc, 2027, true); err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodGet, "/api/v1/forecast/sign-field?year=2027&sun_sign=2", nil)
	w := httptest.NewRecorder()
	handleForecastSignField(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("код %d: %s", w.Code, w.Body.String())
	}
	var resp struct {
		OK   bool `json:"ok"`
		Data struct {
			Field *PersonalSignField `json:"field"`
		} `json:"data"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if !resp.OK || resp.Data.Field == nil || resp.Data.Field.Sign != 2 || len(resp.Data.Field.Months) != 12 {
		t.Fatalf("поле: %+v", resp.Data.Field)
	}
}

func TestForecastLoadSignRejectsStaleVersion(t *testing.T) {
	t.Setenv("FORECAST_STORE_DIR", t.TempDir())
	dir := filepath.Dir(forecastSignPath(2027, 2))
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	old := `{"sign":2,"name":"Близнецы"}`
	if err := os.WriteFile(forecastSignPath(2027, 2), []byte(old), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := forecastLoadSign(2027, 2); err == nil {
		t.Fatal("старый sign-файл без версии должен отклоняться")
	}
	cur := `{"version":"` + forecastFactsVersion + `","sign":2,"name":"Близнецы"}`
	if err := os.WriteFile(forecastSignPath(2027, 2), []byte(cur), 0o644); err != nil {
		t.Fatal(err)
	}
	sf, err := forecastLoadSign(2027, 2)
	if err != nil || sf.Version != forecastFactsVersion {
		t.Fatalf("актуальный sign-файл: %+v, %v", sf, err)
	}
}

func TestForecastSignFieldHTTPUsesUTCOffsetWithCoords(t *testing.T) {
	if GetEphePath() == "" {
		t.Skip("нет каталога эфемерид")
	}
	t.Setenv("FORECAST_STORE_DIR", t.TempDir())
	calc := astro.NewCalculator(GetEphePath())
	defer calc.Close()
	if err := forecastEnsureFacts(context.Background(), calc, 2027, true); err != nil {
		t.Fatal(err)
	}
	get := func(off string) int {
		req := httptest.NewRequest(http.MethodGet, "/api/v1/forecast/sign-field?year=2027&date=2027-03-20&time=12:00&lat=0&lon=0&utc_offset="+off, nil)
		w := httptest.NewRecorder()
		handleForecastSignField(w, req)
		if w.Code != http.StatusOK {
			t.Fatalf("offset %s: код %d: %s", off, w.Code, w.Body.String())
		}
		var resp struct {
			Data struct {
				Field *PersonalSignField `json:"field"`
			} `json:"data"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil || resp.Data.Field == nil {
			t.Fatalf("offset %s: поле: %v %s", off, err, w.Body.String())
		}
		return resp.Data.Field.Sign
	}
	plus := get("12")
	minus := get("-12")
	if plus == minus {
		t.Fatalf("utc_offset проигнорирован: знак Солнца одинаковый (%d)", plus)
	}
}

func TestForecastSignFieldCustomCalendarOrbsInMemory(t *testing.T) {
	if GetEphePath() == "" {
		t.Skip("нет каталога эфемерид")
	}
	t.Setenv("FORECAST_STORE_DIR", t.TempDir())
	calc := astro.NewCalculator(GetEphePath())
	defer calc.Close()
	orbs, err := parseOrbMap("0:7,60:4,90:5,120:6,180:4")
	if err != nil {
		t.Fatal(err)
	}
	field, err := forecastSignFieldFor(context.Background(), calc, 2027, 2, orbs)
	if err != nil || field == nil || field.Sign != 2 || len(field.Months) != 12 {
		t.Fatalf("поле с пользовательскими орбисами: %+v, %v", field, err)
	}
	if _, err := os.Stat(forecastFactsPath(2027)); !os.IsNotExist(err) {
		t.Fatalf("общий facts.json не должен писаться при нестандартных орбисах (err=%v)", err)
	}
}

func TestForecastSignFieldHTTPMonthFilters(t *testing.T) {
	if GetEphePath() == "" {
		t.Skip("нет каталога эфемерид")
	}
	t.Setenv("FORECAST_STORE_DIR", t.TempDir())
	calc := astro.NewCalculator(GetEphePath())
	defer calc.Close()
	if err := forecastEnsureFacts(context.Background(), calc, 2027, true); err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodGet, "/api/v1/forecast/sign-field?year=2027&sun_sign=2&month=3", nil)
	w := httptest.NewRecorder()
	handleForecastSignField(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("код %d: %s", w.Code, w.Body.String())
	}
	var resp struct {
		Data struct {
			Field *PersonalSignField `json:"field"`
		} `json:"data"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil || resp.Data.Field == nil {
		t.Fatalf("ответ: %v %s", err, w.Body.String())
	}
	if len(resp.Data.Field.Months) != 1 || resp.Data.Field.Months["3"].Emphasis == nil {
		t.Fatalf("month=3 должен оставить только март: %+v", resp.Data.Field.Months)
	}
}

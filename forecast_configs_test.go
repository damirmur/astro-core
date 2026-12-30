package main

import (
	"strings"
	"testing"
	"time"

	"github.com/damirmur/swisseph_build/pkg/astro"
)

func TestForecastMinorTrines(t *testing.T) {
	// Уран 60°, Нептун 0°, Плутон 300°: Уран–Плутон трин (120°),
	// Нептун в секстиле к обоим (60°) — малый тригон с вершиной Нептун.
	pos := []astro.PlanetPoint{
		{ID: 0, Longitude: 200}, {ID: 1, Longitude: 210}, {ID: 2, Longitude: 220},
		{ID: 3, Longitude: 230}, {ID: 4, Longitude: 240}, {ID: 5, Longitude: 250},
		{ID: 6, Longitude: 190}, {ID: 7, Longitude: 60}, {ID: 8, Longitude: 0}, {ID: 9, Longitude: 300},
	}
	got := forecastMinorTrines(pos)
	var found *astro.Configuration
	for i := range got {
		if got[i].Apex == "Neptune" && len(got[i].Planets) == 3 &&
			got[i].Planets[0] == "Uranus" && got[i].Planets[1] == "Neptune" && got[i].Planets[2] == "Pluto" {
			found = &got[i]
			break
		}
	}
	if found == nil {
		t.Fatalf("не найден малый тригон Уран–Нептун–Плутон: %+v", got)
	}
	if found.Type != forecastConfigTypeMinorTrine || found.Strength != 1 {
		t.Fatalf("неожиданная конфигурация: %+v", *found)
	}
}

func TestForecastConfigMajor(t *testing.T) {
	if !forecastConfigIsMajor(ForecastConfigInterval{Planets: []string{"Neptune", "Pluto", "Uranus"}}) {
		t.Fatal("Уран–Нептун–Плутон должен быть ключевой")
	}
	if forecastConfigIsMajor(ForecastConfigInterval{Planets: []string{"Sun", "Neptune", "Uranus"}}) {
		t.Fatal("конфигурация с Солнцем не ключевая")
	}
	if forecastConfigIsMajor(ForecastConfigInterval{Planets: []string{"Uranus", "Neptune"}}) {
		t.Fatal("двух планет мало для ключевой")
	}
}

func TestForecastTextVersionCompat(t *testing.T) {
	if !forecastTextVersionOK(forecastFactsVersion) {
		t.Fatal("текущая версия должна читаться")
	}
	if !forecastTextVersionOK("forecast/v1;se=2.10.03;rules=2") {
		t.Fatal("старые тексты rules=2 должны читаться без перегенерации")
	}
	if forecastTextVersionOK("forecast/v0") {
		t.Fatal("чужая версия не должна читаться")
	}
}

func TestForecastPromptConfigs(t *testing.T) {
	ivs := []ForecastConfigInterval{
		{
			Type: "minor_trine", Planets: []string{"Uranus", "Neptune", "Pluto"}, Apex: "Neptune",
			From: "2026-04-15T00:00:00Z", To: "2027-09-03T00:00:00Z",
			Peak: "2026-07-18T00:00:00Z", Strength: 0.97, MoonTriggered: true,
		},
		{
			Type: "t_square", Planets: []string{"Sun", "Mars", "Saturn"}, Apex: "Mars",
			From: "2027-01-01T00:00:00Z", To: "2027-01-03T00:00:00Z",
			Peak: "2027-01-02T00:00:00Z", Strength: 0.5,
		},
		{
			Type: "t_square", Planets: []string{"Sun", "Mars", "Saturn"}, Apex: "Mars",
			From: "2027-06-01T00:00:00Z", To: "2027-06-05T00:00:00Z",
			Peak: "2027-06-02T00:00:00Z", Strength: 0.9,
		},
	}
	out := forecastPromptConfigs(ivs)
	if len(out) != 2 {
		t.Fatalf("записей %d, ожидалось 2: %+v", len(out), out)
	}
	if out[0]["type"] != "малый тригон" || out[0]["major"] != true || out[0]["peak"] != "2026-07-18" {
		t.Fatalf("major-конфигурация не первая/без пика: %+v", out[0])
	}
	if out[0]["moon_triggered"] != true || out[0]["apex"] != "Нептун" || out[0]["from"] != "2026-04-15" || out[0]["to"] != "2027-09-03" {
		t.Fatalf("неверные поля major: %+v", out[0])
	}
	// Разрывные интервалы одного ключа не склеиваются: остаётся сильнейший.
	if out[1]["from"] != "2027-06-01" || out[1]["to"] != "2027-06-05" || out[1]["peak"] != "2027-06-02" {
		t.Fatalf("интервалы одного ключа склеены: %+v", out[1])
	}
}

func TestForecastPromptConfigsKeepsKeyIntervals(t *testing.T) {
	ivs := []ForecastConfigInterval{
		{
			Type: "cradle", Planets: []string{"Venus", "Uranus", "Neptune", "Pluto"},
			From: "2027-01-08T00:00:00Z", To: "2027-01-13T00:00:00Z",
			Peak: "2027-01-10T00:00:00Z", Strength: 0.3, MoonTriggered: true,
		},
		{
			Type: "cradle", Planets: []string{"Venus", "Uranus", "Neptune", "Pluto"},
			From: "2027-08-01T00:00:00Z", To: "2027-08-04T00:00:00Z",
			Peak: "2027-08-02T00:00:00Z", Strength: 0.34, MoonTriggered: true,
		},
		{
			Type: "thor_hammer", Planets: []string{"Venus", "Mars", "Uranus"},
			From: "2027-02-16T00:00:00Z", To: "2027-02-19T00:00:00Z",
			Peak: "2027-02-18T00:00:00Z", Strength: 0.9, MoonTriggered: true,
		},
	}
	out := forecastPromptConfigs(ivs)
	if len(out) != 3 {
		t.Fatalf("ключевые интервалы схлопнуты: %d, %+v", len(out), out)
	}
	for _, c := range out {
		if c["key"] != true {
			t.Fatalf("нет пометки key: %+v", c)
		}
		if mn, _ := c["meaning"].(string); mn == "" {
			t.Fatalf("нет смысла конфигурации: %+v", c)
		}
	}
}

func TestForecastPromptNamedAspectsKeyAndMeaning(t *testing.T) {
	ivs := []ForecastNamedAspect{
		{Pair: []string{"Venus", "Mars"}, Aspect: "trine", From: "2027-02-05T00:00:00Z", To: "2027-02-12T00:00:00Z", Strength: 0.9, MoonTriggered: true},
		{Pair: []string{"Jupiter", "Saturn"}, Aspect: "trine", From: "2027-03-04T00:00:00Z", To: "2027-08-13T00:00:00Z", Strength: 0.4, MoonTriggered: true},
	}
	out := forecastPromptNamedAspects(ivs)
	if len(out) != 2 {
		t.Fatalf("именных аспектов %d: %+v", len(out), out)
	}
	// Промпт отдаёт именные аспекты хронологически: февраль раньше марта.
	if out[0]["pair"].([]string)[0] != "Венера" || out[1]["pair"].([]string)[0] != "Юпитер" {
		t.Fatalf("именные аспекты не по дате: %+v", out)
	}
	if out[1]["key"] != true {
		t.Fatalf("ключевой именной аспект потерял пометку key: %+v", out[1])
	}
	if mn, _ := out[1]["meaning"].(string); mn == "" || !strings.Contains(mn, "структур") {
		t.Fatalf("нет смысла именного аспекта: %+v", out[1])
	}
	if _, has := out[0]["key"]; has {
		t.Fatalf("Венера–Марс не должна быть ключевой парой: %+v", out[0])
	}
}

func TestForecastPromptPopularInterpretsConfigs(t *testing.T) {
	opts := ForecastPromptOptions{Variant: ForecastVariant{Style: "popular", School: "free"}}
	p := forecastYearPromptEx(&ForecastFacts{Year: 2027}, nil, opts)
	for _, want := range []string{"major", "key", "meaning"} {
		if !strings.Contains(p, want) {
			t.Fatalf("в популярном промпте нет %q", want)
		}
	}
	extra := opts.extraPrompt()
	for _, want := range []string{"СТИЛЬ ПОПУЛЯРНЫЙ", "поле meaning", "малый тригон", "Не упоминай планеты", "Если в JSON есть поле meaning", "не выдумывай"} {
		if !strings.Contains(extra, want) {
			t.Fatalf("в popular extraPrompt нет %q", want)
		}
	}
	for _, tmpl := range []string{forecastDefaultYearPrompt, forecastDefaultMonthPrompt} {
		if !strings.Contains(tmpl, "major/key") || !strings.Contains(tmpl, "meaning") {
			t.Fatal("запасной промпт не требует интерпретации ключевых конфигураций")
		}
		if !strings.Contains(tmpl, "без дат") {
			t.Fatal("запасной промпт не запрещает даты в summary")
		}
	}
}

func TestForecastPromptKeyConfigsMatchesMainList(t *testing.T) {
	ivs := []ForecastConfigInterval{
		// Длительный major — попадает.
		{Type: "minor_trine", Planets: []string{"Uranus", "Neptune", "Pluto"}, From: "2026-04-15T00:00:00Z", To: "2027-09-03T00:00:00Z", MoonTriggered: true},
		// Короткая однодневная колыбель с Луной — как в UI, не попадает.
		{Type: "cradle", Planets: []string{"Moon", "Uranus", "Neptune", "Pluto"}, From: "2027-01-04T00:00:00Z", To: "2027-01-04T00:00:00Z", MoonTriggered: true},
		// Без активации Луной — не попадает.
		{Type: "cradle", Planets: []string{"Venus", "Uranus", "Neptune", "Pluto"}, From: "2027-01-08T00:00:00Z", To: "2027-01-13T00:00:00Z"},
		// Редкая с медленной и Луной, 2+ дней — попадает.
		{Type: "cradle", Planets: []string{"Venus", "Uranus", "Neptune", "Pluto"}, From: "2027-01-08T00:00:00Z", To: "2027-01-13T00:00:00Z", MoonTriggered: true},
	}
	out := forecastPromptKeyConfigs(ivs)
	if len(out) != 2 {
		t.Fatalf("ключевых конфигураций %d, ожидалось 2: %+v", len(out), out)
	}
	named := forecastPromptKeyNamedAspects([]ForecastNamedAspect{
		{Pair: []string{"Jupiter", "Saturn"}, Aspect: "trine", From: "2027-03-04T00:00:00Z", To: "2027-08-13T00:00:00Z", MoonTriggered: true},
		{Pair: []string{"Jupiter", "Saturn"}, Aspect: "square", From: "2027-03-04T00:00:00Z", To: "2027-08-13T00:00:00Z"},
		{Pair: []string{"Venus", "Mars"}, Aspect: "trine", From: "2027-02-05T00:00:00Z", To: "2027-02-12T00:00:00Z", MoonTriggered: true},
	})
	if len(named) != 1 || forecastNamedAspectPairKey(named[0].Pair) != "Jupiter-Saturn" {
		t.Fatalf("ключевые именные аспекты: %+v", named)
	}
}

func TestForecastYearPromptPayloadKeyOnly(t *testing.T) {
	facts := &ForecastFacts{Year: 2027}
	facts.General.Configurations = []ForecastConfigInterval{
		{Type: "minor_trine", Planets: []string{"Uranus", "Neptune", "Pluto"}, Apex: "Neptune", From: "2026-04-15T00:00:00Z", To: "2027-09-03T00:00:00Z", Peak: "2026-07-18T00:00:00Z", Strength: 0.9, MoonTriggered: true},
		{Type: "t_square", Planets: []string{"Sun", "Mars", "Saturn"}, Apex: "Mars", From: "2027-01-01T00:00:00Z", To: "2027-01-01T00:00:00Z", Strength: 0.5, MoonTriggered: true},
	}
	facts.General.NamedAspects = []ForecastNamedAspect{
		{Pair: []string{"Jupiter", "Saturn"}, Aspect: "trine", From: "2027-03-04T00:00:00Z", To: "2027-02-13T00:00:00Z", Strength: 0.4, MoonTriggered: true},
		{Pair: []string{"Venus", "Mars"}, Aspect: "trine", From: "2027-02-05T00:00:00Z", To: "2027-02-12T00:00:00Z", Strength: 0.9, MoonTriggered: true},
	}
	p := forecastYearPromptEx(facts, nil, ForecastPromptOptions{})
	for _, want := range []string{`"major":true`, `"key":true`, `"meaning":`, "Юпитер"} {
		if !strings.Contains(p, want) {
			t.Fatalf("в payload годового промпта нет %q", want)
		}
	}
	for _, bad := range []string{"Венера", `"type":"тау-квадрат"`, `"type":"стеллиум"`} {
		if strings.Contains(p, bad) {
			t.Fatalf("в payload попала неключевая конфигурация/аспект %q", bad)
		}
	}

	// Если major/key нет — fallback на 2–3 сильнейшие moon_triggered.
	fb := &ForecastFacts{Year: 2027}
	fb.General.Configurations = []ForecastConfigInterval{
		{Type: "t_square", Planets: []string{"Sun", "Mars", "Saturn"}, Apex: "Mars", From: "2027-01-01T00:00:00Z", To: "2027-01-03T00:00:00Z", Strength: 0.5, MoonTriggered: true},
		{Type: "t_square", Planets: []string{"Sun", "Mars", "Uranus"}, Apex: "Uranus", From: "2027-02-01T00:00:00Z", To: "2027-02-03T00:00:00Z", Strength: 0.9, MoonTriggered: true},
	}
	p2 := forecastYearPromptEx(fb, nil, ForecastPromptOptions{})
	if !strings.Contains(p2, `"configurations"`) || !strings.Contains(p2, "Уран") || !strings.Contains(p2, `"moon_triggered":true`) {
		t.Fatalf("fallback moon_triggered не сформирован: %.300s", p2)
	}
}

func TestForecastPersonalPopularPromptHasConditionalMeaning(t *testing.T) {
	f := &PersonalForecastFacts{Year: 2027}
	opts := ForecastPromptOptions{Variant: ForecastVariant{Style: "popular", School: "free"}}
	for _, p := range []string{forecastPersonalYearPromptEx(f, opts), forecastPersonalMonthPromptEx(f, 1, opts)} {
		if !strings.Contains(p, "Если в JSON есть поле meaning") || !strings.Contains(p, "не выдумывай") {
			t.Fatalf("персональный popular-промпт требует отсутствующие поля: %.400s", p)
		}
	}
}

func TestForecastPreTranslateTerms(t *testing.T) {
	in := "Секиры требуют сил, секира с вершиной Венера; малый тригон и мистический прямоугольник; оси Рака и Козерога."
	out := forecastPreTranslate(in, "ru", "en")
	for _, want := range []string{"Thor's Hammer", "apex", "minor grand trine", "mystic rectangle", "оси Рака"} {
		if !strings.Contains(out, want) {
			t.Fatalf("в предпереводе нет %q: %s", want, out)
		}
	}
	if strings.Contains(out, "Секир") || strings.Contains(out, "вершин") {
		t.Fatalf("термины не заменены: %s", out)
	}
	if got := forecastPreTranslate(in, "en", "ru"); got != in {
		t.Fatalf("для не-RU→EN текст изменён: %s", got)
	}
}

func positionsFromLon(lons map[int]float64) []astro.PlanetPoint {
	out := make([]astro.PlanetPoint, 0, len(lons))
	for id, lon := range lons {
		out = append(out, astro.PlanetPoint{ID: id, Longitude: lon})
	}
	return out
}

func hasConfig(conf []astro.Configuration, typ string, planets []string) bool {
	for _, c := range conf {
		if c.Type != typ || len(c.Planets) != len(planets) {
			continue
		}
		ok := true
		for i := range planets {
			if c.Planets[i] != planets[i] {
				ok = false
				break
			}
		}
		if ok {
			return true
		}
	}
	return false
}

func TestForecastArticleConfigs(t *testing.T) {
	base := func(extra map[int]float64) []astro.PlanetPoint {
		lons := map[int]float64{0: 10, 1: 200, 2: 310, 3: 330, 4: 30, 5: 40, 6: 50, 7: 60, 8: 70, 9: 80}
		for id, lon := range extra {
			lons[id] = lon
		}
		return positionsFromLon(lons)
	}
	cases := []struct {
		name    string
		extra   map[int]float64
		typ     string
		planets []string
	}{
		{
			// Колыбель: 0° — 60° — 120° — 180° (три секстиля, два трина, оппозиция).
			name: "cradle", extra: map[int]float64{2: 0, 3: 60, 4: 120, 5: 180},
			typ: forecastConfigTypeCradle, planets: []string{"Mercury", "Venus", "Mars", "Jupiter"},
		},
		{
			// Мистический прямоугольник: 0° — 60° — 180° — 240°.
			name: "mystic_rectangle", extra: map[int]float64{2: 0, 3: 60, 4: 180, 5: 240},
			typ: forecastConfigTypeMysticRectangle, planets: []string{"Mercury", "Venus", "Mars", "Jupiter"},
		},
		{
			// Секира: квадрат 0°—90°, вершина 225° в 135° к обеим.
			name: "thor_hammer", extra: map[int]float64{4: 0, 5: 90, 6: 225},
			typ: forecastConfigTypeThorHammer, planets: []string{"Mars", "Jupiter", "Saturn"},
		},
		{
			// Бумеранг: йод с вершиной 0°, база 150°—210°, оппозиция к вершине 180°.
			name: "boomerang", extra: map[int]float64{2: 0, 3: 150, 4: 210, 5: 180},
			typ: forecastConfigTypeBoomerang, planets: []string{"Mercury", "Venus", "Mars", "Jupiter"},
		},
		{
			// Звезда Давида: шесть планет с шагом 60°.
			name: "grand_sextile", extra: map[int]float64{4: 0, 5: 60, 6: 120, 7: 180, 8: 240, 9: 300},
			typ: forecastConfigTypeGrandSextile, planets: []string{"Mars", "Jupiter", "Saturn", "Uranus", "Neptune", "Pluto"},
		},
		{
			// Дротик: малый тригон 0°—120° с вершиной 60°, плюс 30° в двух полусекстилях.
			name: "dart", extra: map[int]float64{2: 0, 3: 120, 4: 60, 5: 30},
			typ: forecastConfigTypeDart, planets: []string{"Mercury", "Venus", "Mars", "Jupiter"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			conf, _, _ := forecastDetectDay(base(tc.extra))
			if !hasConfig(conf, tc.typ, tc.planets) {
				t.Fatalf("не найдена конфигурация %s %v: %+v", tc.typ, tc.planets, conf)
			}
		})
	}
}

func TestForecastNamedAspectAndMoonTrigger(t *testing.T) {
	lons := map[int]float64{
		0: 200, 1: 0, 2: 210, 3: 220, 4: 230, 5: 120, 6: 0, 7: 240, 8: 250, 9: 260,
	}
	_, named, moonTargets := forecastDetectDay(positionsFromLon(lons))
	if len(named) == 0 {
		t.Fatalf("именные аспекты не найдены: %+v", named)
	}
	found := false
	for _, na := range named {
		if forecastNamedAspectPairKey(na.Pair) == "Jupiter-Saturn" && na.Aspect == "trine" {
			found = true
			if !forecastNamedAspectMoonTrigger(na, moonTargets) {
				t.Fatal("Луна в аспекте к Юпитеру-Сатурну должна активировать аспект")
			}
		}
	}
	if !found {
		t.Fatalf("нет именного аспекта Юпитер-Сатурн трин: %+v", named)
	}
	// Конфигурация с Луной активируется Луной; без неё и без аспекта Луны — нет.
	if !forecastConfigMoonTriggered(astro.Configuration{Planets: []string{"Moon", "Saturn", "Neptune"}}, map[int]bool{}) {
		t.Fatal("конфигурация с Луной должна считаться активированной")
	}
	if forecastConfigMoonTriggered(astro.Configuration{Planets: []string{"Jupiter", "Saturn", "Uranus"}}, map[int]bool{}) {
		t.Fatal("без аспекта Луны конфигурация не активирована")
	}
}

func TestForecastDartDoesNotDuplicateYod(t *testing.T) {
	// 0°–60° секстиль, 210° в квинконсе к обоим — йод; 120° даёт малый тригон,
	// но не два полусекстиля, поэтому дротика быть не должно.
	pos := positionsFromLon(map[int]float64{2: 0, 3: 60, 4: 120, 5: 210})
	conf, _, _ := forecastDetectDay(pos)
	var hasYod, hasDart bool
	for _, c := range conf {
		switch c.Type {
		case "yod":
			hasYod = true
		case forecastConfigTypeDart:
			hasDart = true
		}
	}
	if !hasYod {
		t.Fatalf("ожидался йод: %+v", conf)
	}
	if hasDart {
		t.Fatalf("квинконсный йод не должен дублироваться дротиком: %+v", conf)
	}
}

func TestForecastClipToMonth(t *testing.T) {
	start := time.Date(2027, 8, 1, 0, 0, 0, 0, time.UTC)
	end := start.AddDate(0, 1, 0)
	cfgs := []ForecastConfigInterval{{
		Type: forecastConfigTypeMinorTrine, Planets: []string{"Uranus", "Neptune", "Pluto"},
		From: "2026-04-15T00:00:00Z", To: "2027-09-03T00:00:00Z", Peak: "2026-07-18T00:00:00Z",
	}}
	got := forecastClipConfigsToWindow(cfgs, start, end)
	if len(got) != 1 || forecastDateYMD(got[0].From) != "2027-08-01" ||
		forecastDateYMD(got[0].To) != "2027-08-31" || got[0].Peak != "" {
		t.Fatalf("неверная обрезка конфигурации: %+v", got)
	}
	named := []ForecastNamedAspect{{
		Pair: []string{"Jupiter", "Saturn"}, Aspect: "trine",
		From: "2027-03-04T00:00:00Z", To: "2027-08-13T00:00:00Z", Peak: "2027-07-12T00:00:00Z",
	}}
	gotN := forecastClipNamedAspectsToWindow(named, start, end)
	if len(gotN) != 1 || forecastDateYMD(gotN[0].From) != "2027-08-01" ||
		forecastDateYMD(gotN[0].To) != "2027-08-13" || gotN[0].Peak != "" {
		t.Fatalf("неверная обрезка именного аспекта: %+v", gotN)
	}
}

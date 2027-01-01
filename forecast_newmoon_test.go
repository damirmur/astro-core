package main

import (
	"context"
	"strings"
	"testing"

	"github.com/damirmur/swisseph_build/pkg/astro"
)

func TestForecastNewMoonFacts(t *testing.T) {
	if ephe := GetEphePath(); ephe == "" {
		t.Skip("нет каталога эфемерид")
	}
	t.Setenv("FORECAST_STORE_DIR", t.TempDir())
	calc := astro.NewCalculator(GetEphePath())
	defer calc.Close()
	facts, _, err := forecastComputeFacts(context.Background(), calc, 2027)
	if err != nil {
		t.Fatal(err)
	}
	nm := facts.Months["1"].NewMoon
	if nm == nil {
		t.Fatal("нет new_moon в фактах января 2027")
	}
	if nm.Sign != 9 || nm.Degree < 16 || nm.Degree > 19 {
		t.Fatalf("новолуние января: sign=%d degree=%.1f (ожидался Козерог ~17°)", nm.Sign, nm.Degree)
	}
	foundMercury := false
	for _, p := range nm.Planets {
		if p.Planet == "2" && p.Sign == 9 {
			foundMercury = true
		}
	}
	if !foundMercury {
		t.Fatalf("нет Меркурия в Козероге в снимке: %+v", nm.Planets)
	}
	foundAspect := false
	for _, a := range nm.Aspects {
		if a.ToNewMoon && len(a.Planets) == 1 && a.Planets[0] == "2" && a.Aspect == "0" {
			foundAspect = true
		}
	}
	if !foundAspect {
		t.Fatalf("нет соединения новолуния с Меркурием: %+v", nm.Aspects)
	}
	if len(nm.Configurations) == 0 {
		t.Fatal("нет активных конфигураций на новолуние")
	}
}

func TestForecastNewMoonPromptStyles(t *testing.T) {
	facts := &ForecastFacts{Year: 2027, Months: map[string]ForecastUnitFacts{
		"1": {NewMoon: &ForecastNewMoon{Date: "2027-01-07T20:24:00Z", Sign: 9, Degree: 17.3,
			Planets: []ForecastNewMoonPlanet{{Planet: "2", Sign: 9, Degree: 21}},
			Aspects: []ForecastNewMoonAspect{{Planets: []string{"2"}, Aspect: "0", Orb: 3.7, ToNewMoon: true}},
		}},
	}}
	astroPrompt := forecastNewMoonPrompt(facts, []int{1}, ForecastPromptOptions{Variant: ForecastVariant{Style: "astro"}}, false, nil)
	if !strings.Contains(astroPrompt, "соединение") || !strings.Contains(astroPrompt, "Меркурий") {
		t.Fatalf("astro-промпт без фактов: %s", astroPrompt)
	}
	popPrompt := forecastNewMoonPrompt(facts, []int{1}, ForecastPromptOptions{Variant: ForecastVariant{Style: "popular"}}, false, nil)
	if !strings.Contains(popPrompt, "Не перечисляй планеты") || !strings.Contains(popPrompt, "без номеров домов") {
		t.Fatalf("popular-промпт без запрета перечня/домов: %s", popPrompt)
	}
	housePrompt := forecastNewMoonPrompt(facts, []int{1}, ForecastPromptOptions{Variant: ForecastVariant{Style: "popular"}}, true, map[string]int{"1": 10})
	if !strings.Contains(housePrompt, `"house":10`) || !strings.Contains(housePrompt, "house_theme") {
		t.Fatalf("personal-промпт без дома: %s", housePrompt)
	}
}

func TestForecastNewMoonParseAndTranslate(t *testing.T) {
	reply := `{"1":"` + strings.Repeat("Новолуние в Козероге подводит к спокойным реалистичным целям. ", 2) + `"}`
	out, errs := forecastNewMoonParseReply(reply, []int{1})
	if len(errs) != 0 || out["1"] == "" {
		t.Fatalf("разбор ответа: %v %q", errs, out)
	}
	if _, errs := forecastNewMoonParseReply(`{"1":"коротко"}`, []int{1}); len(errs) == 0 {
		t.Fatal("слишком короткий текст должен отклоняться")
	}
	dst, n, err := forecastTranslateNewMoon(map[string]string{"1": "текст"}, nil, "ru", "en")
	if err != nil || n != 1 {
		t.Fatalf("translate stub: n=%d err=%v dst=%v", n, err, dst)
	}
}

func TestForecastEnsureNewMoonBackfillOnlyField(t *testing.T) {
	t.Setenv("FORECAST_STORE_DIR", t.TempDir())
	v := ForecastVariant{Style: "astro", School: "free"}
	f := forecastNewTextsFile(2027, "ru")
	f.General.Year = ForecastTextUnit{Summary: "Годовой текст, который нельзя менять."}
	f.General.Months["1"] = ForecastTextUnit{Summary: "Месячный текст, который нельзя менять.", Spheres: map[string]string{"career": "Сфера карьеры."}}
	if err := forecastSaveTextsVariant(2027, f, v); err != nil {
		t.Fatal(err)
	}
	facts := &ForecastFacts{Year: 2027, Months: map[string]ForecastUnitFacts{
		"1": {NewMoon: &ForecastNewMoon{Date: "2027-01-07T20:24:00Z", Sign: 9, Degree: 17.3,
			Planets: []ForecastNewMoonPlanet{{Planet: "2", Sign: 9, Degree: 21}},
			Aspects: []ForecastNewMoonAspect{{Planets: []string{"2"}, Aspect: "0", Orb: 3.7, ToNewMoon: true}},
		}},
	}}
	old := forecastNewMoonLLMCall
	defer func() { forecastNewMoonLLMCall = old }()
	forecastNewMoonLLMCall = func(ctx context.Context, prompt string, months []int, usage *forecastUsage) (map[string]string, string, error) {
		if len(months) != 1 || months[0] != 1 {
			t.Fatalf("должен генерироваться только месяц 1, пришло %v", months)
		}
		return map[string]string{"1": strings.Repeat("Новолуние в Козероге задаёт спокойный и практичный тон месяцу. ", 2)}, "stub", nil
	}
	usage := &forecastUsage{}
	n, err := forecastEnsureNewMoonRU(context.Background(), facts, f, v, ForecastPromptOptions{Variant: v}, usage, nil)
	if err != nil || n != 1 {
		t.Fatalf("backfill: n=%d err=%v", n, err)
	}
	got := forecastLoadTextsVariant(2027, "ru", v)
	if got.General.Year.Summary != "Годовой текст, который нельзя менять." {
		t.Fatal("изменился годовой summary")
	}
	if got.General.Months["1"].Summary != "Месячный текст, который нельзя менять." || got.General.Months["1"].Spheres["career"] != "Сфера карьеры." {
		t.Fatal("изменились поля месячного юнита")
	}
	if strings.TrimSpace(got.NewMoon["1"]) == "" {
		t.Fatal("new_moon не записан")
	}
	if len(forecastNewMoonMissing(got.NewMoon, []int{1})) != 0 {
		t.Fatal("new_moon всё ещё отсутствует")
	}
}

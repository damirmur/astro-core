package main

import (
	"strings"
	"testing"
)

func TestForecastBuildProfileAgeBands(t *testing.T) {
	cases := []struct {
		birth, sex, audience string
		year                 int
		age                  int
		stage                string
		aud                  string
		address              string
		parent, childEd      bool
	}{
		{"2021-05-01", "M", "", 2027, 5, "preschool", "child", "boy", true, true},
		{"2020-03-15", "W", "", 2027, 6, "preschool", "child", "girl", true, true},
		{"2018-03-15", "M", "", 2027, 8, "junior", "child", "boy", true, true},
		{"2015-01-01", "W", "", 2027, 12, "teen", "teen", "girl", true, true},
		{"2013-12-31", "-", "", 2027, 13, "teen", "teen", "neutral", false, false},
		{"2008-01-01", "M", "", 2027, 19, "adult", "adult", "boy", false, false},
		{"2018-03-15", "W", "adult", 2027, 8, "junior", "adult", "girl", false, false},
	}
	for _, c := range cases {
		p := forecastBuildProfile(c.birth, c.year, c.sex, c.audience)
		if p.Age != c.age || p.Stage != c.stage || p.Audience != c.aud || p.Address != c.address ||
			p.ParentAdvice != c.parent || p.ChildEdition != c.childEd {
			t.Errorf("%s %s %s: got %+v", c.birth, c.sex, c.audience, p)
		}
	}
}

func TestForecastPersonalPromptIncludesProfile(t *testing.T) {
	child := forecastBuildProfile("2018-03-15", 2027, "W", "")
	f := &PersonalForecastFacts{
		Year: 2027, AscSign: 5, SunSign: 2, Profile: child,
		Months: map[string]PersonalUnitFacts{"1": {}},
	}
	for _, p := range []string{forecastPersonalYearPrompt(f), forecastPersonalMonthPrompt(f, 1)} {
		for _, want := range []string{`"profile"`, `"audience":"child"`, `"address":"girl"`, `"parent_advice":true`} {
			if !strings.Contains(p, want) {
				t.Errorf("в промпте нет %s", want)
			}
		}
		if !strings.Contains(p, "Пол влияет только на род") {
			t.Errorf("в промпте нет правил пола")
		}
	}
	adult := forecastBuildProfile("1990-06-15", 2027, "M", "")
	f.Profile = adult
	p := forecastPersonalYearPrompt(f)
	if !strings.Contains(p, `"audience":"adult"`) || strings.Contains(p, `"child_edition":true`) {
		t.Errorf("взрослый профиль некорректен в промпте: %s", p)
	}
}

func TestForecastBuildProfileInvalidAndOverride(t *testing.T) {
	empty := forecastBuildProfile("", 2027, "", "")
	if empty.ParentAdvice || empty.ChildEdition || empty.Audience != "adult" {
		t.Fatalf("без даты профиль должен быть нейтральным взрослым: %+v", empty)
	}
	future := forecastBuildProfile("2030-01-01", 2027, "M", "")
	if future.ParentAdvice || future.ChildEdition || future.Stage != "adult" {
		t.Fatalf("будущая дата не детский профиль: %+v", future)
	}
	teen12 := forecastBuildProfile("2015-01-01", 2027, "W", "teen")
	if teen12.ParentAdvice || teen12.ChildEdition || teen12.Audience != "teen" {
		t.Fatalf("override teen для 12 лет: %+v", teen12)
	}
	childOverride := forecastBuildProfile("1990-06-15", 2027, "M", "child")
	if !childOverride.ParentAdvice || !childOverride.ChildEdition || childOverride.Audience != "child" {
		t.Fatalf("override child: %+v", childOverride)
	}
}

func TestForecastNormalizeAudienceSex(t *testing.T) {
	if forecastNormalizeAudience("подросток") != "teen" || forecastNormalizeAudience("auto") != "" {
		t.Fatal("normalize audience")
	}
	if forecastNormalizeSex("женский") != "W" || forecastNormalizeSex("m") != "M" || forecastNormalizeSex("?") != "-" {
		t.Fatal("normalize sex")
	}
}

func TestForecastAudiencePromptRule(t *testing.T) {
	child := forecastBuildProfile("2018-10-06", 2027, "W", "")
	rule := forecastAudiencePromptRule(child)
	for _, want := range []string{
		"АУДИТОРИЯ: РЕБЁНОК", "девочки 8 лет", "«ты»",
		"career — учёба, школа", "love — дружба, симпатии",
		"money — карманные деньги", "advice — только рекомендация родителям",
		"партнёрство", // в списке запрещённых слов
	} {
		if !strings.Contains(rule, want) {
			t.Errorf("в правиле ребёнка нет %q:\n%s", want, rule)
		}
	}
	// Правило добавляется в конец базовых legacy-промптов года и месяца.
	f := &PersonalForecastFacts{
		Year: 2027, AscSign: 5, SunSign: 2, Profile: child,
		Months: map[string]PersonalUnitFacts{"1": {}},
	}
	for _, p := range []string{forecastPersonalYearPrompt(f), forecastPersonalMonthPrompt(f, 1)} {
		if !strings.HasSuffix(p, rule) {
			t.Errorf("правило аудитории не в конце промпта")
		}
	}
	// В structured-режиме (shortIDs) базовый промпт без правила: его добавит
	// forecastCallPersonalUnitStructured в конец каждой части.
	for _, p := range []string{
		forecastPersonalYearPromptBaseEx(f, ForecastPromptOptions{Variant: ForecastVariant{Style: "astro", School: "free"}}, true),
		forecastPersonalMonthPromptBaseEx(f, 1, ForecastPromptOptions{Variant: ForecastVariant{Style: "astro", School: "free"}}, true),
	} {
		if strings.Contains(p, "=== АУДИТОРИЯ:") {
			t.Errorf("shortIDs-промпт не должен содержать правило аудитории")
		}
	}
	// Склонение возраста и адресация по полу.
	boy := forecastAudiencePromptRule(forecastBuildProfile("2026-01-01", 2027, "M", ""))
	if !strings.Contains(boy, "мальчика 1 год") || !strings.Contains(boy, "его родителя") {
		t.Errorf("правило мальчика 1 года: %s", boy)
	}
	neutral := forecastAudiencePromptRule(forecastBuildProfile("2024-01-01", 2027, "-", ""))
	if !strings.Contains(neutral, "ребёнка 3 года") || !strings.Contains(neutral, "его родителя") {
		t.Errorf("нейтральное правило 3 года: %s", neutral)
	}
	// Override child на взрослой карте не печатает нелепый возраст.
	override := forecastAudiencePromptRule(forecastBuildProfile("1990-06-15", 2027, "M", "child"))
	if strings.Contains(override, "37") || !strings.Contains(override, "мальчика и его родителя") {
		t.Errorf("override child на взрослом: %s", override)
	}
	// 12 лет: auto — teen, но parent_advice=true (совет родителям).
	teen12 := forecastBuildProfile("2015-01-01", 2027, "W", "")
	teen := forecastAudiencePromptRule(teen12)
	if teen12.Audience != "teen" || !teen12.ParentAdvice {
		t.Fatalf("12 лет профиль: %+v", teen12)
	}
	if !strings.Contains(teen, "АУДИТОРИЯ: ПОДРОСТОК") || !strings.Contains(teen, "подростка 12 лет") ||
		!strings.Contains(teen, "В advice — рекомендация родителям") || !strings.Contains(teen, "«ты»") {
		t.Errorf("правило подростка 12 лет: %s", teen)
	}
	if adult := forecastAudiencePromptRule(forecastBuildProfile("1990-06-15", 2027, "M", "")); adult != "" {
		t.Errorf("для взрослого правило должно быть пустым: %s", adult)
	}
	if empty := forecastAudiencePromptRule(nil); empty != "" {
		t.Errorf("nil-профиль: %s", empty)
	}
}

func TestForecastPromptWithCorrectionKeepsAudienceLast(t *testing.T) {
	child := forecastBuildProfile("2018-10-06", 2027, "W", "")
	rule := forecastAudiencePromptRule(child)
	prompt := "Базовый промпт" + rule
	got := forecastPromptWithCorrection(prompt, "Ошибки предыдущего ответа: сфера career пуста.")
	if strings.Count(got, "=== АУДИТОРИЯ:") != 1 {
		t.Fatalf("правило аудитории продублировано: %s", got)
	}
	if !strings.HasSuffix(strings.TrimSpace(got), "semantic.") {
		t.Fatalf("правило аудитории не последнее после ретрая: %s", got)
	}
	if strings.Index(got, "Ошибки предыдущего ответа") > strings.Index(got, "=== АУДИТОРИЯ:") {
		t.Fatalf("корректировка ретрая должна идти до правила аудитории: %s", got)
	}
	// Публичный промпт без маркера: корректировка дописывается в конец.
	pub := forecastPromptWithCorrection("Публичный промпт", "Ошибки предыдущего ответа: summary длинный.")
	if pub != "Публичный промпт\n\nОшибки предыдущего ответа: summary длинный." {
		t.Fatalf("публичный промпт: %q", pub)
	}
}

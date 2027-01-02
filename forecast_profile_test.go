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

package main

import (
	"testing"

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
			Peak: "2026-07-18T00:00:00Z", Strength: 0.97,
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
	if out[0]["apex"] != "Нептун" || out[0]["from"] != "2026-04-15" || out[0]["to"] != "2027-09-03" {
		t.Fatalf("неверные поля major: %+v", out[0])
	}
	// Разрывные интервалы одного ключа не склеиваются: остаётся сильнейший.
	if out[1]["from"] != "2027-06-01" || out[1]["to"] != "2027-06-05" || out[1]["peak"] != "2027-06-02" {
		t.Fatalf("интервалы одного ключа склеены: %+v", out[1])
	}
}

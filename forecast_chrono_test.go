package main

import (
	"strings"
	"testing"
)

func TestForecastSortHighlightsByDate(t *testing.T) {
	hs := []ForecastHighlight{
		{Date: "2027-08-17", Fact: "b", Text: "август"},
		{Date: "2027-02-06", Fact: "a", Text: "февраль"},
		{Date: "2027-08-17", Fact: "a", Text: "август-2"},
		{Date: "2027-01-10", Fact: "c", Text: "январь"},
	}
	out := forecastSortHighlights(hs)
	got := []string{out[0].Date, out[1].Date, out[2].Date, out[3].Date}
	want := []string{"2027-01-10", "2027-02-06", "2027-08-17", "2027-08-17"}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("порядок highlights: %v, нужен %v", got, want)
		}
	}
	if out[2].Fact != "b" {
		t.Fatalf("равные даты должны сохранять исходный порядок: %+v", out[2])
	}
}

func TestForecastSortProseChronologyRu(t *testing.T) {
	text := "Карьера и дело в 2027 году держатся на умении строить устойчивые договорённости. " +
		"С 4 марта по 13 августа, особенно ближе к 12 июля, сильнее проявляются ответственность и общественные задачи. " +
		"С 17 августа по 3 октября, с пиком 11 сентября, возможны неожиданные предложения. " +
		"Короткие напряжённые отрезки 16–19 февраля и 25–28 июня требуют точности, а не спешки."
	got := forecastSortProseChronology(text, 2027, 0)
	order := []string{"Карьера и дело", "16–19 февраля", "С 4 марта", "С 17 августа"}
	pos := -1
	for _, part := range order {
		i := strings.Index(got, part)
		if i < 0 {
			t.Fatalf("пропал фрагмент %q: %s", part, got)
		}
		if i <= pos {
			t.Fatalf("фрагмент %q не по хронологии: %s", part, got)
		}
		pos = i
	}
}

func TestForecastSortProseChronologyOpenEndAndYear(t *testing.T) {
	text := "Обучение идёт через практику. " +
		"С 12 августа по 2 сентября жизнь возвращает к задаче. " +
		"Долгая поддержка до 3 сентября помогает раскрывать талант. " +
		"Периоды 8–14 февраля и 25–28 июня хороши для настройки навыков. " +
		"С 20 декабря 2026 по 2 января 2027 действует перестройка."
	got := forecastSortProseChronology(text, 2027, 0)
	order := []string{"20 декабря 2026", "Долгая поддержка", "8–14 февраля", "С 12 августа"}
	pos := -1
	for _, part := range order {
		i := strings.Index(got, part)
		if i < 0 {
			t.Fatalf("пропал фрагмент %q: %s", part, got)
		}
		if i <= pos {
			t.Fatalf("фрагмент %q не по хронологии: %s", part, got)
		}
		pos = i
	}
}

func TestForecastSphereChronologyProblems(t *testing.T) {
	// Между предложениями нарушение исправляется сортировкой, не ошибкой.
	between := "С 17 августа по 3 октября возможны прорывы. С 4 марта по 13 августа устойчивые договорённости."
	if errs := forecastSphereChronologyProblems("career", between, 2027, 0); len(errs) != 0 {
		t.Fatalf("межпредложенческий порядок не должен быть ошибкой: %v", errs)
	}
	if got := forecastSortSpheresChronology(map[string]string{"career": between}, 2027, 0)["career"]; strings.Index(got, "4 марта") > strings.Index(got, "17 августа") {
		t.Fatalf("сортировка предложений не сработала: %s", got)
	}
	// Нарушение внутри одного предложения (исправляется только переписыванием).
	badIn := "С 17 августа возможны прорывы, а с 4 марта — устойчивые договорённости."
	if errs := forecastSphereChronologyProblems("career", badIn, 2027, 0); len(errs) == 0 {
		t.Fatal("нарушение хронологии внутри предложения не найдено")
	}
	good := "С 4 марта по 13 августа устойчивые договорённости. С 17 августа по 3 октября возможны прорывы."
	if errs := forecastSphereChronologyProblems("career", good, 2027, 0); len(errs) != 0 {
		t.Fatalf("ложная ошибка хронологии: %v", errs)
	}
	rangePeak := "С 4 марта по 13 августа, особенно ближе к 12 июля, сильнее проявляются ответственность. С 17 августа по 3 октября, с пиком 11 сентября, возможны предложения."
	if errs := forecastSphereChronologyProblems("career", rangePeak, 2027, 0); len(errs) != 0 {
		t.Fatalf("конец/пик периода не должен считаться нарушением: %v", errs)
	}
}

func TestForecastChronoMonthRelativeAndDecemberJanuary(t *testing.T) {
	// В феврале «в конце месяца» — это 25 февраля, а не 25 января.
	text := "Тема месяца. В конце месяца возможны перемены. С 10 февраля начнётся новый этап."
	got := forecastSortProseChronology(text, 2027, 2)
	if strings.Index(got, "С 10 февраля") > strings.Index(got, "В конце месяца") {
		t.Fatalf("февральские даты не по порядку месяца: %s", got)
	}
	good := "С 10 февраля начнётся новый этап, а в конце месяца возможны перемены."
	if errs := forecastSphereChronologyProblems("career", good, 2027, 2); len(errs) != 0 {
		t.Fatalf("ложная ошибка для «в конце месяца» февраля: %v", errs)
	}
	// Диапазон через декабрь→январь: январь относится к следующему году.
	m1 := forecastSentenceDateMatches("С 20 декабря по 2 января идёт период.", 2027, 0)
	if len(m1) < 2 || m1[0].key.Year != 2027 || m1[1].key.Year != 2028 || !m1[0].key.less(m1[1].key) {
		t.Fatalf("декабрь→январь не перешёл через год: %+v", m1)
	}
	// Явный январь 2027 и неявный декабрь перед ним: декабрь — 2026.
	m2 := forecastSentenceDateMatches("С 20 декабря по 2 января 2027 идёт период.", 2027, 0)
	if len(m2) < 2 || m2[0].key.Year != 2026 || m2[1].key.Year != 2027 {
		t.Fatalf("декабрь перед явным январём: %+v", m2)
	}
}

func TestForecastSummaryRejectsMayForms(t *testing.T) {
	probs := forecastSummaryProblems("Главная тема в мае — бережные перемены и новая практика.")
	if len(probs) == 0 {
		t.Fatal("summary с «в мае» не отклонён")
	}
}

func TestForecastStructuredSemanticAppendixPart3(t *testing.T) {
	for _, monthly := range []bool{false, true} {
		p := forecastStructuredSemanticAppendix("готовый summary", monthly)
		if !strings.Contains(p, "часть 3: резонанс") || strings.Contains(p, "часть 2") {
			t.Fatalf("semantic должен быть частью 3 (monthly=%v): %s", monthly, p)
		}
	}
}

func TestForecastSortResonanceWindowsByDate(t *testing.T) {
	ws := []ForecastResonanceWindow{
		{From: "2027-08-01", To: "2027-08-10", Score: 90},
		{From: "2027-02-01", To: "2027-02-05", Score: 40},
		{From: "2027-05-01", To: "2027-05-09", Score: 70},
	}
	got := forecastSortResonanceWindows(ws)
	if got[0].From != "2027-02-01" || got[1].From != "2027-05-01" || got[2].From != "2027-08-01" {
		t.Fatalf("резонанс не по дате: %+v", got)
	}
}

func TestForecastPromptConfigsChronological(t *testing.T) {
	ivs := []ForecastConfigInterval{
		{Type: "cradle", Planets: []string{"Venus", "Uranus", "Neptune", "Pluto"}, From: "2027-08-01T00:00:00Z", To: "2027-08-04T00:00:00Z", Strength: 0.34, MoonTriggered: true},
		{Type: "thor_hammer", Planets: []string{"Venus", "Mars", "Uranus"}, From: "2027-02-16T00:00:00Z", To: "2027-02-19T00:00:00Z", Strength: 0.9, MoonTriggered: true},
		{Type: "cradle", Planets: []string{"Venus", "Uranus", "Neptune", "Pluto"}, From: "2027-01-08T00:00:00Z", To: "2027-01-13T00:00:00Z", Strength: 0.3, MoonTriggered: true},
	}
	out := forecastPromptConfigs(ivs)
	if len(out) != 3 {
		t.Fatalf("конфигураций %d", len(out))
	}
	if out[0]["from"] != "2027-01-08" || out[1]["from"] != "2027-02-16" || out[2]["from"] != "2027-08-01" {
		t.Fatalf("конфигурации в промпте не по дате: %+v", out)
	}
}

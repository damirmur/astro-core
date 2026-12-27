package main

// forecast_named.go — именные аспекты пар планет из справочника
// «Образные названия аспектов и конфигураций» (таблица 2, кроме Хирона:
// в расчёте прогноза только планеты 0–9).

import "strings"

type forecastNamedAspectDef struct {
	A, B string
}

var forecastNamedAspectDefs = []forecastNamedAspectDef{
	{"Jupiter", "Saturn"},
	{"Jupiter", "Pluto"},
	{"Jupiter", "Uranus"},
	{"Venus", "Jupiter"},
	{"Venus", "Mars"},
	{"Venus", "Pluto"},
	{"Venus", "Neptune"},
	{"Sun", "Jupiter"},
	{"Mercury", "Uranus"},
	{"Mars", "Pluto"},
	{"Saturn", "Pluto"},
}

var forecastNamedAspectNames = map[string]string{
	"Jupiter-Saturn": "аспект королей, аспект власти, большая мутация",
	"Jupiter-Pluto":  "аспект миллионеров (миллиардеров)",
	"Jupiter-Uranus": "аспект счастливчиков, аспект гениев, аспект прорыва",
	"Venus-Jupiter":  "аспект малого и большого счастья",
	"Venus-Mars":     "аспект страсти, аспект влюблённых",
	"Venus-Pluto":    "аспект роковой любви, аспект магнетизма",
	"Venus-Neptune":  "аспект муз и художников (Золушки)",
	"Sun-Jupiter":    "аспект фаворитов, королевский аспект",
	"Mercury-Uranus": "аспект индиго, аспект изобретателей",
	"Mars-Pluto":     "аспект сверхсилы, аспект воина (хирурга)",
	"Saturn-Pluto":   "аспект стальной воли (тяжести)",
}

func forecastNamedAspectPairKey(pair []string) string {
	if len(pair) != 2 {
		return ""
	}
	return pair[0] + "-" + pair[1]
}

func forecastNamedAspectKey(na ForecastNamedAspect) string {
	return forecastNamedAspectPairKey(na.Pair) + "|" + na.Aspect
}

func forecastNamedAspectName(pair []string) string {
	return forecastNamedAspectNames[forecastNamedAspectPairKey(pair)]
}

func forecastNamedAspectRu(aspect string) string {
	switch strings.ToLower(strings.TrimSpace(aspect)) {
	case "conjunction":
		return "соединение"
	case "sextile":
		return "секстиль"
	case "square":
		return "квадрат"
	case "trine":
		return "трин"
	case "opposition":
		return "оппозиция"
	}
	return aspect
}

func forecastNamedAspectMoonTrigger(na ForecastNamedAspect, moonTargets map[int]bool) bool {
	if len(na.Pair) != 2 {
		return false
	}
	for _, name := range na.Pair {
		id, ok := forecastPlanetEnglishToID(name)
		if ok && moonTargets[id] {
			return true
		}
	}
	return false
}

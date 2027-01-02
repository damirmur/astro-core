package main

// forecast_profile.go — профиль человека для персональных прогнозов и
// интерпретаций: пол и возраст на год прогноза, возрастная группа, обращение.
// Профиль считается детерминированно на сервере из даты рождения и года
// прогноза; пол и аудиторию можно переопределить явно (sex/audience в запросе).

import (
	"strings"
	"time"
)

// ForecastPersonProfile — профиль для промптов и UI (блок profile в фактах).
type ForecastPersonProfile struct {
	Sex            string `json:"sex"`                       // M | W | -
	Age            int    `json:"age"`                       // возраст на 1 января года прогноза
	AgeEnd         int    `json:"age_end"`                   // возраст на 31 декабря года прогноза
	Stage          string `json:"stage"`                     // preschool (0–6) | junior (7–11) | teen (12–17) | adult (18+)
	Audience       string `json:"audience"`                  // child | teen | adult
	Address        string `json:"address"`                   // boy | girl | neutral
	ParentAdvice   bool   `json:"parent_advice,omitempty"`   // совет адресован родителю (дети 0–12)
	ChildEdition   bool   `json:"child_edition,omitempty"`   // детское издание: без лунных графиков и таблицы календаря
	AudienceSource string `json:"audience_source,omitempty"` // auto | override
}

// forecastNormalizeSex — M/W/- (принимает m/w, male/female, муж/жен).
func forecastNormalizeSex(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "m", "male", "муж", "мужской", "м":
		return "M"
	case "w", "f", "female", "жен", "женский", "ж":
		return "W"
	}
	return "-"
}

// forecastNormalizeAudience — child/teen/adult или пусто (авто по возрасту).
func forecastNormalizeAudience(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "child", "ребенок", "ребёнок", "дети":
		return "child"
	case "teen", "подросток", "подростки":
		return "teen"
	case "adult", "взрослый", "взрослые":
		return "adult"
	}
	return ""
}

// forecastAgeOn — полных лет на дату (month/day) года year.
func forecastAgeOn(birth time.Time, year int, month time.Month, day int) int {
	age := year - birth.Year()
	if month < birth.Month() || (month == birth.Month() && day < birth.Day()) {
		age--
	}
	if age < 0 {
		age = 0
	}
	return age
}

// forecastStageByAge — возрастная группа: 0–6, 7–11, 12–17, 18+.
func forecastStageByAge(age int) string {
	switch {
	case age <= 6:
		return "preschool"
	case age <= 11:
		return "junior"
	case age <= 17:
		return "teen"
	default:
		return "adult"
	}
}

// forecastAudienceByStage — аудитория для тона и сфер.
func forecastAudienceByStage(stage string) string {
	switch stage {
	case "preschool", "junior":
		return "child"
	case "teen":
		return "teen"
	default:
		return "adult"
	}
}

// forecastBuildProfile — профиль по локальной дате рождения (YYYY-MM-DD),
// году прогноза, полу и необязательному переопределению аудитории.
// При некорректной дате профиль нейтральный взрослый (0 лет, пол — «-»).
func forecastBuildProfile(birthDate string, year int, sexRaw, audienceRaw string) *ForecastPersonProfile {
	p := &ForecastPersonProfile{
		Sex:            forecastNormalizeSex(sexRaw),
		Stage:          "adult",
		Audience:       "adult",
		AudienceSource: "auto",
	}
	validBirth := false
	if t, err := time.Parse("2006-01-02", strings.TrimSpace(birthDate)); err == nil {
		// Дата рождения будущего года в этот профиль не попадает: считаем её
		// невалидной и оставляем нейтральный взрослый профиль.
		if !t.After(time.Date(year, time.December, 31, 0, 0, 0, 0, time.UTC)) {
			validBirth = true
			p.Age = forecastAgeOn(t, year, time.January, 1)
			p.AgeEnd = forecastAgeOn(t, year, time.December, 31)
			p.Stage = forecastStageByAge(p.Age)
			p.Audience = forecastAudienceByStage(p.Stage)
		}
	}
	if a := forecastNormalizeAudience(audienceRaw); a != "" {
		p.Audience = a
		p.AudienceSource = "override"
	}
	switch p.Sex {
	case "M":
		p.Address = "boy"
	case "W":
		p.Address = "girl"
	default:
		p.Address = "neutral"
	}
	// Детское издание и рекомендация родителям — для детей 0–12 лет
	// (по возрасту на начало года; 12-летний остаётся в подростковом тоне,
	// но получает детское оформление и совет родителю).
	if validBirth && p.Age <= 12 && (p.AudienceSource == "auto" || p.Audience == "child") {
		p.ParentAdvice = true
		p.ChildEdition = true
	}
	if p.Audience == "child" {
		p.ParentAdvice = true
		p.ChildEdition = true
	}
	return p
}

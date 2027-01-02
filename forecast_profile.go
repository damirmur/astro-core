package main

// forecast_profile.go — профиль человека для персональных прогнозов и
// интерпретаций: пол и возраст на год прогноза, возрастная группа, обращение.
// Профиль считается детерминированно на сервере из даты рождения и года
// прогноза; пол и аудиторию можно переопределить явно (sex/audience в запросе).

import (
	"fmt"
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

// forecastYearsWord — «год/года/лет» для возраста.
func forecastYearsWord(n int) string {
	if n < 0 {
		n = -n
	}
	if n%100 >= 11 && n%100 <= 14 {
		return "лет"
	}
	switch n % 10 {
	case 1:
		return "год"
	case 2, 3, 4:
		return "года"
	default:
		return "лет"
	}
}

// forecastAudiencePromptRule — короткое жёсткое правило тона и сфер для личного
// прогноза по профилю. Его добавляют в конец базового промпта и каждой части
// structured-ответа: длинный промпт (10k+ токенов) с правилом в начале
// локальная Gemma теряет, и детский прогноз получается взрослым.
// Для adult правило пустое — взрослый тон не меняем.
func forecastAudiencePromptRule(p *ForecastPersonProfile) string {
	if p == nil {
		return ""
	}
	switch p.Audience {
	case "child":
		who, parent := "ребёнка", "его"
		switch p.Address {
		case "girl":
			who, parent = "девочки", "её"
		case "boy":
			who, parent = "мальчика", "его"
		}
		whoAge := who
		// Возраст печатаем только для детского диапазона: при явном override
		// child на взрослой карте «ребёнка 37 лет» звучит бессмысленно.
		if p.Age > 0 && p.Age <= 12 {
			whoAge = fmt.Sprintf("%s %d %s", who, p.Age, forecastYearsWord(p.Age))
		}
		return fmt.Sprintf("\n\n=== АУДИТОРИЯ: РЕБЁНОК (ДЕТСКИЙ ПРОГНОЗ) ===\n"+
			"Это детский прогноз. Пиши только в детском тоне — для %s и %s родителя; обращайся к ребёнку на «ты» (не на «вы»), простыми тёплыми словами, без астрологических и взрослых терминов. "+
			"ЗАПРЕЩЕНЫ взрослые темы и слова: работа, карьера, бизнес, зарплата, профессиональные дела и достижения, авторитет, статус, брак, партнёрство, отношения в паре, беременность, кредиты, ипотека, имущество, юридические и медицинские рекомендации. "+
			"В сферах (поля JSON career/love/money/health/home/growth) пиши только так: career — учёба, школа, любимые занятия и увлечения; love — дружба, симпатии и общение со сверстниками; money — карманные деньги, копилка, обязанности и покупки; health — режим дня, сон, игры, спорт и самочувствие; home — семья, дом, своя комната и близкие; growth — интересы, кружки, новые навыки и учёба. "+
			"В advice — только рекомендация родителям (что делать и на что обратить внимание). "+
			"Правило действует во всех частях ответа: summary, highlights, spheres, advice, resonance_note, semantic.\n",
			whoAge, parent)
	case "teen":
		whoAge := "подростка"
		if p.Age >= 12 && p.Age <= 17 {
			whoAge = fmt.Sprintf("подростка %d %s", p.Age, forecastYearsWord(p.Age))
		}
		rule := fmt.Sprintf("\n\n=== АУДИТОРИЯ: ПОДРОСТОК ===\n"+
			"Пиши в подростковом тоне — для %s; обращайся на «ты»; без взрослых тем (работа, карьера, брак, беременность, кредиты, юридические и медицинские рекомендации) и пугающих формулировок; career — учёба и будущее, love — дружба и симпатии. ",
			whoAge)
		if p.ParentAdvice {
			rule += "В advice — рекомендация родителям. "
		}
		return rule + "Правило действует во всех частях ответа: summary, highlights, spheres, advice, resonance_note, semantic.\n"
	}
	return ""
}

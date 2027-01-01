package main

// forecast_newmoon.go — новолуние месяца: снимок планет и аспектов для
// фактов, генерация текста new_moon (astro/popular, общий и личный) и
// догенерация только этого поля в готовых файлах текстов.

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/damirmur/swisseph_build/pkg/astro"
)

// ForecastNewMoonPlanet — положение планеты в момент новолуния.
type ForecastNewMoonPlanet struct {
	Planet     string  `json:"planet"`
	Sign       int     `json:"sign"`
	Degree     float64 `json:"degree"`
	Retrograde bool    `json:"retrograde,omitempty"`
}

// ForecastNewMoonAspect — аспект новолуния (ToNewMoon) или фоновый аспект
// между другими планетами в момент новолуния.
type ForecastNewMoonAspect struct {
	Planets   []string `json:"planets"`
	Aspect    string   `json:"aspect"`
	Orb       float64  `json:"orb"`
	ToNewMoon bool     `json:"to_new_moon,omitempty"`
}

// ForecastNewMoon — детерминированный снимок новолуния месяца.
type ForecastNewMoon struct {
	Date           string                   `json:"date"`
	Sign           int                      `json:"sign"`
	Degree         float64                  `json:"degree"`
	Planets        []ForecastNewMoonPlanet  `json:"planets,omitempty"`
	Aspects        []ForecastNewMoonAspect  `json:"aspects,omitempty"`
	Configurations []ForecastConfigInterval `json:"configurations,omitempty"`
	NamedAspects   []ForecastNamedAspect    `json:"named_aspects,omitempty"`
}

func forecastRound1(v float64) float64 {
	return math.Round(v*10) / 10
}

func forecastNewMoonActiveAt(from, to, at time.Time) bool {
	if from.IsZero() || to.IsZero() {
		return false
	}
	return !at.Before(from) && !at.After(to)
}

func forecastNewMoonTime(s string) (time.Time, bool) {
	if t, err := time.Parse(time.RFC3339, s); err == nil {
		return t, true
	}
	t, ok := parseForecastCalTime(s)
	return t, ok
}

// forecastComputeNewMoon собирает структуру новолуния месяца из события
// lunation_new: точные положения планет 0..9, аспекты новолуния к планетам и
// сильнейшие фоновые аспекты между планетами, активные конфигурации.
func forecastComputeNewMoon(calc *astro.Calculator, events []ForecastFact, configs []ForecastConfigInterval, named []ForecastNamedAspect) *ForecastNewMoon {
	if calc == nil {
		return nil
	}
	var ev *ForecastFact
	for i := range events {
		if events[i].Type == "lunation_new" {
			ev = &events[i]
			break
		}
	}
	if ev == nil {
		return nil
	}
	t, ok := forecastNewMoonTime(ev.Date)
	if !ok {
		return nil
	}
	ids := []int{0, 1, 2, 3, 4, 5, 6, 7, 8, 9}
	points := calc.PlanetPositions(t, ids)
	if len(points) == 0 {
		return nil
	}
	pos := map[int]astro.PlanetPoint{}
	for _, p := range points {
		pos[p.ID] = p
	}
	nm, ok := pos[1]
	if !ok {
		if len(ev.Degrees) > 0 {
			nm = astro.PlanetPoint{ID: 1, Longitude: float64(ev.Degrees[0])}
		} else {
			return nil
		}
	}
	nmLon := math.Mod(math.Mod(nm.Longitude, 360)+360, 360)
	sign := int(nmLon/30) % 12
	out := &ForecastNewMoon{
		Date:   ev.Date,
		Sign:   sign,
		Degree: forecastRound1(nmLon - float64(sign)*30),
	}
	for _, id := range ids {
		p, ok := pos[id]
		if !ok {
			continue
		}
		lon := math.Mod(math.Mod(p.Longitude, 360)+360, 360)
		s := int(lon/30) % 12
		out.Planets = append(out.Planets, ForecastNewMoonPlanet{
			Planet:     strconv.Itoa(id),
			Sign:       s,
			Degree:     forecastRound1(lon - float64(s)*30),
			Retrograde: p.Speed < 0,
		})
	}
	// Аспекты новолуния к планетам (кроме Солнца и Луны).
	for id := 2; id <= 9; id++ {
		p, ok := pos[id]
		if !ok {
			continue
		}
		if _, angle, orb, ok := astro.CalculateAspect(nmLon, p.Longitude); ok {
			out.Aspects = append(out.Aspects, ForecastNewMoonAspect{
				Planets:   []string{strconv.Itoa(id)},
				Aspect:    strconv.Itoa(int(angle)),
				Orb:       forecastRound1(orb),
				ToNewMoon: true,
			})
		}
	}
	sort.SliceStable(out.Aspects, func(i, j int) bool { return out.Aspects[i].Orb < out.Aspects[j].Orb })
	// Фоновые аспекты между другими планетами — до 6 самых точных.
	var bg []ForecastNewMoonAspect
	for i := 2; i <= 9; i++ {
		pi, oki := pos[i]
		if !oki {
			continue
		}
		for j := i + 1; j <= 9; j++ {
			pj, okj := pos[j]
			if !okj {
				continue
			}
			if _, angle, orb, ok := astro.CalculateAspect(pi.Longitude, pj.Longitude); ok {
				bg = append(bg, ForecastNewMoonAspect{
					Planets: []string{strconv.Itoa(i), strconv.Itoa(j)},
					Aspect:  strconv.Itoa(int(angle)),
					Orb:     forecastRound1(orb),
				})
			}
		}
	}
	sort.SliceStable(bg, func(i, j int) bool { return bg[i].Orb < bg[j].Orb })
	if len(bg) > 6 {
		bg = bg[:6]
	}
	out.Aspects = append(out.Aspects, bg...)
	for _, iv := range configs {
		from, ok1 := forecastNewMoonTime(iv.From)
		to, ok2 := forecastNewMoonTime(iv.To)
		if ok1 && ok2 && forecastNewMoonActiveAt(from, to, t) {
			out.Configurations = append(out.Configurations, iv)
		}
	}
	for _, na := range named {
		from, ok1 := forecastNewMoonTime(na.From)
		to, ok2 := forecastNewMoonTime(na.To)
		if ok1 && ok2 && forecastNewMoonActiveAt(from, to, t) {
			out.NamedAspects = append(out.NamedAspects, na)
		}
	}
	return out
}

func forecastAspectAngleRu(angle string) string {
	switch angle {
	case "0":
		return "соединение"
	case "60":
		return "секстиль"
	case "90":
		return "квадрат"
	case "120":
		return "трин"
	case "180":
		return "оппозиция"
	case "30":
		return "полусекстиль"
	case "45":
		return "полуквадрат"
	case "135":
		return "триоктиль"
	case "150":
		return "квинконс"
	}
	return angle + "°"
}

// forecastNewMoonPlanetName — имя планеты для промпта (0..9).
func forecastNewMoonPlanetName(code string) string {
	return forecastPlanetRuByCode(strings.TrimSpace(code))
}

// forecastNewMoonPromptPayload — компактные факты новолуний для LLM и
// структурированный текст.
func forecastNewMoonPromptPayload(facts *ForecastFacts, months []int, houseByMonth map[string]int) []map[string]any {
	out := make([]map[string]any, 0, len(months))
	for _, m := range months {
		key := strconv.Itoa(m)
		nm := facts.Months[key].NewMoon
		if nm == nil {
			continue
		}
		item := map[string]any{
			"month":  m,
			"sign":   forecastSignNames[nm.Sign],
			"degree": nm.Degree,
		}
		planets := make([]map[string]any, 0, len(nm.Planets))
		for _, p := range nm.Planets {
			pl := map[string]any{
				"planet": forecastNewMoonPlanetName(p.Planet),
				"sign":   forecastSignNames[p.Sign],
				"degree": p.Degree,
			}
			if p.Retrograde {
				pl["retrograde"] = true
			}
			planets = append(planets, pl)
		}
		item["planets"] = planets
		aspects := make([]map[string]any, 0, len(nm.Aspects))
		for _, a := range nm.Aspects {
			names := make([]string, 0, len(a.Planets))
			for _, pid := range a.Planets {
				names = append(names, forecastNewMoonPlanetName(pid))
			}
			am := map[string]any{
				"planets": names,
				"aspect":  forecastAspectAngleRu(a.Aspect),
				"orb":     a.Orb,
			}
			if a.ToNewMoon {
				am["to_new_moon"] = true
			}
			aspects = append(aspects, am)
		}
		item["aspects"] = aspects
		if len(nm.Configurations) > 0 {
			cs := make([]map[string]any, 0, len(nm.Configurations))
			for _, c := range nm.Configurations {
				names := make([]string, 0, len(c.Planets))
				for _, pid := range c.Planets {
					names = append(names, forecastNewMoonPlanetName(pid))
				}
				cs = append(cs, map[string]any{
					"type":    forecastConfigTypeRu(c.Type),
					"planets": names,
					"apex":    forecastNewMoonPlanetName(c.Apex),
				})
			}
			item["configurations"] = cs
		}
		if len(nm.NamedAspects) > 0 {
			ns := make([]map[string]any, 0, len(nm.NamedAspects))
			for _, na := range nm.NamedAspects {
				names := make([]string, 0, len(na.Pair))
				for _, pid := range na.Pair {
					names = append(names, forecastNewMoonPlanetName(pid))
				}
				ns = append(ns, map[string]any{
					"pair":   names,
					"aspect": forecastAspectAngleRu(na.Aspect),
				})
			}
			item["named_aspects"] = ns
		}
		if h := houseByMonth[key]; h > 0 {
			item["house"] = h
			item["house_theme"] = forecastHouseThemeRu(h)
		}
		out = append(out, item)
	}
	return out
}

func forecastNewMoonPrompt(facts *ForecastFacts, months []int, opts ForecastPromptOptions, personal bool, houseByMonth map[string]int) string {
	payload := forecastNewMoonPromptPayload(facts, months, houseByMonth)
	data, _ := json.Marshal(payload)
	var b strings.Builder
	style := opts.Variant.Style
	if style == "popular" {
		b.WriteString("Ты — астролог, который пишет понятным житейским языком. Составь описание новолуний по месяцам.\n")
		b.WriteString("Для каждого месяца напиши 3–5 предложений (250–700 символов): что означает это новолуние, какое у него настроение и темы, как его оттеняют другие планеты, что полезно сделать. ")
		b.WriteString("Не перечисляй планеты и аспекты списком и не называй их: планеты, аспекты, орбы, конфигурации, ретроградность, дома и стеллиумы в тексте не упоминай. ")
		b.WriteString("Назвать знак новолуния можно. Не пиши дату и время — они выводятся отдельно. ")
		if personal {
			b.WriteString("Для личного прогноза, если в фактах указана тема дома (house_theme), естественно вплети её в текст как жизненную сферу; номер дома и слово «дом» не называй. ")
		}
		b.WriteString("Опирайся только на факты из JSON, не выдумывай события, планеты и даты.\n")
	} else {
		b.WriteString("Ты — опытный астролог. Составь описание новолуний по месяцам.\n")
		b.WriteString("Для каждого месяца напиши 2–4 предложения (220–600 символов): знак и градус новолуния, его смысл, как его окрашивают аспекты новолуния к другим планетам и 1–2 ключевых фоновых аспекта/конфигурации. ")
		b.WriteString("Можно использовать астрологические термины (соединение, трин, квадрат, секстиль, оппозиция, орб, стеллиум, знак). ")
		b.WriteString("Не пиши дату и время — они выводятся отдельно. ")
		if personal {
			b.WriteString("Для личного прогноза, если в фактах указан house, раскрой тему этого дома новолуния; номер дома уже выводится отдельной строкой, можешь не повторять его в начале. ")
		}
		b.WriteString("Опирайся только на факты из JSON, не выдумывай события, планеты и даты.\n")
	}
	if style == "popular" {
		if p := strings.TrimSpace(opts.PersonaPrompt); p != "" {
			b.WriteString("Смысловой подход (не называй школу, автора или книгу; применяй его смысл нейтральным житейским языком): " + p + "\n")
		}
		b.WriteString("Правила стиля: простой житейский язык, без астрологических терминов, без перечисления планет и аспектов, без номеров домов.\n")
	} else if extra := opts.extraPrompt(); extra != "" {
		b.WriteString(extra + "\n")
	}
	b.WriteString("\nФакты (JSON):\n")
	b.Write(data)
	b.WriteString("\n\nВерни ТОЛЬКО корректный JSON без markdown и пояснений: {\"1\":\"текст\",\"2\":\"текст\",...} для месяцев из списка.")
	return b.String()
}

func forecastNewMoonParseReply(reply string, months []int) (map[string]string, []string) {
	raw, ok := forecastJSONObject(reply)
	if !ok {
		return nil, []string{"в ответе нет JSON-объекта"}
	}
	var m map[string]string
	if err := json.Unmarshal([]byte(raw), &m); err != nil {
		return nil, []string{"невалидный JSON: " + forecastExtractError(err.Error())}
	}
	out := map[string]string{}
	var errs []string
	for _, month := range months {
		key := strconv.Itoa(month)
		v := strings.TrimSpace(m[key])
		if v == "" {
			errs = append(errs, fmt.Sprintf("месяц %d: пустой текст", month))
			continue
		}
		if n := len([]rune(v)); n < 40 || n > 1400 {
			errs = append(errs, fmt.Sprintf("месяц %d: длина %d символов (нужно 40–1400)", month, n))
			continue
		}
		out[key] = v
	}
	return out, errs
}

var forecastNewMoonLLMCall = forecastCallNewMoonLLM

// forecastCallNewMoonLLM — один вызов модели на список месяцев.
func forecastCallNewMoonLLM(ctx context.Context, prompt string, months []int, usage *forecastUsage) (map[string]string, string, error) {
	engine, _ := llmEngineOf(llmEngineRouterAI)
	models := resolveForecastModelsCtx(ctx, engine)
	if len(models) == 0 {
		return nil, "", fmt.Errorf("нет доступных моделей для описания новолуний")
	}
	var lastErr error
	for _, model := range models {
		limit := forecastLLMInitialTokens
		q := prompt
		for tries := 0; tries < 4; tries++ {
			if err := ctx.Err(); err != nil {
				return nil, "", err
			}
			reply, err := chatCompleteLLMEngineCtx(ctx, engine, model, q, limit, 0.5)
			if err != nil {
				lastErr = err
				break
			}
			usage.addReply(model, reply)
			text := strings.TrimSpace(reply.Text)
			if reply.FinishReason == "length" && limit < forecastLLMMaxTokens {
				next := limit * 2
				if next > forecastLLMMaxTokens {
					next = forecastLLMMaxTokens
				}
				limit = next
				q = prompt
				continue
			}
			if text == "" {
				lastErr = fmt.Errorf("%s: пустой ответ", model)
				break
			}
			out, errs := forecastNewMoonParseReply(text, months)
			if len(errs) == 0 {
				return out, model, nil
			}
			lastErr = fmt.Errorf("%s: %s", model, strings.Join(errs, "; "))
			q = prompt + "\n\nОшибки предыдущего ответа: " + strings.Join(errs, "; ") + ". Верни снова только корректный JSON."
			if limit < forecastLLMMaxTokens {
				limit = forecastLLMMaxTokens
			}
		}
	}
	if lastErr == nil {
		lastErr = fmt.Errorf("все модели недоступны")
	}
	return nil, "", lastErr
}

func forecastNewMoonMissing(months map[string]string, needed []int) []int {
	var out []int
	for _, m := range needed {
		if strings.TrimSpace(months[strconv.Itoa(m)]) == "" {
			out = append(out, m)
		}
	}
	return out
}

func forecastNewMoonNeeded(facts *ForecastFacts) []int {
	if facts == nil {
		return nil
	}
	var out []int
	for m := 1; m <= 12; m++ {
		if facts.Months[strconv.Itoa(m)].NewMoon != nil {
			out = append(out, m)
		}
	}
	return out
}

// forecastEnsureNewMoonRU догенерирует только поле new_moon в готовом RU-файле
// публичного варианта (остальные поля не трогает).
func forecastEnsureNewMoonRU(ctx context.Context, facts *ForecastFacts, f *ForecastTextsFile, variant ForecastVariant, opts ForecastPromptOptions, usage *forecastUsage, progress *forecastProgress) (int, error) {
	if f == nil || facts == nil {
		return 0, nil
	}
	needed := forecastNewMoonNeeded(facts)
	missing := forecastNewMoonMissing(f.NewMoon, needed)
	if len(missing) == 0 {
		return 0, nil
	}
	if f.NewMoon == nil {
		f.NewMoon = map[string]string{}
	}
	prompt := forecastNewMoonPrompt(facts, missing, opts, false, nil)
	texts, model, err := forecastNewMoonLLMCall(ctx, prompt, missing, usage)
	if err != nil {
		return 0, err
	}
	for k, v := range texts {
		f.NewMoon[k] = v
	}
	if model != "" {
		f.Model = model
	}
	f.GeneratedAt = time.Now().UTC().Format(time.RFC3339)
	if err := forecastSaveTextsVariant(facts.Year, f, variant); err != nil {
		return 0, err
	}
	if progress != nil {
		progress.inc("new_moon")
	}
	return len(texts), nil
}

// forecastTranslateNewMoon — переводит недостающие значения new_moon из src
// в dst (только это поле), остальное не трогает.
func forecastTranslateNewMoon(src, dst map[string]string, from, to string) (map[string]string, int, error) {
	var keys []string
	for k, v := range src {
		if strings.TrimSpace(v) == "" {
			continue
		}
		if strings.TrimSpace(dst[k]) == "" {
			keys = append(keys, k)
		}
	}
	if len(keys) == 0 {
		return dst, 0, nil
	}
	sort.Strings(keys)
	texts := make([]string, 0, len(keys))
	for _, k := range keys {
		texts = append(texts, src[k])
	}
	tr, err := forecastTranslateTextsBatch(texts, from, to)
	if err != nil {
		tr = make([]string, len(texts))
		for i, s := range texts {
			v, e := forecastTranslateText(s, from, to)
			if e != nil {
				return dst, 0, e
			}
			tr[i] = v
		}
	}
	if dst == nil {
		dst = map[string]string{}
	}
	for i, k := range keys {
		dst[k] = strings.TrimSpace(tr[i])
	}
	return dst, len(keys), nil
}

// forecastEnsureNewMoonEN догенерирует EN-перевод поля new_moon из RU.
func forecastEnsureNewMoonEN(f *ForecastTextsFile, src map[string]string, variant ForecastVariant) (int, error) {
	if f == nil {
		return 0, nil
	}
	out, n, err := forecastTranslateNewMoon(src, f.NewMoon, "ru", "en")
	if err != nil || n == 0 {
		return n, err
	}
	f.NewMoon = out
	f.GeneratedAt = time.Now().UTC().Format(time.RFC3339)
	if err := forecastSaveTextsVariant(f.Year, f, variant); err != nil {
		return 0, err
	}
	return n, nil
}

// forecastBackfillNewMoonLangs переводит new_moon в уже существующие файлы
// других языков того же варианта (fr/de/es/pt-br/it), не трогая остальные поля.
func forecastBackfillNewMoonLangs(year int, variant ForecastVariant, src map[string]string) int {
	if len(src) == 0 {
		return 0
	}
	total := 0
	for _, lang := range forecastPublicLangs {
		if lang == "ru" || lang == "en" {
			continue
		}
		path := forecastTextsPathVariant(year, lang, variant)
		if _, err := os.Stat(path); err != nil {
			continue
		}
		f := forecastLoadTextsVariant(year, lang, variant)
		if !forecastVariantComplete(f) {
			continue
		}
		out, n, err := forecastTranslateNewMoon(src, f.NewMoon, "ru", lang)
		if err != nil || n == 0 {
			continue
		}
		f.NewMoon = out
		f.GeneratedAt = time.Now().UTC().Format(time.RFC3339)
		if err := forecastSaveTextsVariant(year, f, variant); err == nil {
			total += n
		}
	}
	return total
}

// forecastGeneratePersonalNewMoon генерирует new_moon для личного прогноза
// (одним вызовом на 12 месяцев, с домом для personal).
func forecastGeneratePersonalNewMoon(ctx context.Context, f *PersonalForecastFacts, opts ForecastPromptOptions, usage *forecastUsage) (map[string]string, string, error) {
	general, err := forecastLoadFacts(f.Year)
	if err != nil {
		return nil, "", nil
	}
	needed := forecastNewMoonNeeded(general)
	if len(needed) == 0 {
		return nil, "", nil
	}
	houses := map[string]int{}
	for _, m := range needed {
		key := strconv.Itoa(m)
		for _, ev := range f.Months[key].Events {
			if ev.Type == "lunation_new" {
				if ev.House > 0 {
					houses[key] = ev.House
				} else if len(ev.Houses) > 0 && ev.Houses[0] > 0 {
					houses[key] = ev.Houses[0]
				}
				break
			}
		}
	}
	if forecastPersonalLLMCallIsStub() || forecastLLMCallIsStub() {
		return nil, "", nil
	}
	prompt := forecastNewMoonPrompt(general, needed, opts, true, houses)
	return forecastNewMoonLLMCall(ctx, prompt, needed, usage)
}

// forecastVariantNewMoonDone — все new_moon месяца из фактов есть в файле.
func forecastVariantNewMoonDone(year int, lang string, variant ForecastVariant) bool {
	facts, err := forecastLoadFacts(year)
	if err != nil {
		return true
	}
	needed := forecastNewMoonNeeded(facts)
	if len(needed) == 0 {
		return true
	}
	f := forecastLoadTextsVariant(year, lang, variant)
	return len(forecastNewMoonMissing(f.NewMoon, needed)) == 0
}

// forecastNewMoonNeedsWork — есть ли в полном файле пропущенные new_moon.
func forecastNewMoonNeedsWork(year int, lang string, variant ForecastVariant) bool {
	facts, err := forecastLoadFacts(year)
	if err != nil {
		return false
	}
	needed := forecastNewMoonNeeded(facts)
	if len(needed) == 0 {
		return false
	}
	path := forecastTextsPathVariant(year, lang, variant)
	if _, err := os.Stat(path); err != nil {
		return false
	}
	f := forecastLoadTextsVariant(year, lang, variant)
	if !forecastVariantComplete(f) {
		return false
	}
	return len(forecastNewMoonMissing(f.NewMoon, needed)) > 0
}

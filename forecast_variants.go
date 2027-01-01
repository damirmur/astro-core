package main

// forecast_variants.go — варианты годового прогноза: стиль (astro|popular),
// школа интерпретации (код персоны из bl_astro_personas) и учёт расхода ИИ.
//
// Файлы текстов: стиль astro + школа free — прежние texts.<lang>.json;
// остальные варианты — texts.<style>.<school>.<lang>.json рядом с facts.json.
// Промпт получает инструкцию школы и правила популярного стиля (без
// астрологических терминов); факты при этом остаются полными.

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

// ForecastVariant — стиль текста, школа интерпретации и детализация.
type ForecastVariant struct {
	Style  string `json:"style"`            // astro | popular
	School string `json:"school"`           // free | код персоны
	Detail string `json:"detail,omitempty"` // ""/short — короче, detailed — подробнее
}

var forecastSchoolRe = regexp.MustCompile(`^[a-z0-9_]{1,64}$`)

// forecastNormalizeDetail нормализует режим детализации: detailed | "" (short).
func forecastNormalizeDetail(detail string) string {
	switch strings.ToLower(strings.TrimSpace(detail)) {
	case "detailed", "detail", "long", "подробнее", "подробно":
		return "detailed"
	default:
		return ""
	}
}

func forecastNormalizeVariant(style, school string) ForecastVariant {
	return forecastNormalizeVariantDetail(style, school, "")
}

func forecastNormalizeVariantDetail(style, school, detail string) ForecastVariant {
	style = strings.ToLower(strings.TrimSpace(style))
	if style != "popular" {
		style = "astro"
	}
	school = strings.ToLower(strings.TrimSpace(school))
	if school == "" || !forecastSchoolRe.MatchString(school) {
		school = "free"
	}
	return ForecastVariant{Style: style, School: school, Detail: forecastNormalizeDetail(detail)}
}

func (v ForecastVariant) IsDetailed() bool {
	return forecastNormalizeDetail(v.Detail) == "detailed"
}

func (v ForecastVariant) IsDefault() bool {
	return v.Style == "astro" && v.School == "free" && !v.IsDetailed()
}

// FileStem — суффикс имени файла; у дефолтного варианта пустой,
// у подробного добавляется сегмент detailed.
func (v ForecastVariant) FileStem() string {
	if v.IsDefault() {
		return ""
	}
	stem := v.Style + "." + v.School + "."
	if v.IsDetailed() {
		stem += "detailed."
	}
	return stem
}

func (v ForecastVariant) Key() string {
	k := v.Style + "/" + v.School
	if v.IsDetailed() {
		k += "/detailed"
	}
	return k
}

// DetailKey — значение для API/метаданных: short | detailed.
func (v ForecastVariant) DetailKey() string {
	if v.IsDetailed() {
		return "detailed"
	}
	return "short"
}

// ForecastPromptOptions — дополнительные указания к промпту.
type ForecastPromptOptions struct {
	Variant       ForecastVariant
	PersonaPrompt string // инструкция школы (на русском, из bl_astro_personas)
	Engine        string // routerai (по умолчанию) | local (только явно)
}

func (o ForecastPromptOptions) extraPrompt() string {
	var parts []string
	if p := strings.TrimSpace(o.PersonaPrompt); p != "" {
		if o.Variant.Style == "popular" {
			parts = append(parts, "Смысловой подход (не называй школу, автора или книгу и не ссылайся на них; применяй его смысл, но излагай нейтральным популярным языком без астрологических терминов): "+p)
		} else {
			parts = append(parts, "Смысловой подход (не называй школу, автора или книгу и не ссылайся на них; применяй как основу): "+p)
		}
	}
	parts = append(parts, "Не упоминай название школы интерпретации, автора или книги и не ссылайся на авторитет («согласно …», «по …»).")
	if o.Variant.IsDetailed() {
		parts = append(parts, "Пиши подробно и развёрнуто: раскрывай все важные периоды и события, не сокращай их; для сфер используй подробный лимит (до 2000 символов, без автoобрезки).")
	}
	if o.Variant.Style == "popular" {
		parts = append(parts, "СТИЛЬ ПОПУЛЯРНЫЙ: пиши простым и понятным житейским языком, без астрологических терминов и понятий. "+
			"Не упоминай планеты, знаки Зодиака (кроме знака, для которого составлен прогноз), дома, аспекты (трин, квадрат, секстиль, оппозиция, соединение), "+
			"транзиты, натальную карту, ретроградность, затмения, стеллиумы, конфигурации и названия фигур (малый и большой тригон, колыбель, кайт, йод, секира, бумеранг, мистический прямоугольник, дротик, тау-квадрат, звезда Давида, большой крест) и именные названия аспектов (аспект королей, миллионеров и т.п.). "+
			"Служебные поля type, aspect, name, planets, pair, apex, meaning, major, key, moon_triggered в текст не переноси; даты и периоды пиши по-русски словами, а не именами полей from/to/peak. "+
			"Если в JSON есть поле meaning, обязательно передавай смысл ключевых конфигураций и именных аспектов бытовым языком: переводи его в настроение периода, жизненные темы и конкретные даты; если у периода есть from–to и peak, указывай период и пик, но не выдумывай их, когда этих полей нет. "+
			"Например: малый тригон — «длительный период, когда несколько важных направлений поддерживают друг друга»; колыбель — «период опоры и защиты, когда выбор подталкивает к движению»; бумеранг — «возврат к важной задаче и разрядка напряжения»; секира — «короткий резкий импульс, требующий точного действия»; мистический прямоугольник — «умение соединять противоположности и удерживать равновесие»; йод — «настойчивое указание, к которому возвращаешься»; тау-квадрат — «напряжение, которое подталкивает к действию»; большой тригон — «естественная поддержка и талант»; кайт — «талант, нашедший применение»; дротик — «направленное движение к цели»; именные аспекты — через тему пары словами: устойчивые структуры и ответственность, масштабные финансовые возможности, внезапные озарения и удача, страсть и притяжение, глубокая трансформация чувств, выносливость и воля. "+
			"Передавай смысл событий (затмений, станций, ингрессий, фаз Луны, точных аспектов) так же: настроение периодов, темы и области жизни, конкретные даты, без астрологических названий. "+
			"В highlights поле fact и id события сохраняй как в данных, но текст пиши без астрологических понятий. "+
			"Точная дата — пик или начало влияния: говори о периоде вокруг неё, а не только о конкретном дне. "+
			"Не выдумывай новые события и даты.")
	}
	if len(parts) == 0 {
		return ""
	}
	return "\n\n" + strings.Join(parts, "\n\n")
}

// forecastUsage — суммарные токены вызовов LLM для списания с баланса ИИ.
type forecastUsage struct {
	mu     sync.Mutex
	In     int64
	Out    int64
	Cached int64
	Model  string
}

func (u *forecastUsage) addReply(model string, r llmReply) {
	if u == nil {
		return
	}
	u.mu.Lock()
	u.In += int64(r.PromptTokens)
	u.Out += int64(r.CompletionTokens)
	u.Cached += int64(r.CachedTokens)
	if strings.TrimSpace(model) != "" && u.Model == "" {
		u.Model = model
	}
	u.mu.Unlock()
}

func (u *forecastUsage) Map() map[string]any {
	if u == nil {
		return map[string]any{"prompt_tokens": 0, "completion_tokens": 0, "cached_tokens": 0}
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	return map[string]any{
		"prompt_tokens":     u.In,
		"completion_tokens": u.Out,
		"cached_tokens":     u.Cached,
		"model":             u.Model,
	}
}

// forecastTextsPathVariant — путь файла текстов варианта.
func forecastTextsPathVariant(year int, lang string, v ForecastVariant) string {
	return forecastYearDir(year) + "/texts." + v.FileStem() + lang + ".json"
}

func forecastTextsPathDefault(year int, lang string) string {
	return forecastTextsPathVariant(year, lang, ForecastVariant{Style: "astro", School: "free"})
}

// forecastLegacyTextVersion — версии текстов, созданные на старых правилах
// фактов: читаем без принудительной платной перегенерации.
func forecastLegacyTextVersion(v string) bool {
	switch v {
	case "forecast/v1;se=2.10.03;rules=1", "forecast/v1;se=2.10.03;rules=2", "forecast/v1;se=2.10.03;rules=3", "forecast/v1;se=2.10.03;rules=4":
		return true
	}
	return false
}

func forecastTextVersionOK(v string) bool {
	return v == forecastFactsVersion || forecastLegacyTextVersion(v)
}

// forecastLoadTextsVariant читает файл текстов варианта (пустой файл при отсутствии).
func forecastLoadTextsVariant(year int, lang string, v ForecastVariant) *ForecastTextsFile {
	v = forecastNormalizeVariantDetail(v.Style, v.School, v.Detail)
	data, err := os.ReadFile(forecastTextsPathVariant(year, lang, v))
	if err == nil {
		var f ForecastTextsFile
		if json.Unmarshal(data, &f) == nil && f.Year == year && f.Lang == lang && forecastTextVersionOK(f.Version) {
			if f.General.Months == nil {
				f.General.Months = map[string]ForecastTextUnit{}
			}
			if f.Signs == nil {
				f.Signs = map[string]ForecastTextBlock{}
			}
			if f.Style == "" {
				f.Style = v.Style
			}
			if f.School == "" {
				f.School = v.School
			}
			if f.Detail == "" {
				f.Detail = v.Detail
			}
			return &f
		}
	}
	f := forecastNewTextsFile(year, lang)
	f.Style = v.Style
	f.School = v.School
	f.Detail = v.Detail
	return f
}

// forecastSaveTextsVariant атомарно пишет файл текстов варианта.
func forecastSaveTextsVariant(year int, f *ForecastTextsFile, v ForecastVariant) error {
	v = forecastNormalizeVariantDetail(v.Style, v.School, v.Detail)
	if f.Signs == nil {
		f.Signs = map[string]ForecastTextBlock{}
	}
	for s := 0; s < 12; s++ {
		key := strconv.Itoa(s)
		b := f.Signs[key]
		if b.Months == nil {
			b.Months = map[string]ForecastTextUnit{}
		}
		f.Signs[key] = b
	}
	f.Style = v.Style
	f.School = v.School
	f.Detail = v.Detail
	f.Version = forecastFactsVersion
	f.GeneratedAt = time.Now().UTC().Format(time.RFC3339)
	return forecastWriteJSON(forecastTextsPathVariant(year, f.Lang, v), f)
}

// forecastVariantComplete — все 169 юнитов варианта заполнены (RU).
func forecastVariantComplete(f *ForecastTextsFile) bool {
	if f == nil || !forecastUnitComplete(f.General.Year) {
		return false
	}
	for m := 1; m <= 12; m++ {
		if !forecastUnitComplete(f.General.Months[strconv.Itoa(m)]) {
			return false
		}
	}
	for s := 0; s < 12; s++ {
		b := f.Signs[strconv.Itoa(s)]
		if !forecastUnitComplete(b.Year) {
			return false
		}
		for m := 1; m <= 12; m++ {
			if !forecastUnitComplete(b.Months[strconv.Itoa(m)]) {
				return false
			}
		}
	}
	return true
}

// forecastFileHasCompleteVariant — существует ли на диске полный файл варианта.
func forecastFileHasCompleteVariant(year int, lang string, v ForecastVariant) bool {
	v = forecastNormalizeVariantDetail(v.Style, v.School, v.Detail)
	path := forecastTextsPathVariant(year, lang, v)
	if _, err := os.Stat(path); err != nil {
		return false
	}
	return forecastVariantComplete(forecastLoadTextsVariant(year, lang, v))
}

// forecastProgress — прогресс фоновой/онлайн-генерации варианта для опроса UI.
type forecastProgress struct {
	mu    sync.Mutex
	Stage string
	Done  int
	Total int
}

func (p *forecastProgress) set(stage string, done, total int) {
	if p == nil {
		return
	}
	p.mu.Lock()
	p.Stage = stage
	p.Done = done
	p.Total = total
	p.mu.Unlock()
}

func (p *forecastProgress) inc(stage string) {
	if p == nil {
		return
	}
	p.mu.Lock()
	if p.Stage != stage {
		p.Stage = stage
	}
	p.Done++
	if p.Total < p.Done {
		p.Total = p.Done
	}
	p.mu.Unlock()
}

func (p *forecastProgress) snapshot() (stage string, done, total int) {
	if p == nil {
		return "", 0, 0
	}
	p.mu.Lock()
	stage, done, total = p.Stage, p.Done, p.Total
	p.mu.Unlock()
	return
}

type forecastProgressKey struct{}

func forecastProgressFromContext(ctx context.Context) *forecastProgress {
	if ctx == nil {
		return nil
	}
	if p, ok := ctx.Value(forecastProgressKey{}).(*forecastProgress); ok {
		return p
	}
	return nil
}

func forecastWithProgress(ctx context.Context, p *forecastProgress) context.Context {
	return context.WithValue(ctx, forecastProgressKey{}, p)
}

// forecastRunningJobs — активные публичные генерации по ключу year|style|school.
var forecastRunningJobs sync.Map // key -> *forecastProgress

var forecastVariantLocks sync.Map // key -> *sync.Mutex

// forecastLockVariant сериализует генерацию одного года/стиля/школы между
// фоновым раннером и онлайн-запросом (один файл не должны писать двое).
func forecastLockVariant(year int, v ForecastVariant) func() {
	v = forecastNormalizeVariantDetail(v.Style, v.School, v.Detail)
	key := fmt.Sprintf("%d|%s|%s", year, v.Style, v.School)
	if v.IsDetailed() {
		key += "|detailed"
	}
	mu, _ := forecastVariantLocks.LoadOrStore(key, &sync.Mutex{})
	m := mu.(*sync.Mutex)
	m.Lock()
	return m.Unlock
}

func forecastPublicKey(year int, v ForecastVariant) string {
	v = forecastNormalizeVariantDetail(v.Style, v.School, v.Detail)
	key := fmt.Sprintf("%d|%s|%s", year, v.Style, v.School)
	if v.IsDetailed() {
		key += "|detailed"
	}
	return key
}

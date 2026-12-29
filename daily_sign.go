package main

// daily_sign.go — детерминированный знаковый прогноз дня.
//
// Знаковая карта: 1-й дом — весь знак Солнца, 2-й — следующий знак и т.д.
// Endpoint отдаёт точные события дня и фоновые (неточные, но активные)
// аспекты между транзитными планетами, разложенные по солнечным домам.
// Натальная карта и чат-наложение — отдельный слой; здесь только поле знака.
//
// GET /api/daily/sign?sign=7&date=2026-12-20&offset=5&days=1
// offset — часы со знаком, допускаются дробные (5.5 = UTC+05:30).
// (то же доступно как /api/daily?sign=7&... — оба пути под тяжёлым слотом).

import (
	"context"
	"fmt"
	"math"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/damirmur/swisseph_build/pkg/astro"
)

const (
	dailySignDefaultDays = 1
	dailySignMaxDays     = 7
	dailySignDefaultOff  = dailyZoneMoscow
	// Для /api/daily/sign пояс пользователя может быть дробным и выходит за
	// диапазон целых зон файлов: Индия +05:30, Непал +05:45, UTC-12…+14.
	dailySignMinOffset = -12
	dailySignMaxOffset = 14
)

// Кэш детерминированного ответа /api/daily/sign: один и тот же запрос из
// гороскопов (часто для разных пользователей одного пояса) не должен каждый
// раз занимать тяжёлый CGO-слот.
const dailySignCacheTTL = 10 * time.Minute

type dailySignCacheEntry struct {
	at   time.Time
	resp dailySignResponse
}

var dailySignCache = struct {
	sync.Mutex
	m map[string]dailySignCacheEntry
}{m: map[string]dailySignCacheEntry{}}

func dailySignCacheKey(sign int, date string, off float64, days int) string {
	return fmt.Sprintf("%d|%s|%d|%d", sign, date, int(math.Round(off*60)), days)
}

var dailySignHouseThemes = [...]string{
	"самость, тело, инициатива",
	"ресурсы, деньги, ценности",
	"общение, обучение, ближний круг",
	"дом, семья, фундамент",
	"творчество, романтика, дети",
	"работа, рутина, здоровье",
	"партнёрство, переговоры, открытые оппоненты",
	"кризисы, чужие ресурсы, глубина",
	"мировоззрение, обучение, дальние поездки",
	"карьера, статус, цели",
	"друзья, планы, единомышленники",
	"уединение, завершение, скрытые процессы",
}

var dailySignNames = map[string]int{
	"овен": 0, "aries": 0,
	"телец": 1, "taurus": 1,
	"близнецы": 2, "gemini": 2,
	"рак": 3, "cancer": 3,
	"лев": 4, "leo": 4,
	"дева": 5, "virgo": 5,
	"весы": 6, "libra": 6,
	"скорпион": 7, "scorpio": 7,
	"стрелец": 8, "sagittarius": 8,
	"козерог": 9, "capricorn": 9,
	"водолей": 10, "aquarius": 10,
	"рыбы": 11, "pisces": 11,
}

var dailySignAspectAngles = map[string]int{
	"Conjunction": 0, "Sextile": 60, "Square": 90, "Trine": 120, "Opposition": 180,
	"0": 0, "60": 60, "90": 90, "120": 120, "180": 180,
}

type dailySignWindow struct {
	Start string `json:"start"`
	End   string `json:"end"`
}

type dailySignEvent struct {
	At          string   `json:"at"`
	Type        string   `json:"type"`
	Planets     []string `json:"planets,omitempty"`
	Names       []string `json:"names,omitempty"`
	Aspect      string   `json:"aspect,omitempty"`
	AspectName  string   `json:"aspect_name,omitempty"`
	Degrees     []int    `json:"degrees,omitempty"`
	Sign        *int     `json:"sign,omitempty"`
	Houses      []int    `json:"houses,omitempty"`
	HouseThemes []string `json:"house_themes,omitempty"`
}

type dailySignBackground struct {
	P1          string   `json:"p1"`
	P2          string   `json:"p2"`
	Names       []string `json:"names,omitempty"`
	Aspect      string   `json:"aspect"`
	AspectName  string   `json:"aspect_name,omitempty"`
	Orb         float64  `json:"orb"`
	Phase       string   `json:"phase"` // applying | separating | exact
	Houses      []int    `json:"houses,omitempty"`
	HouseThemes []string `json:"house_themes,omitempty"`
}

type dailySignMoon struct {
	Sign       int               `json:"sign"`
	SignName   string            `json:"sign_name"`
	House      int               `json:"house"`
	HouseTheme string            `json:"house_theme,omitempty"`
	Ingress    string            `json:"ingress,omitempty"`
	Void       []dailySignWindow `json:"void,omitempty"`
	LunarDay   int               `json:"lunar_day,omitempty"`
	Quarter    string            `json:"quarter,omitempty"`
}

type dailySignDay struct {
	Date       string                `json:"date"`
	Weekday    string                `json:"weekday"`
	TZ         string                `json:"tz"`
	UTCOffset  float64               `json:"utc_offset"`
	Moon       dailySignMoon         `json:"moon"`
	Exact      []dailySignEvent      `json:"exact"`
	Background []dailySignBackground `json:"background"`
	Summary    []string              `json:"summary"`
}

type dailySignResponse struct {
	OK       bool           `json:"ok"`
	Sign     int            `json:"sign"`
	SignName string         `json:"sign_name"`
	Days     int            `json:"days"`
	Start    string         `json:"start"`
	TZ       string         `json:"tz"`
	Data     []dailySignDay `json:"data"`
}

func dailySignHouseTheme(h int) string {
	if h >= 1 && h <= len(dailySignHouseThemes) {
		return dailySignHouseThemes[h-1]
	}
	return ""
}

// parseDailySign — число 0–11 или русское/английское имя знака.
func parseDailySign(s string) (int, bool) {
	s = strings.ToLower(strings.TrimSpace(s))
	if s == "" {
		return 0, false
	}
	if n, err := strconv.Atoi(s); err == nil {
		return n, n >= 0 && n < 12
	}
	n, ok := dailySignNames[s]
	return n, ok
}

// dailySignLoc — пояс запроса: Москва (+3) остаётся Europe/Moscow,
// остальные — фиксированные целые смещения, как в dailyTextZoneLoc.
func dailySignLoc(off int) *time.Location {
	return dailySignLocFloat(float64(off))
}

// dailySignLocFloat — то же для дробных смещений (UTC+05:30 и т.п.):
// целые часы сохраняют прежние имена зон, дробные получают точное смещение.
func dailySignLocFloat(off float64) *time.Location {
	if off == float64(dailyZoneMoscow) {
		if loc, err := time.LoadLocation(dailyDefaultTZ); err == nil {
			return loc
		}
	}
	if off == math.Trunc(off) {
		return dailyZoneLoc(int(off))
	}
	totalMin := int(math.Round(off * 60))
	sign := "+"
	if totalMin < 0 {
		sign = "-"
		totalMin = -totalMin
	}
	name := fmt.Sprintf("UTC%s%02d:%02d", sign, totalMin/60, totalMin%60)
	return time.FixedZone(name, int(math.Round(off*3600)))
}

// dailySignEventSigns — знаки участников события. Для exA/r — по долготам,
// для chS — новый знак из e.Sign.
func dailySignEventSigns(e astro.CompactEvent) []int {
	if len(e.Planets) == 0 {
		return nil
	}
	out := make([]int, len(e.Planets))
	for i := range e.Planets {
		sign := -1
		switch {
		case len(e.Degrees) > i:
			sign = ((e.Degrees[i] % 360) + 360) % 360 / 30
		case e.Sign != nil && i == 0:
			sign = *e.Sign
		case len(e.Degrees) == 1 && e.Sign != nil:
			sign = *e.Sign
		}
		out[i] = sign
	}
	return out
}

// dailySignEventHouses — солнечные дома участников события относительно sunSign.
func dailySignEventHouses(e astro.CompactEvent, sunSign int) []int {
	signs := dailySignEventSigns(e)
	if len(signs) == 0 {
		return nil
	}
	out := make([]int, len(signs))
	for i, s := range signs {
		if s < 0 {
			out[i] = 0
			continue
		}
		out[i] = astro.WholeSignHouse(s, sunSign)
	}
	return out
}

func dailySignHousesThemes(houses []int) []string {
	if len(houses) == 0 {
		return nil
	}
	out := make([]string, 0, len(houses))
	for _, h := range houses {
		if t := dailySignHouseTheme(h); t != "" {
			out = append(out, t)
		}
	}
	return out
}

func dailySignPlanetNames(ids []string) []string {
	if len(ids) == 0 {
		return nil
	}
	out := make([]string, 0, len(ids))
	for _, id := range ids {
		out = append(out, astro.GetPlanetRu(id))
	}
	return out
}

func dailySignEventFromCompact(e astro.CompactEvent, sunSign int, loc *time.Location) dailySignEvent {
	at := e.Date
	if t, err := time.ParseInLocation("2006-01-02T15:04", e.Date, loc); err == nil {
		at = t.Format(time.RFC3339)
	}
	houses := dailySignEventHouses(e, sunSign)
	ev := dailySignEvent{
		At:          at,
		Type:        e.Type,
		Planets:     e.Planets,
		Names:       dailySignPlanetNames(e.Planets),
		Aspect:      e.Aspect,
		AspectName:  dailyAspectRu(e.Aspect),
		Degrees:     e.Degrees,
		Sign:        e.Sign,
		Houses:      houses,
		HouseThemes: dailySignHousesThemes(houses),
	}
	if e.Type == "r" {
		ev.Aspect = ""
		ev.AspectName = ""
	}
	if e.Type == "eclS" || e.Type == "eclL" {
		ev.AspectName = dailyEclipseNameRu(e.Type, e.Aspect)
	}
	return ev
}

// dailyEclipseNameRu — «полное солнечное затмение» и т.п.
func dailyEclipseNameRu(typ, kind string) string {
	body := "солнечное"
	if typ == "eclL" {
		body = "лунное"
	}
	return dailyEclipseKindRu(kind, false) + " " + body + " затмение"
}

// dailySignVoidForDay — интервалы Луны без курса, пересекающие сутки.
func dailySignVoidForDay(date string, events []astro.CompactEvent, loc *time.Location) []dailySignWindow {
	dayStart, err := time.ParseInLocation("2006-01-02 15:04", date+" 00:00", loc)
	if err != nil {
		return nil
	}
	dayEnd := dayStart.Add(24 * time.Hour)
	var out []dailySignWindow
	for _, e := range events {
		if e.Type != "noC" {
			continue
		}
		start, err := time.ParseInLocation("2006-01-02T15:04", e.Date, loc)
		if err != nil {
			continue
		}
		endStr := e.VoidEnd
		if endStr == "" {
			endStr = e.ChangeSign
		}
		if endStr == "" {
			continue
		}
		end, err := time.ParseInLocation("2006-01-02T15:04", endStr, loc)
		if err != nil {
			continue
		}
		if end.Before(dayStart) || !start.Before(dayEnd) {
			continue
		}
		out = append(out, dailySignWindow{Start: start.Format(time.RFC3339), End: end.Format(time.RFC3339)})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Start < out[j].Start })
	return out
}

func dailySignLunarDay(date string, events []astro.CompactEvent, loc *time.Location) (int, string) {
	dayStart, err := time.ParseInLocation("2006-01-02 15:04", date+" 00:00", loc)
	if err != nil {
		return 0, ""
	}
	dayEnd := dayStart.Add(24 * time.Hour)
	bestDay := 0
	var best time.Time
	for _, e := range events {
		if e.Type != "lunD" || e.Sign == nil {
			continue
		}
		t, err := time.ParseInLocation("2006-01-02T15:04", e.Date, loc)
		if err != nil || !t.Before(dayEnd) {
			continue
		}
		if t.After(best) {
			best = t
			bestDay = *e.Sign
		}
	}
	if bestDay == 0 {
		return 0, ""
	}
	return bestDay, dailyQuarterName(bestDay, false)
}

// dailySignOfLongitude — знак Зодиака (0–11) по эклиптической долготе.
func dailySignOfLongitude(lon float64) int {
	lon = math.Mod(lon, 360)
	if lon < 0 {
		lon += 360
	}
	return int(lon / 30)
}

// dailySignShortestDiff — кратчайшее угловое расстояние 0..180.
func dailySignShortestDiff(a, b float64) float64 {
	d := math.Mod(math.Abs(a-b), 360)
	if d > 180 {
		d = 360 - d
	}
	return d
}

func dailySignAspectOrb(lon1, lon2, angle float64) float64 {
	return math.Abs(dailySignShortestDiff(lon1, lon2) - angle)
}

// dailySignPhase — сходящийся/расходящийся аспект по скоростям планет.
func dailySignPhase(lon1, lon2, speed1, speed2, angle float64) string {
	const dt = 1.0 / 24.0 // час
	orbNow := dailySignAspectOrb(lon1, lon2, angle)
	if orbNow < 0.02 {
		return "exact"
	}
	orbNext := dailySignAspectOrb(lon1+speed1*dt, lon2+speed2*dt, angle)
	if orbNext < orbNow {
		return "applying"
	}
	return "separating"
}

func dailySignAspectKey(p1, p2, angle string) string {
	if p1 > p2 {
		p1, p2 = p2, p1
	}
	return p1 + "|" + p2 + "|" + angle
}

func dailySignExactKeys(events []astro.CompactEvent) map[string]bool {
	out := map[string]bool{}
	for _, e := range events {
		if e.Type != "exA" || len(e.Planets) < 2 {
			continue
		}
		out[dailySignAspectKey(e.Planets[0], e.Planets[1], e.Aspect)] = true
	}
	return out
}

// dailySignSky — положения Луны (знак) и фоновые аспекты на полдень каждого дня.
// Возвращает moonSigns по индексу дня и background по дате.
func dailySignSky(want []string, sunSign int, loc *time.Location, eventsByDay map[string][]astro.CompactEvent) ([]int, map[string][]dailySignBackground, error) {
	if len(want) == 0 {
		return nil, nil, nil
	}
	first, err := time.ParseInLocation("2006-01-02 15:04", want[0]+" 12:00", loc)
	if err != nil {
		return nil, nil, err
	}
	last, err := time.ParseInLocation("2006-01-02 15:04", want[len(want)-1]+" 12:00", loc)
	if err != nil {
		return nil, nil, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	var res *astro.AstroResult
	func() {
		// Мьютекс держим и вокруг NewCalculator/Close: swe_set_ephe_path и
		// swe_close меняют глобальное состояние Swiss Ephemeris.
		dailyCalcMu.Lock()
		defer dailyCalcMu.Unlock()
		calc := astro.NewCalculator(GetEphePath())
		defer calc.Close()
		res, err = calc.ComputePeriod(ctx, first.UTC(), last.UTC(), 24, astro.FlagSwissEph|astro.FlagSpeed)
	}()
	if err != nil {
		return nil, nil, err
	}

	moonSigns := make([]int, len(want))
	for i := range moonSigns {
		moonSigns[i] = -1
	}
	background := make(map[string][]dailySignBackground, len(want))
	for i, date := range want {
		if i >= len(res.Slices) {
			break
		}
		slice := res.Slices[i]
		pos := make(map[int]astro.Position, len(slice.Planets))
		for _, p := range slice.Planets {
			pos[p.ID] = p
		}
		if m, ok := pos[1]; ok {
			moonSigns[i] = dailySignOfLongitude(m.Longitude)
		}
		exactKeys := dailySignExactKeys(eventsByDay[date])
		var list []dailySignBackground
		for _, a := range slice.Aspects {
			if a.Planet1ID == 1 || a.Planet2ID == 1 {
				continue // Луна — в точных событиях дня, не в фоне
			}
			angle, ok := dailySignAspectAngles[a.Type]
			if !ok {
				continue
			}
			angleStr := strconv.Itoa(angle)
			p1, ok1 := pos[a.Planet1ID]
			p2, ok2 := pos[a.Planet2ID]
			if !ok1 || !ok2 {
				continue
			}
			if exactKeys[dailySignAspectKey(strconv.Itoa(a.Planet1ID), strconv.Itoa(a.Planet2ID), angleStr)] {
				continue // уже в точных событиях дня — не считаем дважды
			}
			s1 := dailySignOfLongitude(p1.Longitude)
			s2 := dailySignOfLongitude(p2.Longitude)
			houses := []int{astro.WholeSignHouse(s1, sunSign), astro.WholeSignHouse(s2, sunSign)}
			list = append(list, dailySignBackground{
				P1:          strconv.Itoa(a.Planet1ID),
				P2:          strconv.Itoa(a.Planet2ID),
				Names:       []string{astro.GetPlanetRu(strconv.Itoa(a.Planet1ID)), astro.GetPlanetRu(strconv.Itoa(a.Planet2ID))},
				Aspect:      angleStr,
				AspectName:  dailyAspectRu(angleStr),
				Orb:         math.Round(dailySignAspectOrb(p1.Longitude, p2.Longitude, float64(angle))*100) / 100,
				Phase:       dailySignPhase(p1.Longitude, p2.Longitude, p1.Speed, p2.Speed, float64(angle)),
				Houses:      houses,
				HouseThemes: dailySignHousesThemes(houses),
			})
		}
		sort.SliceStable(list, func(i, j int) bool {
			if list[i].Orb != list[j].Orb {
				return list[i].Orb < list[j].Orb
			}
			return list[i].P1+list[i].P2 < list[j].P1+list[j].P2
		})
		background[date] = list
	}
	return moonSigns, background, nil
}

func dailySignDaySummary(day dailySignDay) []string {
	var out []string
	if day.Moon.Sign >= 0 && day.Moon.Sign < 12 {
		line := fmt.Sprintf("Луна в знаке %s — %d-й солнечный дом", astro.GetSignRu(day.Moon.Sign), day.Moon.House)
		if day.Moon.HouseTheme != "" {
			line += ": " + day.Moon.HouseTheme
		}
		out = append(out, line+".")
	}
	for _, ev := range day.Exact {
		if ev.Type != "exA" {
			continue
		}
		hhmm := ""
		if len(ev.At) >= 16 {
			hhmm = ev.At[11:16] + " "
		}
		line := hhmm + strings.Join(ev.Names, " ") + " " + ev.AspectName
		if len(ev.Houses) >= 2 {
			line += fmt.Sprintf(" — %d-й и %d-й солнечные дома", ev.Houses[0], ev.Houses[1])
		}
		out = append(out, line+".")
	}
	phaseRu := func(p string) string {
		switch p {
		case "applying":
			return "сходящийся"
		case "separating":
			return "расходящийся"
		case "exact":
			return "точный"
		}
		return p
	}
	for i, bg := range day.Background {
		if i >= 3 {
			break
		}
		line := "Фон: " + strings.Join(bg.Names, " ") + " " + bg.AspectName + fmt.Sprintf(" (орб %.1f°, %s)", bg.Orb, phaseRu(bg.Phase))
		if len(bg.Houses) >= 2 {
			line += fmt.Sprintf(" — %d-й и %d-й солнечные дома", bg.Houses[0], bg.Houses[1])
		}
		out = append(out, line+".")
	}
	for _, v := range day.Moon.Void {
		start, end := v.Start, v.End
		if len(start) >= 16 && len(end) >= 16 {
			if start[:10] != day.Date {
				start = start[8:10] + "." + start[5:7] + " " + start[11:16]
			} else {
				start = start[11:16]
			}
			end = end[11:16]
		}
		out = append(out, "Луна без курса: "+start+"–"+end+".")
	}
	return out
}

func buildDailySignDay(date string, sunSign int, moonSign int, events, all []astro.CompactEvent, background []dailySignBackground, loc *time.Location) dailySignDay {
	day := dailySignDay{
		Date:       date,
		Weekday:    dailyWeekdaysRu[int(mustDateWeekday(date, loc))],
		TZ:         loc.String(),
		UTCOffset:  dailyUTCOffset(date, loc),
		Moon:       dailySignMoon{Sign: moonSign},
		Exact:      []dailySignEvent{},
		Background: background,
	}
	if day.Background == nil {
		day.Background = []dailySignBackground{}
	}
	if moonSign >= 0 && moonSign < 12 {
		day.Moon.SignName = astro.GetSignRu(moonSign)
		day.Moon.House = astro.WholeSignHouse(moonSign, sunSign)
		day.Moon.HouseTheme = dailySignHouseTheme(day.Moon.House)
	}
	for _, e := range events {
		switch e.Type {
		case "exA", "chS", "r", "eclS", "eclL":
			day.Exact = append(day.Exact, dailySignEventFromCompact(e, sunSign, loc))
		}
		if e.Type == "chS" && len(e.Planets) > 0 && e.Planets[0] == "1" {
			if t, err := time.ParseInLocation("2006-01-02T15:04", e.Date, loc); err == nil {
				day.Moon.Ingress = t.Format(time.RFC3339)
			}
		}
	}
	day.Moon.Void = dailySignVoidForDay(date, all, loc)
	day.Moon.LunarDay, day.Moon.Quarter = dailySignLunarDay(date, all, loc)
	sort.SliceStable(day.Exact, func(i, j int) bool { return day.Exact[i].At < day.Exact[j].At })
	day.Summary = dailySignDaySummary(day)
	return day
}

func mustDateWeekday(date string, loc *time.Location) time.Weekday {
	t, err := time.ParseInLocation("2006-01-02", date, loc)
	if err != nil {
		return time.Sunday
	}
	return t.Weekday()
}

// handleDailySign — GET /api/daily/sign?sign=7&date=2026-12-20&offset=5&days=1.
func handleDailySign(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		writeDailyJSON(w, http.StatusMethodNotAllowed, map[string]any{
			"ok": false, "error": "Method not allowed",
		})
		return
	}
	q := r.URL.Query()
	sign, ok := parseDailySign(q.Get("sign"))
	if !ok {
		writeDailyJSON(w, http.StatusBadRequest, map[string]any{
			"ok": false, "error": "sign должен быть числом 0–11 или названием знака (например, 7 или scorpio)",
		})
		return
	}
	off := float64(dailySignDefaultOff)
	if s := strings.TrimSpace(q.Get("offset")); s != "" {
		f, err := strconv.ParseFloat(s, 64)
		if err != nil || math.IsNaN(f) || math.IsInf(f, 0) || f < dailySignMinOffset || f > dailySignMaxOffset {
			writeDailyJSON(w, http.StatusBadRequest, map[string]any{
				"ok": false, "error": "offset должен быть числом -12…+14 (часы, можно дробный)",
			})
			return
		}
		off = f
	}
	loc := dailySignLocFloat(off)
	date := strings.TrimSpace(q.Get("date"))
	if date == "" {
		date = time.Now().In(loc).Format("2006-01-02")
	}
	if _, err := time.Parse("2006-01-02", date); err != nil {
		writeDailyJSON(w, http.StatusBadRequest, map[string]any{
			"ok": false, "error": "date должна быть датой YYYY-MM-DD",
		})
		return
	}
	days := dailySignDefaultDays
	if s := strings.TrimSpace(q.Get("days")); s != "" {
		n, err := strconv.Atoi(s)
		if err != nil || n < 1 || n > dailySignMaxDays {
			writeDailyJSON(w, http.StatusBadRequest, map[string]any{
				"ok": false, "error": fmt.Sprintf("days должно быть целым 1…%d", dailySignMaxDays),
			})
			return
		}
		days = n
	}
	first, _ := time.ParseInLocation("2006-01-02", date, loc)
	want := make([]string, 0, days)
	for i := 0; i < days; i++ {
		want = append(want, first.AddDate(0, 0, i).Format("2006-01-02"))
	}

	cacheKey := dailySignCacheKey(sign, date, off, days)
	dailySignCache.Lock()
	if e, ok := dailySignCache.m[cacheKey]; ok && time.Since(e.at) < dailySignCacheTTL {
		dailySignCache.Unlock()
		writeDailyJSON(w, http.StatusOK, e.resp)
		return
	}
	dailySignCache.Unlock()

	// Календарь на дни — тяжёлый CGO-расчёт: тот же семафор, что у
	// /api/v1/calendar и /api/daily?sign=…; при занятости — 503 + Retry-After.
	release, ok := heavy.acquire(w)
	if !ok {
		return
	}
	defer release()

	all, byDay, err := dailyComputeCalendar(want, loc)
	if err != nil {
		writeDailyJSON(w, http.StatusInternalServerError, map[string]any{
			"ok": false, "error": "календарь: " + err.Error(),
		})
		return
	}
	moonSigns, bg, err := dailySignSky(want, sign, loc, byDay)
	if err != nil {
		writeDailyJSON(w, http.StatusInternalServerError, map[string]any{
			"ok": false, "error": "фоновые аспекты: " + err.Error(),
		})
		return
	}
	data := make([]dailySignDay, 0, len(want))
	for i, d := range want {
		moonSign := -1
		if i < len(moonSigns) {
			moonSign = moonSigns[i]
		}
		data = append(data, buildDailySignDay(d, sign, moonSign, byDay[d], all, bg[d], loc))
	}
	resp := dailySignResponse{
		OK:       true,
		Sign:     sign,
		SignName: astro.GetSignRu(sign),
		Days:     days,
		Start:    date,
		TZ:       loc.String(),
		Data:     data,
	}
	dailySignCache.Lock()
	if len(dailySignCache.m) > 512 {
		dailySignCache.m = map[string]dailySignCacheEntry{}
	}
	dailySignCache.m[cacheKey] = dailySignCacheEntry{at: time.Now(), resp: resp}
	dailySignCache.Unlock()
	writeDailyJSON(w, http.StatusOK, resp)
}

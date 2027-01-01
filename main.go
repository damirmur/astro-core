// Сервис astro-core (:8084) — чистый CGO-расчётник.
// Код расчётов — astro.go (вырезка main.go:1-1277 монолита 1:1), daily — daily_file.go.
// Наружу расчёты открыты только сайту в браузере (api_guard.go); внутренние
// сервисы и контур тестов ходят по loopback.
package main

import (
	"log"
	"net/http"
	_ "net/http/pprof"
	"os"
	"strings"
	"time"

	"github.com/joho/godotenv"
)

// Port — локальный порт astro-core.
const Port = ":8084"

func main() {
	if err := godotenv.Load(".env.astro"); err != nil {
		if err := godotenv.Load(); err != nil {
			log.Println("astro: .env.astro/.env не найден, используются системные переменные")
		}
	}
	log.Printf("astro: эфемериды %s", GetEphePath())
	if calcTokenSecret() == "" {
		log.Println("astro: API_TOKEN_SECRET не задан — расчёты пускаются по браузерному контексту")
	} else {
		log.Println("astro: расчётный API требует подписанный токен")
	}

	mux := http.NewServeMux()
	mux.HandleFunc("/healthz", handleHealth)
	mux.HandleFunc("/api/v1/natal", apiGuard(handleNatal))
	mux.HandleFunc("/api/v1/synastry", apiGuard(handleSynastry))
	mux.HandleFunc("/api/v1/period", apiGuard(handlePeriod))
	mux.HandleFunc("/api/v1/period-series", apiGuard(handlePeriodSeries))
	mux.HandleFunc("/api/v1/natal-period", apiGuard(handleNatalPeriod))
	mux.HandleFunc("/api/v1/returns", apiGuard(handleReturns))
	mux.HandleFunc("/api/v1/calendar", apiGuard(handleCalendar))
	mux.HandleFunc("/api/v1/forecast/personal", apiGuard(handleForecastPersonal))
	mux.HandleFunc("/api/v1/forecast/sign-field", apiGuard(handleForecastSignField))
	mux.HandleFunc("/api/v1/forecast/public/status", apiGuard(handleForecastPublicStatus))
	mux.HandleFunc("/api/v1/forecast/public/list", apiGuard(handleForecastPublicList))
	mux.HandleFunc("/api/v1/forecast/public/texts", apiGuard(handleForecastPublicTexts))
	mux.HandleFunc("/api/v1/forecast/public/generate", apiGuard(handleForecastPublicGenerate))
	mux.HandleFunc("/api/v1/forecast/public/translate", apiGuard(handleForecastPublicTranslate))
	mux.HandleFunc("/api/daily", apiGuard(handleDailyFile))
	mux.HandleFunc("/api/daily/sign", apiGuard(handleDailySign))
	// Дневные SEO-гороскопы по знакам (site-cloud): сохранённый текст + факты дня.
	mux.HandleFunc("/api/v1/horoscope/daily", apiGuard(handleHoroscopeDaily))
	mux.HandleFunc("/api/v1/horoscope/weekly", apiGuard(handleHoroscopeWeekly))
	mux.HandleFunc("/api/v1/horoscope/ready", apiGuard(handleHoroscopeReady))
	mux.HandleFunc("/api/daily/text", apiGuard(handleDailyText))
	mux.HandleFunc("/api/translate", apiGuard(handleTranslate))
	mux.HandleFunc("/api/v1/geo", apiGuard(handleGeo))
	mux.HandleFunc("/api/v1/asc-candidates", apiGuard(handleAscCandidates))
	mux.HandleFunc("/api/v1/points", apiGuard(handlePoints))
	mux.HandleFunc("/api/v1/profections", apiGuard(handleProfections))
	mux.HandleFunc("/api/v1/progressions", apiGuard(handleProgressions))
	mux.HandleFunc("/api/v1/directions", apiGuard(handleDirections))
	mux.HandleFunc("/api/v1/composite", apiGuard(handleComposite))
	mux.HandleFunc("/api/v1/midpoints", apiGuard(handleMidpoints))

	// Фоновый daily_calendar из tasks.json (пишет html/data/daily.json).
	go startTaskRunner()
	// Годовое хранилище календаря: текущий и следующий год, раз в сутки.
	go startCalendarStore()
	// Годовой прогноз: факты + ИИ-тексты для /calendar_annual.html.
	go startForecastRunner()

	addr := Port
	if v := os.Getenv("ASTRO_PORT"); v != "" {
		addr = v
	}
	// Таймауты обязательны: без них медленный клиент держит соединение и
	// горутину бесконечно, а под нагрузкой сервер копит запросы вместо отсечки.
	// WriteTimeout с запасом: самый тяжёлый расчёт (calendar/period) — секунды.
	srv := &http.Server{
		Addr:              addr,
		Handler:           mux,
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      120 * time.Second,
		IdleTimeout:       75 * time.Second,
		MaxHeaderBytes:    1 << 20,
	}
	// pprof — только по явному env-флагу и только loopback:
	// без него горутины и блокировки под нагрузкой не видны.
	if pprofAddr := strings.TrimSpace(os.Getenv("PPROF_ADDR")); pprofAddr != "" {
		go func() {
			log.Printf("pprof слушает %s", pprofAddr)
			if err := http.ListenAndServe(pprofAddr, nil); err != nil {
				log.Printf("pprof: %v", err)
			}
		}()
	}
	log.Printf("astro-core слушает %s", addr)
	if err := srv.ListenAndServe(); err != nil {
		log.Fatalf("astro: ошибка запуска: %v", err)
	}
}

package main

// geo.go — GET /api/v1/geo?city= : часовой пояс и координаты города.
// Нужен site-cloud для digest-рассылок (местное время подписки).
// Геокодер — CGO (swisseph_build), поэтому живёт здесь, а не в site.

import (
	"encoding/json"
	"log"
	"net/http"
	"strings"
)

// GET /api/v1/geo?city=<город> → {ok, city, timezone, lat, lon}.
// Без города — 400; город не распознан — 404.
// Тот же путь обслуживает ?q= (поиск), ?lat=&lon= (обратный геокодер)
// и ?tz=1&lat=&lon=&time= (часовой пояс точки через TimeZoneDB).
func handleGeo(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeJSONError(w, http.StatusMethodNotAllowed, "Метод не поддерживается")
		return
	}
	q := r.URL.Query()
	// Поиск с регионом/страной, обратный геокодер и часовой пояс точки
	// живут на том же точном location = /api/v1/geo: отдельные пути
	// /api/v1/geo/search, /geo/reverse и /geo/tz перехватил бы regex шлюза
	// llm-1c (нужен root на nginx). Различаем по параметрам.
	if strings.TrimSpace(q.Get("q")) != "" {
		handleGeoSearch(w, r)
		return
	}
	if strings.TrimSpace(q.Get("tz")) != "" {
		handleGeoTimeZone(w, r)
		return
	}
	if strings.TrimSpace(q.Get("lat")) != "" || strings.TrimSpace(q.Get("lon")) != "" {
		handleGeoReverse(w, r)
		return
	}
	city := strings.TrimSpace(q.Get("city"))
	if city == "" {
		writeJSONError(w, http.StatusBadRequest, "Не указан город (query city)")
		return
	}
	// Через resolveGeoAndTime, а не GetGeoData напрямую: он умеет «город +
	// регион» («Большой Камень Приморский край» → «Большой Камень»).
	gd, _, err := resolveGeoAndTime(city, "2000-01-01", "12:00")
	if err != nil || gd == nil {
		log.Printf("astro: geo %q не распознан: %v", city, err)
		writeJSONError(w, http.StatusNotFound, "Город не распознан")
		return
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]any{
		"ok": true, "city": gd.City, "timezone": gd.Timezone,
		"lat": gd.Latitude, "lon": gd.Longitude,
	})
}

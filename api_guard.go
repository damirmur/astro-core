// api_guard.go — расчётные ручки astro-core открыты только сайту в браузере.
//
// Владелец сервиса не хочет, чтобы сторонние программы считали гороскопы,
// периоды и прочее через API. Наружу astro-core отдаёт nginx: он всегда
// проставляет X-Real-IP. Отсюда правило:
//   - запрос без X-Real-IP с loopback — внутренний (site-cloud, ИИ-чат,
//     контур тестов, локальный nginx нагрузочного стенда) и разрешён;
//   - браузер на странице сайта получает короткоживущий подписанный токен
//     на /api/defaults?calc_token=1 и присылает его в X-Astro-Token;
//   - без секрета API_TOKEN_SECRET (dev/тесты) остаётся прежняя проверка
//     браузерного контекста по Sec-Fetch-Site/Origin/Referer.
//
// Заголовки может подделать curl, и это осознанный компромисс: токен с
// привязкой к IP и сроком жизни поднимает порог, но не заменяет авторизацию.
package main

import (
	"log"
	"net"
	"net/http"
	"net/url"
	"strings"
)

// apiGuard оборачивает обработчик расчётной ручки и отсекает чужие запросы.
func apiGuard(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		secret := calcTokenSecret()
		allowed := internalAPIRequest(r) ||
			(secret != "" && apiTokenValid(r, secret)) ||
			(secret == "" && apiRequestAllowed(r))
		if !allowed {
			log.Printf("api-guard: отказ %s %s remote=%s x-real-ip=%q sec-fetch-site=%q referer=%q token=%v",
				r.Method, r.URL.Path, r.RemoteAddr,
				r.Header.Get("X-Real-IP"), r.Header.Get("Sec-Fetch-Site"), r.Header.Get("Referer"),
				r.Header.Get(calcTokenHeader) != "")
			w.Header().Set("Cache-Control", "no-store")
			if secret != "" {
				writeJSONError(w, http.StatusUnauthorized, "Нужен токен сайта: обновите страницу astro3d.ru")
				return
			}
			writeJSONError(w, http.StatusForbidden, "Расчёты доступны только на сайте astro3d.ru в браузере")
			return
		}
		// nginx не должен кэшировать расчёты: у /api/daily общий proxy_cache
		// (ключ без заголовков), и тёплый ответ браузера отдавался бы чужим
		// запросам мимо этой проверки. X-Accel-Expires: 0 отключает кэш.
		w.Header().Set("X-Accel-Expires", "0")
		next(w, r)
	}
}

// internalAPIRequest — прямой вызов сервисов по loopback (не через nginx).
func internalAPIRequest(r *http.Request) bool {
	if strings.TrimSpace(r.Header.Get("X-Real-IP")) != "" {
		return false
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	return err == nil && isLoopbackHost(host)
}

// apiRequestAllowed — режим без токена: внутренний вызов либо браузер на сайте.
func apiRequestAllowed(r *http.Request) bool {
	if internalAPIRequest(r) {
		return true
	}
	// Современные браузеры: запрос со страницы того же origin. same-site
	// (другой поддомен) намеренно не пускаем — сайт живёт целиком на одном.
	if strings.EqualFold(strings.TrimSpace(r.Header.Get("Sec-Fetch-Site")), "same-origin") {
		return true
	}
	// Фолбэк для браузеров и webview без Sec-Fetch-*: Origin/Referer сайта.
	for _, name := range []string{"Origin", "Referer"} {
		u, err := url.Parse(strings.TrimSpace(r.Header.Get(name)))
		if err == nil && u.Hostname() != "" && isSiteHost(u.Hostname()) {
			return true
		}
	}
	return false
}

func isLoopbackHost(host string) bool {
	if host == "localhost" {
		return true
	}
	if ip := net.ParseIP(host); ip != nil {
		return ip.IsLoopback()
	}
	return false
}

// isSiteHost — домены сайта и его стендов.
func isSiteHost(host string) bool {
	host = strings.ToLower(strings.TrimSpace(host))
	if host == "astro3d.ru" || host == "www.astro3d.ru" {
		return true
	}
	return strings.HasSuffix(host, ".astro3d.ru")
}

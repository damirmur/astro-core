# astro-core

Расчётный сервис [astro3d.ru](https://astro3d.ru): астрологические расчёты на
Swiss Ephemeris, календарь событий, ежедневный прогноз, локальный геокодер и
часовые пояса. HTTP-слой над библиотекой
[`swisseph_build`](https://github.com/damirmur/swisseph_build); слушает только
loopback, наружу отдаёт nginx.

## Маршруты

| Путь | Что отдаёт |
|---|---|
| `GET /api/v1/natal`, `synastry`, `period`, `period-series`, `natal-period`, `returns`, `calendar` | расчёты карт и периодов |
| `GET /api/v1/geo?city=` | `{ok, city, timezone, lat, lon}`; `?q=`, `?lat=&lon=`, `?tz=1&lat=&lon=&time=` — поиск/обратный геокодер/пояс точки |
| `GET /api/daily` | готовый текст дня (`daily.json`); `?offset=&date=&lang=` — ленивая генерация дня пояса с кэшем в `html/data/daily/utc_*.json` |
| `GET /api/translate` | прокси перевода с кэшем |
| `GET /healthz` | проверка живости |

**Доступ только с сайта.** Расчётные ручки (кроме `/healthz`) закрыты `apiGuard`
в `api_guard.go`: внутренние вызовы по loopback (без `X-Real-IP`) проходят без
токена, остальным нужен подписанный токен от страницы (`X-Astro-Token`; выдаёт
site-cloud на `/api/defaults?calc_token=1`, TTL 15 мин, привязка к IP). Без
`API_TOKEN_SECRET` действует прежняя проверка браузерного контекста. Публичного
API для сторонних расчётов нет.

## Сборка

Нужны Go 1.25+, `gcc`, `ar` и файлы эфемерид Swiss Ephemeris.

```bash
git clone https://github.com/damirmur/swisseph_build ../swisseph_build
(cd ../swisseph_build && ./scripts/build-libswe.sh)

go mod edit -replace github.com/damirmur/swisseph_build=../swisseph_build
./scripts/test.sh                      # gofmt + vet + сборка + тесты
go build -o astro-core .
```

Запуск: `ASTRO_PORT=127.0.0.1:8084 EPHE_PATH=/path/to/ephe ./astro-core`.

Переменные окружения: `ASTRO_PORT`, `EPHE_PATH`, `GEO_INDEX_PATH`,
`TIMEZONEDB_API_KEY` (ключ прокси часовых поясов `?tz=1`, не в репозитории),
`DAILY_LLM_API_KEY` (ежедневный контур), `LOCAL_LLM_API_KEY` (локальная Gemma),
`ROUTERAI_API_KEY` (RouterAI-прогнозы; фолбэк `AI_DEFAULT_KEY`), `NOTIFY_KEY`,
`SITE_CLOUD_URL` (по умолчанию `http://127.0.0.1:8085`); модели и URL — только
в `bl_site_defaults` (`daily.llm.*` — Gemma для ежедневных и `engine=local`,
`ai.default.*` — RouterAI для годовых прогнозов по умолчанию), фолбэков в env/коде нет.
Без `EPHE_PATH` Swiss Ephemeris молча уходит в Moshier — расчёт работает, но
времена событий «плывут».

## Лицензия

**AGPL-3.0** — см. [`LICENSE`](LICENSE). Сервис использует Swiss Ephemeris
(Astrodienst AG) под AGPL-3.0; копирайты, версия upstream, Corresponding Source
и source offer — в [`NOTICE`](NOTICE).

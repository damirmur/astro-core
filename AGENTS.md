# AGENTS.md — astro-core (:8084)

Астрологические расчёты на Swiss Ephemeris, календарь, ежедневный прогноз, геокодер и
часовые пояса. **Единственный сервис с CGO.**

Всё, что пишет человек (комментарии, лог, тексты ошибок), — **по-русски**.

## Маршруты

| Путь | Файл |
|---|---|
| `GET /api/v1/natal`, `synastry`, `period`, `period-series`, `natal-period`, `returns`, `calendar` | `astro.go` |
| `GET /api/v1/points`, `profections`, `progressions`, `directions`, `composite`, `midpoints` — условные методы (малые тела/жребии, профекции, вторичные прогрессии, дирекции, композит/Дэвисон, средние точки) | `derived_handlers.go` |
| `GET /api/v1/geo?city=` → `{ok, city, timezone, lat, lon}`; `?q=`, `?lat=&lon=`, `?tz=1&lat=&lon=&time=` | `geo.go`, `geo_search.go`, `geo_timezone.go` |
| `GET /api/daily` (отдаёт `html/data/daily.json`; `?sign=…` — знаковый прогноз дня) | `daily_file.go` |
| `GET /api/v1/forecast/personal?year=&date=&time=&lat=&lon=&city=&hsys=&lang=&with_text=` — личный годовой прогноз (факты + ИИ-тексты) | `forecast_personal.go`, `forecast_personal_text.go`, `forecast_http.go` |
| `GET /api/daily/sign?sign=7&date=…&offset=5&days=1` — whole-sign дома от Солнца, точные и фоновые аспекты | `daily_sign.go` |
| `GET /api/translate` (прокси Google Translate с кэшем) | `main.go` |
| `GET /healthz` | `main.go` |

**Границы периода.** `period`/`period-series`/`natal-period` принимают не больше
10 лет; если при заданном шаге выходит больше `maxPeriodSlices` (5000) срезов,
`clampPeriodStep` сам увеличивает шаг до минимального целого числа часов, дающего
≤5000 срезов, и расчёт выполняется (раньше был 400 «увеличьте step» — карточки ИИ
в чате и редакторе не строились). `start >= end` и период >10 лет — по-прежнему 400.

**Доступ.** Все расчётные ручки закрыты `apiGuard` (`api_guard.go`): внутренние
loopback-вызовы без `X-Real-IP` (site-cloud, ИИ-чат, раннер, тесты) проходят без
токена, остальным нужен подписанный токен от страницы (`X-Astro-Token`; выдаёт
site-cloud на `/api/defaults?calc_token=1`, TTL 15 мин, привязка к IP). Секрет —
общий `API_TOKEN_SECRET` в env; без него работает прежняя проверка браузерного
контекста (dev/тесты). Публичного API нет: новые маршруты расчётов подключайте
через `apiGuard`, а не напрямую. `apiGuard` ставит `X-Accel-Expires: 0`, чтобы
nginx не кэшировал расчётный ответ и не обходил проверку через `proxy_cache`.

## Орбисы и минорные аспекты (18.12.2026)

`/api/v1/natal|synastry|natal-period|calendar` принимают `orbs=angle:orb,...`
(и `house_orbs` для куспидов) — орбисы по каждому аспекту, включая минорные
30/45/72/135/150. `max_orb` остаётся фильтром/фолбэком; `parseOrbParams` валидирует
углы и диапазон 0..15, параметры входят в `cacheParams`. Обработчики вызывают
`ComputeNatalWithOpts` / `ComputeSynastryWithOpts` / `ComputeNatalPeriodWithOrbs` /
`ComputeCalendarWithOrbs`. `pattern_orbs` переопределяет орбисы фигур (`DetectPatternsWithOrbs`) в натале, синастрии и natal-period.

## Сборка, проверка, деплой

```bash
./scripts/test.sh        # gofmt + vet + сборка + go test -cover, CGO-переменные уже внутри
go build -o /tmp/astro-core-new .
install -m 755 /tmp/astro-core-new /home/dmyr/app/services/astro-core/astro-core
sudo /usr/bin/systemctl restart astro-core.service
curl -s http://127.0.0.1:8084/healthz
```

CGO: `CGO_CFLAGS=-I/home/dmyr/app/src/swisseph_build/include`,
`CGO_LDFLAGS=-L/home/dmyr/app/src/swisseph_build/lib -lswe -lm`; в `go.mod` — `replace` на
`/home/dmyr/app/src/swisseph_build`. Голый `go build` без переменных падает.

Юнит — `astro-core.service`, env — `/home/dmyr/app/services/astro-core/*.env` (600).

## Env

`ASTRO_PORT`, `EPHE_PATH` (сейчас `/home/dmyr/app/data/ephe`),
`GEO_INDEX_PATH` (`/home/dmyr/app/data/geo/cities.idx`), `TIMEZONEDB_API_KEY`
(ключ TimeZoneDB для `?tz=1`, только env, не логируется), `TIMEZONEDB_URL`
(подмена адреса для тестов), `CALENDAR_STORE_DIR`
(по умолчанию `html/data/calendar`), `DAILY_LLM_API_KEY` (ключ поставщика),
`LOCAL_LLM_API_KEY` (локальная Gemma), `ROUTERAI_API_KEY` (RouterAI для годовых
прогнозов; фолбэк `AI_DEFAULT_KEY`), `NOTIFY_KEY`, `SITE_CLOUD_URL` (по
умолчанию `http://127.0.0.1:8085`).
Модели и URL — только в `bl_site_defaults` через loopback
`/internal/llm-settings`: `daily.llm.*` — Gemma (ежедневные задачи и явный
`engine=local`), `ai.default.*` — RouterAI (годовые прогнозы по умолчанию);
env/params-фолбэков моделей в коде нет — без записи в БД задача пишет
понятную ошибку и не вызывает ИИ.

**Без `EPHE_PATH`** Swiss Ephemeris молча уходит в Moshier: расчёты работают, но времена
событий «плывут» на секунды-минуты и падают эталоны `astro3d-e2e`. В логе при старте
должен быть реальный путь, а не голое `ephe`.

## Фоновый расчёт прогноза

`tasks_calendar.go`, раннер `startTaskRunner`: задача `daily_calendar` из `tasks.json`
(читается из `/home/dmyr/app/astro3d.ru`), окно `[вчера, +7 дней]` по Москве, пишет
`/home/dmyr/app/astro3d.ru/html/data/daily.json`; стейт — `output_data/tasks_state.json`.
При `timezones=on_demand` (рекомендуется) зоны −11…+12 (кроме Москвы +3) не греются
фоном: `GET /api/daily?offset=…&date=…&lang=…` генерирует один день одного пояса
по требованию, кэширует в `html/data/daily/utc_*.json`, 202 — генерация идёт.
`timezones=whole` — прежний фоновый прогрев всех зон. Календарь считается один раз
в UTC и сдвигается в пояс зоны, CGO-расчёт сериализован `dailyCalcMu`.
`context_prev` добавляет в промпт хвост предыдущих 24 часов: Луну без курса, начавшуюся
раньше, последний лунный день (если сегодня своего lunD ещё нет), станции/смены знака
за весь прошлый день. ИИ-вызовы идут пулом
(`llm_concurrency`, по умолчанию 4), файл зоны сохраняется сразу после её группы.
При пустом `content` и `finish_reason=length` — повтор с удвоенным `max_tokens`
до 12000. Ручной прогон — `RUN_TASKS_ONCE=1`. ИИ — прямой HTTP к поставщику
(`DAILY_LLM_API_KEY`), модели — только `daily.llm.models` (пусто — общая
`ai.default.model`) из `bl_site_defaults` через loopback site-cloud; без записи
в БД — понятная ошибка, без фолбэков.

## Знаковый прогноз дня

`daily_sign.go`: `GET /api/daily/sign?sign=…&date=YYYY-MM-DD&offset=…&days=1` (или
`/api/daily?sign=…` — без отдельного location в nginx; браузер ходит через него,
чтобы сработал `api-token.js`). `sign` — 0–11 или имя знака; `offset` — число
−12…+14, можно дробное (5.5 = UTC+05:30; по умолчанию +3); `days` — 1…7.
Ответ кэшируется в памяти на 10 мин по `sign|date|offset-в-минутах|days`. Дома — whole-sign от знака
Солнца: 1-й дом = весь знак Солнца. Ответ: Луна (знак, солнечный дом, ингрессия, VOC,
лунный день), точные события дня (`exA`, `chS`, `r`) с солнечными домами и фоновые
мажорные аспекты между транзитными планетами (без Луны; орбис, фаза, дома) на полдень
каждого дня. Точный аспект дня не дублируется в фоне. Расчёт фона — `ComputePeriod`
(шаг 24 ч) под `dailyCalcMu`.

## Календарь и годовое хранилище

`calendar_store.go`: `html/data/calendar/<year>.json` (gitignored, `CALENDAR_STORE_DIR`)
— сырые события календаря в UTC, версия `calendar/v1;se=2.10.03`. Заполняется при
старте и раз в сутки для текущего и следующего года (1 января следующий появляется
сам), тяжёлый слот через `tryAcquire`. `/api/v1/calendar` читает файл, фильтрует
по диапазону и форматирует даты в поясе города; нет файла или версия устарела —
старый расчёт на месте (heavy gate). `calendarStoreVersion` бампать при правках
`pkg/astro/calendar*.go` или обновлении SE. Подробности — `docs/agents/calendar.md`.

## Геокодер

Локальный дамп GeoNames `geo/cities.idx` (~32 МБ, ~171 тыс. НП, формат v2; v1 читается)
читается в память при старте. В v2 есть русское отображаемое имя, регион (admin1) и
название страны; поиск по префиксу (`Search`) отдаёт локальные подсказки автодополнения
`/api/v1/geo?q=` без сети, `Lookup` выбирает самый населённый; смещение считается
**на дату** с историческими правилами DST (`tzOffsetAt`). Nominatim остаётся только
фолбэком для мест вне дампа (кэш 30 дней, `nameMatchesCity`) и для `?q=`/`?lat=&lon=`,
если локально ничего не нашлось / для обратного геокодера.
Обновление индекса — таймер `a3d-geo-update.timer` (1-е число, 05:10 МСК), скрипт
`scripts/update-geo.sh` качает `cities1000`, `admin1CodesASCII`, `countryInfo` и
`alternateNamesV2` и собирает v2.

`GET /api/v1/geo?tz=1&lat=..&lon=..&time=<unix-секунды>` (`geo_timezone.go`) —
прокси TimeZoneDB для часового пояса точки с карты (клиент больше не держит
ключ/не ходит на `api.timezonedb.com`). Ответ — `{timezone, country, tzMin, city}`
(tzMin в конвенции `getTimezoneOffset`, Москва −180); таймаут 3.5 с, LRU-кэш
24 ч по координатам/времени/адресу апстрима; `400` — некорректные lat/lon/time,
`502` — апстрим недоступен или вернул ошибку, `503` — нет `TIMEZONEDB_API_KEY`.

## Ловушки

- `GetGeoData` может вернуть ошибку → город не распознан: отвечать `400` с JSON, а не ронять
  хендлер (был `nil deref` на `gd.City` в `/api/v1/calendar`).
- `houses=none` (космограмма) — без `cusps` и номеров домов; проверяй на всех расчётных ручках.
- Аспекты в ответе — множество, порядок случайный: сравнивай множествами (`diff.sh`),
  а не построчно.
- Бинарь прода собран из «грязного» дерева: `vcs.revision` — база сборки, а не точный код.
  Сверка с `main` — эталонами `astro3d-e2e` (`TestGoldenAstro`).

## Где документация

`docs/agents/task-runner.md` (прогноз), `docs/api/astro.md` (контракты), `docs/agents/services.md`.

## Лицензия

- Репозиторий — **AGPL-3.0** (`LICENSE`): сервис линкует `swisseph_build`, внутри которого
  Swiss Ephemeris под AGPL-3.0. Вариант Professional не выбран, поэтому расчётный контур
  открыт; `site-cloud` и фронтенд — отдельные программы за HTTP и остаются проприетарными.
- `NOTICE` — копирайты Astrodienst, версия SE, Corresponding Source, сборка и source offer §13.
  Репозиторий публичный: <https://github.com/damirmur/astro-core>.
- Секреты в репозиторий не попадают: env и ключи — в `/home/dmyr/app/services/astro-core/*.env` (600).
  Новые зависимости от SE-кода должны оставаться AGPL-совместимыми.

## Годовой прогноз (26.12.2026)

`forecast_facts.go` / `forecast_text.go` / `forecast_generate.go`: статика
`html/data/forecast/<год>/` (факты, знаки, тексты ru/en) и фоновый раннер
`startForecastRunner` (текущий год, в декабре — следующий; `RUN_FORECAST_ONCE=1`,
`FORECAST_DISABLED=1`). Подробности — `docs/agents/forecast.md` сайта.


## Сериализация локальных LLM и fallback (01.01.2027)

- Все локальные вызовы (прогноз, daily_calendar_ai, гороскопы, админские
  генерации) идут через общий семафор `llm_queue.go` (таймаут HTTP стартует
  после слота); юниты локального прогноза дополнительно берут кросс-процессный
  слот `dailyLLMAcquire("daily")` у site-cloud. Локальная генерация по
  умолчанию — 1 юнит (`FORECAST_LLM_CONCURRENCY` — override).
- Structured-прогноз: ошибки валидации ретраятся на той же модели (4 попытки,
  затем ошибка юнита), fallback на следующую модель — только при ошибке вызова
  (сеть/таймаут/HTTP/OOM/пустой/обрезанный ответ). Сферы 90–260 (цель
  110–200), автoобрезки нет: >260 — ошибка валидации и ретрай с просьбой
  сократить формулировки, сохранив все даты/периоды. `runGenJobs`/`runEnJobs`
  продолжают остальные юниты и возвращают
  список упавших; EN не стартует при неполном RU.

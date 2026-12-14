module github.com/damirmur/astro-core

go 1.25

require (
	github.com/damirmur/swisseph_build v0.0.0
	github.com/joho/godotenv v1.5.1
)

// Соседняя рабочая копия swisseph_build. Путь относительный: на каждом стенде
// (dev — /home/dmyr/app, dev2 — /home/dmyr/app2) клоны лежат рядом, и сборка
// берёт библиотеку того же стенда, а не чужого. Подробности — в NOTICE.
replace github.com/damirmur/swisseph_build => ../swisseph_build

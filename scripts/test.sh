#!/usr/bin/env bash
# Быстрые проверки сервиса: формат, go vet, сборка, тесты.
# CGO-переменные заданы на всякий случай — astro-core собирается с Swiss Ephemeris.
#
#   ./scripts/test.sh          формат + vet + сборка + go test
#   ./scripts/test.sh -short   только формат и vet
set -uo pipefail
cd "$(dirname "${BASH_SOURCE[0]}")/.."

# Соседний клон swisseph_build (../swisseph_build от корня репозитория): на dev
# это /home/dmyr/app/src, на dev2 — /home/dmyr/app2/src. Абсолютный путь на
# /home/dmyr/app линковал бы библиотеку чужого стенда.
SWEPH="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)/../swisseph_build"
export CGO_CFLAGS="${CGO_CFLAGS:--I$SWEPH/include}"
export CGO_LDFLAGS="${CGO_LDFLAGS:--L$SWEPH/lib -lswe -lm}"

name=$(basename "$PWD")
# Артефакты проверки — на диске, а не в /tmp: там tmpfs с квотой ~375 МБ,
# и линковка тестов падала с «mapping output file failed: disk quota exceeded».
OUT="${A3D_TEST_OUT:-$HOME/.cache/a3d-test/$name}"
# GOTMPDIR — рабочий каталог линковки Go; по умолчанию тоже /tmp, поэтому уводим
# его на диск: иначе ручной запуск ./scripts/test.sh снова упирается в квоту tmpfs.
export GOTMPDIR="${GOTMPDIR:-$OUT/go-tmp}"
mkdir -p "$OUT" "$GOTMPDIR"
rc=0
fail() { printf 'ПРОВАЛ: %s\n' "$1"; rc=1; }

unformatted=$(gofmt -l . 2>/dev/null | grep -v '^internal/buddy/.*/static/' || true)
if [ -n "$unformatted" ]; then
  printf 'не отформатировано (gofmt -w):\n%s\n' "$unformatted"
  fail "gofmt"
else
  printf '%s: ok gofmt\n' "$name"
fi

if go vet ./... 2>&1 | tee "$OUT"/vet.log | grep -q .; then
  fail "go vet (см. $OUT/vet.log)"
else
  printf '%s: ok go vet\n' "$name"
fi

if [ "${1:-}" = "-short" ]; then
  exit "$rc"
fi

if go build -o "$OUT"/build/ ./... 2>"$OUT"/build.log; then
  printf '%s: ok сборка\n' "$name"
else
  cat "$OUT"/build.log
  fail "сборка"
fi

if go test ./... -count=1 -coverprofile="$OUT"/cover.out 2>&1 | tail -20; then
  if [ -f "$OUT"/cover.out ]; then
    printf '%s: покрытие %s\n' "$name" "$(go tool cover -func="$OUT"/cover.out 2>/dev/null | tail -1)"
  fi
else
  fail "go test"
fi

exit "$rc"

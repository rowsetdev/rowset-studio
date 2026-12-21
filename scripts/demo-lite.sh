#!/bin/sh
set -eu
root=$(CDPATH= cd -- "$(dirname -- "$0")/.." && pwd)
case "${1:-start}" in
  start)
    if ! command -v docker >/dev/null 2>&1; then
      printf '%s\n' 'Docker is required for PostgreSQL and MongoDB. SQLite is available with: sh scripts/demo-lite.sh sqlite' >&2
      exit 1
    fi
    docker compose -f "$root/scripts/demo/lite/compose.yml" up -d --wait
    PYTHONDONTWRITEBYTECODE=1 python3 "$root/scripts/demo/lite/setup.py"
    ;;
  sqlite) PYTHONDONTWRITEBYTECODE=1 python3 "$root/scripts/demo/lite/setup.py" --sqlite-only ;;
  stop) docker compose -f "$root/scripts/demo/lite/compose.yml" stop ;;
  status) docker compose -f "$root/scripts/demo/lite/compose.yml" ps ;;
  *) printf 'Usage: %s [start|sqlite|stop|status]\n' "$0" >&2; exit 2 ;;
esac

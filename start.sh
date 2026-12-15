#!/usr/bin/env bash
set -euo pipefail

ROOT_DIR="$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)"
cd "$ROOT_DIR"

usage() {
  cat <<'EOF'
Usage: ./start.sh [mode] [options]

Modes:
  local    (default) Start Compose middleware (mysql, redis, rabbitmq), build & run
           Go API -> wait /healthz -> Go Worker, and launch React frontend proxied to API.
  docker   Start full Docker Compose dev stack (docker compose up -d --build --wait).
           Pass --no-build (or DOCKER_BUILD=0) to skip image rebuild.
  infra    Start only Compose middleware (mysql, redis, rabbitmq).
  demo     Start React frontend only in standalone demo mode (built-in fixtures + mocks).
  oss      Same as local, but launches frontend in OSS direct-upload mode (port 5174).
  stop     Stop Docker Compose services (pass --down to run docker compose down).
  help     Show this help message.

Key environment variables:
  START_INFRA=1|0            Toggle Compose middleware (default: 1)
  START_MYSQL|REDIS|RABBITMQ Granular Compose middleware toggles (default: START_INFRA)
  START_BACKEND|WORKER|FRONTEND=1|0  Toggle local API, Worker, Frontend (default: 1)
  STOP_DOCKER=1|0            Stop started Compose middleware on exit (default: 0)
  CONFIG_PATH=<path>         Backend YAML (default: configs/config.compose-local.yaml or config.yaml)
  API_PORT=<port>            Go API port (default: ${SERVER_PORT:-8080})
  API_READY_TIMEOUT=<sec>    Seconds to wait for API /healthz before Worker (default: 60)
  FRONTEND_MODE=live|demo|oss  Frontend mode (default: live when backend enabled, else demo)
  FRONTEND_PORT=<port>       Vite port for live/demo modes (default: 5173)
  FRONTEND_INSTALL=auto|1|0  Auto-install deps when node_modules missing (default: auto)
  FRONTEND_SCRIPT=<name>     Optional override to run `npm run <name>` directly
  API_PROXY_TARGET=<url>     Upstream API URL for live/oss modes (default: http://127.0.0.1:$API_PORT)
  COMPOSE_FILE=<path>        Compose file path (default: ./docker-compose.yml)
  ENV_FILE=<path>            Root .env file for unset vars (default: ./.env)
EOF
}

log() { printf '[start.sh] %s\n' "$*"; }
die() { printf '[start.sh] ERROR: %s\n' "$*" >&2; exit 1; }

MODE="local"
DOCKER_NO_BUILD=0
STOP_DOWN=0

while [ "$#" -gt 0 ]; do
  case "$1" in
    local|docker|infra|demo|oss|stop) MODE="$1" ;;
    --docker|--infra|--demo|--oss|--stop) MODE="${1#--}" ;;
    --no-build) DOCKER_NO_BUILD=1 ;;
    --down) STOP_DOWN=1 ;;
    -h|--help|help) usage; exit 0 ;;
    *) printf '[start.sh] Unknown argument: %s\n\n' "$1" >&2; usage >&2; exit 2 ;;
  esac
  shift
done

# Safely load unset KEY=VALUE entries from root .env without executing shell code.
load_env_file() {
  local file="$1" line key val
  [ -f "$file" ] || return 0
  while IFS= read -r line || [ -n "$line" ]; do
    line="${line%$'\r'}"
    case "$line" in ''|'#'*) continue ;; export\ *) line="${line#export }" ;; esac
    case "$line" in *=*) key="${line%%=*}"; val="${line#*=}" ;; *) continue ;; esac
    key="$(printf '%s' "$key" | tr -d '[:space:]')"
    case "$key" in ''|[0-9]*|*[!A-Za-z0-9_]*) continue ;; esac
    if [ -z "${!key+x}" ]; then
      if [[ "$val" == \"*\" && "$val" == *\" && "${#val}" -ge 2 ]] || \
         [[ "$val" == \'*\' && "$val" == *\' && "${#val}" -ge 2 ]]; then
        val="${val:1:${#val}-2}"
      fi
      export "$key=$val"
    fi
  done <"$file"
}

ENV_FILE="${ENV_FILE:-$ROOT_DIR/.env}"
load_env_file "$ENV_FILE"

BACKEND_DIR="${BACKEND_DIR:-$ROOT_DIR/backend}"
FRONTEND_DIR="${FRONTEND_DIR:-$ROOT_DIR/frontend}"
RUN_DIR="${RUN_DIR:-$BACKEND_DIR/.run}"
COMPOSE_FILE="${COMPOSE_FILE:-$ROOT_DIR/docker-compose.yml}"
STOP_DOCKER="${STOP_DOCKER:-0}"
DOCKER_BUILD="${DOCKER_BUILD:-1}"
[ "$DOCKER_NO_BUILD" = "1" ] && DOCKER_BUILD=0

START_INFRA="${START_INFRA:-1}"
START_MYSQL="${START_MYSQL:-$START_INFRA}"
START_REDIS="${START_REDIS:-$START_INFRA}"
START_RABBITMQ="${START_RABBITMQ:-$START_INFRA}"
START_BACKEND="${START_BACKEND:-1}"
START_WORKER="${START_WORKER:-1}"
START_FRONTEND="${START_FRONTEND:-1}"

API_PORT="${API_PORT:-${SERVER_PORT:-8080}}"
API_READY_TIMEOUT="${API_READY_TIMEOUT:-60}"
FRONTEND_INSTALL="${FRONTEND_INSTALL:-auto}"
FRONTEND_PORT="${FRONTEND_PORT:-5173}"
FRONTEND_MODE="${FRONTEND_MODE:-}"
FRONTEND_SCRIPT="${FRONTEND_SCRIPT:-}"

case "$MODE" in
  demo)
    START_MYSQL=0; START_REDIS=0; START_RABBITMQ=0
    START_BACKEND=0; START_WORKER=0; START_FRONTEND=1
    FRONTEND_MODE="demo"
    ;;
  oss) FRONTEND_MODE="oss" ;;
  infra) START_BACKEND=0; START_WORKER=0; START_FRONTEND=0 ;;
esac

if [ -z "$FRONTEND_MODE" ]; then
  if [ "$START_BACKEND" = "1" ] || [ -n "${API_PROXY_TARGET:-}" ]; then
    FRONTEND_MODE="live"
  else
    FRONTEND_MODE="demo"
  fi
fi

COMPOSE_CMD=()
COMPOSE_SUPPORTS_WAIT=0
STARTED_INFRA_SERVICES=()
BACKEND_PID=""
WORKER_PID=""
FRONTEND_PID=""
CLEANED_UP=0

require_dir() { [ -d "$2" ] || die "$1 dir not found: $2"; }
require_cmd() { command -v "$1" >/dev/null 2>&1 || die "command not found: $1"; }

detect_compose() {
  if command -v docker >/dev/null 2>&1 && docker compose version >/dev/null 2>&1; then
    COMPOSE_CMD=(docker compose); COMPOSE_SUPPORTS_WAIT=1; return 0
  fi
  if command -v docker-compose >/dev/null 2>&1 && docker-compose version >/dev/null 2>&1; then
    COMPOSE_CMD=(docker-compose); COMPOSE_SUPPORTS_WAIT=0; return 0
  fi
  return 1
}

http_probe() {
  if command -v curl >/dev/null 2>&1; then
    curl -fsS --max-time 2 "$1" >/dev/null 2>&1; return $?
  fi
  if command -v wget >/dev/null 2>&1; then
    wget -qO- --timeout=2 "$1" >/dev/null 2>&1; return $?
  fi
  return 127
}

pid_alive() {
  local pid="$1" stat
  [ -n "$pid" ] && kill -0 "$pid" >/dev/null 2>&1 || return 1
  if command -v ps >/dev/null 2>&1; then
    stat="$(ps -o stat= -p "$pid" 2>/dev/null | tr -d '[:space:]')"
    case "$stat" in ''|Z*) return 1 ;; esac
  fi
  return 0
}

collect_descendants() {
  local child
  for child in $(pgrep -P "$1" 2>/dev/null || true); do
    collect_descendants "$child"
    printf '%s\n' "$child"
  done
}

stop_process() {
  local name="$1" pid="$2" descendants="" i=0
  pid_alive "$pid" || return 0
  log "Stopping $name (pid=$pid)"
  command -v pgrep >/dev/null 2>&1 && descendants="$(collect_descendants "$pid")"
  # shellcheck disable=SC2086
  [ -n "$descendants" ] && kill $descendants >/dev/null 2>&1 || true
  kill "$pid" >/dev/null 2>&1 || true
  while [ "$i" -lt 30 ]; do
    pid_alive "$pid" || break
    sleep 0.1
    i=$((i + 1))
  done
  # shellcheck disable=SC2086
  [ -n "$descendants" ] && kill -9 $descendants >/dev/null 2>&1 || true
  kill -9 "$pid" >/dev/null 2>&1 || true
  command -v taskkill >/dev/null 2>&1 && taskkill //PID "$pid" //T //F >/dev/null 2>&1 || true
}

cleanup() {
  [ "$CLEANED_UP" = "1" ] && return 0
  CLEANED_UP=1
  set +e
  stop_process "frontend" "$FRONTEND_PID"
  stop_process "worker" "$WORKER_PID"
  stop_process "backend" "$BACKEND_PID"
  [ -n "$FRONTEND_PID" ] && rm -f "$RUN_DIR/frontend.pid" >/dev/null 2>&1 || true
  [ -n "$WORKER_PID" ] && rm -f "$RUN_DIR/worker.pid" >/dev/null 2>&1 || true
  [ -n "$BACKEND_PID" ] && rm -f "$RUN_DIR/backend.pid" >/dev/null 2>&1 || true
  if [ "$STOP_DOCKER" = "1" ] && [ "${#STARTED_INFRA_SERVICES[@]}" -gt 0 ] && [ "${#COMPOSE_CMD[@]}" -gt 0 ] && [ -f "$COMPOSE_FILE" ]; then
    log "Stopping Compose services: ${STARTED_INFRA_SERVICES[*]}"
    "${COMPOSE_CMD[@]}" -f "$COMPOSE_FILE" stop "${STARTED_INFRA_SERVICES[@]}" >/dev/null 2>&1 || true
  fi
}
trap cleanup INT TERM EXIT

run_docker_mode() {
  [ -f "$COMPOSE_FILE" ] || die "Compose file not found: $COMPOSE_FILE"
  detect_compose || die "Docker Compose is unavailable. Start Docker Desktop (and enable WSL 2 integration if using WSL)."
  local args=(-f "$COMPOSE_FILE" up -d)
  [ "$DOCKER_BUILD" = "1" ] && args+=(--build)
  [ "$COMPOSE_SUPPORTS_WAIT" = "1" ] && args+=(--wait)

  log "Starting full Docker Compose dev stack ($COMPOSE_FILE)"
  "${COMPOSE_CMD[@]}" "${args[@]}"
  if http_probe "http://127.0.0.1:5173/api/healthz"; then
    log "API healthz OK via Nginx (http://127.0.0.1:5173/api/healthz)"
  else
    log "Stack started; check health with: curl -fsS http://127.0.0.1:5173/api/healthz"
  fi
  "${COMPOSE_CMD[@]}" -f "$COMPOSE_FILE" ps
  cat <<'EOF'

[start.sh] Docker stack ready:
  Frontend (GikGok):  http://127.0.0.1:5173
  API (direct):       http://127.0.0.1:8080/healthz
  RabbitMQ UI:        http://127.0.0.1:15672
  Stop stack:         ./start.sh stop
EOF
}

run_stop_mode() {
  [ -f "$COMPOSE_FILE" ] || die "Compose file not found: $COMPOSE_FILE"
  detect_compose || die "Docker Compose is unavailable."
  if [ "$STOP_DOWN" = "1" ]; then
    log "Running docker compose down ($COMPOSE_FILE)"
    "${COMPOSE_CMD[@]}" -f "$COMPOSE_FILE" down
  else
    log "Stopping docker compose services ($COMPOSE_FILE)"
    "${COMPOSE_CMD[@]}" -f "$COMPOSE_FILE" stop
  fi
}

start_infra_compose() {
  local services=()
  [ "$START_MYSQL" = "1" ] && services+=(mysql)
  [ "$START_REDIS" = "1" ] && services+=(redis)
  [ "$START_RABBITMQ" = "1" ] && services+=(rabbitmq)
  [ "${#services[@]}" -gt 0 ] || return 0

  [ -f "$COMPOSE_FILE" ] || die "Compose file not found: $COMPOSE_FILE (set START_INFRA=0 for local middleware)"
  detect_compose || die "Docker Compose is unavailable. Start Docker (or enable WSL 2 integration), or set START_INFRA=0."

  log "Starting Compose middleware: ${services[*]} ($COMPOSE_FILE)"
  if [ "$COMPOSE_SUPPORTS_WAIT" = "1" ]; then
    "${COMPOSE_CMD[@]}" -f "$COMPOSE_FILE" up -d --wait "${services[@]}"
  else
    "${COMPOSE_CMD[@]}" -f "$COMPOSE_FILE" up -d "${services[@]}"
    log "docker-compose v1 detected (no --wait); sleeping 5s for middleware initialization"
    sleep 5
  fi
  STARTED_INFRA_SERVICES=("${services[@]}")
  log "Middleware ready: ${services[*]}"
}

wait_for_api() {
  local url="http://127.0.0.1:${API_PORT}/healthz" probe_rc=0 i=0
  log "Waiting for API readiness ($url) so AutoMigrate finishes before Worker starts..."
  while [ "$i" -lt "$API_READY_TIMEOUT" ]; do
    pid_alive "$BACKEND_PID" || die "Backend API exited unexpectedly during startup."
    set +e; http_probe "$url"; probe_rc=$?; set -e
    [ "$probe_rc" -eq 0 ] && { log "API ready at $url"; return 0; }
    [ "$probe_rc" -eq 127 ] && { log "Neither curl nor wget found; waiting 3s"; sleep 3; return 0; }
    sleep 1
    i=$((i + 1))
  done
  die "Timed out after ${API_READY_TIMEOUT}s waiting for API at $url"
}

start_backend() {
  mkdir -p "$RUN_DIR/bin"
  log "Building Go API (CONFIG_PATH=$CONFIG_PATH, port=$API_PORT)"
  (cd "$BACKEND_DIR" && go build -o "$RUN_DIR/bin/api" ./cmd)
  log "Starting Go API"
  (cd "$BACKEND_DIR" && exec "$RUN_DIR/bin/api") &
  BACKEND_PID=$!
  echo "$BACKEND_PID" >"$RUN_DIR/backend.pid"
  log "Backend PID: $BACKEND_PID"
  wait_for_api
}

start_worker() {
  mkdir -p "$RUN_DIR/bin"
  log "Building Go Worker (CONFIG_PATH=$CONFIG_PATH)"
  (cd "$BACKEND_DIR" && go build -o "$RUN_DIR/bin/worker" ./cmd/worker)
  log "Starting Go Worker"
  (cd "$BACKEND_DIR" && exec "$RUN_DIR/bin/worker") &
  WORKER_PID=$!
  echo "$WORKER_PID" >"$RUN_DIR/worker.pid"
  log "Worker PID: $WORKER_PID"
}

start_frontend() {
  if [ "$FRONTEND_INSTALL" = "1" ] || { [ "$FRONTEND_INSTALL" = "auto" ] && [ ! -d "$FRONTEND_DIR/node_modules" ]; }; then
    log "Installing frontend dependencies"
    if [ -f "$FRONTEND_DIR/package-lock.json" ]; then
      (cd "$FRONTEND_DIR" && npm ci)
    else
      (cd "$FRONTEND_DIR" && npm install)
    fi
  fi

  local target="${API_PROXY_TARGET:-http://127.0.0.1:${API_PORT}}"
  if [ -n "$FRONTEND_SCRIPT" ]; then
    log "Starting frontend via npm run $FRONTEND_SCRIPT"
    (cd "$FRONTEND_DIR" && exec npm run "$FRONTEND_SCRIPT") &
  else
    case "$FRONTEND_MODE" in
      live)
        log "Starting React frontend (mode=test, port=$FRONTEND_PORT, API_PROXY_TARGET=$target)"
        (cd "$FRONTEND_DIR" && API_PROXY_TARGET="$target" exec npm exec vite -- --mode test --port "$FRONTEND_PORT" --strictPort) &
        ;;
      demo)
        log "Starting React frontend in standalone demo mode (port=$FRONTEND_PORT)"
        (cd "$FRONTEND_DIR" && exec npm run dev -- --port "$FRONTEND_PORT") &
        ;;
      oss)
        log "Starting React frontend in OSS mode (port=5174, API_PROXY_TARGET=$target)"
        (cd "$FRONTEND_DIR" && API_PROXY_TARGET="$target" exec npm run dev:oss) &
        ;;
      *) die "Unsupported FRONTEND_MODE: $FRONTEND_MODE (expected live, demo, or oss)" ;;
    esac
  fi

  FRONTEND_PID=$!
  echo "$FRONTEND_PID" >"$RUN_DIR/frontend.pid"
  log "Frontend PID: $FRONTEND_PID"
}

[ "$MODE" = "docker" ] && { run_docker_mode; exit 0; }
[ "$MODE" = "stop" ] && { run_stop_mode; exit 0; }

if [ "$START_BACKEND" = "1" ] || [ "$START_WORKER" = "1" ]; then
  require_dir backend "$BACKEND_DIR"
  mkdir -p "$RUN_DIR"
  require_cmd go
fi
if [ "$START_FRONTEND" = "1" ]; then
  require_dir frontend "$FRONTEND_DIR"
  mkdir -p "$RUN_DIR"
  require_cmd npm
fi

USES_COMPOSE_INFRA=0
if [ "$START_MYSQL" = "1" ] || [ "$START_REDIS" = "1" ] || [ "$START_RABBITMQ" = "1" ]; then
  if [ "$MODE" = "infra" ] || [ "$START_BACKEND" = "1" ] || [ "$START_WORKER" = "1" ]; then
    USES_COMPOSE_INFRA=1
  fi
fi

if [ -z "${CONFIG_PATH:-}" ]; then
  [ "$USES_COMPOSE_INFRA" = "1" ] && CONFIG_PATH="configs/config.compose-local.yaml" || CONFIG_PATH="configs/config.yaml"
fi
export CONFIG_PATH
export SERVER_PORT="$API_PORT"

[ "$USES_COMPOSE_INFRA" = "1" ] && start_infra_compose
if [ "$MODE" = "infra" ]; then
  cat <<'EOF'

[start.sh] Middleware ready:
  MySQL:       127.0.0.1:3307
  Redis:       127.0.0.1:6379
  RabbitMQ:    127.0.0.1:5672 (UI: http://127.0.0.1:15672)
  Next step:   ./start.sh
EOF
  exit 0
fi

[ "$START_BACKEND" = "1" ] && start_backend
[ "$START_WORKER" = "1" ] && start_worker
[ "$START_FRONTEND" = "1" ] && start_frontend

if [ "$START_BACKEND" = "1" ] || [ "$START_WORKER" = "1" ] || [ "$START_FRONTEND" = "1" ]; then
  printf '\n[start.sh] Services running:\n'
  if [ "$START_FRONTEND" = "1" ]; then
    if [ "$FRONTEND_MODE" = "oss" ] && [ -z "$FRONTEND_SCRIPT" ]; then
      printf '  Frontend (OSS):     http://127.0.0.1:5174\n'
    else
      printf '  Frontend (GikGok):  http://127.0.0.1:%s (%s)\n' "$FRONTEND_PORT" "${FRONTEND_SCRIPT:-$FRONTEND_MODE}"
    fi
  fi
  [ "$START_BACKEND" = "1" ] && printf '  Go API:             http://127.0.0.1:%s/healthz\n' "$API_PORT"
  [ "$USES_COMPOSE_INFRA" = "1" ] && [ "$START_RABBITMQ" = "1" ] && printf '  RabbitMQ UI:        http://127.0.0.1:15672\n'
  printf '\n'
  log "Press Ctrl+C to stop."
  wait || true
else
  log "Nothing to start. Run './start.sh --help' for modes and options."
fi

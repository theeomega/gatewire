#!/usr/bin/env bash
set -euo pipefail

#  Gatewire - full stack launcher
#  Starts: dashboard (port 3000) + tunnel server (80/443/4443)
#  Ctrl+C stops everything cleanly

TOKENS="${TOKENS:-}"
DOMAIN="${DOMAIN:-127.0.0.1.nip.io}"
DB_PATH="${DB_PATH:-gatewire.db}"
DASHBOARD_PORT="${DASHBOARD_PORT:-3000}"
CONTROL_PORT="${CONTROL_PORT:-4443}"
DATA_PORT="${DATA_PORT:-4444}"
HTTP_PORT="${HTTP_PORT:-8080}"
HTTPS_PORT="${HTTPS_PORT:-8443}"
TCP_MIN="${TCP_MIN:-20000}"
TCP_MAX="${TCP_MAX:-20100}"
MGMT_PORT="${MGMT_PORT:-4445}"
API_KEY="${API_KEY:-}"

# go to repo root
SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
ROOT_DIR="$(cd "$SCRIPT_DIR/.." && pwd)"
cd "$ROOT_DIR"

RED='\033[0;31m'; GREEN='\033[0;32m'; YELLOW='\033[1;33m'
CYAN='\033[0;36m'; BOLD='\033[1m'; RESET='\033[0m'

info()    { echo -e "${CYAN}[INFO]${RESET} $*"; }
success() { echo -e "${GREEN}[OK]${RESET} $*"; }
fatal()   { echo -e "${RED}[ERROR]${RESET} $*"; exit 1; }

generate_secret() {
  if command -v openssl >/dev/null 2>&1; then
    openssl rand -hex 32
  else
    printf '%s-%s\n' "$(date +%s)" "$$"
  fi
}

if [ -z "$TOKENS" ]; then
  TOKENS="dev-$(generate_secret)"
fi

if [ -z "$API_KEY" ]; then
  API_KEY="$(generate_secret)"
fi

PIDS=()

cleanup() {
  echo ""
  echo -e "${BOLD}Stopping Gatewire${RESET}"
  for pid in "${PIDS[@]:-}"; do
    if kill -0 "$pid" 2>/dev/null; then
      kill "$pid" 2>/dev/null
    fi
  done
  sleep 0.6
  for pid in "${PIDS[@]:-}"; do
    kill -9 "$pid" 2>/dev/null || true
  done
  success "All services stopped."
  exit 0
}
trap cleanup SIGINT SIGTERM

echo ""
echo -e "${BOLD}Gatewire development stack${RESET}"
echo ""

echo -e "${BOLD}[0/3] Free ports${RESET}"

_free_port() {
  local port="$1"
  local pids
  pids=$(lsof -ti tcp:"$port" 2>/dev/null || true)
  if [ -n "$pids" ]; then
    echo -e "${YELLOW}[WARN]${RESET} Port $port in use (pid $pids); stopping process"
    # shellcheck disable=SC2086
    kill -9 $pids 2>/dev/null || true
    sleep 0.3
  fi
}

# Kill by binary name first (fastest), then by port as fallback
pkill -9 -x gatewire-server 2>/dev/null || true
pkill -9 -x dashboard       2>/dev/null || true
sleep 0.3

_free_port "${DASHBOARD_PORT}"
_free_port "${CONTROL_PORT}"
_free_port "${DATA_PORT}"
_free_port "${HTTP_PORT}"
_free_port "${MGMT_PORT}"
success "Ports clear"
echo ""
echo -e "${BOLD}[1/3] Build${RESET}"

export CGO_ENABLED=1

info "Building client"
go build -o bin/gatewire ./cmd/gatewire || fatal "Failed to build client"
cp bin/gatewire bin/gwire
success "bin/gatewire, bin/gwire"

info "Building tunnel server"
go build -o bin/gatewire-server ./cmd/server || fatal "Failed to build server"
success "bin/gatewire-server"

info "Building dashboard"
go build -o bin/dashboard ./cmd/dashboard || fatal "Failed to build dashboard"
success "bin/dashboard"

echo ""

echo -e "${BOLD}[2/3] Start services${RESET}"

info "Starting dashboard on :${DASHBOARD_PORT}"
./bin/dashboard \
  --addr            ":${DASHBOARD_PORT}" \
  --db              "${DB_PATH}" \
  --api-key         "${API_KEY}" \
  --tunnel-mgmt-url "http://localhost:${MGMT_PORT}" \
  > /tmp/gw-dashboard.log 2>&1 &
PIDS+=($!)
sleep 1

if ! kill -0 "${PIDS[-1]}" 2>/dev/null; then
  echo -e "${RED}[ERROR]${RESET} Dashboard failed to start. Logs:"
  tail -20 /tmp/gw-dashboard.log
  exit 1
fi
success "Dashboard: http://localhost:${DASHBOARD_PORT}"

info "Starting tunnel server"
./bin/gatewire-server \
  --control       ":${CONTROL_PORT}"                     \
  --data          ":${DATA_PORT}"                        \
  --http          ":${HTTP_PORT}"                        \
  --https         ":${HTTPS_PORT}"                       \
  --domain        "${DOMAIN}"                            \
  --tokens        "${TOKENS}"                            \
  --dashboard-url "http://localhost:${DASHBOARD_PORT}"   \
  --api-key       "${API_KEY}"                           \
  --management    ":${MGMT_PORT}"                        \
  --tcp-min       "${TCP_MIN}"                           \
  --tcp-max       "${TCP_MAX}"                           \
  > /tmp/gw-server.log 2>&1 &
PIDS+=($!)
sleep 1

if ! kill -0 "${PIDS[-1]}" 2>/dev/null; then
  echo -e "${RED}[ERROR]${RESET} Tunnel server failed to start. Logs:"
  tail -20 /tmp/gw-server.log
  exit 1
fi
success "Tunnel server: control :${CONTROL_PORT}, http :${HTTP_PORT}"

echo ""

echo -e "${BOLD}[3/3] Services running${RESET}"
echo ""
echo -e "Dashboard: ${CYAN}http://localhost:${DASHBOARD_PORT}${RESET}"
echo -e "Tunnels:   ${CYAN}http://*.${DOMAIN}${RESET}"
echo -e "Token:     ${CYAN}${TOKENS}${RESET}"
echo ""
echo -e "Connect:   ${BOLD}./bin/gwire http 3000 --server localhost:${CONTROL_PORT} --token ${TOKENS%%,*}${RESET}"
echo ""
echo -e "Logs:      /tmp/gw-dashboard.log | /tmp/gw-server.log"
echo ""
echo -e "${YELLOW}Press Ctrl+C to stop all services${RESET}"

# Streams request/event logs from both services in real time.
# Color scheme:
#   [dash] cyan   - dashboard HTTP requests
#   [serv] magenta - tunnel server events
#   2xx green  |  3xx/4xx yellow  |  5xx red
#   tunnel open/connect green  |  close/error red

BLUE='\033[0;34m'; MAGENTA='\033[0;35m'

colorize_server() {
  awk '
    BEGIN { GREEN="\033[0;32m"; YELLOW="\033[1;33m"; RED="\033[0;31m"
            MAGENTA="\033[0;35m"; RESET="\033[0m" }
    {
      line = $0
      color = RESET
      if (line ~ /(GET|POST|PUT|DELETE|PATCH|HEAD|OPTIONS) /) {
        if      (line ~ / [23][0-9][0-9] /) color = GREEN
        else if (line ~ / [45][0-9][0-9] /) color = YELLOW
        if      (line ~ / 5[0-9][0-9] /)   color = RED
      } else if (line ~ /tunnel.*(open|connect|register|new)/  ) { color = GREEN   }
        else if (line ~ /tunnel.*(close|disconnect)/            ) { color = YELLOW  }
        else if (line ~ /error|ERROR|failed|FAILED|panic/       ) { color = RED     }
      print MAGENTA "[serv] " RESET color line RESET
    }
  '
}

colorize_dash() {
  awk '
    BEGIN { GREEN="\033[0;32m"; YELLOW="\033[1;33m"; RED="\033[0;31m"
            CYAN="\033[0;36m"; RESET="\033[0m" }
    {
      line = $0
      color = RESET
      if      (line ~ / [23][0-9][0-9] /) color = GREEN
      else if (line ~ / [45][0-9][0-9] /) color = YELLOW
      if      (line ~ / 5[0-9][0-9] /)   color = RED
      print CYAN "[dash] " RESET color line RESET
    }
  '
}

echo ""
echo -e "${BOLD}Live log${RESET}"
echo ""

# Tail both log files in parallel; both are killed via the cleanup trap above
tail -n 0 -f /tmp/gw-server.log    | colorize_server &
PIDS+=($!)
tail -n 0 -f /tmp/gw-dashboard.log | colorize_dash &
PIDS+=($!)

wait

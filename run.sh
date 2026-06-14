#!/usr/bin/env bash
set -euo pipefail

#  Gatewire - local dev launcher
#  Usage:  ./run.sh [--tokens "tok1,tok2"] [--domain localhost]

TOKENS="${TOKENS:-}"
DOMAIN="${DOMAIN:-localhost}"
DB_PATH="${DB_PATH:-gatewire.db}"
DASHBOARD_PORT="${DASHBOARD_PORT:-3000}"
CONTROL_PORT="${CONTROL_PORT:-4443}"
DATA_PORT="${DATA_PORT:-4444}"
HTTP_PORT="${HTTP_PORT:-8080}"
HTTPS_PORT="${HTTPS_PORT:-8443}"

# Parse CLI flags
while [[ $# -gt 0 ]]; do
  case "$1" in
    --tokens)  TOKENS="$2";         shift 2 ;;
    --domain)  DOMAIN="$2";         shift 2 ;;
    --db)      DB_PATH="$2";        shift 2 ;;
    *) echo "Unknown flag: $1"; exit 1 ;;
  esac
done

RED='\033[0;31m'; GREEN='\033[0;32m'; YELLOW='\033[1;33m'
CYAN='\033[0;36m'; BOLD='\033[1m'; RESET='\033[0m'

info()    { echo -e "${CYAN}[INFO]${RESET} $*"; }
success() { echo -e "${GREEN}[OK]${RESET} $*"; }
warn()    { echo -e "${YELLOW}[WARN]${RESET} $*"; }
fatal()   { echo -e "${RED}[ERROR]${RESET} $*"; exit 1; }

if [ -z "$TOKENS" ]; then
  if command -v openssl >/dev/null 2>&1; then
    TOKENS="dev-$(openssl rand -hex 24)"
  else
    TOKENS="dev-$(date +%s)-$$"
    warn "openssl not found; generated a weak local-only token"
  fi
fi

# Track child PIDs for cleanup
PIDS=()

cleanup() {
  echo ""
  echo -e "${BOLD}Stopping Gatewire${RESET}"
  for pid in "${PIDS[@]}"; do
    if kill -0 "$pid" 2>/dev/null; then
      kill "$pid" 2>/dev/null && info "Stopped process $pid"
    fi
  done
  # Wait briefly for graceful shutdown
  sleep 0.5
  # Force-kill any stragglers
  for pid in "${PIDS[@]}"; do
    kill -9 "$pid" 2>/dev/null || true
  done
  success "All services stopped."
  exit 0
}

trap cleanup SIGINT SIGTERM

echo ""
echo -e "${BOLD}Gatewire local development${RESET}"
echo ""

echo -e "${BOLD}[1/3] Build${RESET}"

info "Building tunnel client"
go build -o bin/gatewire ./cmd/gatewire \
  || fatal "Failed to build gateway client"
cp bin/gatewire bin/gwire
success "Client binaries: bin/gatewire, bin/gwire"

info "Building tunnel server"
go build -o bin/gatewire-server ./cmd/server \
  || fatal "Failed to build tunnel server"
success "Server binary: bin/gatewire-server"

info "Building dashboard"
go build -o bin/dashboard ./cmd/dashboard \
  || fatal "Failed to build dashboard"
success "Dashboard binary: bin/dashboard"

echo ""

echo -e "${BOLD}[2/3] Start services${RESET}"

info "Starting dashboard on :${DASHBOARD_PORT}"
./bin/dashboard \
  --addr ":${DASHBOARD_PORT}" \
  --db   "${DB_PATH}" \
  > /tmp/gatewire-dashboard.log 2>&1 &
PIDS+=($!)
sleep 0.8   # give it a moment to bind

if ! kill -0 "${PIDS[-1]}" 2>/dev/null; then
  fatal "Dashboard failed to start. Check /tmp/gatewire-dashboard.log"
fi
success "Dashboard: http://localhost:${DASHBOARD_PORT}"

info "Starting tunnel server"
./bin/gatewire-server \
  --control   ":${CONTROL_PORT}" \
  --data      ":${DATA_PORT}"    \
  --http      ":${HTTP_PORT}"    \
  --https     ":${HTTPS_PORT}"   \
  --domain    "${DOMAIN}"        \
  --tokens    "${TOKENS}"        \
  --dashboard-url "http://localhost:${DASHBOARD_PORT}" \
  --tcp-min   20000              \
  --tcp-max   40000              \
  > /tmp/gatewire-server.log 2>&1 &
PIDS+=($!)
sleep 0.8

if ! kill -0 "${PIDS[-1]}" 2>/dev/null; then
  fatal "Tunnel server failed to start. Check /tmp/gatewire-server.log"
fi
success "Tunnel server: control :${CONTROL_PORT}, http :${HTTP_PORT}"

echo ""

echo -e "${BOLD}[3/3] Services running${RESET}"
echo ""
echo -e "Dashboard: ${CYAN}http://localhost:${DASHBOARD_PORT}${RESET}"
echo -e "Tunnels:   ${CYAN}http://*.${DOMAIN}:${HTTP_PORT}${RESET}"
echo -e "Token:     ${CYAN}${TOKENS}${RESET}"
echo ""
echo -e "Connect:   ${BOLD}./bin/gwire http 3000 --server localhost:${CONTROL_PORT} --token ${TOKENS%%,*}${RESET}"
echo ""
echo -e "${YELLOW}Press Ctrl+C to stop all services${RESET}"
echo "Logs: /tmp/gatewire-dashboard.log | /tmp/gatewire-server.log"
echo ""

wait

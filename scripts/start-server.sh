#!/bin/bash

# ============================================================
# Gatewire Server Deployment Script
# Run this on your VPS to start the tunnel server and dashboard
# ============================================================

set -e

# Get the directory where this script is located
SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
PROJECT_DIR="$(dirname "$SCRIPT_DIR")"

# Detect OS and Architecture
detect_platform() {
    case "$(uname -s)" in
        Linux*)     OS=linux;;
        Darwin*)    OS=darwin;;
        CYGWIN*|MINGW*|MSYS*) OS=windows;;
        *)          OS=linux;;  # Default to linux
    esac

    case "$(uname -m)" in
        x86_64|amd64)   ARCH=amd64;;
        aarch64|arm64)  ARCH=arm64;;
        armv7l)         ARCH=arm;;
        i386|i686)      ARCH=386;;
        *)              ARCH=amd64;;  # Default to amd64
    esac
}

detect_platform

# Configuration
DOMAIN="${DOMAIN:-tunnel.example.com}" # Your tunnel domain
DASHBOARD_PORT="3000"                # Dashboard web UI port
CONTROL_PORT="4443"                  # Control connection port
DATA_PORT="4444"                     # Data connection port
HTTP_PORT="80"                       # HTTP tunnel port
MGMT_ADDR="${MGMT_ADDR:-127.0.0.1:4445}" # Internal management API
TCP_PORT_MIN="20000"                 # TCP tunnel port range start
TCP_PORT_MAX="40000"                 # TCP tunnel port range end

if command -v openssl >/dev/null 2>&1; then
    API_KEY="${API_KEY:-$(openssl rand -hex 32)}"
else
    API_KEY="${API_KEY:-$(date +%s)-$$}"
    echo "[WARN] openssl not found; generated a weak local-only API key"
fi

# Auto-detect directories
BIN_DIR="$PROJECT_DIR/bin"           # Binary directory
DATA_DIR="$PROJECT_DIR/data"         # Data directory for database

# File extension for binaries
EXT=""
if [ "$OS" = "windows" ]; then
    EXT=".exe"
fi

# Colors
RED='\033[0;31m'
GREEN='\033[0;32m'
YELLOW='\033[1;33m'
NC='\033[0m' # No Color

echo -e "${GREEN}"
echo "============================================"
echo "       Gatewire server deployment"
echo "============================================"
echo -e "${NC}"
echo "Platform: $OS/$ARCH"
echo ""

# Check if running as root (needed for port 80)
if [ "$EUID" -ne 0 ]; then
    echo -e "${YELLOW}[WARN]${NC} Not running as root. Port 80 may not work."
    echo "Run with: sudo $0"
    echo ""
fi

# Create directories
echo "[1/5] Create directories"
mkdir -p "$DATA_DIR"
mkdir -p "$BIN_DIR"
echo -e "${GREEN}[OK]${NC} Directories created"

# Check if binaries exist
echo ""
echo "[2/5] Check binaries"

# Try different binary names in order of preference
find_binary() {
    local name=$1
    local candidates=(
        "$BIN_DIR/${name}${EXT}"
        "$BIN_DIR/${name}-${OS}-${ARCH}${EXT}"
        "$BIN_DIR/${name}-linux-amd64"
        "$BIN_DIR/${name}-linux-arm64"
    )
    
    for bin in "${candidates[@]}"; do
        if [ -f "$bin" ]; then
            echo "$bin"
            return 0
        fi
    done
    return 1
}

DASHBOARD_BIN=$(find_binary "dashboard") || DASHBOARD_BIN=""
SERVER_BIN=$(find_binary "gatewire-server") || SERVER_BIN=""

if [ -z "$DASHBOARD_BIN" ] || [ -z "$SERVER_BIN" ]; then
    echo -e "${RED}[ERROR]${NC} Binaries not found in $BIN_DIR"
    echo ""
    echo "Expected binaries for $OS/$ARCH:"
    echo "  $BIN_DIR/dashboard${EXT} or $BIN_DIR/dashboard-${OS}-${ARCH}${EXT}"
    echo "  $BIN_DIR/gatewire-server${EXT} or $BIN_DIR/gatewire-server-${OS}-${ARCH}${EXT}"
    echo ""
    echo "Run ./scripts/build.sh first"
    exit 1
fi
echo -e "${GREEN}[OK]${NC} Binaries found"
echo "    Dashboard: $DASHBOARD_BIN"
echo "    Server:    $SERVER_BIN"

# Stop existing services
echo ""
echo "[3/5] Stop existing services"
pkill -f "gatewire-server" 2>/dev/null || true
pkill -f "dashboard.*--addr" 2>/dev/null || true
sleep 2
echo -e "${GREEN}[OK]${NC} Existing services stopped"

# Start Dashboard
echo ""
echo "[4/5] Start dashboard"
cd "$PROJECT_DIR"
nohup "$DASHBOARD_BIN" \
    --addr ":$DASHBOARD_PORT" \
    --db "$DATA_DIR/gatewire.db" \
    --api-key "$API_KEY" \
    --tunnel-mgmt-url "http://$MGMT_ADDR" \
    > "$DATA_DIR/dashboard.log" 2>&1 &
DASHBOARD_PID=$!
echo -e "${GREEN}[OK]${NC} Dashboard started (PID: $DASHBOARD_PID)"
sleep 2

# Check if dashboard is running
if ! kill -0 $DASHBOARD_PID 2>/dev/null; then
    echo -e "${RED}[ERROR]${NC} Dashboard failed to start. Check logs:"
    echo "  tail -f \"$DATA_DIR/dashboard.log\""
    exit 1
fi

# Start Tunnel Server
echo ""
echo "[5/5] Start tunnel server"
nohup "$SERVER_BIN" \
    --control ":$CONTROL_PORT" \
    --data ":$DATA_PORT" \
    --http ":$HTTP_PORT" \
    --domain "$DOMAIN" \
    --dashboard-url "http://localhost:$DASHBOARD_PORT" \
    --api-key "$API_KEY" \
    --management "$MGMT_ADDR" \
    --tcp-min "$TCP_PORT_MIN" \
    --tcp-max "$TCP_PORT_MAX" \
    > "$DATA_DIR/server.log" 2>&1 &
SERVER_PID=$!
echo -e "${GREEN}[OK]${NC} Tunnel Server started (PID: $SERVER_PID)"
sleep 2

# Check if server is running
if ! kill -0 $SERVER_PID 2>/dev/null; then
    echo -e "${RED}[ERROR]${NC} Server failed to start. Check logs:"
    echo "  tail -f \"$DATA_DIR/server.log\""
    exit 1
fi

# Save PIDs
echo "$DASHBOARD_PID" > "$DATA_DIR/dashboard.pid"
echo "$SERVER_PID" > "$DATA_DIR/server.pid"

echo ""
echo -e "${GREEN}============================================"
echo "       Gatewire server is running"
echo "============================================${NC}"
echo ""
echo "  Dashboard:     http://$DOMAIN:$DASHBOARD_PORT"
echo "  Control Port:  $CONTROL_PORT"
echo "  Data Port:     $DATA_PORT"
echo "  HTTP Port:     $HTTP_PORT"
echo "  TCP Ports:     $TCP_PORT_MIN-$TCP_PORT_MAX"
echo "  Domain:        $DOMAIN"
echo ""
echo "Logs:"
echo "  Dashboard: tail -f \"$DATA_DIR/dashboard.log\""
echo "  Server:    tail -f \"$DATA_DIR/server.log\""
echo ""
echo "To stop:"
echo "  pkill -f gatewire-server"
echo "  pkill -f dashboard"
echo ""
echo -e "${YELLOW}[WARN]${NC} Make sure these ports are open in your firewall:"
echo "  - $DASHBOARD_PORT (Dashboard)"
echo "  - $CONTROL_PORT (Control)"
echo "  - $DATA_PORT (Data)"
echo "  - $HTTP_PORT (HTTP)"
echo "  - $TCP_PORT_MIN-$TCP_PORT_MAX (TCP tunnels)"

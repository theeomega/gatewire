#!/bin/bash

# ============================================================
# Gatewire - Stop Server Script
# Run this to stop all Gatewire services
# ============================================================

# Get the directory where this script is located
SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
PROJECT_DIR="$(dirname "$SCRIPT_DIR")"
DATA_DIR="$PROJECT_DIR/data"

# Colors
RED='\033[0;31m'
GREEN='\033[0;32m'
YELLOW='\033[1;33m'
CYAN='\033[0;36m'
NC='\033[0m'

# Detect OS
detect_platform() {
    case "$(uname -s)" in
        Linux*)     OS=linux;;
        Darwin*)    OS=darwin;;
        CYGWIN*|MINGW*|MSYS*) OS=windows;;
        *)          OS=linux;;
    esac
}

detect_platform

echo -e "${CYAN}[INFO]${NC} Stopping Gatewire services"
echo ""

# Stop server
if [ "$OS" = "windows" ]; then
    # Windows: use taskkill
    if taskkill //F //IM "gatewire-server.exe" 2>/dev/null; then
        echo -e "${GREEN}[OK]${NC} Tunnel server stopped"
    else
        echo -e "${YELLOW}[WARN]${NC} Tunnel server was not running"
    fi

    if taskkill //F //IM "dashboard.exe" 2>/dev/null; then
        echo -e "${GREEN}[OK]${NC} Dashboard stopped"
    else
        echo -e "${YELLOW}[WARN]${NC} Dashboard was not running"
    fi
else
    # Linux/macOS: use pkill
    if pkill -f "gatewire-server"; then
        echo -e "${GREEN}[OK]${NC} Tunnel server stopped"
    else
        echo -e "${YELLOW}[WARN]${NC} Tunnel server was not running"
    fi

    if pkill -f "dashboard.*--addr"; then
        echo -e "${GREEN}[OK]${NC} Dashboard stopped"
    else
        echo -e "${YELLOW}[WARN]${NC} Dashboard was not running"
    fi
fi

# Remove PID files
rm -f "$DATA_DIR/dashboard.pid" "$DATA_DIR/server.pid" 2>/dev/null

echo ""
echo -e "${GREEN}All services stopped.${NC}"

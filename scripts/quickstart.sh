#!/bin/bash
# Quick Start Script for gatewire

set -e

# Colors
GREEN='\033[0;32m'
YELLOW='\033[1;33m'
CYAN='\033[0;36m'
RED='\033[0;31m'
NC='\033[0m'

echo -e "${CYAN}"
echo "=========================================="
echo "  Gatewire quick start"
echo "=========================================="
echo -e "${NC}"

# Detect OS and Architecture
detect_platform() {
    case "$(uname -s)" in
        Linux*)     OS=linux;;
        Darwin*)    OS=darwin;;
        CYGWIN*|MINGW*|MSYS*) OS=windows;;
        *)          OS=unknown;;
    esac

    case "$(uname -m)" in
        x86_64|amd64)   ARCH=amd64;;
        aarch64|arm64)  ARCH=arm64;;
        armv7l)         ARCH=arm;;
        i386|i686)      ARCH=386;;
        *)              ARCH=unknown;;
    esac
}

detect_platform
echo "Platform: $OS/$ARCH"
echo ""

# Check if Go is installed
if ! command -v go &> /dev/null; then
    echo -e "${RED}[ERROR] Go is not installed. Please install Go 1.21+ first:${NC}"
    echo "   https://go.dev/doc/install"
    exit 1
fi

echo -e "${GREEN}[OK]${NC} Go is installed: $(go version)"
echo ""

# Get script directory and project root
SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
PROJECT_ROOT="$(dirname "$SCRIPT_DIR")"
cd "$PROJECT_ROOT"

echo "Project directory: $PROJECT_ROOT"
echo ""

# Download dependencies
echo "[INFO] Downloading dependencies"
go mod tidy
echo -e "${GREEN}[OK]${NC} Dependencies downloaded"
echo ""

# Build binaries using build.sh
echo "[INFO] Building binaries"
if [ -f "./scripts/build.sh" ]; then
    bash ./scripts/build.sh
else
    mkdir -p bin
    go build -o bin/gatewire ./cmd/gatewire
    go build -o bin/gatewire-server ./cmd/server
    go build -o bin/dashboard ./cmd/dashboard
    chmod +x bin/* 2>/dev/null || true
fi
echo -e "${GREEN}[OK]${NC} Binaries built"
echo ""

if command -v openssl >/dev/null 2>&1; then
    TOKEN="dev-$(openssl rand -hex 24)"
else
    TOKEN="dev-$(date +%s)-$$"
    echo -e "${YELLOW}[WARN]${NC} openssl not found; generated a weak local-only token"
fi

echo -e "${CYAN}=========================================="
echo "  Setup complete"
echo "==========================================${NC}"
echo ""
echo "1. Start the server (in terminal 1):"
echo "   ./bin/gatewire-server --tokens \"$TOKEN\""
echo ""
echo "2. Create a tunnel (in terminal 2):"
echo ""
echo "   # TCP tunnel (e.g., expose SSH):"
echo "   ./bin/gatewire tcp 22 --token $TOKEN"
echo ""
echo "   # HTTP tunnel (e.g., expose local web server):"
echo "   ./bin/gatewire http 3000 --token $TOKEN"
echo ""
echo "   # HTTPS tunnel:"
echo "   ./bin/gatewire https 3000 --token $TOKEN"
echo ""
echo "=========================================="
echo ""

# Ask if user wants to start server now
read -p "Start the server now? [y/N] " -n 1 -r
echo ""
if [[ $REPLY =~ ^[Yy]$ ]]; then
    echo "Starting server with token: $TOKEN"
    echo "Press Ctrl+C to stop"
    echo ""
    ./bin/gatewire-server --tokens "$TOKEN"
fi

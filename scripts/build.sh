#!/bin/bash

# ============================================================
# GateWire - Build Script
# Builds binaries for current OS/architecture only
# ============================================================

set -e

# Colors
GREEN='\033[0;32m'
CYAN='\033[0;36m'
YELLOW='\033[1;33m'
NC='\033[0m'

# Detect OS
case "$(uname -s)" in
    Linux*)     OS=linux;;
    Darwin*)    OS=darwin;;
    CYGWIN*|MINGW*|MSYS*) OS=windows;;
    *)          OS=unknown;;
esac

# Detect Architecture
case "$(uname -m)" in
    x86_64|amd64)   ARCH=amd64;;
    aarch64|arm64)  ARCH=arm64;;
    armv7l)         ARCH=arm;;
    i386|i686)      ARCH=386;;
    *)              ARCH=unknown;;
esac

echo -e "${CYAN}"
echo "============================================"
echo "       Gatewire build"
echo "============================================"
echo -e "${NC}"
echo -e "Detected: ${YELLOW}${OS}/${ARCH}${NC}"
echo ""

# Validate detection
if [ "$OS" = "unknown" ] || [ "$ARCH" = "unknown" ]; then
    echo -e "${YELLOW}Warning: Could not detect OS or architecture${NC}"
    echo "OS detected as: $(uname -s)"
    echo "Arch detected as: $(uname -m)"
    echo ""
    echo "Using Go defaults"
    OS=""
    ARCH=""
fi

# Create bin directory
mkdir -p bin

# Set file extension for Windows
EXT=""
if [ "$OS" = "windows" ]; then
    EXT=".exe"
fi

# Build binaries
echo "[INFO] Building binaries"

if [ -n "$OS" ] && [ -n "$ARCH" ]; then
    GOOS=$OS GOARCH=$ARCH go build -o "bin/dashboard${EXT}" ./cmd/dashboard
    GOOS=$OS GOARCH=$ARCH go build -o "bin/gatewire-server${EXT}" ./cmd/server
    GOOS=$OS GOARCH=$ARCH go build -o "bin/gatewire${EXT}" ./cmd/gatewire
    cp "bin/gatewire${EXT}" "bin/gwire${EXT}"
else
    go build -o "bin/dashboard${EXT}" ./cmd/dashboard
    go build -o "bin/gatewire-server${EXT}" ./cmd/server
    go build -o "bin/gatewire${EXT}" ./cmd/gatewire
    cp "bin/gatewire${EXT}" "bin/gwire${EXT}"
fi

echo -e "${GREEN}[OK]${NC} dashboard${EXT}"
echo -e "${GREEN}[OK]${NC} gatewire-server${EXT}"
echo -e "${GREEN}[OK]${NC} gatewire${EXT}"
echo -e "${GREEN}[OK]${NC} gwire${EXT} (alias)"

echo ""
echo -e "${GREEN}============================================"
echo "       Build complete"
echo "============================================${NC}"
echo ""
echo "Binaries built for ${OS}/${ARCH}:"
echo ""
ls -lh bin/
echo ""
echo "Run the server:"
echo "  ./bin/gatewire-server --domain tunnel.example.com --dashboard-url http://localhost:3000"
echo ""
echo "Run the dashboard:"
echo "  ./bin/dashboard"
echo ""
echo "Run the client:"
echo "  ./bin/gatewire http 3000"

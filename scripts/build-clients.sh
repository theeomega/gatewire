#!/bin/bash

# ============================================================
# GateWire - Build Client Binaries for All Platforms
# Builds client binaries for download from dashboard
# ============================================================

set -e

# Colors
GREEN='\033[0;32m'
CYAN='\033[0;36m'
YELLOW='\033[1;33m'
NC='\033[0m'

echo -e "${CYAN}"
echo "============================================"
echo "   Gatewire client builds"
echo "============================================"
echo -e "${NC}"

# Create downloads directory
mkdir -p downloads

# Platform configurations
PLATFORMS=(
    "linux amd64 "
    "linux arm64 "
    "darwin amd64 "
    "darwin arm64 "
    "windows amd64 .exe"
)

echo "[INFO] Building client binaries"
echo ""

for platform in "${PLATFORMS[@]}"; do
    read -r os arch ext <<< "$platform"
    
    gatewire_output="downloads/gatewire-${os}-${arch}${ext}"
    gwire_output="downloads/gwire-${os}-${arch}${ext}"
    
    echo -n "[INFO] Building ${os}/${arch} "
    
    CGO_ENABLED=0 GOOS=$os GOARCH=$arch go build -ldflags="-s -w" -o "$gatewire_output" ./cmd/gatewire
    cp "$gatewire_output" "$gwire_output"
    
    echo -e "${GREEN}[OK]${NC} ${gatewire_output} + gwire"
done

echo ""
echo -e "${GREEN}============================================"
echo "       Client builds complete"
echo "============================================${NC}"
echo ""
echo "Binaries available in the 'downloads' directory:"
ls -lh downloads/

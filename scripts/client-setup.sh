#!/bin/bash

# ============================================================
# GateWire Client Setup Script
# Run this on your local machine to set up the tunnel client
# ============================================================

set -e

# Get the directory where this script is located
SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
PROJECT_DIR="$(dirname "$SCRIPT_DIR")"

# Configuration
SERVER_DOMAIN="${SERVER_DOMAIN:-tunnel.example.com}" # Your tunnel server domain
CONTROL_PORT="4443"                   # Control connection port
DATA_PORT="4444"                      # Data connection port
DASHBOARD_URL="http://$SERVER_DOMAIN:3000"

# Colors
RED='\033[0;31m'
GREEN='\033[0;32m'
YELLOW='\033[1;33m'
CYAN='\033[0;36m'
NC='\033[0m' # No Color

echo -e "${CYAN}"
echo "============================================"
echo "       Gatewire client setup"
echo "============================================"
echo -e "${NC}"

# Detect OS and architecture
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

# File extension for binaries
EXT=""
if [ "$OS" = "windows" ]; then
    EXT=".exe"
fi

if [ "$OS" = "unknown" ] || [ "$ARCH" = "unknown" ]; then
    echo -e "${RED}[ERROR]${NC} Unsupported platform: $(uname -s)/$(uname -m)"
    exit 1
fi

echo "Detected: $OS/$ARCH"
echo ""

# Check if gatewire binary exists - try multiple locations
GATEWIRE_BIN=""

# List of candidate paths
CANDIDATES=(
    "./gatewire${EXT}"
    "$PROJECT_DIR/bin/gatewire${EXT}"
    "$PROJECT_DIR/bin/gatewire-${OS}-${ARCH}${EXT}"
    "./bin/gatewire${EXT}"
    "./bin/gatewire-${OS}-${ARCH}${EXT}"
)

for candidate in "${CANDIDATES[@]}"; do
    if [ -f "$candidate" ]; then
        GATEWIRE_BIN="$candidate"
        break
    fi
done

if [ -z "$GATEWIRE_BIN" ]; then
    echo -e "${YELLOW}[WARN]${NC} gatewire binary not found"
    echo ""
    echo "Searched in:"
    for candidate in "${CANDIDATES[@]}"; do
        echo "  $candidate"
    done
    echo ""
    echo "Please build or download the client binary first:"
    echo ""
    echo "  Option 1: Build from source"
    echo "    cd $PROJECT_DIR"
    echo "    ./scripts/build.sh"
    echo ""
    echo "  Option 2: Download from server (if available)"
    echo "    curl -O $DASHBOARD_URL/downloads/gatewire-$OS-$ARCH$EXT"
    echo "    chmod +x gatewire-$OS-$ARCH$EXT"
    echo "    mv gatewire-$OS-$ARCH$EXT gatewire$EXT"
    echo ""
    exit 1
fi

echo -e "${GREEN}[OK]${NC} gatewire binary found: $GATEWIRE_BIN"
echo ""

# Check if already configured
CONFIG_FILE="$HOME/.gatewire/config.json"
if [ -f "$CONFIG_FILE" ]; then
    echo -e "${YELLOW}Existing configuration found:${NC}"
    cat "$CONFIG_FILE"
    echo ""
    read -p "Do you want to reconfigure? (y/N): " RECONFIGURE
    if [ "$RECONFIGURE" != "y" ] && [ "$RECONFIGURE" != "Y" ]; then
        echo ""
        echo "Using existing configuration."
        echo ""
        echo "Commands:"
        echo "  $GATEWIRE_BIN http 3000    # HTTP tunnel for port 3000"
        echo "  $GATEWIRE_BIN tcp 22       # TCP tunnel for SSH"
        exit 0
    fi
fi

echo ""
echo -e "${CYAN}Step 1: Get your token${NC}"
echo "  1. Open: $DASHBOARD_URL"
echo "  2. Create an account or log in"
echo "  3. Go to 'Auth Token' page"
echo "  4. Copy your token"
echo ""

read -p "Paste your token here: " TOKEN

if [ -z "$TOKEN" ]; then
    echo -e "${RED}[ERROR]${NC} Token is required"
    exit 1
fi

echo ""
echo -e "${CYAN}Step 2: Save configuration${NC}"

# Create config directory
mkdir -p "$HOME/.gatewire"

# Save configuration
cat > "$CONFIG_FILE" << EOF
{
  "token": "$TOKEN",
  "server": "$SERVER_DOMAIN:$CONTROL_PORT",
  "data_server": "$SERVER_DOMAIN:$DATA_PORT"
}
EOF

echo -e "${GREEN}[OK]${NC} Configuration saved to $CONFIG_FILE"
echo ""

# Test connection
echo -e "${CYAN}Step 3: Test connection${NC}"
echo ""

# Create a test to verify the token
if $GATEWIRE_BIN http 65534 --test 2>/dev/null; then
    echo -e "${GREEN}[OK]${NC} Connection successful"
else
    echo -e "${YELLOW}[WARN]${NC} Could not verify connection. The client may not support --test."
fi

echo ""
echo -e "${GREEN}============================================"
echo "       Gatewire client is ready"
echo "============================================${NC}"
echo ""
echo "Server:  $SERVER_DOMAIN"
echo "Token:   ${TOKEN:0:16}..."
echo ""
echo -e "${CYAN}Usage examples:${NC}"
echo ""
echo "  # Expose local web server on port 3000"
echo "  $GATEWIRE_BIN http 3000"
echo ""
echo "  # Expose SSH server"
echo "  $GATEWIRE_BIN tcp 22"
echo ""
echo "  # Expose with custom subdomain (if supported)"
echo "  $GATEWIRE_BIN http 3000 --subdomain myapp"
echo ""
echo -e "${CYAN}Quick test:${NC}"
echo ""
echo "  # Start a simple web server"
echo "  python3 -m http.server 8000 &"
echo ""
echo "  # Create tunnel to it"
echo "  $GATEWIRE_BIN http 8000"
echo ""

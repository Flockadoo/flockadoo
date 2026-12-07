#!/bin/bash
set -e

# Colors for output
RED='\033[0;31m'
GREEN='\033[0;32m'
YELLOW='\033[0;33m'
BLUE='\033[0;34m'
NC='\033[0m' # No Color

# Create config directory
CONFIG_DIR="$HOME/.config/flockadoo"
LOG_DIR="$HOME/.local/state/flockadoo/log"
mkdir -p "$CONFIG_DIR"
mkdir -p "$LOG_DIR"
echo -e "${BLUE}Creating config directory: $CONFIG_DIR${NC}"
echo -e "${BLUE}Creating log directory: $LOG_DIR${NC}"

# Detect if script is being piped to sh/bash
if [ -z "$BASH_SOURCE" ] || [ "$BASH_SOURCE" = "$0" ]; then
    # Script is being run directly (not piped)
    SCRIPT_DIR="$(cd "$(dirname "$0")" && pwd)"
else
    # Script is being piped to sh/bash
    SCRIPT_DIR="/tmp"
    cd "$SCRIPT_DIR"
fi

# Detect OS and architecture
OS="$(uname -s)"
ARCH="$(uname -m)"

case "${OS}" in
    Linux*)     
        OS_TYPE=linux
        if [ "$ARCH" = "x86_64" ]; then
            ARCH_TYPE=amd64
        elif [ "$ARCH" = "aarch64" ] || [ "$ARCH" = "arm64" ]; then
            ARCH_TYPE=arm64
        else
            echo -e "${RED}Unsupported architecture: ${ARCH}${NC}"
            exit 1
        fi
        ;;
    Darwin*)    
        OS_TYPE=darwin
        if [ "$ARCH" = "x86_64" ]; then
            echo -e "${RED}Intel Macs are not supported.${NC}"
            exit 1
        elif [ "$ARCH" = "arm64" ]; then
            ARCH_TYPE=arm64
        else
            echo -e "${RED}Unsupported architecture: ${ARCH}${NC}"
            exit 1
        fi
        ;;
    *)          
        echo -e "${RED}Unsupported OS: ${OS}${NC}"
        exit 1
        ;;
esac

echo -e "${BLUE}=== Flockadoo Client Installation Script ===${NC}"
echo -e "${BLUE}Detected OS: ${OS_TYPE}, Architecture: ${ARCH} (${ARCH_TYPE})${NC}"

# Change to installation directory
cd "$SCRIPT_DIR"

# Function to get version from binary
get_binary_version() {
    local binary_path="/usr/local/bin/flockadoo"
    if [ -f "$binary_path" ]; then
        "$binary_path" --version | head -n1 | cut -d' ' -f2
    else
        echo "0.0.0"
    fi
}

# Function to get latest version from GitHub
get_latest_version() {
    local repo="$1"
    local latest_version
    latest_version=$(curl -s "https://api.github.com/repos/${repo}/releases/latest" | grep -o '"tag_name": "[^"]*"' | sed 's/"tag_name": "//;s/^v//;s/"$//')
    if [ -z "$latest_version" ]; then
        echo "0.0.0"
    else
        echo "$latest_version"
    fi
}

# Function to compare versions
version_gt() {
    test "$(printf '%s\n' "$@" | sort -V | head -n 1)" != "$1"
}

# Download and install flockadoo binary
install_binary() {
    echo -e "${BLUE}Downloading flockadoo binary...${NC}"
    
    # Set GitHub repository and latest release info
    GITHUB_REPO="flockadoo/flockadoo"
    BINARY_NAME="flockadoo-${OS_TYPE}-${ARCH_TYPE}"
    # tar.gz, not zip: tar is on every Linux and macOS, unzip is not.
    ARCHIVE="${BINARY_NAME}.tar.gz"
    DOWNLOAD_URL="https://github.com/${GITHUB_REPO}/releases/latest/download/${ARCHIVE}"
    
    # Create temp directory
    TEMP_DIR=$(mktemp -d)
    cd $TEMP_DIR
    
    echo -e "${BLUE}Downloading from: ${DOWNLOAD_URL}${NC}"
    
    # Use a more user-friendly progress display
    if curl -#Lo "${ARCHIVE}" "$DOWNLOAD_URL"; then
        echo -e "${GREEN}Download complete!${NC}"
        SUMS_URL="https://github.com/${GITHUB_REPO}/releases/latest/download/checksums.txt"
        if curl -fsSL -o checksums.txt "$SUMS_URL"; then
            expected=$(awk -v f="${ARCHIVE}" '$2 == f { print $1; exit }' checksums.txt)
            if [ -z "$expected" ]; then
                echo -e "${RED}checksums.txt has no entry for ${ARCHIVE}${NC}"
                exit 1
            fi
            if command -v sha256sum >/dev/null 2>&1; then
                actual=$(sha256sum "${ARCHIVE}" | awk '{print $1}')
            else
                actual=$(shasum -a 256 "${ARCHIVE}" | awk '{print $1}')
            fi
            if [ "$actual" != "$expected" ]; then
                echo -e "${RED}Checksum mismatch for ${ARCHIVE}${NC}"
                exit 1
            fi
            echo -e "${GREEN}Checksum verified.${NC}"
        else
            echo -e "${RED}Could not download checksums.txt, so the download cannot be verified. Nothing was installed.${NC}"
            exit 1
        fi
        # Extract binary
        echo -e "${BLUE}Extracting binary...${NC}"
        tar -xzf "${ARCHIVE}"
        
        # Move binary to /usr/local/bin
        sudo mv $BINARY_NAME /usr/local/bin/flockadoo
        sudo chmod +x /usr/local/bin/flockadoo

    else
        echo -e "${RED}Failed to download flockadoo binary${NC}"
        echo -e "${YELLOW}Please check if the release exists at: https://github.com/${GITHUB_REPO}/releases${NC}"
        exit 1
    fi
    
    # Clean up
    cd - > /dev/null
    rm -rf $TEMP_DIR
}

# Check and install flockadoo binary
GITHUB_REPO="flockadoo/flockadoo"
if [ -f "/usr/local/bin/flockadoo" ]; then
    echo -e "${BLUE}Checking for updates...${NC}"
    CURRENT_VERSION=$(get_binary_version)
    LATEST_VERSION=$(get_latest_version "$GITHUB_REPO")
    
    echo -e "Current version: ${YELLOW}${CURRENT_VERSION}${NC}"
    echo -e "Latest version:  ${YELLOW}${LATEST_VERSION}${NC}"
    
    if version_gt "$LATEST_VERSION" "$CURRENT_VERSION"; then
        echo -e "${YELLOW}New version available. Updating...${NC}"
        install_binary
    else
        echo -e "${GREEN}You have the latest version.${NC}"
    fi
else
    echo -e "${YELLOW}No existing installation found. Installing...${NC}"
    install_binary
fi

# Configuration: interactive wizard, or env-based when FLOCKADOO_SKIP_SETUP=1
echo -e "\n${BLUE}=== Configuration Setup ===${NC}"

if [ "${FLOCKADOO_SKIP_SETUP:-0}" = "1" ]; then
    echo -e "${YELLOW}FLOCKADOO_SKIP_SETUP=1 — configuring from environment (no wizard).${NC}"
    if [ -z "${PROVIDER_API_KEY:-}" ]; then
        echo -e "${RED}Error: PROVIDER_API_KEY is required when FLOCKADOO_SKIP_SETUP=1${NC}"
        exit 1
    fi
    PROVIDER_TYPE="${PROVIDER_TYPE:-vllm}"
    if [ -z "${LLM_URL:-}" ]; then
        case "$PROVIDER_TYPE" in
            llama_cpp) LLM_URL="http://127.0.0.1:8081" ;;
            *)         LLM_URL="http://127.0.0.1:8000" ;;
        esac
    fi
    SETUP_ARGS=(setup --yes --no-start --config "$CONFIG_DIR/config.yaml"
                --api-key "$PROVIDER_API_KEY" --engine "$PROVIDER_TYPE"
                --llm-url "$LLM_URL" --port "${SERVER_PORT:-8080}")
    if [ -n "${PROVIDER_MODEL:-}" ]; then
        SETUP_ARGS+=(--model "$PROVIDER_MODEL")
    fi
    # Setup checks the model against the approved catalog and writes the config.
    if ! flockadoo "${SETUP_ARGS[@]}" </dev/null; then
        echo -e "${RED}Setup failed.${NC} Set PROVIDER_MODEL to an approved model that your engine serves."
        echo -e "List the models this machine can serve: ${YELLOW}flockadoo compatibility --provider-type $PROVIDER_TYPE${NC}"
        exit 1
    fi
    echo -e "${GREEN}Configuration file written.${NC}"
else
    SETUP_ARGS=(setup --config "$CONFIG_DIR/config.yaml")
    if [ -n "$PROVIDER_API_KEY" ]; then
        SETUP_ARGS+=(--api-key "$PROVIDER_API_KEY")
    fi
    if [ -n "$PROVIDER_TYPE" ]; then
        SETUP_ARGS+=(--engine "$PROVIDER_TYPE")
    fi
    # [ -r /dev/tty ] is true even with no controlling terminal (Docker, cron);
    # only opening it tells.
    if (: </dev/tty) 2>/dev/null; then
        echo -e "${BLUE}Starting setup wizard...${NC}"
        flockadoo "${SETUP_ARGS[@]}" </dev/tty
    else
        echo -e "${YELLOW}No TTY detected. Run the wizard next:${NC}"
        echo -e "  ${YELLOW}flockadoo setup${NC}"
    fi
fi

echo -e "\n${GREEN}Installation complete!${NC}"
echo -e "\n${BLUE}FLOCKADOO Files:${NC}"
echo -e "Config file: $CONFIG_DIR/config.yaml"
echo -e "Log directory: $LOG_DIR"

echo -e "\n${BLUE}Start the client:${NC}"
echo -e "  ${YELLOW}flockadoo${NC}"
echo -e "Re-run the wizard anytime:  ${YELLOW}flockadoo setup${NC}"



#!/bin/bash
set -e

# Colors for output
RED='\033[0;31m'
GREEN='\033[0;32m'
YELLOW='\033[0;33m'
BLUE='\033[0;34m'
NC='\033[0m' # No Color

# Check if version argument is provided
if [ $# -ne 1 ]; then
    echo -e "${RED}Error: Version number is required${NC}"
    echo "Usage: $0 <version>"
    echo "Example: $0 1.0.0"
    exit 1
fi

VERSION=$1

# Validate version format (should be numbers separated by dots)
if ! [[ $VERSION =~ ^[0-9]+\.[0-9]+\.[0-9]+$ ]]; then
    echo -e "${RED}Error: Invalid version format${NC}"
    echo "Version should be in format: X.Y.Z (e.g., 1.0.0)"
    exit 1
fi

echo -e "${BLUE}Creating release v${VERSION}${NC}"

# Release from the repository root, on main as merged: the CHANGELOG.md entry
# arrives through a pull request, so this script commits nothing.
cd "$(dirname "${BASH_SOURCE[0]}")/.."

# The release's notes are this version's entry; the release workflow stops without one.
if ! go run ./internal/tools/relnotes "$VERSION" > /dev/null; then
    echo -e "${RED}Error: add a ## [${VERSION}] entry to CHANGELOG.md and merge it first${NC}"
    exit 1
fi

# The tag holds only what is committed, so uncommitted entry edits would be lost.
if ! git diff --quiet HEAD -- CHANGELOG.md; then
    echo -e "${RED}Error: CHANGELOG.md has uncommitted changes; merge them through a pull request first${NC}"
    exit 1
fi

# Never release code that is not merged.
git fetch -q origin main
if [ "$(git rev-parse HEAD)" != "$(git rev-parse origin/main)" ]; then
    echo -e "${RED}Error: HEAD is not origin/main; run: git switch main && git pull${NC}"
    exit 1
fi

echo -e "${BLUE}Creating and pushing tag v${VERSION}...${NC}"
git tag "v${VERSION}"
git push origin "v${VERSION}"

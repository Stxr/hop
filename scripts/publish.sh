#!/usr/bin/env bash
set -euo pipefail

# One-command public GitHub publisher for hop (run inside WSL).
# Usage: bash scripts/publish.sh [repo-name] [tag]

REPO_NAME="${1:-hop}"
TAG="${2:-v0.1.0}"

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
ROOT_DIR="$(cd "${SCRIPT_DIR}/.." && pwd)"
cd "$ROOT_DIR"

if ! command -v gh >/dev/null 2>&1; then
  echo "[publish] Error: gh CLI not found." >&2
  exit 1
fi
if ! gh auth status >/dev/null 2>&1; then
  echo "[publish] Error: gh is not logged in. Run 'gh auth login' first." >&2
  exit 1
fi

OWNER="$(gh api user --jq .login)"
FULL_REPO="${OWNER}/${REPO_NAME}"
echo "[publish] GitHub account: ${OWNER} -> target public repo: ${FULL_REPO}"

# Stamp real GitHub owner/repo into install scripts, config fallback URL, and README.
for f in scripts/install.sh scripts/install.ps1 internal/config/config.go README.md; do
  if [ -f "$f" ]; then
    sed -i "s|your-org/hop|${FULL_REPO}|g" "$f"
  fi
done

# Run tests locally if Go is available; GitHub Actions will also test & build all platforms.
if command -v go >/dev/null 2>&1; then
  echo "[publish] Running local go test..."
  go test -v ./...
else
  echo "[publish] Note: Go is not installed locally; GitHub Actions will test and build all release binaries."
fi

if [ ! -d .git ]; then
  git init -b main
fi

if ! git config user.name >/dev/null 2>&1; then
  git config user.name "$OWNER"
fi
if ! git config user.email >/dev/null 2>&1; then
  git config user.email "${OWNER}@users.noreply.github.com"
fi

chmod +x scripts/install.sh scripts/publish.sh
git add -A
if ! git diff --cached --quiet; then
  git commit -m "feat: initial hop peer-to-peer LAN agent relay CLI (${TAG})"
fi

if gh repo view "$FULL_REPO" >/dev/null 2>&1; then
  echo "[publish] Repo ${FULL_REPO} already exists; pushing main..."
  if ! git remote get-url origin >/dev/null 2>&1; then
    git remote add origin "https://github.com/${FULL_REPO}.git"
  fi
  git push -u origin main
else
  echo "[publish] Creating public repo ${FULL_REPO} and pushing..."
  gh repo create "$FULL_REPO" \
    --public \
    --description "Peer-to-peer LAN relay CLI & MCP server for Antigravity (Agy) and AI agents" \
    --source=. \
    --remote=origin \
    --push
fi

echo "[publish] Tagging ${TAG} to trigger GitHub Actions Release..."
git tag -f "$TAG"
git push -f origin "$TAG"

echo ""
echo "✅ Published: https://github.com/${FULL_REPO}"
echo "⏳ Release build running: https://github.com/${FULL_REPO}/actions"
echo ""
echo "Once the Release workflow finishes (~1 min), install on any Mac / Linux / WSL with 1 command:"
echo "  curl -fsSL https://raw.githubusercontent.com/${FULL_REPO}/main/scripts/install.sh | sh"
echo ""
echo "Or on Windows (PowerShell):"
echo "  irm https://raw.githubusercontent.com/${FULL_REPO}/main/scripts/install.ps1 | iex"

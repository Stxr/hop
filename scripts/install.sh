#!/usr/bin/env sh
set -eu

# Universal 1-line installer for hop (macOS & Linux / WSL)
# Usage:
#   curl -fsSL https://raw.githubusercontent.com/Stxr/hop/main/scripts/install.sh | sh
# Optional env vars:
#   HOP_BASE_URL   Direct download base URL (defaults to GitHub Releases for HOP_REPO)
#   HOP_REPO       GitHub owner/repo (default: Stxr/hop)
#   HOP_JOIN_URL   Automatically pair with an existing LAN host (e.g. http://192.168.1.10:42700)
#   HOP_JOIN_TOKEN Invite token or 6-digit PIN when HOP_JOIN_URL is set

HOP_REPO="${HOP_REPO:-Stxr/hop}"
HOP_BASE_URL="${HOP_BASE_URL:-https://github.com/${HOP_REPO}/releases/latest/download}"
BIN_DIR="${HOME}/.local/bin"
BIN_PATH="${BIN_DIR}/hop"

OS=$(uname -s | tr '[:upper:]' '[:lower:]')
ARCH=$(uname -m)
case "$ARCH" in
  x86_64|amd64) ARCH="amd64" ;;
  arm64|aarch64) ARCH="arm64" ;;
  *) echo "[hop] Unsupported architecture: $ARCH" >&2; exit 1 ;;
esac

ASSET="hop-${OS}-${ARCH}"
mkdir -p "$BIN_DIR"

echo "[hop] Downloading ${ASSET} from ${HOP_BASE_URL}..."
curl -fsSL "${HOP_BASE_URL}/${ASSET}" -o "${BIN_PATH}.tmp"
mv "${BIN_PATH}.tmp" "$BIN_PATH"
chmod +x "$BIN_PATH"

case ":$PATH:" in
  *":$BIN_DIR:"*) ;;
  *)
    for rc in "$HOME/.zshrc" "$HOME/.bashrc" "$HOME/.profile"; do
      if [ -f "$rc" ] && ! grep -q '\.local/bin' "$rc"; then
        printf '\nexport PATH="$HOME/.local/bin:$PATH"\n' >> "$rc"
      fi
    done
    export PATH="$BIN_DIR:$PATH"
    ;;
esac

if [ -n "${HOP_JOIN_URL:-}" ] && [ -n "${HOP_JOIN_TOKEN:-}" ]; then
  echo "[hop] Auto-joining LAN cluster at ${HOP_JOIN_URL}..."
  "$BIN_PATH" join "$HOP_JOIN_URL" --token "$HOP_JOIN_TOKEN" --start
else
  "$BIN_PATH" init
fi

package daemon

import (
	"fmt"
	"strings"
	"sync"
	"time"

	"hop/internal/crypto"
	"hop/internal/protocol"
)

const defaultInviteTTL = 10 * time.Minute

// InviteManager manages a time-limited pairing window so new LAN devices can
// install, pair, and register Agy MCP in a single copy-pasted curl command.
type InviteManager struct {
	mu        sync.RWMutex
	token     string
	pin       string
	expiresAt time.Time
}

// Rotate opens or refreshes a temporary pairing window.
func (m *InviteManager) Rotate(addr string, ttl time.Duration) protocol.InviteInfo {
	if ttl <= 0 {
		ttl = defaultInviteTTL
	}
	tok, err := crypto.RandomHex(16)
	if err != nil {
		tok = crypto.RandomID("inv")
	}
	pin := crypto.RandomPIN()
	exp := time.Now().UTC().Add(ttl)

	m.mu.Lock()
	m.token = tok
	m.pin = pin
	m.expiresAt = exp
	m.mu.Unlock()

	return m.buildInfo(addr, tok, pin, exp)
}

// Current returns the active invite if not expired, otherwise creates a new one.
func (m *InviteManager) Current(addr string) protocol.InviteInfo {
	m.mu.RLock()
	tok, pin, exp := m.token, m.pin, m.expiresAt
	m.mu.RUnlock()
	if tok != "" && time.Now().UTC().Before(exp) {
		return m.buildInfo(addr, tok, pin, exp)
	}
	return m.Rotate(addr, defaultInviteTTL)
}

// Validate checks a presented token or 6-digit PIN against the active invite.
func (m *InviteManager) Validate(candidate string) bool {
	candidate = strings.TrimSpace(candidate)
	if candidate == "" {
		return false
	}
	m.mu.RLock()
	tok, pin, exp := m.token, m.pin, m.expiresAt
	m.mu.RUnlock()
	if tok == "" || time.Now().UTC().After(exp) {
		return false
	}
	return crypto.EqualConstantTime(candidate, tok) || crypto.EqualConstantTime(candidate, pin)
}

func (m *InviteManager) buildInfo(addr, tok, pin string, exp time.Time) protocol.InviteInfo {
	return protocol.InviteInfo{
		Token:     tok,
		PIN:       pin,
		Addr:      addr,
		ExpiresAt: exp,
		UnixCmd:   fmt.Sprintf("curl -fsSL \"http://%s/join.sh?t=%s\" | sh", addr, tok),
		WinCmd:    fmt.Sprintf("irm \"http://%s/join.ps1?t=%s\" | iex", addr, tok),
	}
}

func renderJoinShellScript(inviterAddr, token, releaseBaseURL string) string {
	return fmt.Sprintf(`#!/usr/bin/env sh
set -eu

INVITER_URL="http://%s"
JOIN_TOKEN="%s"
RELEASE_BASE="%s"
BIN_DIR="${HOME}/.local/bin"
BIN_PATH="${BIN_DIR}/hop"

OS=$(uname -s | tr '[:upper:]' '[:lower:]')
ARCH=$(uname -m)
case "$ARCH" in
  x86_64|amd64) ARCH="amd64" ;;
  arm64|aarch64) ARCH="arm64" ;;
  *) echo "[hop] Unsupported architecture: $ARCH" >&2; exit 1 ;;
esac

mkdir -p "$BIN_DIR"
ASSET="hop-${OS}-${ARCH}"

echo "[hop] Installing ${ASSET}..."
if curl -fsSL "${INVITER_URL}/dl/${ASSET}" -o "${BIN_PATH}.tmp" 2>/dev/null; then
  mv "${BIN_PATH}.tmp" "$BIN_PATH"
  chmod +x "$BIN_PATH"
  echo "[hop] Downloaded binary directly over LAN."
elif [ -n "$RELEASE_BASE" ] && curl -fsSL "${RELEASE_BASE}/${ASSET}" -o "${BIN_PATH}.tmp" 2>/dev/null; then
  mv "${BIN_PATH}.tmp" "$BIN_PATH"
  chmod +x "$BIN_PATH"
  echo "[hop] Downloaded binary from release mirror."
elif command -v hop >/dev/null 2>&1; then
  BIN_PATH=$(command -v hop)
  echo "[hop] Using existing hop binary at ${BIN_PATH}"
else
  rm -f "${BIN_PATH}.tmp"
  echo "[hop] No prebuilt binary found for ${OS}/${ARCH} on inviter." >&2
  echo "[hop] Run 'make dist' on the inviter machine to serve ${ASSET} over LAN, then retry." >&2
  exit 1
fi

case ":$PATH:" in
  *":$BIN_DIR:"*) ;;
  *)
    if [ "$OS" = "darwin" ] && [ ! -f "$HOME/.zshrc" ]; then
      touch "$HOME/.zshrc"
    fi
    for rc in "$HOME/.zshrc" "$HOME/.bashrc" "$HOME/.profile"; do
      if [ -f "$rc" ] && ! grep -q '\.local/bin' "$rc"; then
        printf '\nexport PATH="$HOME/.local/bin:$PATH"\n' >> "$rc"
      fi
    done
    export PATH="$BIN_DIR:$PATH"
    ;;
esac

echo "[hop] Pairing with ${INVITER_URL} and configuring Agy MCP..."
"$BIN_PATH" join "$INVITER_URL" --token "$JOIN_TOKEN" --start
`, inviterAddr, token, releaseBaseURL)
}

func renderJoinPowerShellScript(inviterAddr, token, releaseBaseURL string) string {
	return fmt.Sprintf(`$ErrorActionPreference = "Stop"

$InviterUrl = "http://%s"
$JoinToken = "%s"
$ReleaseBase = "%s"
$BinDir = Join-Path $env:LOCALAPPDATA "hop\bin"
$BinPath = Join-Path $BinDir "hop.exe"

$Arch = if ($env:PROCESSOR_ARCHITECTURE -match "ARM64") { "arm64" } else { "amd64" }
$Asset = "hop-windows-$Arch.exe"

New-Item -ItemType Directory -Force -Path $BinDir | Out-Null

Write-Host "[hop] Installing $Asset..."
$Downloaded = $false
try {
  Invoke-WebRequest -Uri "$InviterUrl/dl/$Asset" -OutFile "$BinPath.tmp" -UseBasicParsing
  Move-Item -Force "$BinPath.tmp" $BinPath
  $Downloaded = $true
  Write-Host "[hop] Downloaded binary directly over LAN."
} catch {}

if (-not $Downloaded -and $ReleaseBase) {
  try {
    Invoke-WebRequest -Uri "$ReleaseBase/$Asset" -OutFile "$BinPath.tmp" -UseBasicParsing
    Move-Item -Force "$BinPath.tmp" $BinPath
    $Downloaded = $true
  } catch {}
}

if (-not $Downloaded) {
  $Existing = Get-Command hop -ErrorAction SilentlyContinue
  if ($Existing) {
    $BinPath = $Existing.Source
  } else {
    throw "No prebuilt binary found for windows/$Arch on inviter. Run 'make dist' on inviter first."
  }
}

$UserPath = [Environment]::GetEnvironmentVariable("Path", "User")
if (-not ($UserPath -split ";" | Where-Object { $_ -eq $BinDir })) {
  [Environment]::SetEnvironmentVariable("Path", "$UserPath;$BinDir", "User")
  $env:Path = "$env:Path;$BinDir"
}

Write-Host "[hop] Pairing with $InviterUrl and configuring Agy MCP..."
& $BinPath join $InviterUrl --token $JoinToken --start
`, inviterAddr, token, releaseBaseURL)
}

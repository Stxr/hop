$ErrorActionPreference = "Stop"

# Universal 1-line installer for hop on Windows (PowerShell)
# Usage:
#   irm https://raw.githubusercontent.com/Stxr/hop/main/scripts/install.ps1 | iex

$Repo = if ($env:HOP_REPO) { $env:HOP_REPO } else { "Stxr/hop" }
$BaseUrl = if ($env:HOP_BASE_URL) { $env:HOP_BASE_URL } else { "https://github.com/$Repo/releases/latest/download" }
$BinDir = Join-Path $env:LOCALAPPDATA "hop\bin"
$BinPath = Join-Path $BinDir "hop.exe"

$Arch = if ($env:PROCESSOR_ARCHITECTURE -match "ARM64") { "arm64" } else { "amd64" }
$Asset = "hop-windows-$Arch.exe"

New-Item -ItemType Directory -Force -Path $BinDir | Out-Null

Write-Host "[hop] Downloading $Asset from $BaseUrl..."
Invoke-WebRequest -Uri "$BaseUrl/$Asset" -OutFile "$BinPath.tmp" -UseBasicParsing
Move-Item -Force "$BinPath.tmp" $BinPath

$UserPath = [Environment]::GetEnvironmentVariable("Path", "User")
if (-not ($UserPath -split ";" | Where-Object { $_ -eq $BinDir })) {
  [Environment]::SetEnvironmentVariable("Path", "$UserPath;$BinDir", "User")
  $env:Path = "$env:Path;$BinDir"
}

if ($env:HOP_JOIN_URL -and $env:HOP_JOIN_TOKEN) {
  Write-Host "[hop] Auto-joining LAN cluster at $env:HOP_JOIN_URL..."
  & $BinPath join $env:HOP_JOIN_URL --token $env:HOP_JOIN_TOKEN --start
} else {
  & $BinPath init
}

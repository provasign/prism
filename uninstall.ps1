# Uninstall Prism from GitHub Releases install.
#
#   irm https://raw.githubusercontent.com/provasign/prism/main/uninstall.ps1 | iex
#
# Parameters (pass as env vars or dot-source):
#   $env:INSTALL_DIR   directory where prism was installed   (default: $HOME\bin)
#   $env:PROJECT       project dir to deregister MCP and steering from (default: none)
#   $env:KILL_MCPS     set to "1" to stop running MCP processes; "0" to skip
#
[CmdletBinding()]
param(
  [string]$InstallDir = $env:INSTALL_DIR,
  [string]$Project    = $env:PROJECT,
  [string]$KillMCPs   = $env:KILL_MCPS
)
$ErrorActionPreference = "Stop"
$PRODUCT = "prism"
if (-not $InstallDir) { $InstallDir = "$env:USERPROFILE\bin" }

function ok($msg)   { Write-Host "✅ $msg" -ForegroundColor Green }
function info($msg) { Write-Host "==> $msg" -ForegroundColor Blue }

# ── PATH helper ───────────────────────────────────────────────────────────────

# Remove InstallDir from the User-scope PATH in the registry.
function Remove-PathEntry {
  param([string]$Dir)
  try {
    $userPath = [System.Environment]::GetEnvironmentVariable("PATH", "User")
    if (-not $userPath) { return }
    $parts = $userPath -split ';' | Where-Object { $_ -ne $Dir -and $_ -ne "$Dir\" }
    $newPath = ($parts | Where-Object { $_ }) -join ';'
    if ($newPath -ne $userPath) {
      [System.Environment]::SetEnvironmentVariable("PATH", $newPath, "User")
      ok "removed $Dir from User PATH"
    }
  } catch {
    Write-Verbose "could not update PATH: $_"
  }
}

# ── Process kill ──────────────────────────────────────────────────────────────

function Test-ShouldKillMCPs {
  if ($KillMCPs -match '^(1|true|yes)$') { return $true }
  if ($KillMCPs -match '^(0|false|no)$') { return $false }
  if ([Environment]::UserInteractive -and -not [Console]::IsInputRedirected) {
    $reply = Read-Host "Stop running prism MCP processes now? [y/N]"
    return $reply -match '^(y|yes)$'
  }
  info "Skipping running MCP process termination; set KILL_MCPS=1 to stop it during non-interactive uninstall."
  return $false
}

# ── Main ──────────────────────────────────────────────────────────────────────

$prismExe = "$InstallDir\$PRODUCT.exe"

if (Test-ShouldKillMCPs) {
  info "Stopping running prism MCP processes…"
  Get-CimInstance Win32_Process -ErrorAction SilentlyContinue |
    Where-Object { $_.CommandLine -match '(^|[\\/ ])prism(\.exe)?([ ]|$).*mcp([ ]|$)' } |
    ForEach-Object { Stop-Process -Id $_.ProcessId -Force -ErrorAction SilentlyContinue }
  ok "requested process termination"
}

info "Removing PATH entry…"
Remove-PathEntry -Dir $InstallDir

# Find the program before it is removed: it takes out what it put in.
if (-not (Test-Path $prismExe)) {
  $detected = Get-Command prism -ErrorAction SilentlyContinue
  if ($detected) {
    $prismExe = $detected.Source
    info "Found prism at $prismExe (not in default InstallDir)"
  }
}

# ── Agent configuration ───────────────────────────────────────────────────────

# This script edits no configuration file. They hold far more than Prism's
# entry (.claude.json has the sign-in and every project's history), and
# prism itself removes exactly its own part of them. A file is never deleted
# here, and what could not be removed is named.
if (Test-Path $prismExe) {
  info "Deregistering prism from global AI tool configs…"
  & $prismExe cleanup-global
  if ($LASTEXITCODE -ne 0) {
    info "Not removed: a 'prism' MCP server may still be named in your user-level agent settings (the message above says where)"
  }
  if ($Project) {
    info "Removing prism from project in $Project…"
    & $prismExe uninstall $Project
    if ($LASTEXITCODE -ne 0) {
      info "Not removed, in ${Project}: the block from '## Prism' to '<!-- prism:end -->' in CLAUDE.md, AGENTS.md and the like, the 'prism' MCP server in .mcp.json and the like, and prism.yaml"
    }
  }
} else {
  info "Not removed: agent settings that name prism; its program, which takes them out, was not found"
}

# ── Binary ────────────────────────────────────────────────────────────────────

if (Test-Path $prismExe) {
  Remove-Item $prismExe -Force
  ok "removed $prismExe"
} else {
  info "prism binary not found (already removed?)"
}

# ── Cache / ledger ────────────────────────────────────────────────────────────

$cacheDir = Join-Path $env:LOCALAPPDATA "prism"
if (Test-Path $cacheDir) {
  Remove-Item $cacheDir -Recurse -Force
  ok "removed cache directory $cacheDir"
}

Write-Host ""
Write-Host "$PRODUCT uninstalled."

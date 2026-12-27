#!/usr/bin/env bash
#
# Uninstall Prism from GitHub Releases install.
#
#   curl -fsSL https://raw.githubusercontent.com/provasign/prism/main/uninstall.sh | bash
#
# Environment variables (all optional):
#   INSTALL_DIR    directory where prism was installed   (default: $HOME/bin)
#   PROJECT        project dir to deregister MCP and steering from (default: none)
#   KILL_MCPS      set to 1 to stop running MCP processes; 0 to skip
#
set -euo pipefail

PRODUCT="prism"
INSTALL_DIR="${INSTALL_DIR:-$HOME/bin}"
PROJECT="${PROJECT:-}"
KILL_MCPS="${KILL_MCPS:-}"
PRISM="${INSTALL_DIR}/${PRODUCT}"

info() { printf '\033[1;34m==>\033[0m %s\n' "$*"; }
ok()   { printf '\033[1;32m✅\033[0m %s\n' "$*"; }
err()  { printf '\033[1;31m❌\033[0m %s\n' "$*" >&2; }

# ── PATH helper ───────────────────────────────────────────────────────────────

# Remove the PATH export line that install.sh appended to shell profiles.
cleanup_path_entry() {
  local dir="$1"
  local rc
  for rc in "$HOME/.zshrc" "$HOME/.bashrc" "$HOME/.zprofile" "$HOME/.bash_profile"; do
    [ -f "$rc" ] || continue
    if grep -qF "export PATH=\"${dir}:" "$rc" 2>/dev/null; then
      local tmp="${rc}.tmp.$$"
      # Written back into the file: it can be a link into a dotfiles
      # repository, which a file moved over it would replace.
      { grep -vF "export PATH=\"${dir}:" "$rc" || true; } > "$tmp"
      cat "$tmp" > "$rc"
      rm -f "$tmp"
      ok "removed PATH entry from $rc"
    fi
  done
}

# ── Process kill ──────────────────────────────────────────────────────────────

kill_match() {
  local pat="$1"
  if command -v pkill >/dev/null 2>&1; then
    pkill -f "$pat" 2>/dev/null || true
  else
    ps -Ao pid=,command= | grep -E "$pat" | grep -v grep | awk '{print $1}' | xargs -n1 kill 2>/dev/null || true
  fi
}

should_kill_mcps() {
  case "$KILL_MCPS" in
    1|true|TRUE|yes|YES) return 0 ;;
    0|false|FALSE|no|NO) return 1 ;;
  esac
  if [ -t 0 ]; then
    printf 'Stop running prism MCP processes now? [y/N] '
    read -r reply || return 1
    case "$reply" in y|Y|yes|YES) return 0 ;; *) return 1 ;; esac
  fi
  info "Skipping running MCP process termination; set KILL_MCPS=1 to stop it during non-interactive uninstall."
  return 1
}

# ── Main ──────────────────────────────────────────────────────────────────────

if should_kill_mcps; then
  info "Stopping running prism MCP processes…"
  kill_match '(^|[ /])prism([[:space:]]|$).*mcp([[:space:]]|$)'
  ok "requested process termination"
fi

info "Removing PATH entry from shell profiles…"
cleanup_path_entry "$INSTALL_DIR"

# Find the program before it is removed: it takes out what it put in.
if [ ! -f "$PRISM" ]; then
  detected=$(command -v prism 2>/dev/null || true)
  if [ -n "$detected" ]; then
    PRISM="$detected"
    info "Found prism at $PRISM (not in default INSTALL_DIR=${INSTALL_DIR})"
  fi
fi

# ── Agent configuration ───────────────────────────────────────────────────────

# This script edits no configuration file. They hold far more than Prism's
# entry (~/.claude.json has the sign-in and every project's history), and
# prism itself removes exactly its own part of them. A file is never deleted
# here, and what could not be removed is named.
by_hand() {
  info "Not removed: $1"
}

if [ -f "$PRISM" ]; then
  info "Deregistering prism from global AI tool configs…"
  "$PRISM" cleanup-global ||
    by_hand "a \"prism\" MCP server may still be named in your user-level agent settings (the message above says where)"
  if [ -n "$PROJECT" ]; then
    info "Removing prism from project in ${PROJECT}…"
    "$PRISM" uninstall "$PROJECT" ||
      by_hand "in ${PROJECT}: the block from \"## Prism\" to \"<!-- prism:end -->\" in CLAUDE.md, AGENTS.md and the like, the \"prism\" MCP server in .mcp.json and the like, and prism.yaml"
  fi
else
  by_hand "agent settings that name prism; its program, which takes them out, was not found"
fi

# ── Binary ────────────────────────────────────────────────────────────────────

if [ -L "$PRISM" ] && [[ "$(readlink "$PRISM")" == *Cellar* ]]; then
  info "Not removed: $PRISM is Homebrew's; run: brew uninstall prism"
elif [ -f "$PRISM" ]; then
  rm -f "$PRISM"
  ok "removed $PRISM"
else
  info "prism binary not found (already removed?)"
fi

# ── Cache / ledger ────────────────────────────────────────────────────────────

if [ "$(uname)" = "Darwin" ]; then
  CACHE_DIR="$HOME/Library/Caches/prism"
else
  CACHE_DIR="${XDG_CACHE_HOME:-$HOME/.cache}/prism"
fi
if [ -d "$CACHE_DIR" ]; then
  rm -rf "$CACHE_DIR"
  ok "removed cache directory $CACHE_DIR"
fi

printf '\n%s uninstalled.\n' "$PRODUCT"

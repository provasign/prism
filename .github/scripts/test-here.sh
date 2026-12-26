#!/usr/bin/env bash
# test-here.sh [commit]: runs the tests of macos-arm64.yml on this Mac and
# puts the result on the commit, for passed.sh. GitHub often has no machine
# of the kind for hours. The commit (origin/main without one) is checked out
# anew, so that nothing of a working copy is tested in its place.
set -euo pipefail
repo=${GITHUB_REPOSITORY:-provasign/prism}
context="macOS arm64 (a maintainer's Mac)"
[ "$(uname -sm)" = "Darwin arm64" ] || { echo "this is $(uname -sm), not macOS on arm64"; exit 2; }
git fetch -q origin main
sha=$(git rev-parse --verify "${1:-origin/main}^{commit}")
git merge-base --is-ancestor "$sha" origin/main || { echo "$sha is not on main"; exit 2; }

dir=$(mktemp -d)
trap 'git worktree remove --force "$dir/src" 2>/dev/null || true; rm -rf "$dir"' EXIT
git worktree add -q --detach "$dir/src" "$sha"
cd "$dir/src"
# The Go of CI, and no setting of this machine's own.
go=$(sed -n 's/^  GO_VERSION: "\(.*\)"$/\1/p' .github/workflows/macos-arm64.yml)
[ -n "$go" ] || { echo "no GO_VERSION in macos-arm64.yml at $sha"; exit 2; }
for name in $(env | cut -d= -f1 | grep -E '^(PRISM|GROVE)_' || true); do unset "$name"; done
export GOWORK=off GOTOOLCHAIN="go$go"

report() {
  gh api "repos/$repo/statuses/$sha" -f state="$1" -f context="$context" -f description="$2" --silent
  echo "$1: $2 ($sha)"
}
start=$SECONDS
if go test ./... -count=1 -timeout 900s > "$dir/log" 2>&1 && go build ./... >> "$dir/log" 2>&1; then
  packages=$(grep -c '^ok' "$dir/log")
  report success "$packages packages, go$go, $(((SECONDS - start + 59) / 60)) min"
else
  grep -E '^(--- FAIL|FAIL|panic:)|_test\.go:[0-9]+:' "$dir/log" | head -40 || tail -40 "$dir/log"
  report failure "tests failed with go$go"
  exit 1
fi

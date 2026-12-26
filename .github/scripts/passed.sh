#!/usr/bin/env bash
# passed.sh <commit>: exits 0 when the commit was pushed to main and all a
# release depends on succeeded on it. Run it before tagging; release.yml runs
# it again before anything is published.
set -euo pipefail
sha=${1:?usage: passed.sh <commit>}
repo=${GITHUB_REPOSITORY:-provasign/prism}
here=$(cd "$(dirname "$0")" && pwd)
case "$sha" in *[!0-9a-f]*) echo "not a commit: $sha"; exit 2 ;; esac
[ ${#sha} -eq 40 ] || { echo "give the whole commit, not $sha"; exit 2; }

# state <workflow>: its newest run on this commit of main, last attempt:
# "status conclusion id url", nothing when it never ran.
state() {
  gh api "repos/$repo/actions/workflows/$1/runs?head_sha=$sha&event=push&branch=main&per_page=1" \
    --jq '.workflow_runs[0] // empty | "\(.status) \(.conclusion) \(.id) \(.html_url)"' || true
}
bad=0
for workflow in ci.yml invariants.yml; do
  s=$(state "$workflow")
  case "$s" in
    "completed success "*) echo "passed: $workflow ${s##* }" ;;
    "") echo "never ran on main: $workflow at $sha"; bad=1 ;;
    *) echo "not passed: $workflow is $s"; bad=1 ;;
  esac
done

# macOS on arm64: GitHub's machine or a maintainer's (test-here.sh). Tests
# that failed on either are failed; no machine is no answer.
theirs=$(state macos-arm64.yml)
ours=$(gh api "repos/$repo/commits/$sha/statuses?per_page=100" \
  --jq "[.[] | select(.context == \"macOS arm64 (a maintainer's Mac)\")][0] // empty | \"\(.state) \(.description)\"")
failed=""
case "$theirs" in
  "completed success "*) ;;
  "completed "*)
    read -r _ _ id _ <<< "$theirs"
    bash "$here/no-machine.sh" "$id" > /dev/null || failed="macos-arm64.yml ${theirs##* }" ;;
esac
case "$ours" in "" | "success "*) ;; *) failed="on a maintainer's Mac: $ours" ;; esac
if [ -n "$failed" ]; then
  echo "not passed: macOS arm64, $failed"; bad=1
elif [ "${theirs#completed success }" != "$theirs" ]; then
  echo "passed: macos-arm64.yml ${theirs##* }"
elif [ -n "$ours" ]; then
  echo "passed: macOS arm64 on a maintainer's Mac (${ours#success })"
else
  echo "not passed: macOS arm64 has run nowhere yet (${theirs:-never started}); test-here.sh runs it on a Mac"; bad=1
fi
exit $bad

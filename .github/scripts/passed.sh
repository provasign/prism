#!/usr/bin/env bash
# passed.sh <commit>: exits 0 when the commit was pushed to main and every
# workflow a release depends on succeeded on it there. Run it before tagging;
# release.yml runs it again before anything is published.
set -euo pipefail
sha=${1:?usage: passed.sh <commit>}
repo=${GITHUB_REPOSITORY:-provasign/prism}
case "$sha" in *[!0-9a-f]*) echo "not a commit: $sha"; exit 2 ;; esac
[ ${#sha} -eq 40 ] || { echo "give the whole commit, not $sha"; exit 2; }
bad=0
for workflow in ci.yml invariants.yml; do
  # The newest run counts, and its last attempt.
  state=$(gh api "repos/$repo/actions/workflows/$workflow/runs?head_sha=$sha&event=push&branch=main&per_page=1" \
    --jq '.workflow_runs[0] // empty | "\(.status) \(.conclusion) \(.html_url)"')
  case "$state" in
    "completed success "*) echo "passed: $workflow ${state##* }" ;;
    "") echo "never ran on main: $workflow at $sha"; bad=1 ;;
    *) echo "not passed: $workflow is $state"; bad=1 ;;
  esac
done
exit $bad

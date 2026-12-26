#!/usr/bin/env bash
# no-machine.sh <run id>: exits 0 when every job of the run that did not
# succeed was never given a machine, so that running them again is no
# second try at a test that failed.
set -euo pipefail
run=${1:?usage: no-machine.sh <run id>}
repo=${GITHUB_REPOSITORY:-provasign/prism}
jobs=$(gh api --paginate "repos/$repo/actions/runs/$run/jobs?per_page=100" \
  --jq '.jobs[] | select(.conclusion != "success" and .conclusion != "skipped" and .conclusion != "neutral") | "\(.id) \(.name)"')
[ -n "$jobs" ] || { echo "every job succeeded"; exit 1; }
while read -r id name; do
  said=$(gh api "repos/$repo/check-runs/$id/annotations" --jq '.[].message')
  if [[ $said == *"not acquired by Runner"* ]]; then
    echo "no machine: $name"
  else
    echo "not for want of a machine: $name"; exit 1
  fi
done <<< "$jobs"

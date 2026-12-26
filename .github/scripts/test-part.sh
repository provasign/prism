#!/usr/bin/env bash
# test-part.sh <part> [go test flags]: runs one share of the tests, for a
# platform whose machines are slow. "core-1" and "core-2" are every other
# test of internal/core, which takes longer than all else together; "others"
# is every other package. Without a part, everything.
set -euo pipefail
part=${1-}
[ $# -eq 0 ] || shift
case "$part" in
  "") go test ./... "$@" ;;
  others)
    # shellcheck disable=SC2046 # a list of packages
    go test $(go list ./... | grep -v '/internal/core$') "$@" ;;
  core-1 | core-2)
    all=$(go test -list '^(Test|Example|Fuzz)' ./internal/core | grep -E '^(Test|Example|Fuzz)')
    mine=$(awk -v rest=$((${part#core-} - 1)) 'NR % 2 == rest' <<< "$all")
    echo "$part: $(wc -l <<< "$mine" | tr -d ' ') of $(wc -l <<< "$all" | tr -d ' ') tests of internal/core"
    go test ./internal/core -run "^($(paste -sd '|' - <<< "$mine"))\$" "$@" ;;
  *) echo "no such part: $part"; exit 2 ;;
esac

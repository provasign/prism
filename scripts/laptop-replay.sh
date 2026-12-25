#!/usr/bin/env bash
# Laptop replay: the same commands on the same checkouts with two prism
# binaries, and a byte comparison of what they print. It is the gate for
# "answers on a laptop with no link server do not change".
#
#   scripts/laptop-replay.sh <baseline-prism> <candidate-prism> [corpus-root]
#
# corpus-root (default /tmp/ci-corpus) holds the checkouts that
# research/harness/scoring/ci_invariants.py fetches; run that first. The
# commands are in scripts/laptop-replay.commands: a "[name]" line starts a
# checkout, each following line is the arguments of one prism command.
# A checkout that is not in corpus-root is reported and skipped.
#
#   ONLY="gin gson" scripts/laptop-replay.sh old new     # some checkouts
#   KEEP=1 ...                                           # keep the outputs
#
# Each checkout is copied once. The baseline indexes the copy and answers,
# the index is deleted, and the candidate does the same in the same
# directory, so paths in the answers are equal. No workspace server and no
# linked repository is configured in the copy. Exit 0: every answer equal,
# and the baseline answered every command.
set -uo pipefail
BASE=${1:?baseline prism binary}
CAND=${2:?candidate prism binary}
ROOT=${3:-/tmp/ci-corpus}
HERE=$(cd "$(dirname "$0")" && pwd)
CMDS=${COMMANDS:-$HERE/laptop-replay.commands}
WORK=$(mktemp -d)
[ -n "${KEEP:-}" ] || trap 'rm -rf "$WORK"' EXIT
export PRISM_NO_PROGRESS=1
unset PRISM_WORKSPACE_SERVER PRISM_LINK_TOKEN

for b in "$BASE" "$CAND"; do
	[ -x "$b" ] || { echo "not an executable: $b"; exit 2; }
done
echo "baseline:  $("$BASE" --version 2>&1 | head -1)  ($BASE)"
echo "candidate: $("$CAND" --version 2>&1 | head -1)  ($CAND)"

# answers <binary> <side> <name>: index the copy, then run its commands.
answers() {
	local bin=$1 side=$2 name=$3 dir=$WORK/src/$3 out=$WORK/$2/$3 n=0 line
	mkdir -p "$out"
	rm -rf "$dir/.grove" "$dir/.prism"
	(cd "$dir" && "$bin" index --allow-heuristic >"$out/index.log" 2>&1)
	case $? in 0 | 3) ;; *) echo "  $side: index failed, see $out/index.log"; return 1 ;; esac
	while IFS= read -r line; do
		n=$((n + 1))
		# shellcheck disable=SC2086
		(cd "$dir" && "$bin" $line --format text >"$out/$n.txt" 2>&1; echo "exit $?" >>"$out/$n.txt")
	done <"$WORK/cmds/$name"
}

# Split the commands file by checkout.
mkdir -p "$WORK/cmds" "$WORK/src"
name=""
names=()
while IFS= read -r line || [ -n "$line" ]; do
	case $line in
	"" | \#*) ;;
	\[*\]) name=${line#[}; name=${name%]}; names+=("$name"); : >"$WORK/cmds/$name" ;;
	*) [ -n "$name" ] && echo "$line" >>"$WORK/cmds/$name" ;;
	esac
done <"$CMDS"

same=0 differ=0 skipped=0 noanswer=0
for name in "${names[@]}"; do
	if [ -n "${ONLY:-}" ] && ! echo " $ONLY " | grep -q " $name "; then continue; fi
	if [ ! -d "$ROOT/$name" ]; then
		echo "SKIP  $name: no checkout at $ROOT/$name"
		skipped=$((skipped + 1))
		continue
	fi
	cp -R "$ROOT/$name" "$WORK/src/$name"
	answers "$BASE" base "$name" && answers "$CAND" cand "$name" || { differ=$((differ + 1)); continue; }
	n=0
	while IFS= read -r line; do
		n=$((n + 1))
		if [ "$(tail -1 "$WORK/base/$name/$n.txt")" != "exit 0" ]; then
			noanswer=$((noanswer + 1))
			echo "NOANSWER  $name: prism $line  ($(head -1 "$WORK/base/$name/$n.txt" | cut -c1-120))"
		elif cmp -s "$WORK/base/$name/$n.txt" "$WORK/cand/$name/$n.txt"; then
			same=$((same + 1))
		else
			differ=$((differ + 1))
			echo "DIFF  $name: prism $line"
			diff "$WORK/base/$name/$n.txt" "$WORK/cand/$name/$n.txt" | head -20
		fi
	done <"$WORK/cmds/$name"
	echo "done  $name: $n command(s)"
	rm -rf "$WORK/src/$name"
done
echo "equal $same, different $differ, no answer from the baseline $noanswer, checkouts skipped $skipped"
[ -n "${KEEP:-}" ] && echo "outputs kept in $WORK"
[ "$differ" = 0 ] && [ "$noanswer" = 0 ] && [ "$same" -gt 0 ]

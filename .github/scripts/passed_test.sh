#!/usr/bin/env bash
# passed_test.sh: passed.sh against every state its answers can be in, with
# a gh that says what each case gives it.
set -euo pipefail
here=$(cd "$(dirname "$0")" && pwd)
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
cat > "$tmp/gh" <<'GH'
#!/usr/bin/env bash
case "$*" in
  *workflows/ci.yml*) echo "$CI" ;;
  *workflows/invariants.yml*) echo "$INVARIANTS" ;;
  *workflows/macos-arm64.yml*) echo "$MAC" ;;
  */statuses*) echo "$HERE" ;;
  *runs/7/jobs*) echo "70 Test (macos-latest)" ;;
  *check-runs/70/annotations*) echo "$WHY" ;;
  *) echo "unexpected: gh $*" >&2; exit 1 ;;
esac
GH
chmod +x "$tmp/gh"
bad=0
# want <exit> <name>, with the answers in the environment
want() {
  local rc=0
  PATH="$tmp:$PATH" bash "$here/passed.sh" 0123456789012345678901234567890123456789 > "$tmp/out" 2>&1 || rc=$?
  if [ "$rc" != "$1" ]; then echo "FAIL: $2: exit $rc, want $1"; cat "$tmp/out"; bad=1; fi
}
ok="completed success 7 url"
none="The job was not acquired by Runner of type hosted even after multiple attempts"
export CI="$ok" INVARIANTS="$ok" MAC="$ok" HERE="" WHY=""
want 0 "all at GitHub"
MAC="queued null 7 url" want 1 "no Mac yet"
MAC="" want 1 "the Mac's workflow never ran"
MAC="queued null 7 url" HERE="success 25 packages" want 0 "GitHub's Mac waits, ours passed"
MAC="completed cancelled 7 url" WHY="$none" HERE="success 25 packages" want 0 "GitHub had none, ours passed"
MAC="completed cancelled 7 url" WHY="$none" want 1 "GitHub had none, and nobody ran it"
MAC="completed failure 7 url" WHY="Process completed with exit code 1." HERE="success 25 packages" want 1 "failed at GitHub, passed here"
HERE="failure tests failed" want 1 "passed at GitHub, failed here"
HERE="pending" want 1 "still running here"
CI="completed failure 7 url" HERE="success 25 packages" want 1 "the other tests failed"
CI="queued null 7 url" HERE="success 25 packages" want 1 "the other tests are not done"
CI="" want 1 "never pushed to main"
INVARIANTS="completed failure 7 url" want 1 "the engine check failed"
[ "$bad" = 0 ] && echo "passed.sh: every case as it should be"
exit $bad

#!/bin/bash
# usage: gen.sh prism|syft|trivy|cdxgen [corpus...]
S=${BOM_WORK:?Set BOM_WORK to the directory containing corpus and bin}
OUT=$S/out; mkdir -p "$OUT" "$S/work" || exit 1
PRISM=${PRISM_BIN:-$S/bin/prism}
TRIVY_IMAGE=${TRIVY_IMAGE:-aquasec/trivy:0.77.0}
CDXGEN_IMAGE=${CDXGEN_IMAGE:-ghcr.io/cyclonedx/cdxgen:v13.2.0}
tool=$1; shift
list=${*:-$(awk '{print $1}' "$(dirname "$0")/corpora.txt")}
failed=0
now() { python3 -c 'import time;print(time.time())'; }
el() { python3 -c "import time;print(f'{time.time()-$1:.1f}')"; }
for n in $list; do
  [[ $n =~ ^[[:alnum:]_.-]+$ && $n != .* ]] || exit 2
  d=$S/corpus/$n
  [[ -d $d ]] || exit 2
  s=$(now)
  case $tool in
    prism)  "$PRISM" index "$d" > "$OUT/$n.prism-index.log" 2>&1; rc=$?
            echo "index rc=$rc $(el "$s")" > "$OUT/$n.prism-index.time"
            if ((rc == 0)); then
              s=$(now); "$PRISM" sbom --dir "$d" --format cyclonedx > "$OUT/$n.prism.json" 2> "$OUT/$n.prism.err"; rc=$?
            fi ;;
    syft)   SYFT_JAVASCRIPT_INCLUDE_DEV_DEPENDENCIES=true SYFT_JAVA_USE_NETWORK=true SYFT_JAVA_RESOLVE_TRANSITIVE_DEPENDENCIES=true SYFT_JAVA_USE_MAVEN_LOCAL_REPOSITORY=true SYFT_GOLANG_SEARCH_LOCAL_MOD_CACHE_LICENSES=true SYFT_GOLANG_SEARCH_REMOTE_LICENSES=true \
              syft scan "dir:$d" --exclude './.prism/**' --exclude './.grove/**' -o "cyclonedx-json=$OUT/$n.syft.json" -q 2> "$OUT/$n.syft.err"; rc=$? ;;
    trivy)  docker run --rm -v "$d:/src:ro" -v "$HOME/.cache/trivy-cmp:/root/.cache/trivy" -v "$HOME/.m2:/root/.m2:ro" "$TRIVY_IMAGE" fs --format cyclonedx --scanners license --include-dev-deps --list-all-pkgs --skip-dirs /src/.prism --skip-dirs /src/.grove /src > "$OUT/$n.trivy.json" 2> "$OUT/$n.trivy.err"; rc=$? ;;
    cdxgen) w=$(mktemp -d "$S/work/$n.XXXXXX") || exit 1
            rsync -a --exclude .prism --exclude .grove "$d/" "$w/" &&
            docker run --rm -v "$w:/app" -v "$OUT:/out" "$CDXGEN_IMAGE" -r /app -o "/out/$n.cdxgen.json" --spec-version 1.6 > "$OUT/$n.cdxgen.log" 2>&1; rc=$?
            rm -rf -- "$w" ;;
    *) exit 2 ;;
  esac
  echo "rc=$rc $(el "$s")" > "$OUT/$n.$tool.time"
  echo "$(date +%T) $n $tool $(cat "$OUT/$n.$tool.time")"
  if ((rc != 0)); then failed=1; fi
done
exit "$failed"

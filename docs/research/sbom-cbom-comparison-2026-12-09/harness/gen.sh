#!/bin/bash
# usage: gen.sh prism|syft|trivy|cdxgen [corpus...]
S=/private/tmp/claude-501/s/313679434905/scratchpad
OUT=$S/out; mkdir -p $OUT $S/work
PRISM=$S/bin/prism
tool=$1; shift
list=${@:-$(awk '{print $1}' $S/h/corpora.txt)}
now() { python3 -c 'import time;print(time.time())'; }
el() { python3 -c "import time;print(f'{time.time()-$1:.1f}')"; }
for n in $list; do
  d=$S/corpus/$n
  s=$(now)
  case $tool in
    prism)  $PRISM index $d > $OUT/$n.prism-index.log 2>&1; echo "index rc=$? $(el $s)" > $OUT/$n.prism-index.time
            s=$(now); $PRISM sbom --dir $d --format cyclonedx > $OUT/$n.prism.json 2> $OUT/$n.prism.err; rc=$? ;;
    syft)   SYFT_JAVASCRIPT_INCLUDE_DEV_DEPENDENCIES=true SYFT_JAVA_USE_NETWORK=true SYFT_JAVA_RESOLVE_TRANSITIVE_DEPENDENCIES=true SYFT_JAVA_USE_MAVEN_LOCAL_REPOSITORY=true SYFT_GOLANG_SEARCH_LOCAL_MOD_CACHE_LICENSES=true SYFT_GOLANG_SEARCH_REMOTE_LICENSES=true \
              syft scan dir:$d --exclude './.prism/**' --exclude './.grove/**' -o cyclonedx-json=$OUT/$n.syft.json -q 2> $OUT/$n.syft.err; rc=$? ;;
    trivy)  docker run --rm -v $d:/src:ro -v $HOME/.cache/trivy-cmp:/root/.cache/trivy -v $HOME/.m2:/root/.m2:ro aquasec/trivy:latest fs --format cyclonedx --scanners license --include-dev-deps --list-all-pkgs --skip-dirs /src/.prism --skip-dirs /src/.grove /src > $OUT/$n.trivy.json 2> $OUT/$n.trivy.err; rc=$? ;;
    cdxgen) w=$S/work/$n; rm -rf $w; rsync -a --exclude .prism --exclude .grove $d/ $w/
            docker run --rm -v $w:/app -v $OUT:/out ghcr.io/cyclonedx/cdxgen:latest -r /app -o /out/$n.cdxgen.json --spec-version 1.6 > $OUT/$n.cdxgen.log 2>&1; rc=$?
            rm -rf $w ;;
  esac
  echo "rc=$rc $(el $s)" > $OUT/$n.$tool.time
  echo "$(date +%T) $n $tool rc=$rc $(cat $OUT/$n.$tool.time)"
done

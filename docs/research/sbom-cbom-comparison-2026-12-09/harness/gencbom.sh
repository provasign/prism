#!/bin/bash
# usage: gencbom.sh prism|cbomkit|cdxgen [corpus...]
S=/private/tmp/claude-501/s/313679434905/scratchpad
OUT=$S/cbom; mkdir -p $OUT $S/work
PRISM=$S/bin/prism
tool=$1; shift
list=${@:-$(awk '{print $1}' $S/h/cbom-corpora.txt)}
now() { python3 -c 'import time;print(time.time())'; }
el() { python3 -c "import time;print(f'{time.time()-$1:.1f}')"; }
for n in $list; do
  d=$S/corpus/$n; s=$(now)
  case $tool in
    prism)   [ -d $d/.prism ] || $PRISM index $d > $OUT/$n.prism-index.log 2>&1
             s=$(now); $PRISM cbom --dir $d --format cyclonedx > $OUT/$n.prism.json 2> $OUT/$n.prism.err; rc=$?
             $PRISM cbom --dir $d --format json > $OUT/$n.prism.sites.json 2>/dev/null ;;
    cbomkit) w=$S/work/cbk-$n; rm -rf $w; rsync -a --exclude .prism --exclude .grove --exclude .git $d/ $w/; rm -rf $OUT/$n.cbomkit; mkdir -p $OUT/$n.cbomkit; chmod -R a+rwX $w $OUT/$n.cbomkit
             docker run --rm -e GITHUB_WORKSPACE=/src -e CBOMKIT_OUTPUT_DIR=/out -e CBOMKIT_JAVA_REQUIRE_BUILD=false -v $w:/src -v $OUT/$n.cbomkit:/out ghcr.io/cbomkit/cbomkit-action:latest > $OUT/$n.cbomkit.log 2>&1; rc=$?; rm -rf $w ;;
    cdxgen)  w=$S/work/cdc-$n; rm -rf $w; rsync -a --exclude .prism --exclude .grove $d/ $w/
             docker run --rm -v $w:/app -v $OUT:/out ghcr.io/cyclonedx/cdxgen:latest -r /app --include-crypto --spec-version 1.6 -o /out/$n.cdxgen.json > $OUT/$n.cdxgen.log 2>&1; rc=$?; rm -rf $w ;;
  esac
  echo "rc=$rc $(el $s)" > $OUT/$n.$tool.time
  echo "$(date +%T) $n $tool rc=$rc $(cat $OUT/$n.$tool.time)"
done

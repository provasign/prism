#!/bin/bash
# Fresh set: qelens, cdxgen, CBOMkit (no build), CodeQL (Python; Java build-mode=none baseline).
B=/private/tmp/claude-501/s/105085785202/scratchpad/cbom2; T=$B/tools; C=/private/tmp/claude-501/s/105085785202/scratchpad/cbom3
O=$C/out; mkdir -p $O/db; Q=$T/codeql/qlpacks/codeql
export JAVA_HOME=/opt/homebrew/opt/openjdk/libexec/openjdk.jdk/Contents/Home
JQ=$(ls -d $Q/java-queries/*/experimental/quantum/InventorySlices); PQ=$(ls -d $Q/python-queries/*/experimental/cryptography/inventory/new_models)
ALL=$(cut -d' ' -f1 $C/repos.txt)
lang() { case $1 in eladmin|cryptomator|xpipe) echo java;; borg|django-allauth|cowrie) echo python;; esac; }
for r in $ALL; do d=$C/corpus/$r
  s=$(date +%s); (cd $d && $T/qelens/bin/cbom scan -p . -f cyclonedx > $O/$r.qelens.json 2> $O/$r.qelens.err); echo "$r qelens rc=$? $(( $(date +%s)-s ))s" >> $O/log.txt
  s=$(date +%s); w="$C/work/cdc-$r"; rm -rf "$w"; mkdir -p $C/work; rsync -a --exclude .prism --exclude .grove --exclude .git $d/ "$w"/
  docker run --rm -e ATOM_MAX_HEAP=6g -v "$w":/app -v $O:/out ghcr.io/cyclonedx/cdxgen:latest -r /app --include-crypto --spec-version 1.6 -o /out/$r.cdxgen.json > $O/$r.cdxgen.log 2>&1; echo "$r cdxgen rc=$? $(( $(date +%s)-s ))s" >> $O/log.txt; rm -rf "$w"
  s=$(date +%s); w="$C/work/cbk-$r"; o="$O/$r.cbomkit"; rm -rf "$w" "$o"; rsync -a --exclude .prism --exclude .grove --exclude .git $d/ "$w"/; mkdir -p "$o"; chmod -R a+rwX "$w" "$o"
  docker run --rm -e GITHUB_WORKSPACE=/src -e CBOMKIT_OUTPUT_DIR=/out -e CBOMKIT_JAVA_REQUIRE_BUILD=false -v "$w":/src -v "$o":/out ghcr.io/cbomkit/cbomkit-action:latest > "$o".log 2>&1; echo "$r cbomkit rc=$? $(( $(date +%s)-s ))s" >> $O/log.txt; rm -rf "$w"
  l=$(lang $r); [ -n "$l" ] || continue; s=$(date +%s)
  extra=""; [ $l = java ] && extra="--build-mode=none"
  $T/codeql/codeql database create $O/db/$r-nobuild --language=$l $extra --source-root=$d --overwrite > $O/$r.codeql-db.log 2>&1; rc=$?
  q=$JQ; [ $l = python ] && q=$PQ
  if [ $l = java ]; then $T/codeql/codeql database analyze $O/db/$r-nobuild $q --format=csv --output=/dev/null --threads=0 > $O/$r.codeql-an.log 2>&1
    : > $O/$r.codeql.csv; for b in $(find $O/db/$r-nobuild/results -name '*.bqrs'); do n=$(basename $b .bqrs); $T/codeql/codeql bqrs decode --format=csv $b | sed "s/^/$n,/" >> $O/$r.codeql.csv; done
  else $T/codeql/codeql database analyze $O/db/$r-nobuild $q --format=sarif-latest --output=$O/$r.codeql.sarif --threads=0 > $O/$r.codeql-an.log 2>&1; fi
  echo "$r codeql($l) db=$rc analyze=$? $(( $(date +%s)-s ))s" >> $O/log.txt
done
echo DONE >> $O/log.txt

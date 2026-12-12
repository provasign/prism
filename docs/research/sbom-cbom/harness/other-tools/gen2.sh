#!/bin/bash
# usage: gen2.sh prism|osv|sbomtool|github [corpus...]   (corpora and truth from the 12-09 run, read-only)
O=/private/tmp/claude-501/s/313679434905/scratchpad
N=/private/tmp/claude-501/s/105085785202/scratchpad
OUT=$N/out; W=$N/work
tool=$1; shift
list=${@:-$(awk '{print $1}' $N/h/corpora.txt)}
for n in $list; do
  d=$O/corpus/$n; s=$(date +%s)
  case $tool in
    prism)  prism index $d > $OUT/$n.prism-index.log 2>&1
            prism sbom --dir $d --format cyclonedx > $OUT/$n.prism.json 2> $OUT/$n.prism.err; rc=$? ;;
    prismr) prism sbom --dir $d --format cyclonedx --resolve > $OUT/$n.prismr.json 2> $OUT/$n.prismr.err; rc=$? ;;
    prismrf) prism sbom --dir $d --format cyclonedx --resolve --fixtures > $OUT/$n.prismrf.json 2> $OUT/$n.prismrf.err; rc=$? ;;
    osv)    rm -rf $W/$n; rsync -a --exclude .prism --exclude .grove --exclude .git $d/ $W/$n/
            osv-scanner scan source -r --all-packages --format cyclonedx-1-6 --output $OUT/$n.osv.json $W/$n > $OUT/$n.osv.err 2>&1; rc=$?
            rm -rf $W/$n ;;
    sbomtool) rm -rf $W/$n $W/$n-m; rsync -a --exclude .prism --exclude .grove --exclude .git $d/ $W/$n/; mkdir -p $W/$n-m
            sbom-tool generate -b $W/$n -bc $W/$n -m $W/$n-m -pn $n -pv 1 -ps cmp -nsb https://example.invalid -V Warning > $OUT/$n.sbomtool.err 2>&1; rc=$?
            python3 $N/h/spdx2cdx.py $W/$n-m/_manifest/spdx_2.2/manifest.spdx.json $OUT/$n.sbomtool.json 2>>$OUT/$n.sbomtool.err
            cp $W/$n-m/_manifest/spdx_2.2/manifest.spdx.json $OUT/$n.sbomtool.spdx.json 2>/dev/null
            rm -rf $W/$n $W/$n-m ;;
    github) r=$(awk -v n=$n '$1==n{print $2}' $N/h/urls.txt | sed -E 's#https://github.com/##; s#\.git$##')
            gh api repos/$r/dependency-graph/sbom > $OUT/$n.github.spdx.json 2> $OUT/$n.github.err; rc=$?
            gh api repos/$r/commits/HEAD --jq '.sha + " " + .commit.committer.date' > $OUT/$n.github.head 2>>$OUT/$n.github.err
            [ $rc = 0 ] && python3 $N/h/spdx2cdx.py $OUT/$n.github.spdx.json $OUT/$n.github.json ;;
  esac
  echo "rc=$rc $(( $(date +%s)-s ))s" > $OUT/$n.$tool.time
  echo "$(date +%T) $n $tool $(cat $OUT/$n.$tool.time)"
done

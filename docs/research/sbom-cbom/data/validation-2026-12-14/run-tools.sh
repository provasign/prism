#!/bin/sh
# Validation set 2026-12-14: Prism v2.8.0 (release), frozen candidate (wt-jose 366a971), Bearer 2.1.3 + Cycode pqc-rules c786dd3.
set -u
V=/private/tmp/claude-501/s/105085785202/scratchpad/cbom4
for r in $(cut -d' ' -f1 $V/repos.txt); do
  [ -d $V/work/prism-$r ] || cp -R $V/corpus/$r $V/work/prism-$r
  /private/tmp/claude-501/s/105085785202/scratchpad/cbom3/bin/prism-v2.8.0-darwin-arm64 cbom --dir $V/work/prism-$r --format json > $V/out/$r.v280.sites.json 2> $V/out/$r.v280.err
  /private/tmp/claude-501/s/105085785202/scratchpad/cbom3/bin/prism-v2.8.0-darwin-arm64 cbom --dir $V/work/prism-$r --format cyclonedx > $V/out/$r.v280.prism.json 2>> $V/out/$r.v280.err
  $V/bin/prism-cand cbom --dir $V/work/prism-$r --format json > $V/out/$r.cand.sites.json 2> $V/out/$r.cand.err
  $V/bin/prism-cand cbom --dir $V/work/prism-$r --format cyclonedx > $V/out/$r.cand.prism.json 2>> $V/out/$r.cand.err
  bearer scan $V/corpus/$r --external-rule-dir /private/tmp/claude-501/s/105085785202/scratchpad/cbom3/tools/pqc-rules/rules --disable-default-rules --format json --output $V/out/$r.bearer.json --quiet --exit-code 0 --skip-path node_modules > $V/out/$r.bearer.err 2>&1
  echo "$r done"
done

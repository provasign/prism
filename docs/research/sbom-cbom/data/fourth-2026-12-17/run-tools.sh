#!/bin/sh
# Fourth set 2026-12-17: the v2.9.0 code (the third set's frozen candidate, wt-jose e3f7be3), Prism v2.12.0 (release),
# the frozen candidate (cbom-gaps ff924d6), and Bearer 2.1.3 + Cycode pqc-rules c786dd3. Run only after the reference
# was final. Each build gets its own git checkout at the pinned commit (work/<build>-<repo>), as in the earlier sets
# the tools ran on git checkouts; a first run on copies without .git gave no output for two repositories (Prism takes
# a directory with no .git and no root build manifest as no project) and is not used.
set -u
V=/private/tmp/claude-501/s/105085785202/scratchpad/cbom6
while read r n sha dt; do
  c=$V/clones/$(echo $n | tr / _)
  [ "$(git -C $c rev-parse HEAD)" = "$sha" ] || { echo "$r: clone not at $sha"; exit 1; }
  for b in v2.9.0-code v2.12.0 cand; do
    w=$V/work/$b-$r; [ -d $w ] || cp -R $c $w
    $V/bin/prism-$b cbom --dir $w --format json > $V/out/$r.$b.sites.json 2> $V/out/$r.$b.err
    $V/bin/prism-$b cbom --dir $w --format cyclonedx > $V/out/$r.$b.prism.json 2>> $V/out/$r.$b.err
  done
  w=$V/work/bearer-$r; [ -d $w ] || cp -R $c $w
  (cd $w && bearer scan . --external-rule-dir /private/tmp/claude-501/s/105085785202/scratchpad/cbom3/tools/pqc-rules/rules --disable-default-rules --format json --output $V/out/$r.bearer.json --quiet --exit-code 0 --skip-path node_modules > $V/out/$r.bearer.err 2>&1)
  echo "$r done"
done < $V/repos.txt

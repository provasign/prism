#!/bin/bash
C=/private/tmp/claude-501/s/105085785202/scratchpad/cbom3; O=$C/out-build; mkdir -p $O/db
T=$C/../cbom2/tools/codeql/codeql; Q=$C/../cbom2/tools/codeql/qlpacks/codeql
JQ=$(ls -d $Q/java-queries/*/experimental/quantum/InventorySlices)
J17=/opt/homebrew/opt/openjdk@17/libexec/openjdk.jdk/Contents/Home; J27=/opt/homebrew/opt/openjdk/libexec/openjdk.jdk/Contents/Home
for r in eladmin cryptomator xpipe; do
  case $r in
    eladmin) JH=$J17; CMD="mvn -B -q -DskipTests -Dmaven.javadoc.skip=true clean compile";;
    cryptomator) JH=$J27; CMD="mvn -B -q -DskipTests -Dmaven.javadoc.skip=true clean compile";;
    xpipe) JH=$J27; CMD="./gradlew --no-daemon -q compileJava";;
  esac
  export JAVA_HOME=$JH; w=$C/work/build-$r; rm -rf $w; rsync -a --exclude .git $C/corpus/$r/ $w/
  s=$(date +%s); (cd $w && $CMD) > $O/$r.build.log 2>&1; echo "$r build rc=$? $(( $(date +%s)-s ))s classes=$(find $w -name '*.class' | wc -l)" >> $O/log.txt
  s=$(date +%s); $T database create $O/db/$r --language=java --source-root=$w --command="$CMD" --overwrite > $O/$r.codeql-db.log 2>&1; rc=$?
  $T database analyze $O/db/$r $JQ --format=csv --output=/dev/null --threads=0 > $O/$r.codeql-an.log 2>&1
  : > $O/$r.codeql.csv; for b in $(find $O/db/$r/results -name '*.bqrs'); do n=$(basename $b .bqrs); $T bqrs decode --format=csv --entities=url $b | sed "s/^/$n,/" >> $O/$r.codeql.csv; done
  echo "$r codeql-build db=$rc rows=$(grep -c file:// $O/$r.codeql.csv) $(( $(date +%s)-s ))s" >> $O/log.txt
  # CBOMkit on the compiled copy (build required)
  s=$(date +%s); cw=$C/work/cbkb-$r; o=$O/$r.cbomkit; rm -rf $cw $o; rsync -a $w/ $cw/; mkdir -p $o; chmod -R a+rwX $cw $o
  docker run --rm -e GITHUB_WORKSPACE=/src -e CBOMKIT_OUTPUT_DIR=/out -v $cw:/src -v $o:/out ghcr.io/cbomkit/cbomkit-action:latest > $o.log 2>&1
  echo "$r cbomkit-build rc=$? $(( $(date +%s)-s ))s" >> $O/log.txt; rm -rf $cw
done
echo DONE >> $O/log.txt

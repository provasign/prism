#!/bin/bash
C=/private/tmp/claude-501/s/105085785202/scratchpad/cbom3; O=$C/out-build; L=$C/tools/codeql-linux/codeql
for r in eladmin cryptomator xpipe; do
  case $r in
    eladmin) IMG=maven:3-eclipse-temurin-17; CMD="mvn -B -q -f eladmin/pom.xml -DskipTests -Dmaven.javadoc.skip=true clean compile";;
    cryptomator) IMG=maven:3-eclipse-temurin-27; CMD="mvn -B -q -DskipTests -Dmaven.javadoc.skip=true clean compile";;
    xpipe) IMG=maven:3-eclipse-temurin-27; CMD="./gradlew --no-daemon -q compileJava";;
  esac
  w=$C/work/cqd-$r; rm -rf $w $O/dbd-$r; rsync -a --exclude .git $C/corpus/$r/ $w/; mkdir -p $O/dbd-$r
  s=$(date +%s)
  docker run --rm --platform linux/amd64 -v $w:/src -v $L:/codeql:ro -v $O/dbd-$r:/db -v $HOME/.m2:/root/.m2 -w /src $IMG bash -c "
    /codeql/codeql database create /db/db --language=java --source-root=/src --command='$CMD' --overwrite > /db/create.log 2>&1; echo create=\$?;
    Q=\$(ls -d /codeql/qlpacks/codeql/java-queries/*/experimental/quantum/InventorySlices);
    /codeql/codeql database analyze /db/db \$Q --format=csv --output=/dev/null --threads=0 > /db/analyze.log 2>&1; echo analyze=\$?;
    for b in \$(find /db/db/results -name '*.bqrs'); do n=\$(basename \$b .bqrs); /codeql/codeql bqrs decode --format=csv --entities=url \$b | sed \"s/^/\$n,/\"; done > /db/codeql.csv" > $O/$r.codeqld.log 2>&1
  cp $O/dbd-$r/codeql.csv $O/$r.codeql.csv 2>/dev/null
  echo "$r codeql-docker $(tr '\n' ' ' < $O/$r.codeqld.log) rows=$(grep -c file:// $O/$r.codeql.csv 2>/dev/null) $(( $(date +%s)-s ))s" >> $O/log2.txt
  if [ $r = eladmin ]; then
    b=$C/work/build-eladmin; rm -rf $b; rsync -a --exclude .git $C/corpus/eladmin/ $b/
    (cd $b/eladmin && JAVA_HOME=/opt/homebrew/opt/openjdk@17/libexec/openjdk.jdk/Contents/Home mvn -B -q -DskipTests -Dmaven.javadoc.skip=true clean compile) > $O/eladmin.build2.log 2>&1
    echo "eladmin build2 rc=$? classes=$(find $b -name '*.class' | wc -l)" >> $O/log2.txt
    cw=$C/work/cbkb-eladmin; o=$O/eladmin.cbomkit; rm -rf $cw $o; rsync -a $b/ $cw/; mkdir -p $o; chmod -R a+rwX $cw $o
    docker run --rm -e GITHUB_WORKSPACE=/src -e CBOMKIT_OUTPUT_DIR=/out -v $cw:/src -v $o:/out ghcr.io/cbomkit/cbomkit-action:latest > $o.log 2>&1
    echo "eladmin cbomkit-build rc=$?" >> $O/log2.txt; rm -rf $cw
  fi
done
echo DONE >> $O/log2.txt

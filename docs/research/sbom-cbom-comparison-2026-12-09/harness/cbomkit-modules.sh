#!/bin/bash
# CBOMkit per Maven module; merge into cbom/<n>.cbomkit/cbom.json with module-prefixed locations
S=/private/tmp/claude-501/s/313679434905/scratchpad
n=$1; src=$S/corpus/$n; w=$S/work/cbkm-$n; rm -rf $w; rsync -a --exclude .prism --exclude .grove --exclude .git $src/ $w/
parts=$S/cbom/$n.cbomkit-parts; rm -rf $parts; mkdir -p $parts
for pom in $(cd $w && find . -name pom.xml -not -path '*/target/*' -not -path '*/src/test/*' | sort); do
  m=$(dirname $pom | sed 's|^\./||; s|^\.$||'); [ -d "$w/$m/src" ] || continue
  o=$parts/$(echo "${m:-root}" | tr / _); mkdir -p $o; chmod -R a+rwX $o $w
  docker run --rm -e GITHUB_WORKSPACE=/src -e CBOMKIT_OUTPUT_DIR=/out -e CBOMKIT_JAVA_REQUIRE_BUILD=false -v $w/$m:/src -v $o:/out ghcr.io/cbomkit/cbomkit-action:latest > /dev/null 2>&1
  echo "${m:-root}" > $o/module.txt
done
python3 - "$parts" "$S/cbom/$n.cbomkit" <<'PY'
import json,glob,os,sys
parts,dst=sys.argv[1],sys.argv[2]; os.makedirs(dst,exist_ok=True)
comps=[]
for d in sorted(glob.glob(parts+"/*")):
    m=open(d+"/module.txt").read().strip(); m="" if m=="root" else m+"/"
    for f in glob.glob(d+"/*.json"):
        for c in json.load(open(f)).get("components",[]):
            for o in (c.get("evidence") or {}).get("occurrences") or []:
                loc=o.get("location","")
                o["location"]="src/"+m+(loc[4:] if loc.startswith("src/") else loc)
            comps.append(c)
json.dump({"bomFormat":"CycloneDX","specVersion":"1.6","components":comps},open(dst+"/cbom.json","w"))
print(len(comps),"components")
PY
rm -rf $w

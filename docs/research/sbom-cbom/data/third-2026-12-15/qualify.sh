#!/bin/bash
# Same rule as the fresh and validation sets: rank order, licence present, 5-80 files using a crypto API; first 3 per language.
S=/private/tmp/claude-501/s/105085785202/scratchpad; cd $S/cbom5
count() { lang=$1; d=$2; case $lang in
go) grep -rlE --include='*.go' '"(crypto/[a-z0-9/]+|golang.org/x/crypto/[a-z0-9/]+)"' $d 2>/dev/null | grep -v /vendor/ | wc -l;;
java) grep -rlE --include='*.java' 'javax\.crypto|java\.security\.(MessageDigest|Signature|KeyPairGenerator|KeyFactory|SecureRandom|spec|interfaces|KeyStore)|javax\.net\.ssl' $d 2>/dev/null | wc -l;;
python) grep -rlE --include='*.py' '^\s*(import|from)\s+(hashlib|hmac|ssl|secrets|cryptography|Crypto|nacl|bcrypt)\b' $d 2>/dev/null | wc -l;;
typescript) grep -rlE --include='*.ts' --include='*.js' --include='*.tsx' --include='*.mjs' "from ['\"](node:)?crypto['\"]|require\(['\"](node:)?crypto['\"]\)|crypto\.subtle|webcrypto" $d 2>/dev/null | grep -v node_modules | grep -v '\.min\.js' | wc -l;;
esac; }
for L in go java python typescript; do
  got=0
  grep "^$L " walk.txt | while read lang n; do
    [ $got -ge 3 ] && break
    lic=$(awk -F'\t' -v n="$n" '$2==n{print $5; exit}' $S/fresh/topics.tsv)
    d=clones/$(echo $n | tr / _)
    [ -d $d ] || git clone -q --depth 1 https://github.com/$n $d 2>/dev/null
    c=$(count $lang $d | tr -d ' ')
    q=""; if [ -n "$lic" ] && [ "$lic" != none ] && [ "$lic" != other ] && [ "$c" -ge 5 ] && [ "$c" -le 80 ]; then q=QUALIFIES; got=$((got+1)); fi
    echo "$lang $n lic=$lic files=$c $q"
  done
done

"""Blind mixed-tool precision round on the 2026-12-14 fresh set: up to 100 claims per tool, seed 202612141."""
import json, re, os, glob, csv, random, sys
C = '/private/tmp/claude-501/s/105085785202/scratchpad/cbom3'; O = C + '/out'
sys.path.insert(0, C); from extract import rel, KEYFILE
repos = [l.split()[0] for l in open(C + '/repos.txt')]
pool = {'prism': [], 'cbomkit': [], 'codeql': [], 'qelens': []}
def cdx(tool, r, paths, strip=''):
    for p in paths:
        if not os.path.exists(p) or os.path.getsize(p) == 0: continue
        for c in json.load(open(p)).get('components', []):
            if c.get('type') not in (None, 'cryptographic-asset'): continue
            cp = c.get('cryptoProperties') or {}
            claim = {'name': c.get('name')}
            for k in ('assetType', 'algorithmProperties', 'protocolProperties', 'certificateProperties', 'relatedCryptoMaterialProperties'):
                if cp.get(k): claim[k] = cp[k]
            if 'algorithmProperties' in claim:
                claim['algorithmProperties'] = {k: v for k, v in claim['algorithmProperties'].items() if k not in ('executionEnvironment', 'implementationPlatform', 'nistQuantumSecurityLevel')}
            for o in (c.get('evidence') or {}).get('occurrences') or []:
                f = rel(r, o.get('location', ''))
                if strip and f.startswith(strip): f = f[len(strip):]
                if not o.get('line') or KEYFILE.search(f) or not os.path.isfile(f'{C}/corpus/{r}/{f}'): continue
                pool[tool].append({'repo': r, 'file': f, 'line': o['line'], 'claim': claim})
for r in repos:
    cdx('prism', r, [f'{O}/{r}.prism.json'])
    cdx('cbomkit', r, glob.glob(f'{O}/{r}.cbomkit/*.json'), strip='src/')
    cdx('qelens', r, [f'{O}/{r}.qelens.json'])
    p = f'{O}/{r}.codeql.csv'
    if os.path.exists(p):
        for row in csv.reader(open(p)):
            for i, cell in enumerate(row):
                m = re.match(r'file://(.+):(\d+):\d+:\d+:\d+$', cell)
                if m:
                    f = rel(r, m.group(1)); desc = (row[0] + ': ' + ' '.join(x for x in row[i + 1:] if x and not x.startswith('file://'))).strip()
                    if os.path.isfile(f'{C}/corpus/{r}/{f}'): pool['codeql'].append({'repo': r, 'file': f, 'line': int(m.group(2)), 'claim': {'name': desc}})
    p = f'{O}/{r}.codeql.sarif'
    if os.path.exists(p):
        for run in json.load(open(p))['runs']:
            for res in run['results']:
                for loc in res.get('locations', []):
                    pl = loc['physicalLocation']; f = rel(r, pl['artifactLocation']['uri'])
                    if os.path.isfile(f'{C}/corpus/{r}/{f}'): pool['codeql'].append({'repo': r, 'file': f, 'line': pl['region']['startLine'], 'claim': {'name': res['message']['text']}})
rnd = random.Random(202612141); picked = []; key = {}
for t in sorted(pool):
    seen = set(); uniq = []
    for c in pool[t]:
        k = (c['repo'], c['file'], c['line'], json.dumps(c['claim'], sort_keys=True))
        if k not in seen: seen.add(k); uniq.append(c)
    rnd.shuffle(uniq); take = uniq[:100]
    print(f'{t:8} pool {len(uniq):5}  drawn {len(take)}')
    picked += [(t, c) for c in take]
rnd.shuffle(picked); claims = []
for i, (t, c) in enumerate(picked):
    cid = f'f{i:03d}'; key[cid] = t; claims.append(dict(c, id=cid))
claims.sort(key=lambda c: (c['repo'], c['file'], c['line']))  # group by repo for reviewers; ids stay shuffled
os.makedirs(C + '/prec', exist_ok=True)
json.dump(key, open(C + '/prec-key.json', 'w'), indent=0)
N = 16; size = -(-len(claims) // N)
for b in range(N):
    json.dump(claims[b * size:(b + 1) * size], open(f'{C}/prec/batch{b}.json', 'w'), indent=1)
print('claims', len(claims), 'batches', N, 'size', size)

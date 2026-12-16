"""Blind precision round on the third set, 2026-12-15 (seed 202612151): 100 random candidate claims, up to 60 claims
at sites the candidate reports and v2.8.0 does not, and 100 random Bearer + pqc-rules findings. Reviewers are not
told which tool made which claim."""
import json, os, random, collections, re
V = '/private/tmp/claude-501/s/105085785202/scratchpad/cbom5'; O = V + '/out'
repos = [l.split()[0] for l in open(V + '/repos.txt')]
KEYFILE = re.compile(r'\.(pem|key|cer|crt|der|p12|pfx|pub|jks)$')
def rel(r, p):
    p = p.replace('file://', '')
    for root in (f'{V}/corpus/{r}', f'{V}/work/prism-{r}'):
        if p.startswith(root + '/'): return p[len(root) + 1:]
    return p[2:] if p.startswith('./') else p
def v280(r):
    o = collections.defaultdict(set); d = json.load(open(f'{O}/{r}.v280.sites.json'))
    for s in d.get('sites', []): o[s['file']].add(s['line'])
    for a in d.get('assets', []):
        for s in a.get('sites', []): o[s['file']].add(s['line'])
    return o
cand, new, bearer = [], [], []
for r in repos:
    old = v280(r)
    p = f'{O}/{r}.cand.prism.json'
    for c in (json.load(open(p)).get('components', []) if os.path.getsize(p) else []):
        if c.get('type') not in (None, 'cryptographic-asset'): continue
        cp = c.get('cryptoProperties') or {}; claim = {'name': c.get('name')}
        for k in ('assetType', 'algorithmProperties', 'protocolProperties', 'certificateProperties', 'relatedCryptoMaterialProperties'):
            if cp.get(k): claim[k] = cp[k]
        if 'algorithmProperties' in claim:
            claim['algorithmProperties'] = {k: v for k, v in claim['algorithmProperties'].items() if k not in ('executionEnvironment', 'implementationPlatform', 'nistQuantumSecurityLevel')}
        for o in (c.get('evidence') or {}).get('occurrences') or []:
            f = rel(r, o.get('location', ''))
            if not o.get('line') or KEYFILE.search(f) or not os.path.isfile(f'{V}/corpus/{r}/{f}'): continue
            # The component's cryptoFunctions are every site's; the claim at a line carries the
            # function Prism reports for that occurrence ("function: <fn>" in its context), or none.
            cl = json.loads(json.dumps(claim))
            if 'algorithmProperties' in cl:
                cl['algorithmProperties'].pop('cryptoFunctions', None)
                m = re.search(r'function: (\w+)', o.get('additionalContext') or '')
                if m: cl['algorithmProperties']['cryptoFunctions'] = [m.group(1)]
            x = {'repo': r, 'file': f, 'line': o['line'], 'claim': cl}
            cand.append(x)
            if not any(abs(l - o['line']) <= 1 for l in old.get(f, ())): new.append(x)
    p = f'{O}/{r}.bearer.json'
    if os.path.exists(p) and os.path.getsize(p):
        for sev, items in json.load(open(p)).items():
            for it in items:
                f = it['filename']
                if os.path.isfile(f'{V}/corpus/{r}/{f}'):
                    bearer.append({'repo': r, 'file': f, 'line': it['line_number'], 'claim': {'name': it['title'], 'description': (it.get('description') or '').split('\n')[0][:300]}})
def uniq(L):
    seen = set(); out = []
    for c in L:
        k = (c['repo'], c['file'], c['line'], json.dumps(c['claim'], sort_keys=True))
        if k not in seen: seen.add(k); out.append(c)
    return out
rnd = random.Random(202612151)
cand, new, bearer = uniq(cand), uniq(new), uniq(bearer)
rnd.shuffle(cand); rnd.shuffle(new); rnd.shuffle(bearer)
take_c = cand[:100]; ids = {json.dumps(c, sort_keys=True) for c in take_c}
take_n = [c for c in new if json.dumps(c, sort_keys=True) not in ids][:60]
take_b = bearer[:100]
print(f'candidate pool {len(cand)} drawn {len(take_c)}; new-site pool {len(new)} drawn {len(take_n)} extra; bearer pool {len(bearer)} drawn {len(take_b)}')
picked = [('cand', c) for c in take_c] + [('cand-new', c) for c in take_n] + [('bearer', c) for c in take_b]
rnd.shuffle(picked); key = {}; claims = []
for i, (t, c) in enumerate(picked):
    cid = f't{i:03d}'; key[cid] = {'tool': t, 'new': t == 'cand-new' or (t == 'cand' and c in new)}; claims.append(dict(c, id=cid))
claims.sort(key=lambda c: (c['repo'], c['file'], c['line']))
os.makedirs(V + '/prec', exist_ok=True); json.dump(key, open(V + '/prec-key.json', 'w'), indent=0)
N = 4; size = -(-len(claims) // N)
T = open('/private/tmp/claude-501/s/105085785202/scratchpad/cbom4/briefs/prec0.txt').read()
o = 'or anything under /private/tmp/claude-501/s/105085785202/scratchpad/cbom2 or /private/tmp/claude-501/s/105085785202/scratchpad/cbom3,'
assert o in T
T = T.replace(o, 'or anything under /private/tmp/claude-501/s/105085785202/scratchpad/cbom2, /private/tmp/claude-501/s/105085785202/scratchpad/cbom3, /private/tmp/claude-501/s/105085785202/scratchpad/cbom4 or /private/tmp/claude-501/s/105085785202/scratchpad/dev,').replace('/scratchpad/cbom4/', '/scratchpad/cbom5/')
assert 'cbom4/' not in T
for b in range(N):
    json.dump(claims[b * size:(b + 1) * size], open(f'{V}/prec/batch{b}.json', 'w'), indent=1)
    open(f'{V}/briefs/prec{b}.txt', 'w').write(T.replace('prec/batch0.json', f'prec/batch{b}.json').replace('prec/verdicts0.json', f'prec/verdicts{b}.json'))
print('claims', len(claims), 'batches', N, 'size', size)

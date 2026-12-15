"""Extract each tool's sites and families on the 2026-12-14 fresh set; same rules as heldout-2026-12-13."""
import json, re, glob, collections, os, sys, csv
C = '/private/tmp/claude-501/s/105085785202/scratchpad/cbom3'; O = C + '/out'
sys.path.insert(0, '/private/tmp/claude-501/s/105085785202/scratchpad/cbom2'); from fam import fams
repos = [l.split()[0] for l in open(C + '/repos.txt')]
KEYFILE = re.compile(r'\.(pem|key|cer|crt|der|p12|pfx|pub|jks)$')
def rel(r, p):
    p = p.replace('file://', '')
    for root in (f'{C}/corpus/{r}', f'{C}/work/prism-{r}', '/app', '/src', '/github/workspace'):
        if p.startswith(root + '/'): return p[len(root) + 1:]
    return p[2:] if p.startswith('./') else p
def load(r, paths, strip=''):
    occ = collections.defaultdict(set); names = set(); seen = False
    for p in paths:
        if not os.path.exists(p): continue
        seen = True
        if os.path.getsize(p) == 0: continue
        d = json.load(open(p))
        for c in d.get('components', []):
            if c.get('type') not in (None, 'cryptographic-asset'): continue
            cp = c.get('cryptoProperties') or {}
            o_all = (c.get('evidence') or {}).get('occurrences') or []
            code = [o for o in o_all if o.get('line') and not KEYFILE.search(o.get('location', ''))]
            if code: names |= fams(c.get('name', '') + ' ' + json.dumps(cp.get('algorithmProperties') or {}) + ' ' + json.dumps(cp.get('protocolProperties') or {}))
            for o in o_all:
                loc = rel(r, o.get('location', ''))
                if strip and loc.startswith(strip): loc = loc[len(strip):]
                if o.get('line'): occ[loc].add(o['line'])
    return (occ if seen else None), names
def codeql(r):
    occ = collections.defaultdict(set); names = set(); seen = False
    p = f'{O}/{r}.codeql.csv'
    if os.path.exists(p):
        seen = True
        for row in csv.reader(open(p)):
            for i, cell in enumerate(row):
                m = re.match(r'file://(.+):(\d+):\d+:\d+:\d+$', cell)
                if m: occ[rel(r, m.group(1))].add(int(m.group(2))); names |= fams(' '.join(row[i + 1:]))
    p = f'{O}/{r}.codeql.sarif'
    if os.path.exists(p):
        seen = True
        for run in json.load(open(p))['runs']:
            for res in run['results']:
                for loc in res.get('locations', []):
                    pl = loc['physicalLocation']; occ[rel(r, pl['artifactLocation']['uri'])].add(pl['region']['startLine'])
                names |= fams(res['message']['text'])
    return (occ if seen else None), names
out = collections.defaultdict(dict)
for r in repos:
    occ, names = load(r, [f'{O}/{r}.prism.json'])
    allocc = collections.defaultdict(set)
    d = json.load(open(f'{O}/{r}.sites.json'))
    for s in d.get('sites', []): allocc[rel(r, s['file'])].add(s['line'])
    for a in d.get('assets', []):
        for s in a.get('sites', []): allocc[rel(r, s['file'])].add(s['line'])
    out['Prism v2.8.0 (all sites)'][r] = (allocc, names)
    out['Prism v2.8.0 (assets only)'][r] = (occ, names)
    out['CBOMkit (no build)'][r] = load(r, glob.glob(f'{O}/{r}.cbomkit/*.json'), strip='src/')
    out['cdxgen --include-crypto'][r] = load(r, [f'{O}/{r}.cdxgen.json'])
    out['qelens cbom 0.1.2'][r] = load(r, [f'{O}/{r}.qelens.json'])
    out['CodeQL 2.27.6 (no build for Java)'][r] = codeql(r)
json.dump({t: {r: {'sites': ({f: sorted(l) for f, l in o.items()} if o is not None else None), 'families': sorted(n)} for r, (o, n) in per.items()} for t, per in out.items()},
          open(f'{C}/cbom-recall-occurrences.json', 'w'), indent=0, sort_keys=True)
# path sanity: sample file names per tool
for t, per in out.items():
    fs = [f for r in ('gost','eladmin','PKI.js') for f in list((per[r][0] or {}).keys())[:1]]
    print(t, fs)

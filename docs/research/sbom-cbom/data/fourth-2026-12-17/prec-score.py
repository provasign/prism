"""Fourth set: tally the blind precision verdicts by tool (prec-key.json says which tool made each claim)."""
import json, math, os, collections
V = os.path.dirname(os.path.abspath(__file__))
P = V + '/precision' if os.path.isdir(V + '/precision') else V + '/prec'
key = json.load(open((V + '/precision/prec-key.json') if os.path.exists(V + '/precision/prec-key.json') else V + '/prec-key.json'))
ver = {}; claims = {}
for b in range(4):
    for c in json.load(open(f'{P}/batch{b}.json')):
        if c['id'] in claims:
            raise ValueError("duplicate claim " + c['id'])
        claims[c['id']] = c
    for v in json.load(open(f'{P}/verdicts{b}.json')):
        if v['id'] in ver or v['verdict'] not in {'CORRECT', 'PARTIAL', 'WRONG'}:
            raise ValueError("duplicate or unrecognized verdict " + v['id'])
        ver[v['id']] = v
if set(claims) != set(key) or set(ver) != set(key):
    raise ValueError("claim IDs, keys and judgments must agree")
missing = [i for i in key if i not in ver]
print('claims', len(key), 'judged', len(ver), 'missing', missing)
def wilson(k, n, z=1.96):
    if n == 0: return (0, 0)
    p = k / n; d = 1 + z * z / n; c = (p + z * z / (2 * n)) / d; h = z * math.sqrt(p * (1 - p) / n + z * z / (4 * n * n)) / d
    return (100 * (c - h), 100 * (c + h))
def row(name, ids):
    n = len(ids); c = sum(ver[i]['verdict'] == 'CORRECT' for i in ids); p = sum(ver[i]['verdict'] == 'PARTIAL' for i in ids)
    if not n: print(f'{name:52} none'); return
    a, b = wilson(c, n); a2, b2 = wilson(c + p, n)
    print(f'{name:52} {n:4}  fully correct {c:3} ({100 * c / n:5.1f}%, CI {a:.0f}-{b:.0f})  correct or under-specified {c + p:3} ({100 * (c + p) / n:5.1f}%, CI {a2:.0f}-{b2:.0f})  wrong {n - c - p}')
ids = [i for i in key if i in ver]
row('Candidate, random 100', [i for i in ids if key[i]['tool'] == 'cand'])
row('Candidate, sites v2.12.0 does not report', [i for i in ids if key[i]['tool'] == 'cand-new' or (key[i]['tool'] == 'cand' and key[i]['new'])])
row('Candidate, random 100, non-test files', [i for i in ids if key[i]['tool'] == 'cand' and not any(t in claims[i]['file'].lower() for t in ('test', 'spec', 'mock', 'example'))])
row('Bearer 2.1.3 + pqc-rules (all findings)', [i for i in ids if key[i]['tool'] == 'bearer'])
print('\nwrong or under-specified candidate claims:')
for i in ids:
    if key[i]['tool'] != 'bearer' and ver[i]['verdict'] != 'CORRECT':
        c = claims[i]; print(f"  {ver[i]['verdict']:7} {'new ' if key[i]['new'] else '    '}{c['repo']}/{c['file'][-52:]}:{c['line']}  [{c['claim'].get('name')}]  {ver[i]['reason'][:110]}")

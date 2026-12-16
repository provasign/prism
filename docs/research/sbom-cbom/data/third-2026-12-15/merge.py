"""Third set 2026-12-15. Merge the two reviewers' lists (same rules as the fresh set): items within two lines in the same file
are agreed; the rest are disputed and go to an adjudicator. Writes refs/<r>.disputed.json and briefs/adj-<r>.txt."""
import json, os
S = '/private/tmp/claude-501/s/105085785202/scratchpad'; V = S + '/cbom5'
T = open(S + '/cbom3/briefs/adj-gost.txt').read()
old = f'anything under {S}/cbom3/out or {S}/cbom2,'
assert old in T
T = T.replace(old, f'anything under {S}/cbom5/out, {S}/cbom4, {S}/dev, {S}/cbom3 or {S}/cbom2,').replace(S + '/cbom3/', S + '/cbom5/')
DONE = set()
for r in [l.split()[0] for l in open(V + '/repos.txt')]:
    pa, pb = f'{V}/refs/{r}.A.json', f'{V}/refs/{r}.B.json'
    if not (os.path.exists(pa) and os.path.exists(pb)): print(r, 'waiting'); continue
    if os.path.exists(f'{V}/refs/{r}.adjudicated.json') or os.path.exists(f'{V}/briefs/adj-{r}.txt') or (os.path.exists(f'{V}/refs/{r}.disputed.json') and r in DONE): print(r, 'already merged'); continue
    a, b = json.load(open(pa)), json.load(open(pb))
    near = lambda x, L: any(y['file'] == x['file'] and abs(y['line'] - x['line']) <= 2 for y in L)
    d = [x for x in a if not near(x, b)] + [x for x in b if not near(x, a)]
    seen = set(); dd = []
    for x in d:
        k = (x['file'], x['line'])
        if k in seen: continue
        seen.add(k); x = dict(x); x['id'] = f'{r}-{len(dd) + 1}'; dd.append(x)
    json.dump(dd, open(f'{V}/refs/{r}.disputed.json', 'w'), indent=1)
    if dd:
        t = T.replace('corpus/gost', f'corpus/{r}').replace('refs/gost.', f'refs/{r}.')
        assert 'gost' not in t
        open(f'{V}/briefs/adj-{r}.txt', 'w').write(t)
    print(f'{r:24} A {len(a):4} B {len(b):4} disputed {len(dd):4}')

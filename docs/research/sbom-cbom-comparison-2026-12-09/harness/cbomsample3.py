#!/usr/bin/env python3
"""Draw sample 3 of the CBOM resample: sites new or renamed since sample 2
(pre-heldout-fix snapshot) and unchanged sites, excluding samples 1 and 2."""
import json, random, os, sys

S = '/private/tmp/claude-501/s/313679434905/scratchpad'
D = '/Users/tapabratapal/Projects/provasign/prism/docs/research/sbom-cbom-comparison-2026-12-09/data/resample'
repos = [l.split()[0] for l in open(S + '/h/cbom-corpora.txt') if l.strip()]


def sites(path):
    out = {}
    if not os.path.exists(path):
        return out
    for x in json.load(open(path)).get('sites', []):
        if x.get('decision') != 'asset':
            continue
        name = x['asset'].split('/')[-1]
        k = (x['file'], x['line'], name)
        out.setdefault(k, x)
    return out


seen = set()
for f in ('sample1.json', 'sample2.json'):
    for c in json.load(open(os.path.join(D, f))):
        seen.add((c['repo'], c['file'], c['line']))

new, same = [], []
for r in repos:
    before = sites(f'{S}/cbom/pre-heldout-fix/{r}.prism.sites.json')
    after = sites(f'{S}/cbom/{r}.prism.sites.json')
    for k, x in after.items():
        if (r, k[0], k[1]) in seen or k[0].startswith('file:'):
            continue
        claim = {'repo': r, 'file': k[0], 'line': k[1], 'col': x.get('col'), 'asset': k[2],
                 'key': x['key'], 'args': x.get('args'), 'via': x.get('via', ''), 'test': x.get('test', False)}
        (same if k in before else new).append(claim)

rnd = random.Random(20261210)
rnd.shuffle(new)
rnd.shuffle(same)
n_new, n_same = int(sys.argv[1]), int(sys.argv[2])
pick = [dict(c, stratum='new') for c in new[:n_new]] + [dict(c, stratum='unchanged') for c in same[:n_same]]
rnd.shuffle(pick)
for i, c in enumerate(pick):
    c['id'] = 3000 + i
print(f'population: new {len(new)}, unchanged {len(same)}; drawn {len(pick)}', file=sys.stderr)
json.dump(pick, open(S + '/sample5/sample.json', 'w'), indent=1)

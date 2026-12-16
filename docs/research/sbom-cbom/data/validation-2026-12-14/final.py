"""Build crypto-reference.json: agreed items plus disputed items an adjudicator kept (same as the fresh set)."""
import json, random
V = '/private/tmp/claude-501/s/105085785202/scratchpad/cbom4'
tot = 0; allref = []
for r in [l.split()[0] for l in open(V + '/repos.txt')]:
    a = json.load(open(f'{V}/refs/{r}.A.json')); b = json.load(open(f'{V}/refs/{r}.B.json'))
    near = lambda x, S: any(y['file'] == x['file'] and abs(y['line'] - x['line']) <= 2 for y in S)
    out = []; seen = set()
    for x in a:
        if near(x, b) and (x['file'], x['line']) not in seen:
            seen.add((x['file'], x['line'])); out.append(dict(x, repo=r, source='both'))
    dis = {d['id']: d for d in json.load(open(f'{V}/refs/{r}.disputed.json'))}
    if dis:
        for v in json.load(open(f'{V}/refs/{r}.adjudicated.json')):
            if v['verdict'] == 'keep':
                d = dict(dis[v['id']]); d['line'] = v.get('line') or d['line']; d.pop('id', None)
                if (d['file'], d['line']) not in seen:
                    seen.add((d['file'], d['line'])); out.append(dict(d, repo=r, source='adjudicated'))
    json.dump(out, open(f'{V}/refs/{r}.agreed.json', 'w'), indent=1)
    print(f'{r:24}{len(out):5}'); tot += len(out); allref += out
json.dump(allref, open(V + '/crypto-reference.json', 'w'), indent=1)
print('total', tot)

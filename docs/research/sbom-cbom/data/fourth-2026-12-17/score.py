"""Fourth set 2026-12-17 (untouched): recall of the v2.9.0 code, Prism v2.12.0, the frozen candidate (cbom-gaps ff924d6) and Bearer + Cycode pqc-rules
against the reviewer reference. Same rules as the fresh set: a reference item is found when the tool
reports a site in the same file within one line. QV = quantum-vulnerable subset (same regex as the fresh set).

Prism's site list includes lines it read and labelled not-asset (they name no algorithm). By default those
count as reported, as in recall-any-line.txt. STRICT=1 excludes not-asset and unclassified
sites but retains forwarded sites and linked operations. Use harness/measure.py for
quantum-vulnerable labels and harness/score_bearer.py for PQC rule findings."""
import json, re, collections, math, os
V = os.path.dirname(os.path.abspath(__file__))
repos = [l.split()[0] for l in open(V + '/repos.txt')]
ref = json.load(open(V + '/crypto-reference.json'))
QV = re.compile(r'\brsa|\bRS(256|384|512)\b|\bPS(256|384|512)\b|withrsa|pss|ecdsa|\bES(256|384|512)\b|ed25519|ed448|eddsa|ecdh|x25519|x448|curve25519|\bdsa\b|diffie|\bdh\b|elliptic|secp|p-?256|p-?384|p-?521|\bec\b|ecc|keypairgenerator|generatekeypair|rsa_|_rsa', re.I)
STD = re.compile(r'^(crypto[/.]|crypto$|encoding/pem|golang\.org/x/crypto|java\.security|javax\.crypto|javax\.net\.ssl|MessageDigest|Signature|Mac\b|Cipher|KeyFactory|KeyPairGenerator|SecureRandom|hashlib|hmac|secrets|cryptography|crypto\.)', re.I)
STRICT = os.environ.get('STRICT', '0') == '1'

def read_output(p):
    import gzip
    if os.path.isfile(p):
        with open(p) as f:
            return json.load(f)
    archived = os.path.join(V, 'tool-output', os.path.basename(p) + '.gz')
    with gzip.open(archived) as f:
        return json.load(f)

def prism(p):
    o = collections.defaultdict(set)
    d = read_output(p)
    for s in d.get('sites', []):
        if STRICT and s.get('decision') in ('not-asset', 'unclassified'): continue
        o[s['file']].add(s['line'])
    for a in d.get('assets', []):
        for s in a.get('sites', []): o[s['file']].add(s['line'])
    return o
def bearer(r):
    o = collections.defaultdict(set); p = f'{V}/out/{r}.bearer.json'
    for sev, items in read_output(p).items():
        for it in items:
            f = it['filename'].split(f'/corpus/{r}/')[-1]
            o[f].add(it['line_number'])
    return o
def wilson(k, n, z=1.96):
    if n == 0: return (0, 0)
    p = k / n; d = 1 + z * z / n; c = (p + z * z / (2 * n)) / d; h = z * math.sqrt(p * (1 - p) / n + z * z / (4 * n * n)) / d
    return (100 * (c - h), 100 * (c + h))
tools = {'Prism v2.9.0 code': lambda r: prism(f'{V}/out/{r}.v2.9.0-code.sites.json'),
         'Prism v2.12.0': lambda r: prism(f'{V}/out/{r}.v2.12.0.sites.json'),
         'Candidate (ff924d6)': lambda r: prism(f'{V}/out/{r}.cand.sites.json'),
         'Bearer 2.1.3 + pqc-rules': bearer}
S = {t: {r: f(r) for r in repos} for t, f in tools.items()}
hit = lambda t, e: any(abs(l - e['line']) <= 1 for l in S[t][e['repo']].get(e['file'], ()))
subsets = {'quantum-vulnerable': [e for e in ref if QV.search(e['api'] + ' ' + e['what'])],
           'standard-API': [e for e in ref if not e['api'].startswith('encoding/pem') and STD.match(e['api'])],
           'all sites': ref}
for name, items in subsets.items():
    print(f'\n== {name}: {len(items)} reference sites')
    for t in tools:
        k = sum(hit(t, e) for e in items); lo, hi = wilson(k, len(items))
        print(f'  {t:26} {k:4} ({100 * k / max(1, len(items)):5.1f}%, 95% CI {lo:.1f}-{hi:.1f})')
print('\nquantum-vulnerable per repository (v2.9.0 code / v2.12.0 / candidate / Bearer):')
for r in repos:
    it = [e for e in subsets['quantum-vulnerable'] if e['repo'] == r]
    if it: print(f'  {r:24} {len(it):4}  ' + ' / '.join(str(sum(hit(t, e) for e in it)) for t in tools))

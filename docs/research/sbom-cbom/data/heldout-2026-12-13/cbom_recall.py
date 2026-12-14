"""CBOM recall and precision on 12 held-out repositories (2026-12-13).

Recall: every tool is scored the same way against crypto-reference.json, the
sites two reviewers listed by reading the source (kept when both listed it, or
when an adjudicator confirmed it). A reference item is found when the tool
reports a site in the same file within one line. "std" items are calls into a
standard crypto API (the STD pattern, matched on the API name). Families count
for a tool only when it ties the family to a line of source code.
cbom-recall-occurrences.json holds each tool's sites and families, extracted
from its output: Prism v2.6.0 and v2.8.0 (cbom --format cyclonedx for assets
only, --format json for all recorded sites), CBOMkit (cbomkit-action, image of
2026-12-08), cdxgen --include-crypto --spec-version 1.6, qelens cbom 0.1.2
(scan -f cyclonedx) and CodeQL 2.27.6 (Java experimental/quantum/InventorySlices
with --build-mode=none, Python experimental/cryptography/inventory/new_models;
CodeQL has no crypto inventory for Go or JavaScript). Repositories and commits:
repos.txt.

Precision: three blind rounds. precision/ holds Prism v2.6.0 and CBOMkit claims;
precision-2/ holds Prism v2.7, CodeQL and qelens claims; precision-3/ holds 100
Prism v2.8.0 claims (seed 20261214). Each has the claims
(batch*.json), the reviewers' verdicts and the key that maps each claim to its
tool. Run: python3 cbom_recall.py
"""
import json, re, os, glob, math
HERE = os.path.dirname(os.path.abspath(__file__))
ref = json.load(open(os.path.join(HERE, 'crypto-reference.json')))
tools = json.load(open(os.path.join(HERE, 'cbom-recall-occurrences.json')))
STD = re.compile(r'^(crypto[/.]|crypto$|encoding/pem|golang\.org/x/crypto|java\.security|javax\.crypto|javax\.net\.ssl|MessageDigest|Signature|Mac\b|Cipher|KeyFactory|KeyPairGenerator|SecureRandom|hashlib|hmac|secrets|cryptography|crypto\.)', re.I)
FAM = [('HMAC', r'hmac|\bHS(256|384|512)\b'), ('RSA-PSS', r'pss|\bPS(256|384|512)\b'),
       ('RSA', r'\brsa|\bRS(256|384|512)\b|withrsa'), ('ECDSA', r'ecdsa|\bES(256|384|512)\b|withecdsa|\bp-?256|secp256'),
       ('EdDSA', r'ed25519|ed448|eddsa'), ('ECDH', r'ecdh|x25519|x448|curve25519'),
       ('SHA-1', r'sha-?1\b|\bsha1|"sha"'), ('SHA-2', r'sha-?(224|256|384|512)|sha2'), ('SHA-3', r'sha3[-_]|sha-3'),
       ('MD5', r'md5'), ('AES', r'\baes'), ('ChaCha20', r'chacha'), ('3DES', r'3des|desede|triple'),
       ('PBKDF2', r'pbkdf2'), ('HKDF', r'hkdf'), ('scrypt', r'scrypt'), ('bcrypt', r'bcrypt'), ('Argon2', r'argon2'),
       ('TLS', r'\btls|ssl'), ('X.509', r'x\.?509|certificate'), ('RC4', r'rc4|arcfour'),
       ('DES', r'(?<![3e])\bdes\b(?!ede)|des-cbc|des_cbc'), ('MD4', r'md4'), ('Blowfish', r'blowfish'),
       ('BLAKE2', r'blake2'), ('DSA', r'(?<![ec])\bdsa\b'),
       ('CSPRNG', r'crypto/rand|securerandom|urandom|secrets\.|randombytes|csprng|getrandomvalues')]
def fams(text):
    return {f for f, rx in FAM if re.search(rx, text.lower())}
def std(e):
    return not e['api'].startswith('encoding/pem') and STD.match(e['api'])
repos = sorted({e['repo'] for e in ref})
ref_f = {r: set().union(*(fams(e['api'] + ' ' + e['what']) for e in ref if e['repo'] == r)) for r in repos}
s = [e for e in ref if std(e)]
print(f"{'tool':28} {'standard-API sites':>20} {'every listed site':>20} {'families':>14}")
for t, per in tools.items():
    def hits(items):
        return sum(1 for e in items if (per[e['repo']]['sites'] or {}) and
                   any(abs(l - e['line']) <= 1 for l in per[e['repo']]['sites'].get(e['file'], ())))
    hs, ha = hits(s), hits(ref)
    ft = sum(len(ref_f[r]) for r in repos); fh = sum(len(ref_f[r] & set(per[r]['families'])) for r in repos)
    print(f"{t:28} {hs:4}/{len(s)} {100*hs/len(s):5.1f}%   {ha:4}/{len(ref)} {100*ha/len(ref):5.1f}%   {fh:3}/{ft} {100*fh/ft:5.1f}%")
    print('   by repository (standard API):', ', '.join(f"{r} {hits([e for e in s if e['repo']==r])}/{sum(1 for e in s if e['repo']==r)}" for r in repos))

def wilson(k, n, z=1.96):
    p = k / n; d = 1 + z * z / n; c = (p + z * z / (2 * n)) / d; h = z * math.sqrt(p * (1 - p) / n + z * z / (4 * n * n)) / d
    return 100 * (c - h), 100 * (c + h)
def rounds():
    for d in ('precision', 'precision-2', 'precision-3'):
        P = os.path.join(HERE, d)
        key = json.load(open(os.path.join(P, 'key.json')))
        verdicts = {v['id']: v['verdict'] for f in glob.glob(os.path.join(P, 'verdicts*.json')) for v in json.load(open(f))}
        yield d, key, verdicts
def show(label, vs):
    n = len(vs); c = vs.count('CORRECT'); cp = c + vs.count('PARTIAL')
    lo, hi = wilson(c, n); lo2, hi2 = wilson(cp, n)
    print(f"  {label:22} n={n:3}  fully correct {100*c/n:5.1f}% ({lo:.0f}-{hi:.0f})  correct or under-specified {100*cp/n:5.1f}% ({lo2:.0f}-{hi2:.0f})")
print('\nprecision (blind samples):')
pooled = {}
for d, key, verdicts in rounds():
    for tool in sorted(set(key.values())):
        vs = [verdicts[i] for i, t in key.items() if t == tool and i in verdicts]
        show(f"{tool} ({d})", vs)
        pooled.setdefault(tool, []).extend(vs)
show('prism (all rounds)', pooled['prism'])

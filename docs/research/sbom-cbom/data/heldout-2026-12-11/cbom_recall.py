"""CBOM recall on the held-out repositories (2026-12-13).

Every tool is scored the same way against crypto-reference.json, the list an
independent reviewer made by reading the source:
  sites    - a reference item is found when the tool reports a site in the same
             file within one line;
  std      - items whose API is a standard crypto API (the STD pattern below);
  families - algorithm families per repository, counted for a tool only when it
             ties the family to a line of source code (not a key file).
cbom-recall-occurrences.json holds each tool's sites and families, extracted
from its CycloneDX output: Prism v2.6.0 and v2.8.0 (cbom --format cyclonedx for assets
only, --format json for all recorded sites), CBOMkit (cbomkit-action, image of
2026-12-08) and cdxgen --include-crypto --spec-version 1.6 (image of 2026-10),
qelens cbom 0.1.2 and CodeQL 2.27.6 (Java and Python crypto inventory queries).
Run: python3 cbom_recall.py
"""
import json, re, os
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
       ('TLS', r'\btls|ssl'), ('X.509', r'x\.?509|certificate'), ('CSPRNG', r'crypto/rand|securerandom|urandom|secrets\.|randombytes|csprng|getrandomvalues')]
def fams(text):
    return {f for f, rx in FAM if re.search(rx, text.lower())}
def std(e):
    return not e['api'].startswith('encoding/pem') and STD.match(e['api'])
repos = sorted({e['repo'] for e in ref})
ref_f = {r: set().union(*(fams(e['api'] + ' ' + e['what']) for e in ref if e['repo'] == r)) for r in repos}
print(f"{'tool':28} {'standard-API sites':>20} {'every listed site':>20} {'families':>14}")
for t, per in tools.items():
    def hits(items):
        return sum(1 for e in items if (per[e['repo']]['sites'] or {}) and
                   any(abs(l - e['line']) <= 1 for l in per[e['repo']]['sites'].get(e['file'], ())))
    s = [e for e in ref if std(e)]
    hs, ha = hits(s), hits(ref)
    ft = sum(len(ref_f[r]) for r in repos); fh = sum(len(ref_f[r] & set(per[r]['families'])) for r in repos)
    print(f"{t:28} {hs:4}/{len(s)} {100*hs/len(s):5.1f}%   {ha:4}/{len(ref)} {100*ha/len(ref):5.1f}%   {fh:3}/{ft} {100*fh/ft:5.1f}%")
    print('   by repository (standard API):', ', '.join(f"{r} {hits([e for e in s if e['repo']==r])}/{sum(1 for e in s if e['repo']==r)}" for r in repos))

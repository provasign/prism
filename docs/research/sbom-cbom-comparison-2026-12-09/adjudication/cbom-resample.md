# CBOM accuracy resample after the fixes (2026-12-09)

The first adjudication (`cbom.md`, 158 sites) was taken before items 18–28 were fixed and was judged
by the same session that wrote the fixes. This resample measures the post-fix output with judges
that had no part in the fixes.

## Method

- Population: every distinct asset site (file, line, asset) in `prism cbom --format json` over the
  20 CBOM corpora. "New" means the site is not in the pre-fix output; "unchanged" means it is.
- Two samples, each drawn with a fixed seed and stratified, with new sites over-sampled:
  - Sample 1 (seed 20261209): 200 sites. 70 unchanged, 45 jwx (Go name-based fallback),
    35 Python, 25 plain JS, 25 Java.
  - Sample 2 (seed 91202026): 100 sites, drawn after the fixes that sample 1 led to and excluding
    every sample-1 site. 20 unchanged, 30 jwx, 25 Python, 15 JS, 10 Java.
- Judges: fresh agents, 34–40 sites each, given only the claims (file, line, asset, matched API,
  arguments) and the rubric of `cbom.md` (C, U, U\*, W). They were not told which tool made the
  claims, which sites were new, or what result was expected. They read the corpus source.
- Data: `data/resample/sample{1,2}.json` (the claims) and `sample{1,2}-verdicts.json` (verdicts
  and reasons).

These judges were stricter than the first adjudication: a type named only in a declaration, a
constant in an error message, or an algorithm constant in a test's expected-value struct counts
as W. The figures here are therefore not directly comparable with the 98.1% in `cbom.md`.

## Sample 1: found a regression in the new readers

| stratum | n | C | U (U\*) | W |
|---|---|---|---|---|
| unchanged | 70 | 48 | 17 (15) | 5 |
| new: jwx Go fallback | 45 | 36 | 3 (3) | 6 |
| new: Python | 35 | 20 | 2 (2) | 13 |
| new: plain JS | 25 | 25 | 0 | 0 |
| new: Java | 25 | 24 | 1 (1) | 0 |
| all | 200 | 153 | 23 (21) | 24 |

The two readers that work from syntax alone reported types that are only named:
- Python, 13 W. The table reader synthesized reads of key classes (`EllipticCurvePublicKey`,
  `Ed448PublicKey`, `rsa_crt_iqmp`) on continuation lines of parenthesized imports, in type
  aliases (`Union[...]`) and in isinstance tuples (pyjwt, paramiko).
- jwx Go fallback, 6 W: `*ecdsa.PrivateKey` in signatures, interface methods and type arguments,
  and an empty `rsa.PrivateKey{}` used as a type sample.

Fixed:
- The Python reader now synthesizes only what a table holds (ciphers, hashes, MACs, modes) and
  skips import continuation lines.
- The Go fallback skips type-only positions: signatures, struct, interface and type declarations,
  variable types, type assertions, pointer, slice and map type arguments, `new(T)`, and empty
  composite literals. A type switch's case is kept.
- Two catalog errors: `x509.ExtKeyUsage*` and `KeyUsage*` were reported as an X.509 certificate,
  and `ssh.PassphraseMissingError` and the other ssh error types as SSH.

These fixes removed 18 W sites and 3 sites judged C. The 3 C sites are a type assertion, a
parameter type and a type argument. Other judges in the same sample marked those shapes W.
No algorithm name was lost in any repo. One W (gojose `asymmetric.go:334`) was a sampling
artifact: prism reports RSA-PSS-SHA-256, -384 and -512 there, one per switch case, and the judge
saw only the SHA-384 entry. Sample 1 is not used for the headline figure, because the fixes were
made against it.

## Sample 2: held-out measure of the current output

| stratum | n | C | U (U\*) | W | not wrong (95% CI) |
|---|---|---|---|---|---|
| unchanged | 20 | 16 | 3 (3) | 1 | 95.0% (76–99) |
| new: jwx Go fallback | 30 | 24 | 2 (2) | 4 | 86.7% (70–95) |
| new: Python | 25 | 21 | 4 (4) | 0 | 100% (87–100) |
| new: plain JS | 15 | 12 | 2 (2) | 1 | 93.3% (70–99) |
| new: Java | 10 | 9 | 0 | 1 | 90.0% (60–98) |
| **all** | **100** | **82** | **11 (11)** | **7** | **93.0% (86–97)** |

Weighted by each stratum's share of all 2,903 asset sites (unchanged 1,858, jwx 820, JS 97,
Python 79, Java 49): 92.6% ± 7.0 not wrong, 80.3% correct.

Combining both samples' unchanged sites as first judged, before any fix was made against them:
90 sites, 5 W (one of them the gojose sampling artifact), so 94.4–95.6% not wrong.

W in sample 2:

| site | prism | judge | status |
|---|---|---|---|
| jwx `internal/keyconv/keyconv.go:94`, `:155` | Ed25519 | `ed25519.PrivateKeySize` / `PublicKeySize` only inside an `fmt.Errorf` message | open: the Go fallback cannot tell a constant in a message from a length check |
| jwx `jwk/convert_test.go:205` | RSA | `rsa.PublicKey` only as a type argument | open: a bare `pkg.Name` index could be a value, so the fallback keeps it |
| jwx `jwt/strict_ecdsa_verify_test.go:37` | EC-P-256 | `elliptic.P256()` only compared for equality | open |
| commons-net `IMAPSClient.java:148` | TLS | this constructor takes a caller's SSLContext; the "TLS" default is not used on this path | open |
| forge `tests/unit/rsa.js:146` | unspecified algorithm | `typeof require('crypto').generateKeyPairSync === 'function'` only checks that the function exists | fixed: a reference read only by `typeof` is not an asset (also removed :142) |
| golang-jwt `rsa_utils.go:59` | X.509 certificate | `x509.DecryptPEMBlock` decrypts a private key | fixed: now "private key" |

Four of the seven are in the jwx fallback, which reads syntax only. It runs only when `go list`
fails, and the CBOM then says Go was "read through imported package names, not type-checked".

U\* in sample 2 (the value was a literal in the repo):
- age `agessh_test.go:24` (SSH → RSA-2048) and `plugin/encode_go1.20.go:23` (ECDH → X25519).
- jwx `key_provider_test.go:40` (ECDSA → P-256) and `mldsa_test.go:198` (ML-DSA → -44/-65/-87,
  from a test table).
- paramiko `test_packetizer.py:78` (AES-CBC → AES-128-CBC, a 16-byte literal key).
- python-jose `cryptography_backend.py:411-419` (AES-GCM/CBC; the size is only in the dict key
  name, `A192GCM`).
- forge `ghsa-ppp5-5v6c-4jwp.js:143` and jose `rsa-pss.test.mjs:90` (key size or hash from a
  nearby literal).

## Sample 3: after the second round of fixes

Drawn (seed 20261210, `harness/cbomsample3.py`) from the output after work-list item 30, excluding
every site of samples 1 and 2. "New" is a site whose (file, line, asset) is not in the output
sample 2 measured: 263 such sites, 2,293 unchanged. Three fresh judges, same rubric and blinding.
Data: `data/resample/sample3.json`, `sample3-verdicts.json`.

| stratum | n | C | U (U\*) | W | not wrong (95% CI) |
|---|---|---|---|---|---|
| new since sample 2 | 60 | 38 | 16 (7) | 6 | 90.0% (80–95) |
| unchanged | 40 | 28 | 9 (1) | 3 | 92.5% (80–97) |
| **all** | **100** | **66** | **25 (8)** | **9** | **91.0% (84–95)** |

Weighted by stratum share (263 new, 2,293 unchanged): 92.3% not wrong.

W and U\* in sample 3, and what was done:

| site | prism | judge | status |
|---|---|---|---|
| golang-jwt `mldsa_test.go:94,156` | ML-DSA | `(*mldsa.PublicKey)(nil)`, a conversion of nil | fixed: a conversion to a pointer type is a type-only position |
| jwx `jwk/convert.go:405,460`, `jwe/jwebb/hpke_params.go:80` | ECDH | `k.Curve()` only compared or put in a message | fixed: `ecdh` `PrivateKey.Curve`/`PublicKey.Curve` are accessors (operations) |
| jwx `jwe/jwebb/hpke_params.go:125` | ECDSA | `k.ECDH()` turns the ECDSA key into an ECDH key | fixed: `ecdsa` `*.ECDH` is ECDH |
| python-jose `ecdsa_backend.py:112` | ECDSA | `isinstance(..., ecdsa.VerifyingKey)` | fixed: a class read only by isinstance/issubclass is a not-asset (also paramiko 8, python-jose 5 more) |
| age `internal/stream/stream.go:141` | ChaCha20-Poly1305 | `[chacha20poly1305.NonceSize]byte` in a parameter type | fixed: a size constant in a function's parameter or result type is a signature (3 sites); elsewhere size constants are kept |
| dtls `signaturehash_test.go:384` | RSA-PKCS1-1.5-MD5 | an input in a test table expected to be rejected | fixed: a keyed table row whose error field is `true` or names an error (`wantErr: true`, `err: errX`) is a rejected input; a list of several in that row is kept, since the error may be another element's (dtls: 3 sites) |
| U\*: jwx `jws/mldsa.go:22`, golang-jwt `mldsa.go:49` | ML-DSA | `mldsa.MLDSA44()` / `MLDSA87()` name the parameter set | fixed: ML-DSA-44/65/87 |
| U\*: jwx `jws_test.go:1561`, `jwk/jwk_test.go:1201`, `jwk/okp.go:123` | ECDH | the key came from `ecdh.X25519()` | fixed where the key is made in the same function (receiver flow now takes an ECDH curve's own name); not across functions (`jwxtest.GenerateX25519Key`) |
| U\*: pyjwt `algorithms.py:159` | ECDSA-SHA-256 | the curve `SECP256R1` is the next argument | fixed: the curve passed to a constructor is added where the class checks `isinstance(key.curve, self.attr)` (ECDSA-P-256-SHA-256, -secp256k1, -P-384, -P-521) |
| U\*: paramiko `test_packetizer.py:103` | AES-128 | the mode is on the `Cipher` site of the same statement | open: the cipher-object site carries AES-128-CBC |
| U\*: forge `pbkdf2.js:58` | PBKDF2 | four-argument `pbkdf2Sync` uses Node's default SHA-1 | fixed: a catalog default for a left-out argument, applied when the call's source has no such argument |

These fixes were made against sample 3, so sample 3 is the measure of the output before them, as
sample 2 was for the first round. Checked against the regenerated output: all 9 wrong sites are
gone or correctly named, and 7 of the 8 resolvable sites are resolved. jwx `jwk_test.go:1201` is
resolved by reading the maker function from the Go source when the key comes from a repository
function in another package (it also named 19 spiffe sites ECDSA-P-256 through
`test.NewEC256Key`); paramiko `test_packetizer.py:103` by giving the cipher inside a `Cipher(...)`
call that call's mode. Left as is: jwx `jwk/okp.go:123`, where the key is any `*ecdh.PrivateKey`
and only jwx's label says X25519; "ECDH" is what the code guarantees. All of this is in prism's
CBOM code; the index, graph and change-impact are untouched (ci_invariants: all held). After
them: no algorithm name lost except dtls RSA-PKCS1-1.5-MD2, which appeared only as a rejected test input; removed sites are the
isinstance, nil-conversion and curve-accessor lines above; the ML-DSA and X25519 sites gained
their parameter.

## The same judging applied to CBOMkit and cdxgen

Every finding either tool gave with a location (CBOMkit 109, cdxgen 5) went to three more fresh
judges, with the same rubric and blind to the tool. CBOMkit's findings are all in Java and Python;
cdxgen's located ones are in JavaScript. Verdicts: `data/resample/other-tools-verdicts.json`.

| tool | judged | C | U | W | not wrong (95% CI) |
|---|---|---|---|---|---|
| prism, held-out sample 2 | 100 (sample of 2,903) | 82 | 11 | 7 | 93.0% (86–97) |
| CBOMkit, strict | 109 (all) | 79 | 1 | 29 | 73.4% (64–81) |
| CBOMkit, lenient | 109 (all) | 88 | 1 | 20 | 81.7% (73–88) |
| cdxgen | 5 (all located) | 4 | 1 | 0 | 100% (57–100) |

"Lenient" counts as correct the 9 CBOMkit claims that name the inner hash (MD5, SHA-256/384/512)
on a line that builds an HMAC key or instance, where the judges wanted HMAC-MD5 or HMAC-SHA-x.
CBOMkit by language, strict: Java 54 C, 1 U\*, 15 W; Python 25 C, 14 W.

CBOMkit's wrong findings that the lenient reading does not excuse:
- paramiko `kex_mlkem.py:75,88`: `MLKEM768PrivateKey.generate()` reported as X448, Ed448,
  Ed25519, X25519, SHA-512 and SHAKE256, plus an extra private key; ML-KEM-768 is not named. 13 W.
- jjwt `AesAlgorithm` and `ConcatKDF`: AES-128 for a key length chosen at run time;
  `Pbes2HsAkwAlgorithm.java:130` AES-40, which does not exist.
- python-jose `cryptography_backend.py:507`: `aes_key_wrap` as AES-128.
- codec `DigestUtils.java:333,345`: an extra plain SHA-512 beside SHA-512/224 and SHA-512/256.
- commons-compress `AES256SHA256Decoder.java:99`: a key asset on a line that only gets a Cipher.

cdxgen's 5 located findings are right by name (paseto `sha-384` is the hash of an HMAC, so U\*).
It has no located findings in Go, Java or Python code; its 3 Java algorithm names have no location.

Key and certificate files (checked by file content, not by judges): cdxgen lists 147 files, all
typed "certificate", with no algorithm or size. Of the 132 found in the corpora, 39 are
certificates (35 X.509, 4 OpenSSH), 56 private keys, 32 public keys, 2 key stores and 3 not keys
(empty, corrupt or not PEM). So cdxgen types 30% of them right. Prism reports 120 of the same 132
files and types all 120 right, with algorithm and size. It skips 12: 6 rightly (corrupt, empty,
not PEM) and 6 that are misses: the 4 OpenSSH certificates (`*-cert.pub`, paramiko), and
jsonwebtoken `ecdsa-public.pem` and `ecdsa-public-x509.pem`, which use explicit EC parameters.

Caveats: prism's figure is a sample, the others are complete; CBOMkit and cdxgen cover fewer
languages, so their sites are on average easier (direct JCA and cryptography calls); prism's
sample over-weights its newest readers, which is why the stratum-weighted figure is also given.

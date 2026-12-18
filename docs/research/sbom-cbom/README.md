# prism sbom and prism cbom: how they compare (2026-12-09 to 2026-12-15)

This is the current report. It replaces the dated write-ups of 2026-12-09 to 2026-12-12. The package (SBOM)
figures are from released Prism v2.5.0 (Grove v0.71.0); no later release changed how packages are read. The
cryptography (CBOM) figures name the release they were measured on, v2.6.0 to v2.9.0.

## Result

**Packages.** 43 public repositories, 16,701 packages that the projects' own lockfiles pin (fixture and test-data
lockfiles left out). Every tool ran with its defaults:

| tool | recall | precision | found | extras |
|---|---|---|---|---|
| Prism 2.5.0 | 97.9% | 99.5% | 16,352 | 77 |
| cdxgen 13.2.0 | **98.1%** | 98.9% | 16,381 | 176 |
| OSV-Scanner 2.7.1 | 95.7% | 98.4% | 15,987 | 257 |
| Trivy 0.77.0 | 95.1% | **99.6%** | 15,887 | 63 |
| Syft 1.57.2 | 94.6% | 91.0% | 15,796 | 1,571 |
| GitHub dependency graph | 88.5% | 92.1% | 14,780 | 1,268 |
| Microsoft sbom-tool 4.1.13 | 59.5% | 98.6% | 9,938 | 138 |

Prism is second on recall (0.2 points behind cdxgen) and second on precision (0.1 points behind Trivy). It is the
only tool in the top two on both. cdxgen's lead is one repository: on jellyfin it runs `dotnet restore` itself
and reads the result (100 packages). Prism finds 71 packages that cdxgen misses, spread over 11 repositories.

**With the package manager allowed.** `prism sbom --resolve` asks each package manager, in a temporary copy of
the build files, which versions it would install where no lockfile says:

| | recall | precision |
|---|---|---|
| Prism `--resolve` | **99.8%** (16,662) | 96.3% |
| Prism `--resolve`, packages labelled `resolved` left out | 99.8% | **99.7%** |
| cdxgen (runs `dotnet restore` by default) | 98.1% (16,381) | 98.9% |

The 39 Prism still misses are RxJava (35, its build needs a JDK 26 toolchain this machine lacked), vcpkg (2),
jellyfin (1) and eShop (1). On 2026-12-11, with JDK 26 present, `--resolve --fixtures` listed 16,698 of 16,701
(100.0%), and RxJava 35 of 35. 585 of the 635 extras are packages Prism labels `resolved`: versions a package
manager would choose today, which no lockfile reference can hold.

**Held out.** 13 repositories used in no earlier work (v2.4.0, 2026-12-11): Prism 3,482 of 3,482 locked
packages, 8 extras (2 real Carthage pins, 6 made-up pins in webpack's test cases). Syft 3,415, Trivy 3,450,
cdxgen 3,482. Every document valid under the CycloneDX CLI 0.33.1 and the 1.6 schema. Trivy reading Prism's
SBOM finds the vulnerabilities Trivy finds scanning the repository.

**Licenses.** Offline, Prism names a license for 53.7% of packages, from metadata already on the machine (the
other tools: 22–25%). With `--fetch-licenses` (deps.dev) it is 98.2%. Of 91 licensed packages drawn at random,
87 were exact SPDX ids, 4 the right license under a non-SPDX name, none wrong. On 154 packages where tools
disagreed, Prism was never wrong (Syft right 61.5%, Trivy 89.5%, cdxgen 77.6%).

**Cryptography (CBOM).** Five tools: Prism, CBOMkit, cdxgen `--include-crypto`, qelens `cbom` 0.1.2 and CodeQL
2.27.6 (its experimental crypto inventory queries: Java `quantum/InventorySlices`, Python
`cryptography/inventory/new_models`; it has none for Go or JavaScript).

Recall: reviewers read the source of 18 repositories used in no earlier work and listed every cryptographic site.
A site is found when the tool reports one in the same file within one line. "Standard-API sites" are calls into a
standard crypto API (Go `crypto/*`, Java JCA, Python `hashlib`/`hmac`/`cryptography`, Node `crypto`, WebCrypto).

| set | standard-API sites | Prism v2.8.0, all recorded sites | Prism v2.8.0, CBOM assets | CodeQL | CBOMkit | qelens | cdxgen |
|---|---|---|---|---|---|---|---|
| 6 repositories, 2026-12-11 | 290 | 82.4% | 68.3% | 9.0% | 1.0% | 9.0% | 0% |
| 12 repositories, 2026-12-13 | 469 | 87.6% | 65.9% | 18.1% | 7.2% | 4.9% | 0% |
| both | 759 | **85.6%** (650) | **66.8%** (507) | 14.6% (111) | 4.9% (37) | 6.5% (49) | 0% |
| Java and Python repositories only | 306 | 83.0% (254) | 55.6% (170) | 36.3% (111) | 12.1% (37) | 7.8% (24) | 0% |

The last row is the 9 repositories in the languages CodeQL and CBOMkit read. Algorithm families tied to a line of
code, 12-repository set: Prism 71.1% (96/135), qelens 37.0%, CodeQL 28.1%, CBOMkit 20.0%, cdxgen 0%; qelens'
families come mostly from import lines, which the scorer counts as code.

Prism v2.6.0 on the 12-repository set was 69.5% all recorded sites and 48.0% assets only. The set showed gaps,
fixed in v2.7.0–v2.7.2, and was then rerun unchanged: Node crypto and WebCrypto reached through values the type
checker cannot follow (node-jose 1 → 67 of 78, simplewebauthn 0 → 7 of 7); Python methods on a crypto object held
in a local name (jwcrypto 9 → 17 of 17); methods on a Node crypto object, also through a promise; and operations
on a value whose algorithm is known, listed as uses of that asset. On 71 earlier repositories the fixes added 166
sites and removed or relabelled none; every added site was read against its source. v2.8.0 lists a JDK key's
getter (`RSAKey.getModulus()`) as an operation, not an RSA or EC site: 63 lines leave the assets view, 4 of them
reference sites (a point encoding, a curve-order check), which stay listed as operations.

Precision: claims were drawn at random from each tool's output and judged against the source by reviewers not told
which tool made them. "Fully correct" names the right algorithm with its parameters; "correct or under-specified"
also counts a right algorithm missing a parameter (for example, AES without its mode).

| sample | claims | fully correct | correct or under-specified |
|---|---|---|---|
| Prism v2.6.0, 12 repositories, round 1 | 150 | 84.7% (78–90%) | 96.0% (92–98%) |
| Prism v2.7, 12 repositories, round 2 | 150 | 68.0% (60–75%) | 92.7% (87–96%) |
| Prism v2.8.0, 12 repositories, round 3 | 100 | 68.0% (58–76%) | 92.0% (85–96%) |
| **Prism, all rounds** | 400 | **74.2%** (70–78%) | **93.8%** (91–96%) |
| CodeQL, round 2 | 60 | 41.7% (30–54%) | 78.3% (66–87%) |
| CBOMkit, round 1 | 60 | 28.3% (19–41%) | 65.0% (52–76%) |
| qelens, round 2 | 60 | 6.7% (3–16%) | 10.0% (5–20%) |

Prism's rounds 1 and 2 differ by sample, not by reviewer: on the 17 claims both rounds judged, 16 verdicts agree, and
137 of round 2's 150 claims are sites v2.6.0 already listed. Round 2 drew more test code that reads a key's parts
(`getModulus()` in an assertion), which v2.7 listed as an RSA site and the reviewers judged wrong; v2.8.0 lists
them as operations. Round 3 drew none of them (they were 4% of sites), and its figures match round 2's. Most of its
partial verdicts are a function the asset has elsewhere ("keygen") claimed at a line that only holds or loads a key:
CycloneDX states an asset's functions once, for all its occurrences, and the claims carry them to each line. Its
wrong verdicts: a size constant (`aes.BlockSize`, `md5.Size`; in gokrb5 the only trace of AES in its own code, so
they stay listed), key files, a test wrapper of `importKey`, an HMAC import claimed as encryption, a feature check of
a PSS constant, and an OpenSSH certificate written as X.509 (fixed in v2.8.0). Most of qelens'
claims are import lines and exception types (`GENERALSECURITYEXCEPTION`). Earlier samples (v2.3.0–v2.4.0, 6–13
repositories): 82%, 66%, 70% and 93% fully correct; 93.0%, 91.0%, 92.8% and 100% correct or under-specified.
cdxgen ties no finding to a line of code.

**Post-quantum labels (v2.8.0).** Each asymmetric algorithm and key file is labelled quantum-vulnerable (NIST IR
8547), post-quantum (FIPS 203/204/205, SP 800-208) or hybrid, with its role. On the 18 repositories every asymmetric
asset and key file got a label, and none was wrong on reading: plain `RSA` and `RSA-2048` keys are "key", not
"encryption", since the catalog cannot tell whether such a key signs. Assets whose algorithm the code does not name
stay unlabelled. Quantum-vulnerable sites, outside tests: sshj 257 of 458, caddy 48 of 89, jose 24 of 32. Post-quantum:
sshj (ML-KEM-768, ML-DSA), caddy (X25519MLKEM768, a hybrid, named in its TLS configuration code). `--callers` marks
sites in functions the call graph finds no caller for: 1 of caddy's 453 crypto sites and none of sshj's.

Data and scorers: [heldout-2026-12-11](data/heldout-2026-12-11/cbom_recall.py),
[heldout-2026-12-13](data/heldout-2026-12-13/cbom_recall.py), with the reference lists, each tool's extracted
sites, and the three precision rounds with their claims, verdicts and keys.

What Prism still misses:

- sshj, 42 of 141: calls on sshj's own `Signature`, `Cipher` and `MAC` interfaces. The scorer counts them as
  standard API because the names match; they are the library's wrappers, and Prism lists the JCA calls inside them.
- Assets only: a constant-time compare (`hmac.Equal`, `compare_digest`) names no algorithm and is not an asset
  (gokrb5's 24 misses). An operation on a cipher or digest held in a field of a shared base class (sshj's
  `BaseDigest`, `BaseCipher`) is recorded but not tied to an asset: each subclass gives it a different algorithm.
- Algorithms named by a string a library reads (JWS `"RS256"`, a table of signature methods). v2.9.0 reads them
  for the JWT/JOSE libraries listed in the main README; other libraries' strings are still not read.

CBOMkit reads Java, Python and C# only; CodeQL's crypto inventory Java and Python only. cdxgen lists key and
certificate files by name and no line of code. Limits: one run per tool; the 12-repository reference was built by
two reviewers per repository with an adjudicator for disagreements, the 6-repository one by one reviewer.

## Quantum-vulnerable cryptography, compared with Bearer (2026-12-14 to 12-15)

Bearer 2.1.3 with Cycode's pqc-rules (c786dd3) finds RSA, DSA, DH, ECDH, ECDSA and EdDSA in code. It was compared
with Prism on three sets of 12 repositories, each picked by the same fixed rule: GitHub crypto topics, 500–30,000
stars, ranked by stars, a licence, 5–80 files using a crypto API, three per language (Go, Java, Python,
JavaScript/TypeScript), none used before. Two reviewers per repository listed every crypto site in non-test code;
an adjudicator settled each site only one listed. A site is found when a tool reports the same file within one
line. "Quantum-vulnerable" is the subset of reference sites naming one of the algorithms above.

"v2.9.0" below is the JWT/JOSE and precision work released in v2.9.0, measured as a frozen candidate build
(binary checksum recorded) of the same code. It was written while looking at the first set, so that set is
development data. The second set's precision showed name-table false positives, fixed before the third set was
picked. Only the third set measures v2.9.0 on repositories it was not tuned on.

| set | reference sites (quantum-vulnerable) | Prism v2.8.0 | Prism v2.9.0 | Bearer + pqc-rules |
|---|---|---|---|---|
| first, 2026-12-14 (tuned on) | 1,285 (319) | 14.1% (45) | 26.0% (83) | 17.9% (57) |
| second, 2026-12-14 | 875 (211) | 40.3% (85) | 40.3% (85) | 10.4% (22) |
| **third, 2026-12-15** | 1,019 (317) | 34.7% (110) | **37.5% (119), 95% CI 32–43** | **19.6% (62), CI 16–24** |

Standard crypto API sites, third set: Prism 65.0% (223 of 343), Bearer 5.5%. First set: 65.7% and 5.3%. Prism
finds more quantum-vulnerable sites than Bearer in 5 of the third set's repositories and fewer in 2 (pocket-id,
django-oauth-toolkit); in 4 neither finds any. Both still miss most quantum-vulnerable sites.

**Counting rule, corrected 2026-12-17.** The table counts a reference site as found when Prism lists any site on
that line. Prism's list includes lines it read and labelled `not-asset` (a PEM decode, a certificate field: the
line names no algorithm), so those counted as found. Bearer's findings are all claims. Counting only the sites
Prism lists as an asset or an operation on one, which is the like-for-like figure:

| set | Prism v2.8.0 | Prism v2.9.0 | Bearer + pqc-rules |
|---|---|---|---|
| first (tuned on) | not rescored | 22.9% (73) | 17.9% (57) |
| second | 36.0% (76) | 36.0% (76) | 10.4% (22) |
| **third** | 30.3% (96) | **32.5% (103), 95% CI 28–38** | **19.6% (62), CI 16–24** |

Standard crypto API sites under the same rule: third set 61.8% (212 of 343), first set 62.4% (269 of 431); all
third-set sites 40.9% (417 of 1,019), not 44.4%. Prism still finds more than Bearer on every set, and the
per-repository count on the third set is unchanged (more in 5, fewer in 2). Use these figures when comparing
with Bearer. `STRICT=1` on the second and third sets' `score.py` gives them (`recall-strict.txt`); the default
still reproduces `recall.txt`.

Precision, judged blind as above (claims drawn at random; on the third set each claim shows the function Prism
reports at that line, not the asset's functions over all its sites):

| sample | claims | fully correct | correct or under-specified |
|---|---|---|---|
| Prism v2.8.0, first set | 100 | 85.0% (77–91%) | 98.0% (93–99%) |
| v2.9.0 code before the name-table fix, second set | 100 | 23% (16–32%) | 29% |
| **Prism v2.9.0, third set** | 100 | **82% (73–88%)** | **93% (86–97%)** |
| Prism v2.9.0, third set, sites v2.8.0 does not report | 22 | 55% | 100% |
| Bearer + pqc-rules, second set | 24 | 100% | 100% |
| **Bearer + pqc-rules, third set** | 64 (all) | **80% (68–88%)** | **84% (74–91%)** |

On the second set, 74 of the 100 Prism claims fell in sslyze, whose cipher-suite name table
(`_cipher_suites_rfc_names.py`, 2,022 occurrences) Prism listed line by line; v2.8.0 does the same. Without that
file, 54.8% were fully correct. The table rows, cipher names in tests' expected values, X.509 name attributes and
RSA's CRT helpers are no longer listed. Bearer's claims are rule titles, so a reviewer could tell them apart.

What Prism misses on the third set: algorithm constants of lestrrat-go/jwx (pocket-id: Bearer 18, Prism 9),
jwcrypto calls and `RS256` names in django-oauth-toolkit (Bearer 3, Prism 0), JSch and libsodium calls; fq's own TLS suite table (75 rows); algorithms
passed to the `openssl` command (pem); and aioquic's algorithm enums. They were found on the third set and are not
fixed here, so that set stays a measurement.

**After v2.12.0 (2026-12-17): the third set becomes development data.** Those misses were then worked on:
lestrrat-go/jwx, jwcrypto, JSch, jasypt, paramiko, libsodium, crypto-js, bcrypt, argon2, fast-jwt and the noble
libraries; `openssl`, `keytool` and `ssh-keygen` command lines; SSH and JOSE algorithm names in source strings;
a Python `algorithms=["RS256"]` list. The build was written while looking at the third set, so its figures there
show what moved and measure nothing: 49.8% (158 of 317) of the quantum-vulnerable sites listed as an asset or an
operation (55.2%, 175, counting any listed line), 51.5% (525) of all sites, and standard API sites unchanged at
61.8%, since nothing added is a standard API. Still missed there: fq's vendored TLS suite table (76 sites, bare
Go identifiers, not read so as not to repeat the second set's name-table false positives), aioquic's TLS group
and signature-scheme enums (30), `openssl` options pem builds from variables (16), and defaults, tables and
configuration values that name an algorithm without calling anything.

Over the 36 repositories of the three sets the build lists 6,317 asset sites where v2.12.0 lists 5,745: 583
added, 240 of them in tests, 223 read from text (names and command lines) and 360 from library rules. Eleven
v2.12.0 sites are gone: nine "unspecified signature" sites that now name their algorithm, and two read from a
minified bundle (`dist/index.js`), which is no longer read. Code sites tied to a runtime or package rose from
85.9% to 95.1%. Precision was not measured blind. The agent that wrote the change read 60 added claims drawn at
random against their source: none named a wrong algorithm; five were imprecise or repeated (a lone `"ssh-rsa"`
read as RSA with SHA-1, jwcrypto's `algs=` not read, a name repeated from the call above it), and those cases
were then fixed. Names in test files' strings were dropped as a class before that sample. A fourth set, picked
by the same rule and reviewed before this build is run on it, is needed to measure recall and precision; it
was run the same day (below).

**A fault in the third set's reference.** 76 of its 317 quantum-vulnerable sites are rows of fq's TLS suite
table (`format/tls/tlsdecrypt/cipher_suites.go`). The rows carry names such as
`TLS_ECDHE_RSA_WITH_AES_128_GCM_SHA256`, but fq decrypts captured traffic from a key log and does no key
exchange: the table's key-agreement entries (`ecdheRSAKA`, `ecdheECDSAKA`) are stubs that return nil, and the
file says fq uses only the cipher, MAC and AEAD. Those 76 are not uses of RSA or ECDHE. No tool reported them,
so every tool's quantum-vulnerable recall on this set is understated by the same 76 sites in the denominator.
The reference is left as the reviewers wrote it; a next set's reviewer brief should ask for a use, not a name.

**Not built, and why.** Listing fq's table rows or aioquic's TLS enum declarations: they define names and use
nothing. Following the repository's own enum or constant to the algorithm it stands for (aioquic's
`Group.SECP256R1`, lego's `certcrypto.RSA2048`): correct where it works, but a new mechanism that would add about
ten sites here, and it should come with its own blind precision check. Listing every caller of a helper whose
algorithm is fixed inside it (aioquic's `hkdf_expand_label`, Bastillion's `hashV2`): the algorithm is already
listed where the helper calls it, a caller adds no asset, and `prism query` lists the callers; Prism already
lists a caller where the caller chooses the algorithm. Labelling key loading (`jwk.ParseKey`,
`load_pem_private_key`) as an asset: the line names no algorithm, so it would add claims that say nothing.
`openssl` arguments pem assembles from variables, and UUIDs, are not read.

**Library models added after that (2026-12-17).** Chosen from how widely the libraries are used, not from the
benchmark's misses: Spring Security's crypto module, jBCrypt, Commons Codec, Guava `Hashing`, Cloudflare circl,
pquerna/otp, passlib, Werkzeug, Django's hashers, signing and crypto utilities, itsdangerous, pyotp, otplib,
speakeasy and argon2-browser. Four of them occur in the 36 repositories and add 53 sites there, 20 in tests
and 13 with the algorithm unspecified because a setting or a variable decides it (bcrypt in eladmin and
springdoc-openapi, Django signing and password hashing in django-allauth and django-oauth-toolkit, one-time
passwords in lego, DeepNotes and ack-nestjs-boilerplate); none is lost, and Guava's `Hashing.crc32()` in
cryptomator is correctly not listed. All 53 were read against their source by the agent that wrote the rules
and name the right algorithm; that is not a blind check. The rest are covered by unit tests, and circl and
pquerna/otp by a real Go module read through the compiler. On the third set this moves all sites from 525 to
529 and nothing else.

The post-quantum table gained lines for golang.org/x/crypto, circl, jwx v4, go-jose v4, the maintained JSch
fork, npm `jose`, jwcrypto, paramiko and PyCryptodome, each from the project's own release notes or changelog
as read on 2026-12-17. Left out because no released version, or no confirmed one, offers a post-quantum
algorithm: Nimbus JOSE+JWT (planned for 11.0), PyNaCl, sodium-native, the libsodium npm wrappers (0.8.3 ships
libsodium 1.0.22's `crypto_kem`, but which package exposes it was not confirmed), jsonwebtoken, fast-jwt, PyJWT,
python-jose, golang-jwt, jjwt and auth0 java-jwt.

### Fourth set (2026-12-17): the build above, on repositories it was not tuned on

The build with the gap work and the library models (`cbom-gaps` ff924d6, binary checksum recorded) was frozen,
then a fourth set of 12 repositories was picked by the same rule and reviewed, and only then were the tools run.

| reference sites | Prism v2.12.0 | frozen build | Bearer + pqc-rules |
|---|---|---|---|
| quantum-vulnerable, 283 | 57.2% (162), CI 51–63 | **65.7% (186), 95% CI 60–71** | **25.8% (73), CI 21–31** |
| standard crypto API, 483 | 81.6% (394) | **81.6% (394), CI 78–85** | 7.7% (37) |
| all, 1,208 | 48.7% (588) | 53.1% (641) | 6.3% (76) |

These count only sites Prism lists as an asset or an operation on one (`recall-strict.txt`). Counting also the
lines it labels as naming no algorithm: 71.4%, 84.5% and 62.7% for the frozen build (`recall-any-line.txt`). The
v2.9.0 code gives the same figures as v2.12.0 on this set. Prism finds more quantum-vulnerable sites than Bearer in
9 of the 10 repositories that have any (v2.12.0: in 7, fewer in uaa); in wreq-python neither finds one.

Precision, judged blind (234 claims in four batches, reviewers not told the tool):

| sample | claims | fully correct | correct or under-specified | wrong |
|---|---|---|---|---|
| **frozen build, drawn at random** | 100 | **70% (60–78%)** | **91% (84–95%)** | 9 |
| frozen build, sites v2.12.0 does not report | 69 | 68% (56–78%) | 83% (72–90%) | 12 |
| **Bearer + pqc-rules, every finding** | 74 | **99% (93–100%)** | **100%** | 0 |

Prism reports about eight times as many of the reference sites as Bearer and is less exact: 9 of 100 claims were
wrong and 21 named the right algorithm with less detail than the code fixes (a mode, a hash, a key size) or with
the wrong function. Bearer's 74 findings were all right. Fully-correct precision is lower than on the third set
(82%).

What was wrong in the frozen build's claims, from the verdicts:

- Algorithm names read from string literals where the code performs nothing: seven lines of uaa's own catalog of
  algorithm names (`cbom/CryptoAlgorithms.java`), its OIDC discovery document, a `"RS256"` returned by a name
  method in gopass. This is the name reader added after v2.12.0 and it is the largest group: 9 of the 12 wrong
  claims at sites v2.12.0 does not report.
- A JSch key-type constant compared in a branch (`KeyPair.RSA` in opscloud4's `SSHUtil`), listed as RSA and DSA.
- `totp.Generate` of pquerna/otp listed as a MAC; it creates a secret.
- A Spring `BCryptPasswordEncoder` constructor parameter listed as bcrypt.
- SSH key formatting (`ssh.NewPublicKey`, `MarshalAuthorizedKey`) listed as the SSH protocol; a default
  algorithm name set in uaa's `SignatureVerifier`; test assertions on an algorithm constant; a `KeyManager`
  wrapper listed as TLS. These seven are in v2.12.0 as well.

They are not fixed in the measured build, so the figures above are a measurement of it.

**After the measurement (same day): the fourth set becomes development data.** The groups above that have a
cause in the code were then fixed:

- A map entry's key written as a call (`entry("RS256", ...)`, `m.put("RS256", ...)`) is not read, like the
  `"RS256": ...` form before it; the row's value is read where it is the JDK's name for the algorithm
  (`put("RS384", "SHA384withRSA")`). A name method's answer (`case RS256: return "RS256"`) is not read.
- A Java constant compared or used as a case label (`KeyPair.RSA == type`) is not listed.
- A class of Spring Security's crypto module is listed where it is constructed, not where it is a field's or a
  parameter's type or `X.class`.
- `totp.Generate` and `hotp.Generate` of pquerna/otp are listed as random generation.
- `golang.org/x/crypto/ssh` functions that read, write or wrap a key are labelled as naming no algorithm, not as
  the SSH protocol; its fingerprint functions are SHA-256 and MD5.

Over all 48 repositories this removes 82 asset sites and adds 7 (8,349 remain); every removed site was read and
is one of the cases above. Of the 19 claims the judges called wrong, 10 are no longer made. Of the 110 they
called fully correct, one is lost: a row of uaa's `JwtAlgorithms` table whose value is a constant
(`put("ES256", DEFAULT_EC)`); four such rows are no longer listed. Still made: algorithm constants in test
assertions and defaults (`JWSAlgorithm.RS256`), uaa's list of supported algorithms in its OIDC discovery
document, the two `case "ES256"` labels in its catalog, a `KeyManager` wrapper. On the fourth set the fixed build
lists 185 of the 283 quantum-vulnerable sites (measured build 186) and 634 of all 1,208 (641): the seven fewer
are SSH key parsing lines in gopass, now labelled as naming no algorithm. That is a check that the fixes cost no
recall, not a measurement: the fixes were written from this set's verdicts, and the fixed build's precision has
not been judged blind.

What both tools miss: 51 reference sites are in files neither reads (41 Rust lines in wreq-python, which is a
Python wrapper over a Rust library; YAML and shell in opscloud4 and uaa). crypto-attacks has six sites, all one XOR
helper. Beyond those, Prism misses calls into libraries it has no model for (OpenSAML and Nimbus validators in
pac4j, age in gopass, Spring's `PasswordEncoder` interface in uaa), the repository's own wrappers (gun's `SEA`
functions, hanko's `aes_gcm`), and PEM and key parsing lines that name no algorithm.

How this set differs from the third, all decided before any tool was run on it:

- Go, Java and Python continue the same ranked list from where the third set stopped. That list had no unused
  JavaScript/TypeScript repository left, so the same search was run again without its 50-results-per-query cap and
  ranked by stars (`topics-ts.tsv`, `walk.txt`, `qualify.log`).
- The reviewers' brief has one more sentence: an algorithm table entry counts only where the code acts on it. It
  answers the third set's fq fault. The adjudicators were given the same sentence.
- The tools ran on git checkouts at the pinned commits, one copy per build. A first run on copies without `.git`
  gave no Prism output for hanko and crypto-attacks (Prism takes a directory with no `.git` and no build manifest at
  its root as no project); that run was discarded before scoring was read into any result.

Limits: one set of 12, one run per tool; the reviewers, adjudicators and precision judges are AI agents (Claude
Sonnet), as on the earlier sets; quantum-vulnerable recall differs widely between sets (third set 32.5% for
v2.9.0, this set 57.2% for the same code), so one set's figure does not carry to another codebase.

Data: [first](data/fresh-2026-12-14), [second](data/validation-2026-12-14), [third](data/third-2026-12-15),
[fourth](data/fourth-2026-12-17): the
selection, pinned commits, both reviewers' lists, adjudications, references, the recall results
(`recall.txt`), precision claims, verdicts and keys, and the scorers. Each tool's raw output is kept by us and
not published; the scorers expect it, unzipped, in an `out/` folder beside them. The run, merge and claim
scripts name the working directories of the run at their top; set them before rerunning.

## By ecosystem (recall, project lockfiles)

| ecosystem | packages | Prism | Prism `--resolve` | cdxgen | OSV | Trivy | Syft | GitHub | sbom-tool |
|---|---|---|---|---|---|---|---|---|---|
| npm | 12,046 | 100% | 100% | 100% | 100% | 100% | 100% | 94% | 65% |
| Cargo | 1,419 | 100% | 100% | 99% | 100% | 90% | 100% | 100% | 97% |
| PyPI | 816 | 100% | 100% | 95% | 100% | 100% | 86% | 95% | 8% |
| NuGet | 685 | 56% | 99.7% | 71% | 38% | 56% | 37% | 13% | 0% |
| Composer | 662 | 100% | 100% | 100% | 100% | 100% | 74% | 90% | 0% |
| Go | 533 | 100% | 100% | 99% | 100% | 100% | 100% | 96% | 55% |
| Maven/Gradle | 472 | 90% | 93% | 88% | 51% | 26% | 62% | 6% | 66% |
| Swift | 55 | 100% | 100% | 100% | 0% | 100% | 100% | 47% | 0% |
| Conan | 9 | 100% | 100% | 78% | 100% | 78% | 78% | 0% | 0% |
| vcpkg | 4 | 50% | 50% | 0% | 0% | 0% | 0% | 0% | 0% |

Maven/Gradle with `--resolve` is 100% with JDK 26 present (RxJava). NuGet without `--resolve` is low because
jellyfin and eShop commit no `packages.lock.json`; Prism lists the declared packages and says the rest are
missing.

## What the other tools miss

- **cdxgen** runs package managers by default (`dotnet restore`, and npm for a project without a lockfile),
  which is where its lead comes from. It wrote no SBOM for vite or poetry.
- **OSV-Scanner** writes no SBOM for Gradle without a lockfile, C# with central package versions, or vcpkg (5
  repositories: "No package sources found"). Maven resolution through deps.dev fails on SNAPSHOT parents. Swift
  is not read. 108 extras are NuGet versions written as ranges (`[1.8.6]`); 104 are transitive packages it
  resolved for `requirements.txt` files that pin only direct dependencies.
- **Trivy** finds 26% of Maven/Gradle packages and 90% of Cargo packages.
- **Syft**'s 91.0% precision comes from Maven transitive resolution, which we turned on; without the seven Java
  repositories it is 99.8%.
- **GitHub's dependency graph** describes the default branch today, not the commit scored: 26 of 45
  repositories had moved. On the 18 that had not, it scores 84.7% / 98.4% (Prism 93.2% / 99.6%; that subset is
  small and Java/C#-heavy). Without a dependency-submission action, Maven and Gradle are at 6%. It writes
  `package.json` ranges as versions (`^5.0.0`).
- **Microsoft sbom-tool** has no Composer detector, fails to parse current `pnpm-lock.yaml` files, found 8% of
  Python packages (its Poetry and uv detectors are beta), and reads no Swift, Conan or vcpkg. It writes
  `bcde.mvndeps` beside each `pom.xml`, so it was run on a copy.
- **Socket.dev** was not run. Its SBOM is built on Socket's servers from uploaded lockfiles and needs an
  account; its local `socket cdxgen` command runs cdxgen.

## Fixture lockfiles

Prism leaves `fixtures` and `__fixtures__` directories out by default: their lockfiles list what a test installs,
not what the project ships. It names them in the SBOM (`prism:sbom:not-read`). Counting them, recall is 81.2%
(other tools 69–98%); the difference is react's 3,911 fixture packages. `--fixtures` reads them (99.5% on
2026-12-11, with JDK 26).

## Without a lockfile

On 41 small projects, one per ecosystem and state (lockfile, installed tree only, build file only), compared with
each package manager's own answer (v2.4.0): Prism lists every package in 27 and calls none complete with packages missing.
In 13 of the others it lists what the build file names and says the rest is not known. With `--resolve` it lists
every package in 35. A lockfile that is stale, cut short or unparsable, and a package manager Prism does not read
(`Gemfile.lock`, `MODULE.bazel`, `pubspec.yaml` and others), make the SBOM incomplete and are named.

## Speed

A repository without Java or Kotlin gets its SBOM from the build files, with no index. webpack (111,000 files,
2,071 packages), first run on a fresh clone: Prism 6 s, Syft 12 s, Trivy 56 s, cdxgen 14 min 12 s.

## Known gaps (SBOM v2.5.0, CBOM v2.9.0)

- The SBOM has no serial number, timestamp, hashes or supplier.
- Optional dependencies of a project without a lockfile are not listed.
- A version range changed in `Cargo.toml`, `composer.json` or `pyproject.toml`, with the package still in the
  lockfile, is not detected. Bun's lockfile and npm workspace members are not checked against the lock.
- vcpkg versions fixed only by a registry baseline are left empty unless a vcpkg checkout is found. The
  installed-tree reader has not been tried on a real vcpkg tree.
- CBOM: OpenSSL cipher-string keywords (`HIGH`, `DEFAULT`) are not expanded into suites (since v2.6.0,
  named suites are listed with their algorithms); cryptography inside third-party
  libraries (circl, `jws`) is not followed; PEM encode and decode are not recorded. Rust and PHP usage sites are
  read through imports (4 of 16 wrong in the re-check); C# and Swift have no usage sites. JWT/JOSE libraries
  other than those the main README lists (lestrrat-go/jwx, jwcrypto), JSch, libsodium bindings,
  algorithms passed to the `openssl` command, and a project's own suite or algorithm tables (fq, aioquic) are
  not read.
- The Java and C# figures need the toolchain the project builds with. Without it Prism says the list is not
  whole, and why.

## How it was measured

- **Repositories and truth.** 45 public repositories ([harness/corpora.txt](harness/corpora.txt)), cloned
  2026-11-26 to 2026-12-09. Truth per repository from each ecosystem's own lockfile or resolver
  ([harness/truth.py](harness/truth.py)), never mutating the checkout. Totals cover the 43 where Prism, Syft,
  Trivy and cdxgen all wrote an SBOM; a later tool's missing output counts as nothing found.
- **Scoring.** Packages compared by ecosystem, name and version ([harness/compare.py](harness/compare.py)).
  PyPI versions compare by PEP 440. Fixture-only packages are left out of both sides for the project figures.
- **Adjudication.** On 2026-12-09 every difference between tools was traced to a lockfile line, a resolver's
  output or a source line and judged ([adjudication/](adjudication/)). Prism's 77 extras: 57 are exact pins in
  nest's sample `package.json` files; 20 are packages the truth missed, 4 of them vcpkg feature packages.
- **Tools.** Syft, Trivy and cdxgen ran 2026-12-09 ([harness/gen.sh](harness/gen.sh)); OSV-Scanner, sbom-tool
  and GitHub's API 2026-12-12 ([harness/other-tools/](harness/other-tools/)), with sbom-tool's and GitHub's
  SPDX converted for scoring. OSV-Scanner and sbom-tool ran on copies. Prism `--resolve` ran with .NET SDKs 8,
  10 and 11 installed; no corpus file changed (git status before and after).
- **Held out.** [data/heldout-2026-12-11](data/heldout-2026-12-11): repositories, commits, totals, the CBOM
  sample with verdicts, the 558-site crypto inventory and the misses.
- **CBOM samples.** [data/resample](data/resample) and [adjudication/cbom-resample.md](adjudication/cbom-resample.md).
- **Data.** [data/tools-2026-12-12](data/tools-2026-12-12) (seven-tool totals, per repository, `--resolve`,
  GitHub drift), [data/followup-2026-12-11](data/followup-2026-12-11) (by-language figures with the opt-in
  flags).

The scripts name their working directories at the top (`S` for the 2026-12-09 corpora, `N` for the
2026-12-12 run); set them before rerunning.

Limits: one machine, one run per tool, repositories chosen by us. CBOM reviewers are AI agents; samples of their
verdicts were checked by hand and held.

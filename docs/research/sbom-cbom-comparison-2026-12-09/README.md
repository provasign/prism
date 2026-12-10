# prism sbom / prism cbom against Syft, Trivy, cdxgen and CBOMkit (2026-12-09)

Every difference between tools was traced to a lockfile line, a resolver's output or a source line,
and a verdict was given: the tool is wrong, the ground truth was wrong, or the difference is a
scope choice. Prism candidate: local build of prism `302b1ee` with grove `9921636a` (unreleased).

## Result

An independent re-check on the released v2.3.0 is in [recheck-2026-12-10.md](recheck-2026-12-10.md):
the figures below hold, and it lists what they do not show.

After the SBOM fixes (items 1–17), a rerun split by language is in [by-language.md](by-language.md):
prism 97.9% recall, 99.9% precision on project lockfiles.

**SBOM.** On the project's own lockfiles (fixture, example and test-data lockfiles left out),
prism has the best precision and the second-best recall:

| tool | recall | precision | packages found / truth |
|---|---|---|---|
| prism | 97.2% | **99.9%** | 15,942 / 16,405 |
| cdxgen 13.2.0 | **98.3%** | 98.9% | 16,125 / 16,405 |
| trivy 0.77.0 | 95.0% | 99.3% | 15,591 / 16,405 |
| syft 1.57.2 | 94.7% | 90.8% | 15,540 / 16,405 |

Counting every lockfile in the repository, fixtures included, prism's recall is 80.4%. Others are
95.8–98.5%. The gap is react's 3,911 packages in `fixtures/*/yarn.lock`, which prism skips by design.

Totals are over the 43 repositories where all four tools wrote an SBOM. cdxgen wrote none for vite
or poetry. Of prism's 16 extra packages, 14 are right and the truth missed them; 2 are vcpkg packages
listed with an empty version (see the verdicts).

Prism's 463 misses come from eight causes. Five are prism bugs or gaps:

1. **Maven SKIPPED modules vanish** (bug, 32 packages). With `-fae`, Maven marks modules downstream
   of a failed one as SKIPPED. grove recovers only FAILURE modules through `dependency:collect`,
   so SKIPPED modules are dropped with no trace. Examples: jjwt-impl, guava-tests, guava-gwt.
   jjwt's SBOM then says `complete`. guava's blames only Kotlin, and doctor reports Java "complete".
2. **Stale cached Maven classpath** (bug). `java-classpath.json` survives `prism index --force`.
   Its merged list drops jars missing from disk at the first run, while the per-module contexts keep
   them. guava kept 3 of 5 `guava` jars until the file was deleted by hand. 16 of 45 packages after that.
3. **Dot-directories are skipped and not reported** (84 packages). gh-cli
   `.github/skills/cli-exercise/` (go.mod, package-lock.json) and tca
   `.github/package.xcworkspace/.../Package.resolved` are real projects. Every other tool reads
   them, and prism still says `complete`.
4. **Gradle ignored when a pom.xml exists** (11 packages, petclinic). Every tool misses the same 11.
5. **vcpkg baseline versions not resolved** (2 packages). With `builtin-baseline` and no override,
   the version is fixed (pegtl 3.2.7, gtest 1.15.2). prism leaves it empty and says why.

The other three are scope or environment, not prism errors:

- NuGet projects with no `packages.lock.json` (jellyfin, eShop): prism lists declared versions
  and says transitives are missing (~300). Only cdxgen runs `dotnet restore`; trivy matches prism.
- RxJava needs a JDK 26 toolchain this machine lacks (35). All four tools get 0.
- Fixture and example lockfiles (react, composer, poetry). Prism is right to skip test data:
  composer's fixture locks hold fake versions like `symfony/process@12345.1.2`. React's `fixtures/`
  are demo apps, which is debatable, and prism does not say it skipped them.

**Licenses.** 154 contested packages were checked against deps.dev, packagist and published POMs.
When prism gave a license, it was never wrong: 94% exact SPDX, 6% the right license under a
non-SPDX name. Syft was right 61.5% of the time, trivy 89.5%, cdxgen 77.6%. Coverage depends on
what is on this machine (Go 72%, Maven 81%, npm 47%, Cargo 74%, Composer 100%). One bug: Gradle-cache
jars report "the jar has no POM" because the `.pom` sits in another hash folder. That costs jadx 66
licenses.

**CBOM.** CBOMkit never found a valid site that prism missed. On 158 hand-checked prism sites,
130 were correct, 25 right but unspecified, and 3 wrong (98.1% not wrong). CBOMkit was 75.6% correct
(59/78) and finds nothing in Go or JavaScript. cdxgen names 8 algorithms in total. The 5 in JavaScript carry a file:line:col (in a `cdx:crypto:sourceLocation` property, not `evidence.occurrences`), and prism reports the same algorithm at every one of those lines; the 3 in Java have no location.

**CBOM after the fixes (same day, items 18–28 below).** Across the 20 corpora, asset names went from
345 to 437 and asset sites from 2,040 to 3,408 (1,139 to 1,751 outside tests). Unspecified sites
went from 86 to 77. No name was lost, except paseto's "HKDF" and "unspecified algorithm", which are
now HKDF-SHA-384 and the specific keys. CBOMkit still finds no valid site that prism misses: its
extra names are the same adjudicated set as before, minus paramiko Ed448, which prism now reports.
Table: `data/cbom-before-after.txt`; tool comparison: `data/cbom-after-fixes.txt`.

**CBOM accuracy after the fixes, judged independently** (`adjudication/cbom-resample.md`). Fresh
judges checked two seeded samples against the source; they did not know the tool or which sites
were new. The first sample (200 sites) found that the two new syntax-only readers (Python tables,
Go fallback) reported types that are only named, 19 wrong sites. That is fixed. The second,
held-out sample (100 sites, drawn after those fixes) gives **93.0% not wrong (95% CI 86–97%),
82% correct, 11% right but unspecified, 7% wrong**. Weighted by stratum size, it is 92.6% ± 7.0 not
wrong. Four of the 7 wrong sites are in the Go fallback used only when `go list` fails (jwx); 2 more
were fixed after the sample. These judges were stricter than the first adjudication (a type named
only in a declaration counts as wrong), so the figure is not directly comparable with the 98.1%
above. Three more fresh judges, also not told the tool, then checked every located CBOMkit and cdxgen finding:
**CBOMkit 73.4% not wrong (109 findings; 81.7% if an HMAC's inner hash counts), cdxgen 5 of 5**,
against prism's 93.0%. cdxgen types 30% of key and certificate files right (all are "certificate");
prism types all 120 it reports right and misses 6 (4 OpenSSH certificates, 2 explicit-parameter EC
files); those 6 are now read (item 29). Details at the end of `adjudication/cbom-resample.md`.
A second round of fixes (item 30) resolved most generic and unspecified sites (775 → 597 over the
20 corpora) and made jwx build with its `GOEXPERIMENT`. A third blind sample of 100 sites drawn
after it gives **91.0% not wrong (95% CI 84–95%), 66% correct**, 92.3% weighted; the new sites
score 90.0%, the unchanged 92.5%. All 9 of its wrong sites and 7 of its 8 resolvable ones were then fixed,
in prism's CBOM code only (no index or graph change); the one left is by design
(`adjudication/cbom-resample.md`, sample 3). The three samples agree within their
intervals; none found a regression in output that had already been judged.
The numbers above (437 names, 3,408 sites) are from before the resample fixes, which removed
type-only sites (jwx 1,166 → 892, pyjwt 112 → 66) and lost no algorithm name.

Prism's real CBOM misses at the time of the comparison, verified at the source (status in the work
list):

- Promisified Node calls lose their arguments: `promisify(crypto.generateKeyPair)` (jose Ed448/X448,
  paseto RSA-2048/Ed25519/P-384).
- Java constants passed through a constructor, `super()` or an enum: shiro AES and SHA-2, codec
  HMAC-SHA-*, about 12 jjwt names that end up "UNSPECIFIED".
- Python class attributes and algorithm tables: pyjwt SHA-384/512, paramiko's cipher and MAC table,
  python-jose AES-CBC.
- BouncyCastle not modelled: shiro Argon2 and BCrypt.
- A Go build tag drops code silently: golang-jwt `mldsa.go` is `//go:build go1.27`, so ML-DSA is
  absent while coverage says complete.
- Plain JavaScript (no TypeScript compiler) gets no code analysis at all, only key files:
  jsonwebtoken, forge. Prism says "javascript (absent)".
- JS/TS repositories need `node_modules`. Without it jose drops from 26 to 8 algorithms, paseto from
  11 to 0, and prism says so.

## Work list (priority order)

Status is tracked here. The evidence for each item is in "Verdicts" below and in `adjudication/`.

### SBOM: wrong or silent results

1. Maven modules skipped after a failure disappear. grove `internal/native/javac.go` re-collects only
   FAILURE modules; SKIPPED ones need `dependency:collect` too, or a recorded failure
   (jjwt-impl, guava-tests, guava-gwt; jjwt's SBOM says complete).
   **Status:** Fixed. A module the Reactor Summary lists as SKIPPED is recorded as failed, then collected with `dependency:collect`; a module whose collect goal fails after its header is no longer taken as collected with nothing. Jars that collect names but Maven never downloaded are listed from the module's classpath, noted "declared by the build; the jar is not downloaded". jjwt 88% → 100% recall; guava-tests collected; guava-gwt (its collect goal fails on snapshot source jars) is a named failure and guava's SBOM says "java (the classpath is not whole ...)".
2. `prism index --force` reuses a stale `java-classpath.json`. Its merged list drops jars that were
   not on disk at the first run, while the per-module lists keep them (guava 3 of 45 packages).
   **Status:** Fixed. A cache hit adds module entries now on disk that the merged list lacks. With items 1 and 2, guava 35.6% → 100% recall, edges 19.4% → 97.2%.
3. `prism doctor` reports `java: complete` with modules missing and 70k tolerated compile errors;
   the SBOM blames only Kotlin.
   **Status:** Fixed. javac's attributed-file and error counts are kept in the classpath record; at 50 or more errors and at least one per 20 files, Java reference sites are "partial" with the counts (guava: 33,694 errors in 3,251 files). Missing modules now reach the SBOM through item 1.
4. Dot-directories are skipped while the SBOM says complete (gh-cli and swift-composable-architecture
   `.github/` projects). Read them, or name them as not read.
   **Status:** Fixed. `.github` is read: gh-cli 84.3% → 100% recall, swift-composable-architecture 83.8% → 100%. Other dot-directories and fixtures that hold build files are named in `prism:sbom:not-read` and the text output; they do not change completeness.
5. False incompleteness for yarn v1 workspaces (react: `scheduler` is sibling workspace
   `packages/scheduler`).
   **Status:** Fixed. A dependency on a sibling workspace is an edge to that unit, and a workspace that depends only on siblings is not reported as unlocked (react: 6 false notes → 0).
6. False "Gradle edges not recorded: run prism index" right after indexing, on projects that only
   group other projects (jadx).
   **Status:** Fixed: the note appears only when no Gradle module has edges.
7. Gradle build ignored when a `pom.xml` exists, without saying so (spring-petclinic, 11 packages).
   **Status:** Fixed: the SBOM says "java (the Gradle build build.gradle is not read: the classpath is Maven's, from pom.xml)".
8. Skipped fixture lockfiles not named in the SBOM (react `fixtures/`).
   **Status:** Fixed with item 4: react names `fixtures` and `packages/react-devtools-cdt-mcp/fixtures`.

### SBOM: missing support

9. vcpkg purl type: write `pkg:vcpkg/<name>@<version>`, not `pkg:generic/...?repository_url=` with a raw `/`.
   **Status:** Fixed.
10. vcpkg versions fixed by `builtin-baseline` left empty (pegtl 3.2.7, gtest 1.15.2); at least emit
    `?repository_revision=<baseline>`.
    **Status:** Fixed. Every baseline package gets `?repository_revision=`; when a vcpkg checkout at that commit is found (`$VCPKG_ROOT`, `vcpkg/` beside the manifest or at the root), the version is its `versions/baseline.json` entry.
11. No `bun.lock` reader, and the note says nothing covers the package (axios `tests/smoke/bun`).
    **Status:** Fixed: packages and edges from `bun.lock`; `bun.lockb` alone is named as Bun's unread binary format. axios lists the 4 bun packages (not in the ground truth, which predates the reader).
12. No PEP 751 `pylock.toml` reader (pipenv, pydantic `.github/*`).
    **Status:** Fixed: packages, dev groups and edges. Read after Pipfile.lock, which pipenv keeps current beside a possibly stale pylock.toml (pipenv's `examples/`). pydantic gains 38 packages from `.github/` (precision against the old ground truth 100% → 89%; the truth did not read pylock files).
13. No dependency edges from pip-compile `requirements.txt` `# via` comments.
    **Status:** Fixed. flask gains 26 edges (`examples/celery`) and xtr 10; all are true dependencies, missing from the ground truth, which records no requirements.txt edges (edge precision against it reads 78.7% and 0%).
14. Minor: Conan purls without `?rrev=` from `conan.lock`.
    **Status:** Fixed.

### Licenses

15. Gradle-cache jars report "the jar has no POM": `jarLicenses` (`internal/core/sbomlicense.go`) looks
    only in or beside the jar; reuse the `pomRepositories` lookup (jadx 34% → ~94%).
    **Status:** Fixed: jadx 35.1% → 94.7% licensed.
16. Unmapped license names: `MPL 1.1`, `LGPL 2.1`, `GPL2 w/ CPE`,
    `GNU Lesser General Public License Version 3`, `Openfont-1.1`, mysql's
    "GPL v2 with Universal FOSS Exception".
    **Status:** Fixed: GNU, MPL and OFL names by family and version, with Classpath and Universal FOSS exceptions. Licensed share rises on ts-jose (56.9% → 92.1%), react, vite, core, koel.
17. Outer parentheses kept on npm license expressions, e.g. `(MIT OR CC0-1.0)`.
    **Status:** Fixed.

### CBOM: misses

18. Node crypto wrapped in `promisify` loses its arguments (jose Ed448, X448, secp256k1; paseto
    RSA-2048, Ed25519, P-384, HKDF-SHA-384, RSA-PSS-SHA-384).
    **Status:** Fixed. The alias forwards to its call sites: jose Ed448, X448, secp256k1; paseto RSA-2048, Ed25519, EC-P-384, HKDF-SHA-384. Left: paseto `crypto_worker.js:108-109` (`sign: util.promisify(crypto.sign)` reached through a worker message, not a call).
19. Java algorithm names through a constructor, `super()` or enum not resolved (shiro AES and SHA-2,
    commons-codec HMAC-SHA-*, about 12 jjwt names left "UNSPECIFIED").
    **Status:** Fixed for fields, getters, `super(...)`, enum constants and protected self-calls: shiro AES, Blowfish and SHA-2; codec HMAC-SHA-1/256/384/512; jjwt RSA-OAEP-SHA-256, RSA-PSS sizes, Ed448, x448. Left: jjwt `JcaTemplate` factory dispatch (26 unspecified sites, kept unresolved on purpose), shiro `JcaCipherService.java:417` (a built transformation string), codec `HmacUtils`/`DigestUtils` generic wrappers.
20. Python class-attribute algorithm tables not read (pyjwt SHA-384/512, paramiko
    `transport.py:228-293`, python-jose AES-CBC).
    **Status:** Fixed. astkit records class-body reads; prism reads unrecorded table names through the file's imports and pairs each table entry's cipher with its mode and key size: pyjwt SHA-384/512; paramiko AES-128/192/256-CTR/CBC, 3DES-CBC; python-jose AES-CBC and AES-GCM. Second round: paramiko `pkey.py:750` AES-256 (key from `key_iv[:32]`), `test_packetizer.py` AES-128 (`zero_byte * 16`), `transport.py:273,280` AES-128/256-GCM (entry key size without a mode row), `transport.py:289-296` HMAC-SHA-1/256/512 and HMAC-MD5 (entries keyed `hmac-*`); pyjwt `algorithms.py:494` HMAC-SHA-256/384/512 and `:766` ECDSA-SHA-256/384/512 at each algorithm's construction (`self.hash_alg` set in `__init__`, read through the class constant the constructor is given). Left: python-jose AES sizes that appear only in dict key names (`A192GCM`), not inferred from names.
21. BouncyCastle not modelled (shiro Argon2, BCrypt).
    **Status:** Fixed: lightweight API digests, engines, modes, MACs, signers, KDFs (Argon2i/d/id, bcrypt, SCrypt), agreements and the PQC packages. shiro Argon2* and bcrypt now reported.
22. Go files excluded by a build tag drop out while coverage says complete (golang-jwt `mldsa.go`,
    `//go:build go1.27`).
    **Status:** Fixed: Go coverage turns partial and names the files. Second round: those files are now read through their imported package names, so golang-jwt lists ML-DSA (13 sites); the detail says "read through imported package names instead".
23. WebCrypto algorithm objects set in a `switch` stay unspecified (jose `browser/generate.ts:46,152`).
    **Status:** Fixed: each case's object is named at its own line (jose `browser/generate.ts` RSA-PSS, ECDSA-P-256/384/521, ECDH). Left: the case `{ name: crv }`, where `crv` comes from the caller, keeps one "unspecified" at :152.
24. Plain JavaScript without TypeScript gets no code analysis, only key files (jsonwebtoken, forge).
    **Status:** Fixed when a typescript@5 is available outside the repository (global npm install, or `GROVE_TYPESCRIPT`); grove also uses Node10 resolution for plain-JS groups and the `@types/node` beside that compiler. jsonwebtoken now has `sign.js:116,119`, `verify.js:122,125`; forge `rsa.js:963,1043`. Second round: forge `prng.js:331,340` (a variable declared `null` and later given `require('crypto')` is read through that module), ts-uuid `native.ts` (a function re-exported as `{ randomUUID }`). Left: `util.globalScope.crypto` (typed `any`). Without any typescript@5 JavaScript coverage reads "absent" and only key files are listed; there is no syntax-only JavaScript reader.
25. Go not analysed at all when `go list` fails (jwx); needs a name-based fallback.
    **Status:** Fixed: a syntax-only reader of selectors on imported crypto packages, with literal arguments and locals declared from one crypto call; coverage says "read through imported package names, not type-checked". jwx: 2 → 37 asset names, 1,166 sites. Second round: the reader skips a member named only as a type (signatures, type arguments such as `Export[rsa.PublicKey]`, `new`), inside a message (`fmt.Errorf(..., ed25519.PrivateKeySize)`) or compared (`curve == elliptic.P256()`); the same filter applies to compiler-pass refs. jwx itself now builds: its Makefile sets `GOEXPERIMENT=jsonv2`, and grove retries `go list` with that experiment when the failure names `encoding/json/jsontext` or `encoding/json/v2` (kept in `.grove/go-experiment`). jwx is type-checked except its ML-DSA files (Go 1.27 package); generic CBC/HMAC/PBKDF2/AES/RSA/ECDSA sites 120 → 39, PBKDF2-SHA-256/384/512 and RSA-OAEP-SHA-* named.

### CBOM: wrong results

26. Wrong sites: jjwt `EdwardsPublicKeyDeriver.java:62` (ConstantRandom as SecureRandom); dtls
    `signaturehash_test.go:396` (UnknownSignatureAlgorithm as a signature); commons-net
    `FTPSClient.java:294` (hostname check as an X.509 certificate).
    **Status:** Fixed: all three are now not-assets or operations with a reason.
27. Inconsistent results:
    - jjwt `StandardKeyAlgorithms.java:43` RSA-OAEP vs RSA-OAEP-SHA-256 elsewhere.
    - commons-net TLS socket calls counted as assets, not operations.
    - 7 "unspecified" sites whose literal values could have been resolved.
    **Status:** Fixed: jjwt line 43 is RSA-OAEP-SHA-256 (the `PSource` label is now an option, not a second RSA-OAEP); commons-net TLS socket accessors are operations (94 → 34 asset sites). Of the 7 resolvable "unspecified" sites, 4 are resolved (jose `generate.ts:10`, paseto `crypto_worker.js:12`, `v1/key.js:6`, shiro `AbstractSymmetricCipherService.java:56`). Second round: all three resolved. gojose `symmetric.go:332,447` PBKDF2-SHA-256/384/512 (grove follows a same-file function's return values: `keyLen, h := getPbkdf2Params(alg)`); pyjwt `algorithms.py:494`; paramiko `pkey.py:750`. paseto `crypto_worker.js:108` is not resolvable (worker dispatch).
28. RSA-PSS key files not parsed (jsonwebtoken `test/rsa-pss-private.pem`).
    **Status:** Fixed, with Ed448 and X448 key files.
29. Found by the resample (open): OpenSSH certificates (`*-cert.pub`) not read (paramiko, 4 files);
    EC public keys and certificates with explicit curve parameters not reported (jsonwebtoken
    `ecdsa-public.pem`, `ecdsa-public-x509.pem`); Go fallback still reports a size constant inside an
    error message, a bare type argument and a curve comparison (jwx); commons-net `IMAPSClient` gets
    "TLS" on a constructor path that takes the caller's SSLContext.
    **Status:** Fixed except commons-net. OpenSSH certificates are read as certificates of the key
    they certify (paramiko: RSA-1024, EC-P-256, Ed25519); EC keys and certificates with explicit
    parameters are matched to their named curve (jsonwebtoken: 3 files, EC-P-256, signature
    ECDSA-SHA-1); the jwx message, type-argument and comparison sites are not-assets. commons-net
    `IMAPSClient.java:148` stays: the constructor stores "TLS" in the field the context factory reads
    when the caller's context is null, so the value does reach `SSLContext.getInstance` on that path.
30. Found in the second round (all fixed unless noted):
    - Generic key sites in Go. `ecdsa.GenerateKey` now reads its curve (ECDSA-P-256 from
      `elliptic.P256()`), and a method called on a key names what the key was made as (`key.Public()`
      after `ecdsa.GenerateKey(elliptic.P384(), …)` is ECDSA-P-384; `ecdh.P256().GenerateKey`
      gives ECDH-P-256). grove records the receiver's origin for Go method calls. gojose, dtls,
      jwx, spiffe: about 90 sites named with their curve.
    - A caller's local passed to a helper (`block, err := aes.NewCipher(key); ctr(block, iv)`):
      followed to its one value. srtp `crypto_test.go:17` CTR → AES-CTR at its callers; codec
      `DigestUtilsTest` MD5/SHA-224 at `new DigestUtils(algo)`.
    - Node `crypto.sign`/`verify` name their scheme from the key object's padding
      (`RSA_PKCS1_PSS_PADDING` → RSA-PSS-SHA-x, `RSA_PKCS1_PADDING` → RSA-PKCS1-1.5-SHA-x):
      forge `ghsa-ppp5-5v6c-4jwp.js:141,151,155`.
    - grove lost every compiler edge on `index --force` when the compiler was unavailable on that
      run (TypeScript 7 on PATH): `UpsertFile` deletes a re-extracted file's edges, and only
      cross-file incoming edges were saved. jsonwebtoken lost all 11 code sites while coverage said
      "complete". Now an unchanged file's own compiler edges are carried, and an analyzer that could
      not run while files of its languages changed is no longer marked complete (coverage "absent").
    - Left as designed: jjwt `JcaTemplate` (26 unspecified sites; the name arrives through a factory
      registry), shiro `JcaCipherService.java:417` (transformation string built from setter-held
      fields), paseto `crypto_worker.js:108` (worker dispatch), jose `browser/generate.ts:152`
      (`{ name: crv }`, constrained only by the enclosing case labels), jose `rsa-pss.test.mjs:90`
      (hash from a template literal over a loop variable), dtls and jwx test tables of algorithm
      constants, python-jose sizes in dict key names, age `plugin/encode_go1.20.go:20` (a curve in a
      guard is a comparison, so X25519 is not claimed at :23). The HMAC convention (CBOMkit names the
      inner hash where judges wanted HMAC-x) is a policy question; prism already names HMAC-x.
    - Sample 3 findings, fixed: a class read only by `isinstance`/`issubclass` (paramiko,
      python-jose: 14 sites), `(*T)(nil)` conversions, `ecdh` `Curve()` accessors, `ecdsa` key
      `.ECDH()` (now ECDH), ML-DSA parameter sets (`mldsa.MLDSA44()` → ML-DSA-44), X25519 keys named
      through their maker, size constants in a function's parameter types (age), rejected rows of
      a Go test table (`wantErr: true`; dtls), a curve the class enforces (pyjwt
      `ECAlgorithm(SHA256, SECP256R1)` → ECDSA-P-256-SHA-256), Node's default PBKDF2 hash (forge →
      PBKDF2-SHA-1), a key made by a repository function in another package (jwx
      `jwxtest.GenerateX25519Key` → x25519; spiffe `test.NewEC256Key` → ECDSA-P-256, 19 sites), the
      cipher inside `Cipher(algorithms.AES(k), modes.CBC(iv))` (paramiko → AES-128-CBC). Left by
      design: jwx `jwk/okp.go:123`, an `*ecdh.PrivateKey` of any curve that jwx labels X25519.

## Setup

- **Repositories**: 45 SBOM corpora covering every grove language with a package manager, at least
  three per ecosystem. 20 CBOM corpora: Go 7, Java 5, JS/TS 5, Python 3. Shallow clones; commits
  are in the table below.
- **Tools**: syft 1.57.2 with dev deps, local Maven repo, transitive Maven and remote Go licenses
  turned on. trivy 0.77.0 in Docker with `--include-dev-deps`, license scanner and `~/.m2` mounted.
  cdxgen 13.2.0 in Docker, on a copy. CBOMkit action (`ghcr.io/cbomkit/cbomkit-action:latest`,
  2026-12-08), on a copy, run once per Maven module (see below). cdxgen `--include-crypto`.
- **Ground truth** (`harness/truth.py`) comes from each ecosystem's resolver where one runs offline
  or in a container. Lockfiles are parsed only where the lockfile is the resolver's output.
  - Go: `go list -m all`, `go mod graph`. Maven: `mvn dependency:tree -Dverbose`, every scope.
  - Gradle: `gradlew dependencies` per project, in Docker with the build's own JDK; source-set
    compile and runtime classpaths only. NuGet: `packages.lock.json`, else `dotnet restore` in Docker.
  - npm, pnpm, yarn, Cargo, Composer, uv, Poetry, Pipfile, Swift and Conan: the lockfile.
    requirements.txt: `==` pins. vcpkg: `vcpkg.json` plus `versions/baseline.json` at `builtin-baseline`.
  - Local, workspace and `file:` packages are first-party code and are scored apart.
- **Scoring** (`harness/compare.py`): package identity is purl type, name and version, normalized the
  same way for every tool. The `classify.py` and `totals.py` scripts produce the categories and totals.
- **Adjudication**: every category of difference, for every tool, was traced to evidence. The
  detailed tables are in `adjudication/` (`js.md`, `other.md`, `licenses.md`, `cbom.md`), each row
  with its lockfile line or source line.

### Fairness fixes made during the run

Each was found by a difference that turned out not to be a tool's fault.

- Maven Central rate-limited this IP (HTTP 429) for 30 minutes during the first pass. Every Maven
  and Gradle result (prism index, trivy, syft, cdxgen) was rerun after the block cleared.
- The truth first missed dot-directories, `requirements.txt` next to a uv.lock, eShop's
  `artifacts/obj` assets (`UseArtifactsOutput`) and Gradle build-tool classpaths. jadx's Gradle report
  interleaved under `org.gradle.parallel` and was rerun with one report file per project. jadx went
  from 64% to 100% for prism once the truth was right.
- CBOMkit finds nothing from the root of a multi-module Maven build: jjwt from the root found 0 assets,
  from `impl/` 6. It was run per module and the results merged. Compiling first did not change
  its result.
- Prism is offline by design. A second prism pass ran after the resolvers had filled the Go and Cargo
  caches. The cold pass is kept as `*.prismcold.json`: same packages, fewer licenses and Go edges
  (etcd 67.6% edges, honestly marked incomplete).

## Results per repository (project scope, recall / precision %)

| repo | lockfiles | truth | prism | syft | trivy | cdxgen |
|---|---|---|---|---|---|---|
| age | go | 7 | 100 / 100 | 100 / 100 | 100 / 100 | 100 / 100 |
| spiffe | go | 11 | 100 / 100 | 100 / 100 | 100 / 100 | 100 / 100 |
| gin | go | 32 | 100 / 100 | 100 / 100 | 100 / 100 | 100 / 100 |
| ghcli | go, npm | 458 | 85 / 100 | 100 / 100 | 100 / 100 | 99 / 100 |
| etcd | go (14 modules) | 300 | 100 / 100 | 100 / 100 | 100 / 100 | 100 / 100 |
| commons-compress | maven | 57 | 100 / 100 | 100 / 22 | 0 / – | 100 / 95 |
| jackson-databind | maven | 26 | 100 / 100 | 81 / 33 | 8 / 100 | 100 / 100 |
| guava | maven | 45 | 36 / 100 | 89 / 9 | 16 / 88 | 96 / 98 |
| petclinic | maven, gradle | 170 | 94 / 100 | 88 / 16 | 62 / 100 | 94 / 100 |
| jjwt | maven | 25 | 88 / 100 | 100 / 18 | 24 / 100 | 64 / 100 |
| rxjava | gradle | 35 | 0 / – | 0 / – | 0 / – | 0 / – |
| jadx | gradle | 114 | 100 / 100 | 0 / – | 0 / – | 100 / 64 |
| ts-jose | npm | 404 | 100 / 100 | 100 / 100 | 100 / 100 | 100 / 100 |
| axios | npm | 679 | 100 / 100 | 100 / 99 | 100 / 99 | 100 / 99 |
| nest | npm | 1419 | 100 / 100 | 100 / 100 | 100 / 100 | 100 / 100 |
| core | pnpm | 610 | 100 / 100 | 100 / 97 | 100 / 100 | 100 / 100 |
| vite | pnpm | 1201 | 100 / 100 | 100 / 99 | 100 / 100 | no SBOM |
| koel | pnpm, composer | 1108 | 100 / 100 | 96 / 100 | 100 / 100 | 100 / 100 |
| prettier | yarn berry | 1048 | 100 / 100 | 100 / 100 | 100 / 99 | 100 / 100 |
| jest | yarn berry | 2160 | 100 / 100 | 100 / 100 | 99 / 99 | 100 / 100 |
| react | yarn v1 | 3324 | 100 / 100 | 100 / 100 | 100 / 100 | 100 / 100 |
| ripgrep | cargo | 73 | 100 / 100 | 100 / 100 | 96 / 100 | 100 / 100 |
| rage | cargo | 380 | 100 / 100 | 100 / 100 | 73 / 100 | 99 / 100 |
| alacritty | cargo | 288 | 100 / 100 | 100 / 100 | 98 / 100 | 98 / 100 |
| axum | cargo | 234 | 100 / 100 | 100 / 100 | 91 / 100 | 100 / 100 |
| composer | composer | 36 | 100 / 100 | 83 / 100 | 100 / 100 | 100 / 100 |
| bookstack | composer, npm | 804 | 100 / 100 | 96 / 100 | 100 / 100 | 100 / 100 |
| monica | composer | 247 | 100 / 100 | 65 / 100 | 100 / 100 | 100 / 100 |
| pydantic | uv, cargo, npm | 306 | 100 / 100 | 100 / 100 | 100 / 89 | 100 / 100 |
| fastapi | uv | 166 | 100 / 100 | 100 / 100 | 100 / 100 | 100 / 100 |
| flask | uv, requirements | 78 | 100 / 100 | 100 / 99 | 100 / 99 | 100 / 99 |
| poetry | poetry | 95 | 81 / 100 | 100 / 82 | 100 / 99 | no SBOM |
| textual | poetry | 111 | 100 / 100 | 100 / 100 | 100 / 100 | 100 / 100 |
| pipenv | Pipfile.lock | 86 | 100 / 100 | 10 / 100 | 98 / 92 | 100 / 67 |
| httpx | requirements | 15 | 100 / 100 | 100 / 100 | 100 / 100 | 100 / 71 |
| server (bitwarden) | nuget, npm, cargo | 924 | 100 / 99 | 100 / 100 | 100 / 100 | 100 / 99 |
| jellyfin | nuget (no lock) | 170 | 41 / 100 | 0 / – | 43 / 99 | 100 / 97 |
| eshop | nuget (no lock), npm | 266 | 24 / 90 | 3 / 100 | 24 / 90 | 24 / 90 |
| swiftlint | swift | 9 | 100 / 100 | 100 / 100 | 100 / 100 | 100 / 100 |
| tca | swift | 43 | 72 / 100 | 100 / 100 | 100 / 100 | 100 / 78 |
| sourcekitten | swift | 3 | 100 / 100 | 100 / 100 | 100 / 100 | 100 / 100 |
| xtr | conan, requirements | 42 | 100 / 100 | 98 / 100 | 98 / 100 | 98 / 95 |
| resdata | conan, uv | 88 | 100 / 100 | 99 / 100 | 99 / 100 | 99 / 100 |
| cppgraphqlgen | vcpkg | 1 | 0 / 0 | 0 / 0 | 0 / – | 0 / – |
| fixed-containers | vcpkg | 3 | 67 / 67 | 0 / 0 | 0 / – | 0 / – |

Notes on the rows:

- **vite and poetry**: these two rows count every lockfile, because cdxgen wrote no SBOM there and
  they are left out of the project-scope totals. poetry's 81% for prism is entirely its skip of
  `tests/fixtures/*/poetry.lock`, which the adjudication counts as prism right.
- **vcpkg**: prism's "wrong version" is an empty version, with the reason stated.
- **eShop**: the truth's 3 MAUI projects could not restore in the container. prism's 7 "extras"
  there are their declared packages, so prism is right.

## Verdicts: who is wrong

### Prism wrong (fix list)

| # | finding | evidence | effect |
|---|---|---|---|
| 1 | Maven SKIPPED modules dropped silently; SBOM says complete | jjwt: reactor summary `JJWT :: Impl ... SKIPPED`; `java-classpath.json` has no `impl` context; guava-tests/guava-gwt same | jjwt misses bcprov/bcpkix/bcutil 1.84; guava misses caliper, mockito, jimfs, ... (29) |
| 2 | Cached `java-classpath.json` not refreshed by `index --force`; merged list filtered by jar existence at first run | guava `Contexts[guava/main]` 5 jars, top-level `Classpath` 3 (jspecify, error_prone missing) | guava 3 → 16 packages after deleting the cache |
| 3 | doctor reports `java: complete` with 70k tolerated compile errors and missing modules | `prism doctor` on guava | no warning to the user |
| 4 | Dot-directories skipped, composition still `complete` | gh-cli `.github/skills/cli-exercise/{tool/go.mod,scripts/package-lock.json}`; tca `.github/package.xcworkspace` | 84 packages |
| 5 | Gradle POMs not found for licenses (Gradle cache keeps `.pom` in another hash folder) | `internal/core/sbomlicense.go` `jarLicenses`; jadx 66 of 70 "no POM" jars have one | jadx Maven license coverage 34% instead of ~94% |
| 6 | vcpkg purl type | purl-spec registers `vcpkg`; prism writes `pkg:generic/...?repository_url=https://github.com/microsoft/vcpkg` with raw `/` | wrong purl type for every vcpkg package |
| 7 | vcpkg baseline version not resolved | cppgraphqlgen pegtl → 3.2.7, fixed-containers gtest → 1.15.2 at the pinned baseline | empty versions; could at least emit `?repository_revision=<baseline>` |
| 8 | False incompleteness for yarn v1 workspaces | react: "no yarn.lock covers packages/react-dom" and "scheduler@^0.28.0 not in yarn.lock", but `scheduler` is workspace `packages/scheduler` | react marked incomplete when it is not |
| 9 | No `bun.lock` reader; note says nothing covers the package | axios `tests/smoke/bun/bun.lock` | 1 package |
| 10 | No PEP 751 `pylock.toml` | pipenv `pylock.toml`, pydantic `.github/*/pylock*.toml` (trivy reads them) | not scored (truth lacks it too) |
| 11 | No edges from pip-compile `# via` comments | xtr `requirements.txt` `pyyaml==6.0.3  # via conan` | 0 edges where cdxgen gets 42 right |
| 12 | Gradle edges "not recorded: run prism index" right after indexing, for aggregate projects | jadx `build.gradle`, `jadx-commons/build.gradle` | false incompleteness note |
| 13 | Gradle build ignored when a pom.xml exists, not reported | petclinic (11 packages; all tools miss them) | silent |
| 14 | Unmapped license names: `MPL 1.1`, `LGPL 2.1`, `GPL2 w/ CPE`, `GNU Lesser General Public License Version 3`, `Openfont-1.1`; npm outer parentheses kept | `adjudication/licenses.md` | non-SPDX but correct |
| 15 | Minor: conan purl without `rrev`; skipped fixture lockfiles not named in the SBOM | xtr `fmt/12.1.0#50abab23...` | none |

CBOM, prism wrong or missing (all verified at the source line, `adjudication/cbom.md`):

| # | finding | evidence |
|---|---|---|
| C1 | Promisified Node crypto loses its arguments | jose `src/runtime/node/generate.ts:61-104` (Ed448, X448, secp256k1 absent); paseto `lib/v1/key.js:20`, `v2/key.js:76`, `v3/key.js:22` |
| C2 | Java constants through constructor / `super()` / enum not resolved | shiro `AesCipherService.java:47`; codec `HmacUtils.java:109-189`; jjwt ~12 names "UNSPECIFIED" at `JcaTemplate` |
| C3 | Python class attributes and tables not read | pyjwt `algorithms.py:320-322` (SHA-384/512 absent); paramiko `transport.py:228-293`; python-jose AES-CBC |
| C4 | BouncyCastle not modelled | shiro `Argon2Hash.java:248`, `BCryptHash.java:154` |
| C5 | Build-tag-excluded Go files drop silently while coverage says complete | golang-jwt `mldsa.go` `//go:build go1.27` on Go 1.26 |
| C6 | Plain JavaScript gets no code CBOM (declared "javascript (absent)") | jsonwebtoken, forge; jwx Go likewise when `go list` fails |
| C7 | Three wrong sites | jjwt `EdwardsPublicKeyDeriver.java:62` (ConstantRandom as SecureRandom); dtls `signaturehash_test.go:396` (UnknownSignatureAlgorithm); commons-net `FTPSClient.java:294` (hostname check as X.509 certificate) |
| C8 | Naming inconsistency | jjwt `StandardKeyAlgorithms.java:43` RSA-OAEP where Go/Python say RSA-OAEP-SHA-256; commons-net 70 TLS "asset" sites that are operations |

Status: C1–C8 were fixed the same day; what is left of each is under items 18–27 of the work list.

### Prism right where others disagree

- **Fixture lockfiles** (composer, poetry): test inputs with fake versions. Syft, trivy and cdxgen
  report them as dependencies.
- **Composer `replace`**: prism's extra edges to laravel/framework (monica 41, koel 22, bookstack 4)
  are right. My truth ignored `replace`.
- **yarn `resolutions` and v1 `optionalDependencies`**: prism's edges in jest, prettier and react are
  right. With the truth fixed, prism's react edge precision is 100%.
- **npm `peerDependencies` edges** (axios 114, nest 113, bookstack 36): prism, trivy and cdxgen
  include them. npm 7+ installs peers, so this is defensible; the truth left them out.
- **`JSONStream`**: npm purl names are case-sensitive. Trivy and cdxgen lowercase it.
- **NuGet without a lock**: declared versions are right, and prism says transitives are missing.
  bitwarden `AppHost.csproj` has no lock; prism lists its Aspire packages and the others miss them.
- **CBOM name disagreements** (7 sites): prism right or more precise in all. CBOMkit says AES-40
  (no such algorithm), SHA-1 for SHA1PRNG, AES-128 for AES-KW, and six unrelated names for an
  ML-KEM-768 call.

### Other tools wrong (summary; one line each with repro in `adjudication/`)

- **Syft**
  - Maven transitive resolution ignores mediation and dependencyManagement. petclinic lists 938
    packages against 170 resolved, e.g. junit-platform-commons 1.9.3 where the BOM manages 6.1.3.
  - Ignores Composer `packages-dev` and Pipfile `develop` (monica 65%, pipenv 10%).
  - Links npm edges by name, not by node_modules nesting, and turns poetry `[package.extras]`
    into edges.
  - Lists pnpm's own package-manager entries as packages, and reads test `dist-info` fixtures.
  - Maven licenses are mostly raw POM names (61.5% correct).
- **Trivy**
  - Maven: compile/runtime scope only, by design (commons-compress 0, jackson 8%).
  - Cargo: drops dev- and build-dependencies of members (rage 73%), and loses a second version of
    a direct crate (axum `serde_html_form@0.2.8`).
  - Uses alias names (`@jest/react-is-18`) and names packages `*` from `workspace:*`.
  - Wrong uv.lock edge versions, no Go or Cargo licenses, invalid license ids.
- **cdxgen**
  - Lists Go `replace ../path` modules as packages (etcd 18).
  - Cargo crates with 2+ versions get no dependency entry.
  - Swift versions are re-resolved instead of read from Package.resolved (tca swift-syntax 604.0.0
    vs pinned 603.0.2).
  - Invents versions for unpinned pip/setuptools and installs packages to pick versions (httpx).
  - Merges a workspace root with a same-named registry package (prettier, 153 wrong edges).
  - No SBOM for vite or poetry.
  - CBOM: algorithm names only, no locations, every key file typed "certificate".
- **CBOMkit**
  - Nothing for Go or JS.
  - From a multi-module Maven root it finds nothing; per module, it misses most of jjwt, pyjwt,
    python-jose and paramiko.
  - 19 of 78 findings wrong.

## Not covered or not checked

- Truth gaps still open, none of which change a prism verdict above: pylock.toml, bun.lock,
  deno.lock; MAUI projects (no workload in the container); guava-gwt (needs installed siblings).
- NuGet license coverage beyond the local cache; pnpm/yarn licenses not installed locally.
- The DSA-1024 key inside commons-net `ftpserver.jks` (no keytool) and keys embedded in spiffe's README.
- RxJava (JDK 26 toolchain): no tool produced anything; prism says the Gradle classpath is not
  resolvable.

## Rerun

Corpora: `harness/corpora.txt`, `harness/cbom-corpora.txt`. Commits:

| repo | commit | repo | commit |
|---|---|---|---|
| FiloSottile/age | 482cf6fc9b | apache/commons-codec | bce00a3eab |
| spiffe/go-spiffe | bccc0b19bd | apache/commons-compress | 7a267dcb2d |
| gin-gonic/gin | eb4d4b52e5 | apache/commons-net | b7ccca3de9 |
| cli/cli | ba1007a6a8 | pion/dtls | d065c49619 |
| etcd-io/etcd | 5393ed909f | go-jose/go-jose | 4c4caf1d7f |
| FasterXML/jackson-databind | d08db85836 | pion/srtp | 099a0b0c20 |
| google/guava | 809b9390ef | lestrrat-go/jwx | b63a2be6dd |
| spring-projects/spring-petclinic | 1a87d2987d | golang-jwt/jwt | fbcecfe98d |
| jwtk/jjwt | fb71496164 | apache/shiro | 1314313bb6 |
| ReactiveX/RxJava | 82984a2c05 | panva/jose | c5919e4b91 |
| skylot/jadx | af3b40a9ff | uuidjs/uuid | d01f2239e4 |
| axios/axios | 26fd9fd43a | auth0/node-jsonwebtoken | b924272f29 |
| nestjs/nest | b60a70f089 | digitalbazaar/forge | da92fbd668 |
| vuejs/core | 13c67bd85b | panva/paseto | 04d57493b0 |
| vitejs/vite | f6409546af | jpadilla/pyjwt | 0d231bfe08 |
| koel/koel | b5a0069bcc | paramiko/paramiko | e93073265b |
| prettier/prettier | 81209616ee | mpdavis/python-jose | 018b310ddb |
| jestjs/jest | fd6e6bb329 | facebook/react | ec57b8ff4b |
| BurntSushi/ripgrep | 3e85c6c148 | str4d/rage | 39ca692d9a |
| alacritty/alacritty | 966f93a352 | tokio-rs/axum | d88cac276b |
| composer/composer | 591c7d8610 | BookStackApp/BookStack | 3bec014aa7 |
| monicahq/monica | 142dfecc19 | pydantic/pydantic | 84e14d2134 |
| fastapi/fastapi | 91a970723a | pallets/flask | 49943b5a94 |
| python-poetry/poetry | 3e3f1827b9 | Textualize/textual | 5e5b7ef58b |
| pypa/pipenv | a97b5b48cd | encode/httpx | e347fb5e93 |
| bitwarden/server | 078e2e26fd | jellyfin/jellyfin | 7ea2828de3 |
| dotnet/eShop | f75cb1d7f5 | realm/SwiftLint | 24491f8d37 |
| pointfreeco/swift-composable-architecture | bf66bd83f3 | jpsim/SourceKitten | 6e1805bb1d |
| choll/xtr | 080c6fe7b9 | equinor/resdata | 11ed41635d |
| microsoft/cppgraphqlgen | 7df6c3f5dd | teslamotors/fixed-containers | 76110158e9 |

The scripts hard-code the scratchpad path used for this run (`S=`); change it first.

After an engine change, re-index every CBOM corpus (`prism index --force <dir>`): `prism cbom`
refuses an index another resolver version wrote. The after-fixes run set
`GROVE_TYPESCRIPT=<a typescript@5 package>` (jose's 5.2.2), standing in for a global typescript@5,
so jsonwebtoken and forge get the compiler pass.

1. Run `gen.sh <tool>` and `gencbom.sh <tool>` for each tool.
2. For multi-module Maven repositories, run CBOMkit with `cbomkit-modules.sh <repo>`.
3. Build the truth with `truth.py` (needs Docker for Gradle and dotnet).
4. Score with `compare.py`, `classify.py`, `totals.py` and `cbomcmp.py`.

Data: `data/table.txt` (all metrics incl. direct and edge recall/precision, license coverage),
`data/totals.json`, `data/classified.txt`, `data/cbom.txt`.

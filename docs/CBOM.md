[Prism](../README.md) / Cryptography bill of materials

# Trace cryptography to its source

[Assets](#assets) · [Quantum labels](#quantum-labels) · [Providers](#providers) · [Coverage](#coverage) · [Measurements](#measurements)

A cryptography bill of materials (CBOM) connects algorithms, protocols, keys and certificates to evidence in your checkout. Start with a trusted repository. On unfamiliar code, run `prism untrust .` first.

```sh
prism cbom --format text
prism cbom -o cbom.cdx.json
prism sbom --crypto --no-tests --format text
prism graph
```

In the [sample service graph](SBOM.md), five services depend on `jose`. Which ones use RSA? Open **Crypto** and select **RSA-PKCS1-1.5-SHA-256**. The graph identifies three verification functions.

[![RSA connects to verifyAccessToken, verifyInvoiceToken and verifyExportToken.](images/prism-crypto.png)](images/prism-crypto.png)

Check the source at each site. A package can offer a newer algorithm while the application still uses RSA.

## Assets

`prism cbom` lists the cryptographic assets the repository's own Go, Java,
JavaScript/TypeScript and Python code names: algorithms (with primitive, mode, padding, curve and
key size where the code fixes them), protocols, certificates and key material, each with every
site as an evidence occurrence. A call whose algorithm is a constant argument
(`Cipher.getInstance("AES/GCM/NoPadding")`, `createHash("sha256")`) is named by it. An argument
that is not a constant is followed: through a local value, a parameter to the callers' arguments,
a helper that returns the object, and the choices of a conditional; a key size is read from the
key's length where the code fixes it. A call whose algorithm is still chosen at run time is listed
as an unresolved asset of its primitive. Sites in test code are marked.

### Keys, certificates and configuration

It also reads the repository's files: PEM and DER certificates and keys (also inside YAML or
JSON), OpenSSH keys, Java keystores (the entries of JKS and JCEKS stores; PKCS#12 and BKS stores
are listed, not opened), and the protocol versions, cipher lists and algorithms that OpenSSL,
`java.security`, nginx, Apache and sshd configuration files set. A certificate is listed with its
subject, issuer, validity and algorithms; a key with its type and size. A key's value is never
written.

### TLS suites

A TLS cipher suite is listed with its algorithms: `TLS_ECDHE_RSA_WITH_AES_128_GCM_SHA256` is a
protocol asset whose CycloneDX `cipherSuites` entry names its code point and points to ECDH, RSA,
AES-128-GCM and SHA-256, each an algorithm asset at the same line. Suites are read where they are
named: Go's `crypto/tls` constants, suite names in Java, Kotlin, Python, JavaScript, C#, Rust and
other source (`setEnabledCipherSuites`, `TlsCipherSuite`, rustls), OpenSSL cipher strings
(`set_ciphers`, Node's `ciphers` option, nginx `ssl_ciphers`, Apache `SSLCipherSuite`, OpenSSL
`CipherString` and `Ciphersuites`), and cipher settings in properties and YAML files (Spring Boot's
`server.ssl.ciphers`).

A cipher-string keyword such as `HIGH` or `DEFAULT` selects suites that
depend on the OpenSSL version: it is listed as not expanded (`prism:cbom:cipher-rule-not-expanded`),
with any algorithm it names (`ECDHE+AESGCM` is ECDH and AES-GCM). A weak asset carries
`prism:cbom:weak` with the reason: a suite with no encryption, export keys, anonymous key exchange,
RC4, DES, Triple DES or MD5, or one IANA marks discouraged (static RSA key exchange, which has no
forward secrecy).

## Quantum labels

Look for `prism:cbom:quantum` on asymmetric algorithms, keys and certificates.

| Label | Examples |
|---|---|
| `quantum-vulnerable` | RSA, DSA, DH, ECDH, ECDSA and EdDSA (NIST IR 8547) |
| `post-quantum` | ML-KEM, ML-DSA, SLH-DSA (FIPS 203–205), LMS and XMSS (SP 800-208) |
| `hybrid` | ML-KEM combined with a classical exchange, such as X25519MLKEM768 |

The role distinguishes key establishment, encryption and signatures. A key with no visible use gets the role `key`. Symmetric ciphers and hashes have no quantum label.

The `nistQuantumSecurityLevel` field is zero for vulnerable algorithms. For post-quantum parameter sets, Prism uses the FIPS category (3 for ML-KEM-768) and omits the field when no category applies.

### Review the evidence

`prism cbom --format text` and the explorer’s **Crypto** view group quantum-vulnerable sites by role, count test sites and show post-quantum sites.

Use `--callers` or the explorer to flag functions without a known caller. An exported API may have callers outside the repository. Reflection, dependency injection, framework entry points and generated code can also hide callers.

A label describes the algorithm at a source location. Assess what the code protects and for how long. Runtime defaults, such as Go 1.24 offering X25519MLKEM768, can be absent from source. Prism does not inspect the internals of third-party libraries.

## Providers

Prism links an asset to a provider when it can match source and build evidence. Ambiguous versions stay unresolved.

| Provider | Evidence |
|---|---|
| Go | The nearest `go.mod` file’s `go` directive |
| Java | Target release in the nearest Maven or Gradle build |
| Node.js | `.nvmrc`, `.node-version` or `engines.node` |
| Python | `hashlib`, `hmac` and `ssl` can depend on the interpreter’s OpenSSL version, which the checkout alone cannot establish. |

In Cloud Foundry UAA, select `nimbus-jose-jwt` under **Libraries** to inspect its version, cryptography and Java use sites.

[![The Nimbus JOSE + JWT library and its source references in Cloud Foundry UAA.](images/prism-uaa.png)](images/prism-uaa.png)

### What a version offers

Prism matches library APIs such as Bouncy Castle, pyca `cryptography` and `@noble/curves`
to versions in the SBOM. Operations such as `cipher.doFinal` and `h.update` inherit the
provider of the original value without adding to its site count. The table lists versions
that introduce post-quantum capabilities and their prerequisites.

| provider | from | offers |
|---|---|---|
| Go | 1.24 | ML-KEM (`crypto/mlkem`); X25519MLKEM768 on by default in `crypto/tls` |
| Go | 1.26 | SecP256r1MLKEM768 and SecP384r1MLKEM1024 on by default |
| Go | 1.27 | ML-DSA (`crypto/mldsa`) |
| JDK | 24 | ML-KEM (JEP 496), ML-DSA (JEP 497) |
| JDK | 27 | X25519MLKEM768 in TLS 1.3, preferred by default (JEP 527) |
| Node.js | 24.7.0 | ML-KEM and ML-DSA in `node:crypto` and WebCrypto, with OpenSSL 3.5 or later |
| OpenSSL | 3.5.0 | ML-KEM, ML-DSA, SLH-DSA; X25519MLKEM768 a default TLS key share |
| Bouncy Castle (Java) | 1.79 | ML-KEM, ML-DSA, SLH-DSA in the BC provider |
| pyca `cryptography` | 48.0.0 | ML-KEM and ML-DSA, in wheels built with OpenSSL 3.5 or later |
| golang.org/x/crypto | 0.38.0 | `mlkem768x25519-sha256` key exchange in `x/crypto/ssh`, on by default, with Go 1.24 or later |
| Cloudflare circl | 1.4.0 | ML-KEM (`kem/mlkem`) |
| Cloudflare circl | 1.5.0 | ML-DSA (`sign/mldsa`) and the X25519MLKEM768 hybrid KEM |
| Cloudflare circl | 1.6.2 | SLH-DSA (`sign/slhdsa`) |
| lestrrat-go/jwx v4 | 4.0.0 | ML-DSA and ML-KEM, through the companion modules `jwx-go/mldsa` and `jwx-go/mlkem` |
| go-jose v4 | 4.1.8 | ML-DSA-44, -65 and -87 signatures, with Go 1.27 or later |
| JSch (`com.github.mwiede:jsch`) | 0.2.16 | `sntrup761x25519-sha512@openssh.com` key exchange |
| JSch (`com.github.mwiede:jsch`) | 0.2.22 | ML-KEM hybrid key exchanges, with Bouncy Castle; from 0.2.25 on the JDK's own ML-KEM |
| `jose` (npm) | 6.1.0 | ML-DSA-44, -65 and -87 signatures, where the runtime offers ML-DSA |
| jwcrypto | 1.5.9 | ML-DSA signatures (RFC 9964) |
| paramiko | 5.1.0 | `mlkem768x25519-sha256` key exchange, where `cryptography` offers ML-KEM |
| PyCryptodome | 4.1.0 | ML-DSA; ML-KEM from 4.2.0, SLH-DSA from 4.6.0 |

Treat this table as upgrade guidance. **Offered** means the release supports the capability
under the conditions listed. The backend or companion library may still need to be installed.
Prism checks the nearest Go directive for x/crypto and go-jose and the Java target for
JSch's JDK implementation. A lower build minimum leaves availability unknown because
the deployed runtime can be newer. Complex ranges and prereleases can also yield unknown.
`prism cbom --format text` ends with the list, the explorer's **Post-quantum** section shows it, and the
CycloneDX CBOM writes each provider as a component (a `platform` for a runtime, a `library` with its
package URL for a package) whose dependency entry `provides` the assets its sites name. A version
that offers ML-KEM does not mean the code uses it; what changes is what an upgrade makes available.

### Include crypto in an SBOM

`prism sbom --crypto` refreshes the index and links each package to the assets it provides. It reports the number of crypto sites, how many use quantum-vulnerable algorithms and what post-quantum capabilities the version offers. Sites using the runtime directly are counted separately.

Look for `prism:crypto:*` properties in CycloneDX or the `crypto` field in JSON. In the explorer, open **Libraries** and select a package in **Cryptography**.

## Coverage

The package list, dependency graph and crypto analysis have separate coverage indicators.
Without `--crypto`, no crypto summary is generated. With it, check `crypto.complete`,
`crypto.incomplete`, exclusions and unclassified keys before interpreting a zero.
Site counts are asset occurrences. Multiple algorithms can share one location, counted
once in `crypto.locations` by file, line and column. `--no-tests` filters the crypto
analysis using path conventions and keeps the package inventory intact. Oversized files,
symlinks and unread material can limit file coverage. By default test and example paths
are included, and gaps confined to those paths are identified in the report.

### Compilers and imports

Go, Java and TypeScript sites come from each language's compiler, so the name at a site is the
declaration the compiler resolved. JavaScript and TypeScript call sites need the TypeScript
compiler: the project's own `typescript` dependency, or a TypeScript 5 installed globally
(`npm install -g typescript@5`) or named by `GROVE_TYPESCRIPT`. Without one, Node `crypto` and
WebCrypto calls are read by name, with their constant arguments; the CBOM is marked incomplete and
says what to install, and `prism index --force` then reads them with the compiler. A call on a value
the compiler cannot type (a helper module's getter, a Deno project) is read by name too.

A method called on a Python crypto object held in a local name (`h.finalize()`) is an operation on its
algorithm, as is a JDK key's or key spec's getter (`RSAKey.getModulus()`, `ECPublicKey.getW()`),
which reads a part of a key made elsewhere, and every operation on a value whose algorithm is known is listed as a use of that asset.

Python sites are read through the names a file imports
(`hashlib`, `hmac`, `ssl`, `secrets`, `cryptography`, PyCryptodome, PyNaCl, pyOpenSSL, bcrypt,
argon2, `ecdsa`, `rsa`, paramiko, passlib, itsdangerous, pyotp, and the crypto modules of Werkzeug and
Django), which is less exact; a document with Python sites says so and is marked
incomplete. An index an older engine wrote, or one whose last run was not finished, may lack sites and is brought up to date first.

### Libraries and helpers

JWT and JOSE libraries are read too: golang-jwt, go-jose and lestrrat-go/jwx in Go; auth0 java-jwt,
jjwt and Nimbus in Java; PyJWT, python-jose and jwcrypto in Python; and `jsonwebtoken`, `jose` and
`fast-jwt` in JavaScript. Other JavaScript libraries are read by name from their imports:
`jsencrypt`, `node-rsa`, `elliptic`, `tweetnacl`, `node-forge`, libsodium (`libsodium-wrappers`,
`libsodium-wrappers-sumo`, `sodium-native`), `crypto-js`, `bcrypt`, `bcryptjs`, `argon2`, and
`@noble/curves`, `@noble/hashes`, `@noble/ed25519` and `@noble/secp256k1`. In Java, JSch's key types
and key generation and jasypt's `setAlgorithm` are read.

Widely used helper libraries are read where a call names its algorithm.

- **Password hashing** uses Spring
Security's encoders (`BCryptPasswordEncoder`, `Argon2PasswordEncoder`, `Encryptors.stronger`), jBCrypt,
passlib (`passlib.hash.bcrypt`, `CryptContext(schemes=["bcrypt"])`), Werkzeug's
`generate_password_hash(method=...)`, Django's `make_password(hasher=...)` and hasher classes, and
`argon2-browser`.
- **Digests** include Commons Codec (`DigestUtils.sha256Hex`, `HmacUtils`) and Guava's `Hashing`
(its cryptographic functions; `crc32` and `murmur3` are not listed).
- **Signed tokens** include itsdangerous and
Django's `signing` and `salted_hmac`.
- **One-time passwords** include pquerna/otp, pyotp, otplib and speakeasy, as
the HMAC they compute.
- **Post-quantum algorithms** taken from Cloudflare's circl are listed by package
(`kem/mlkem/mlkem768` is ML-KEM-768, `sign/mldsa/mldsa65` ML-DSA-65, `kem/hybrid.X25519MLKEM768` the
hybrid).

Where the algorithm is a library default that a setting or a stored value decides (Werkzeug
and Django password hashing without a named method, a one-time password whose options sit in a
variable), the site is listed with the algorithm unspecified, not guessed.

An algorithm a token is signed or verified with (`"RS256"`, `SignatureAlgorithm.ES256`,
`Algorithm.RSA256(...)`, a library's default such as `jsonwebtoken`'s HS256) is listed as the
signature or MAC it names, the post-quantum JOSE names `ML-DSA-44`, `-65` and `-87` included; a
verifier's `algorithms` option is read too, also from an options object a `const` above holds, and
in Python where the list has one entry (`algorithms=["RS256"]`, jwcrypto's `algs=["ES256"]`). A
Python module a repository file re-exports (a `LazyModule` or
`TYPE_CHECKING` import) is followed to the calls made through it. A cipher-suite name in a mapping
table (`"ECDHE-RSA-AES128-SHA": "TLS_ECDHE_RSA_WITH_AES_128_CBC_SHA"`) or in a test's expected
value names no suite the code uses and is not listed.

### Text matches

Three kinds of names are read from text, outside the compiler's references.

- A command line that
generates a key or names an algorithm: `openssl` (`genrsa`, `genpkey`, `ecparam`, `dhparam`,
`req -newkey`, `dgst`, `enc`), `keytool` (`-keyalg`, `-keysize`, `-sigalg`) and `ssh-keygen` (`-t`,
`-b`), in shell scripts, Makefiles, Dockerfiles, YAML and Gradle files, and in the argument lists
source code passes to a process (`"-keyalg", "RSA", "-keysize", "2048"`).
- An SSH algorithm name in a
source string or an `sshd_config` list (`"ssh-ed25519"`, `curve25519-sha256,ecdh-sha2-nistp256`).
- A JOSE algorithm name in a source string (`"RS256"`, `"ECDH-ES+A256KW"`).

A name is read only where
the whole string is the name or a list of such names. Not read: a table's key (`"RS256": ...`,
`put("RS256", ...)`; the value is read where it is the JDK's name, `put("RS384", "SHA384withRSA")`), a name
method's answer (`case RS256: return "RS256"`), a
member of a TypeScript union type, a docstring or block comment, any string in a test file, and a
name the call on that line or just above it already gave.

A line over 2,000 characters is a bundle's
or minifier's output and is not read, for cipher strings either. `"ssh-rsa"` alone is the RSA key type; it
is RSA with SHA-1 only on a line that lists signature algorithms (`rsa-sha2-256`). A component's `cryptoFunctions` are every
site's; each occurrence's `additionalContext` says the function its own site performs
(`function: keygen`).

### Blind spots

The inventory can miss or omit:

- Operations inside third-party code, including Bouncy Castle, `jws`, certmagic and circl
- Suites selected through a cipher-string keyword such as `HIGH`
- An algorithm named only in a string interpreted by an unsupported library
- PEM encoding and decoding calls
- A key or certificate that is encoded once more, such as one in base64 in a Kubernetes secret
- Kotlin code

Check the CycloneDX `compositions` and `prism:*:incomplete` properties for gaps in the inventory.

## Measurements

On the fourth CBOM set of 12 projects, Prism v2.12.0 labelled a nearby asset
quantum-vulnerable for **106 of 283** quantum-related reference rows (**37.5%**).
The frozen candidate matched **126 (44.5%)** and Bearer with Cycode's PQC rules
reported nearby findings for **73 (25.8%)**. Nearby means the same file within one line.
The broader Prism scores of 57.2% and 65.7% also credit other cryptography at those
locations. AI reviewers judged 70 of 100 sampled candidate claims fully correct,
21 partial and 9 wrong. See the [comparison, replay and holdout](research/sbom-cbom/verification.md).

Use the inventory to plan changes. Start with the package or algorithm, inspect its source
locations, then follow callers and tests. A missing finding cannot establish that a deployment
is free of the dependency or ready for a cryptographic migration.

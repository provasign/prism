# CBOM adjudication: prism vs CBOMkit vs cdxgen 13.2.0 (20 repos)

Ground truth is the source in `$S/corpus/<repo>`. Key and certificate parameters were checked with `openssl x509|pkey` and `ssh-keygen -l`.
Verdicts:
- **C**: correct.
- **U**: right but unspecified. The name is right but a size, hash or mode is missing. **U\*** means the missing value is a literal the tool could have resolved.
- **W**: wrong name, wrong parameters, or not crypto.

Scripts are in `$S/adj/cb/`:
- `sample.py` prints sites with their source lines.
- `sweep.py` and `gosweep.py` run the independent regex sweep of non-test source and match each hit against every prism site (asset, operation or not-asset) within ±1 line.

Recall coverage:
- The automated sweep covered all non-test source files in every repo, including dtls, gojose and jjwt. Test, testdata, example and docs paths were excluded.
- Every unmatched hit was read by hand.
- For Go, type-only references were filtered out: declarations, type assertions and `case *rsa.PublicKey`.

---

## Go

### age
| site | prism name | verdict | source line |
|---|---|---|---|
| agessh/agessh.go:78 | RSA-OAEP-SHA-256 | C | `rsa.EncryptOAEP(sha256.New(), rand.Reader,` |
| agessh/agessh.go:218 | HKDF-SHA-256 | C | `hkdf.New(sha256.New, nil, r.sshKey.Marshal(), ...)` |
| primitives.go:58 | HMAC-SHA-256 | C | `hmac.New(sha256.New, hmacKey)` |
| scrypt.go:77 | scrypt | C | `scrypt.Key(r.password, salt, 1<<logN, 8, 1, chacha20poly1305.KeySize)` |
| agessh/agessh.go:234 | ChaCha20-Poly1305 | C | `make([]byte, chacha20poly1305.KeySize)` |
| agessh/agessh.go:203 | x25519 | C | `make([]byte, curve25519.ScalarSize)` |
| agessh/agessh.go:289 | Ed25519 | C | `h.Write(pk.Seed())` |
| agessh/agessh.go:288 | SHA-512 | C | `h := sha512.New()` |
| cmd/age/testdata/rsa.txt:21 | RSA-3072 | C | OpenSSH key, ssh-keygen says 3072 |
| plugin/encode_go1.20.go:20 | ECDH (+ x25519) | U | `if pk.Curve() != ecdh.X25519() {`. The generic ECDH from `PublicKey.Curve` duplicates the x25519 entry at the same line. |

Recall: no misses. The 2 unmatched hits are `math/rand.Int()` (plugin/client.go:82,226), which is not crypto.

### srtp
| site | prism | v | source |
|---|---|---|---|
| srtp_cipher_aes_cm_hmac_sha1.go:81 | HMAC-SHA-1 / SHA-1 | C | `hmac.New(sha1.New, srtcpSessionAuthTag)` |
| srtp_cipher_aead_aes_gcm.go:48 | AES-GCM | C | `cipher.NewGCM(srtpBlock)` |
| crypto_test.go:55 | AES-128 | C | `key := make([]byte, 16); aes.NewCipher(key)` |
| key_derivation.go:30 | AES | U | `aes.NewCipher(masterKey)` (the key length depends on the SRTP profile) |
| crypto_test.go:17 | CTR | U | `cipher.NewCTR(block, iv)` (the block is AES) |
| keying_test.go:23 | system CSPRNG | C | `rand.Read(m.exported)` |

Recall: no misses. The unmatched `c.cipher.*` hits are srtp's own interface.

### golang-jwt
| site | prism | v | source |
|---|---|---|---|
| ecdsa.go:34 / :40 | SHA-256 / SHA-384 | C | `&SigningMethodECDSA{"ES256", crypto.SHA256, 32, 256}` |
| ecdsa.go:83 | ECDSA | C | `ecdsa.Verify(ecdsaKey, hasher.Sum(nil), r, s)` |
| ecdsa.go:111 | system CSPRNG | C | `ecdsa.Sign(rand.Reader, ...)` |
| rsa.go:65 | RSA-PKCS1-1.5 | C | `rsa.VerifyPKCS1v15(rsaKey, m.Hash, ...)` |
| rsa_pss.go:35 | RSA-PSS | C | `SaltLength: rsa.PSSSaltLengthEqualsHash,` |
| ed25519.go:44 | Ed25519 | C | `ed25519.PublicKeySize` |
| hmac.go:73 | HMAC | U | `hmac.New(m.Hash.New, keyBytes)` |
| rsa_test.go:123 | RSA-2048 | C | `rsa.GenerateKey(rand.Reader, 2048)` |
| test/ec512-private.pem | EC-P-521 | C | openssl says secp521r1 |

Recall miss:
- **mldsa.go:37,43,49,69**: `mldsa.MLDSA44()`, `MLDSA65()`, `MLDSA87()` and `mldsa.Verify`. ML-DSA is absent from the CBOM.
- The file has `//go:build go1.27`. The installed toolchain is go1.26.3, so the file is excluded, yet Go coverage still says "complete".
- This is a real miss for a CBOM: a post-quantum algorithm is silently dropped.
- The other 53 unmatched hits are type references.

### go-jose (large: full non-test sweep)
| site | prism | v | source |
|---|---|---|---|
| asymmetric.go:199 | RSA-PKCS1-1.5 | C | `rsa.EncryptPKCS1v15(randReader, ctx.publicKey, cek)` |
| asymmetric.go:201 | RSA-OAEP-SHA-1 | C | `rsa.EncryptOAEP(sha1.New(), ...)` |
| asymmetric.go:203 | RSA-OAEP-SHA-256 | C | `rsa.EncryptOAEP(sha256.New(), ...)` |
| asymmetric.go:292 | RSA-PKCS1-1.5-SHA-384 | C | `rsa.SignPKCS1v15(randReader, ctx.privateKey, hash, hashed)` (hash value-set 5/6/7) |
| asymmetric.go:294 | RSA-PSS-SHA-512 | C | `rsa.SignPSS(randReader, ctx.privateKey, hash, hashed, ...)` |
| symmetric.go:527 | HMAC-SHA-384 | C | `hmac.New(hash, ctx.key)` (switch assigns sha256/New384/sha512) |
| symmetric.go:332 | PBKDF2 | U\* | `pbkdf2.Key(h, ...)`. `h` comes from `getPbkdf2Params`, a switch over SHA-256/384/512 (the same pattern that was resolved for HMAC). |
| cipher/cbc_hmac.go:91 | CBC | U | `cipher.NewCBCEncrypter(ctx.blockCipher, nonce)` (the block is AES) |
| cryptosigner_test.go:163 | EC-P-224 | C | `ecdsa.GenerateKey(elliptic.P224(), rand.Reader)` |
| jws_test.go:31 | RSA-4096 | C | inline certificate, 4096-bit modulus |

Recall: no misses. The 12 unmatched hits are local variables named `rsa` or `hmac`, for example `rsa.Precomputed.Dp` and `hmac.Sum(nil)`.

### spiffe
| site | prism | v | source |
|---|---|---|---|
| svid/jwtsvid/svid_test.go:27 | EC-P-384 | C | `ecdsa.GenerateKey(elliptic.P384(), rand.Reader)` |
| svid/jwtsvid/svid_test.go:28 | RSA-2048 | C | `rsa.GenerateKey(rand.Reader, 2048)` |
| spiffetls/tlsconfig/config_test.go:841 | ECDH-P-256 | C | `[]tls.CurveID{tls.CurveP256}` |
| svid/x509svid/svid.go:241 | Ed25519 | C | `privateKey.Public().(ed25519.PublicKey)` |
| bundle/x509bundle/testdata/cert.pem | RSA-768 | C | openssl: 768-bit key |
| bundle/x509bundle/testdata/cert.pem | RSA-PKCS1-1.5-SHA-256 | C | openssl: sha256WithRSAEncryption |
| internal/test/ca.go:199 | system CSPRNG | C | `x509.CreateCertificate(rand.Reader, ...)` |
| exp/bundle/witbundle/bundle_test.go:31 | ECDSA | C | `key.Public()` |
| svid/jwtsvid/svid_test.go:55 | RSA | C | `key2.Public()` |

Recall: no misses. All 144 unmatched hits are type references.

### pion/dtls (large: full non-test sweep)
| site | prism | v | source |
|---|---|---|---|
| config_test.go:26 | DSA-1024 | C | `dsa.GenerateParameters(..., dsa.L1024N160)` |
| pkg/crypto/elliptic/elliptic.go:113 / :117 | x25519 / ECDH-P-384 | C | `return ecdh.X25519(), nil` / `ecdh.P384()` |
| conn_test.go:391 | ECDSA-P-521-SHA-512 | C | `tls.ECDSAWithP521AndSHA512` |
| pkg/crypto/signaturehash/signaturehash.go:154 | ECDSA-SHA-1 | C | `case x509.ECDSAWithSHA1:` |
| signaturehash.go:130 | RSA-PSS-SHA-256 (+PKCS1-SHA-256) | C | `case x509.SHA256WithRSA, x509.SHA256WithRSAPSS:` |
| signaturehash_test.go:390 | RSA-PKCS1-1.5-MD2 | C | `sigAlg: x509.MD2WithRSA,` |
| keyschedule_test.go:27 (via keyschedule.go:34) | HKDF-SHA-256 | C | `HkdfExtract(sha256.New, salt, ikm)` |
| ciphersuite/ccm_test.go:96 | AES-128 | C | `key := make([]byte, 16); aes.NewCipher(key)` |
| fingerprint/hash.go:18 | SHA-224 | C | `"sha-224": crypto.SHA224` |
| signaturehash_test.go:396 | unspecified signature | **W** | `sigAlg: x509.UnknownSignatureAlgorithm,` is a sentinel, not an algorithm |

Recall: no real misses.
- `config.go:252` (`defaultCurves = []elliptic.Curve{elliptic.X25519, elliptic.P256, elliptic.P384}`) is a package-level variable, which prism declares unrecorded. Those curves are reported anyway in pkg/crypto/elliptic.
- The other unmatched hits are dtls's own `elliptic` package types and enums.

### jwx
| site | prism | v | source |
|---|---|---|---|
| cmd/jwx/README.md:167 | EC-P-256 | C | openssl: prime256v1 |
| cmd/jwx/README.md:204 | RSA-1024 | C | openssl: 1024-bit key |

Recall: every crypto line is missed: 476 grep hits, 127 of them non-type calls (for example `jws/streaming_detached.go:426 hmac.New(meta.HashFunc, keyBytes)`). This is the known gap: Go coverage is absent because the code needs GOEXPERIMENT=jsonv2. prism declares it.

---

## Java

### commons-codec
| site | prism | v | source |
|---|---|---|---|
| DigestUtils.java:212 | MD2 | C | `getDigest(MessageDigestAlgorithms.MD2)` |
| DigestUtils.java:280 | SHA3-256 | C | `getDigest(MessageDigestAlgorithms.SHA3_256)` |
| DigestUtils.java:333 | SHA-512/224 | C | `getDigest(MessageDigestAlgorithms.SHA_512_224)` |
| Sha2Crypt.java:113 | SHA-256 | C | `sha2Crypt(..., MessageDigestAlgorithms.SHA_256)` |
| DigestUtilsTest.java:343 | SHA-224 | C | `new DigestUtils(MessageDigestAlgorithms.SHA_224)` |
| HmacUtilsTest.java:117 (via HmacUtils.java:236) | HMAC-MD5 | C | `getInitializedMac("HmacMD5", ...)` |
| B64.java:81 | SecureRandom | C | `new SecureRandom()` |
| HmacUtils.java:69 | unspecified MAC | U | `Mac.getInstance(name)` |
| HmacUtils.java:235 | unspecified algorithm | U | `new SecretKeySpec(key, algorithm)` |
| DigestUtils.java:170 | unspecified hash | U | `MessageDigest.getInstance(algorithm)` (generic wrapper) |

Recall misses (real): **HMAC-SHA-1, HMAC-SHA-256, HMAC-SHA-384 and HMAC-SHA-512 (and HMAC-MD5 in main code)**.
- Sites: HmacUtils.java:109, 129, 149, 169, 189 (`getInitializedMac(HmacAlgorithms.HMAC_SHA_256, key)`) and HmacUtils.java:85 (`Mac.getInstance(name.getName())`).
- The `HmacAlgorithms` enum constructor strings (HmacAlgorithms.java:47-88) are not propagated. HMAC-MD5 appears only through a test.
- Out of scope: Blake3 and the other pure-Java hash implementations, which are implementations rather than API uses.

### commons-compress
| site | prism | v | source |
|---|---|---|---|
| sevenz/AES256SHA256Decoder.java:97 | AES-256 | C | `new SecretKeySpec(aesKeyBytes, "AES")` (the key is a SHA-256 digest or `new byte[32]`) |
| AES256SHA256Decoder.java:99 | AES-256-CBC-NoPadding | C | `Cipher.getInstance("AES/CBC/NoPadding")` |
| AES256SHA256Decoder.java:77 | SHA-256 | C | `MessageDigest.getInstance("SHA-256")` |
| AES256SHA256Decoder.java:100 | initialization vector | C | `new IvParameterSpec(iv)` |
| TarArchiveOutputStreamTest.java:763 | MD5 | C | `MessageDigest.getInstance("MD5")` |
| ZipMemoryFileSystemTest.java:113 | SecureRandom-strong | C | `SecureRandom.getInstanceStrong()` |

Recall: no misses. All unmatched hits are `Calendar.getInstance()` and other non-crypto calls.

### commons-net
| site | prism | v | source |
|---|---|---|---|
| imap/AuthenticatingIMAPClient.java:173 | HMAC-MD5 | C | `Mac.getInstance("HmacMD5")` |
| pop3/POP3Client.java:215 | MD5 | C | `MessageDigest.getInstance("MD5")` |
| util/SSLContextUtils.java:64 | TLS | C | `SSLContext.getInstance(protocol)` (DEFAULT_PROTOCOL = "TLS") |
| util/KeyManagerUtils.java:67 | key store | C | `KeyStore.getDefaultType()` |
| ftp/FTPSClient.java:264 | TLS | C (noise) | `socket.setEnableSessionCreation(isCreation)`: a method on an SSLSocket counted as an asset site |
| ftp/FTPSClient.java:294 | X.509 certificate | **W** | `hostnameVerifier.verify(...)` is a hostname check, not a certificate asset |

The DSA-1024 and DSA-SHA-1 entries in ftpserver.jks were not verified because keytool is not available.

Recall: no misses. The `"TLS"` constants (FTPSClient:67, IMAPSClient:62, SMTPSClient:58, POP3SClient:66) are reported as TLS where they reach SSLContext.

Noise: 70 "TLS" asset sites, almost all SSLSocket accessors (`getEnabledCipherSuites`, `startHandshake`, ...). Elsewhere prism classifies methods like these as operations.

### jjwt (large: full non-test sweep)
| site | prism | v | source |
|---|---|---|---|
| api/.../security/Keys.java:73 | HMAC-SHA-256 | C | `new SecretKeySpec(bytes, "HmacSHA256")` |
| Keys.java:69 | HMAC-SHA-512 | C | `new SecretKeySpec(bytes, "HmacSHA512")` |
| impl/.../RsaSignatureAlgorithm.java:67 | MGF1 | C | `new MGF1ParameterSpec("SHA-" + digestBitLength)` |
| RsaSignatureAlgorithm.java:69 | RSA-PSS | C | `new PSSParameterSpec(ps.getDigestAlgorithm(), "MGF1", ps, saltByteLength, 1)` |
| StandardKeyAlgorithms.java:43 | RSA-OAEP | U | `new OAEPParameterSpec("SHA-256", "MGF1", MGF1ParameterSpec.SHA256, ...)`. The args carry SHA-256, but the name is not RSA-OAEP-SHA-256 as it is in Go and Python. |
| AesAlgorithm.java:74 | AES | C | `new SecretKeySpec(bytes, KEY_ALG_NAME)` (the length is checked as 128/192/256 at runtime) |
| AesAlgorithm.java:175 | GCM | U | `new GCMParameterSpec(BLOCK_SIZE, iv)` |
| EdwardsPublicKeyDeriver.java:62 | SecureRandom | **W** | `public ConstantRandom(byte[] value)` is a deterministic SecureRandom subclass that returns the private key bytes. It is not an RNG. |
| test RS512.crt.pem | RSA-4096 | C | openssl: 4096-bit key |
| test ES512.crt.pem | EC-P-521 | C | openssl: secp521r1 |
| test X25519.pkcs8.pem | x25519 | C | openssl: X25519 private key |

Recall misses (real): the JCA names live in constants or constructor arguments and reach `JcaTemplate` (lines 462, 495, 506, 517, 528), which prism reports only as "unspecified".
- StandardKeyAlgorithms.java:37,39,41: `RSA/ECB/PKCS1Padding`, `RSA/ECB/OAEPWithSHA-1AndMGF1Padding`, `RSA/ECB/OAEPWithSHA-256AndMGF1Padding`.
- GcmAesAeadAlgorithm.java:39 and AesGcmKeyAlgorithm.java:42: `AES/GCM/NoPadding`. HmacAesAeadAlgorithm.java:50: `AES/CBC/PKCS5Padding`.
- EcdhKeyAlgorithm.java:59-60: `ECDH`, `XDH`. RsaSignatureAlgorithm.java:51: `RSASSA-PSS`. RsaSignatureAlgorithm.java:105: `SHA<n>withRSA`. EcSignatureAlgorithm.java:128: `SHA<n>withECDSA`.
- Pbes2HsAkwAlgorithm.java:96: `PBKDF2WithHmacSHA<n>`. DefaultMacAlgorithm.java:77 and HmacAesAeadAlgorithm.java:68: `HmacSHA<n>`.
- Net effect: AES-GCM, AES-CBC, RSA-PKCS1 encryption, ECDH/XDH and PBKDF2 appear only as "UNSPECIFIED *". The EC, RSA and Ed asset sizes come only from the test key files.

### shiro
| site | prism | v | source |
|---|---|---|---|
| crypto/cipher/.../JcaCipherService.java:257 | SHA1PRNG | C | `SecureRandom.getInstance(RANDOM_NUM_GENERATOR_ALGORITHM_NAME)` (= "SHA1PRNG") |
| core/.../SimpleCredentialsMatcher.java:157 | SecureRandom | C | `new SecureRandom()` |
| JcaCipherService.java:615 | initialization vector | C | `new IvParameterSpec(iv)` |
| AesCipherService.java:112 | GCM | U | `new GCMParameterSpec(getKeySize(), iv)` |
| AbstractSymmetricCipherService.java:56 | unspecified algorithm | U\* | `KeyGenerator.getInstance(getAlgorithmName())`. The name is "AES", passed via `super(ALGORITHM_NAME)` (AesCipherService.java:47,100). |
| crypto/hash/.../AbstractHash.java:179 | unspecified hash | U | `MessageDigest.getInstance(algorithmName)` |
| test-keystore.pem / .jks | RSA-2048 | C | openssl: 2048-bit key |
| test-keystore.pem | RSA-PKCS1-1.5-SHA-256 | C | openssl: sha256WithRSAEncryption |

Recall misses (real):
- **AES**, through the AesCipherService constant and super-constructor chain. The cipher is AES/GCM, reaching `Cipher.getInstance` at JcaCipherService.java:417, which is reported as unspecified.
- **SHA-256/384/512 hashes**: Sha256Hash.java:40, Sha384Hash.java:41, Sha512Hash.java:40, and the SimpleHashProvider.java:214 default "SHA-512".
- **Argon2**: Argon2Hash.java:248, `new Argon2BytesGenerator()` (BouncyCastle).
- **bcrypt**: BCryptHash.java:154, `OpenBSDBCrypt.generate(...)` (BouncyCastle).

---

## JavaScript / TypeScript

### panva/jose (ts-jose)
| site | prism | v | source |
|---|---|---|---|
| src/runtime/browser/decrypt.ts:25 | AES-CBC-PKCS7 | C | `crypto.subtle.importKey('raw', ..., 'AES-CBC', ...)` (WebCrypto AES-CBC uses PKCS#7) |
| browser/decrypt.ts:83 | AES-GCM | C | `importKey('raw', cek, 'AES-GCM', false, ['decrypt'])` |
| browser/aeskw.ts:21 | AES-KW | C | `importKey('raw', key, 'AES-KW', true, [usage])` |
| browser/pbes2kw.ts:14 | PBKDF2 | C | `importKey('raw', key, 'PBKDF2', false, ['deriveBits'])` |
| node/rsaes.ts:23 | RSA-OAEP | C | `constants.RSA_PKCS1_OAEP_PADDING` |
| node/rsaes.ts:25 | RSA-PKCS1-1.5 | C | `constants.RSA_PKCS1_PADDING` |
| node/node_key.ts:10 | RSA-PSS | C | `padding: constants.RSA_PKCS1_PSS_PADDING` |
| browser/random.ts:3 | system CSPRNG | C | `crypto.getRandomValues.bind(crypto)` |
| browser/decrypt.ts:32 | HMAC | U | `importKey('raw', ..., {hash: ..., name: 'HMAC'})` |
| node/generate.ts:10 | unspecified algorithm | U\* | `const generate = promisify(generateKeyPairCb)`. The call sites have literals. |

Recall misses (real):
- **Ed448, X448, secp256k1, EC-P-256/384/521 and RSA key generation in code**: node/generate.ts:61-104 (`generate('ed448')`, `generate('x448')`, `generate('ec', { namedCurve: 'secp256k1' })`, ...) and node/ecdhes.ts:66,68,72. The promisified alias loses the arguments.
- **browser/generate.ts:46,152**: `subtle.generateKey(algorithm, ...)`, where `algorithm` is a literal object in each switch case (`{ name: 'RSA-PSS', hash: ... }`, `{ name: 'ECDSA', namedCurve: 'P-256' }`, ...). Reported as unspecified.
- Ed448 and X448 do not appear anywhere in the CBOM.
- node/pbes2kw.ts:43,61 (`sha${alg.slice(8, 11)}`) is dynamic, so unspecified is acceptable there.

### uuid (ts-uuid)
| site | prism | v | source |
|---|---|---|---|
| src/md5.ts:10 | MD5 | C | `createHash('md5')` |
| src/sha1.ts:10 | SHA-1 | C | `createHash('sha1')` |
| src/native-browser.ts:2 | system CSPRNG | C | `crypto.randomUUID.bind(crypto)` |

Recall: one minor miss.
- `src/native.ts:1,3` (`import { randomUUID } from 'crypto'; export default { randomUUID }`) is a re-export that is not reported.
- The CSPRNG is listed anyway.

### jsonwebtoken (plain JS; prism coverage absent)
| site | prism | v | source |
|---|---|---|---|
| test/dsa-public.pem | DSA-4096 | C | openssl: 4096-bit key |
| test/prime256v1-private.pem | EC-P-256 | C | openssl: prime256v1 |
| test/ecdsa-private.pem | EC | U | 256-bit field with explicit parameters |
| test/invalid_pub.pem | RSA-2048 / RSA-PKCS1-1.5-SHA-1 | C | openssl: 2048-bit key, sha1WithRSA |

Recall: all code is missed, as declared ("javascript absent"). Sites: sign.js:116 (`createPrivateKey`), sign.js:119 (`createSecretKey`), sign.js:232 (`jws.createSign`), verify.js:122 and verify.js:125.

### node-forge (plain JS; prism coverage absent)
| site | prism | v | source |
|---|---|---|---|
| tests/server.crt | RSA-2048 | C | openssl: 2048-bit key |
| tests/server.crt | RSA-PKCS1-1.5-SHA-1 | C | openssl: sha1WithRSA |
| tests/unit/ssh.js:119 | RSA | U | inline RSA private key |

Recall: all code is missed, as declared. Real API uses:
- lib/rsa.js:963 (`_crypto.generateKeyPair('rsa', ...)`), lib/rsa.js:987 (`subtle.generateKey`) and lib/rsa.js:1043.
- lib/prng.js:274 (`getRandomValues`) and lib/prng.js:331,340 (`randomBytes`).
- forge's pure-JS AES, DES, RC2, SHA*, HMAC, PBKDF2 and RSA implementations are implementations, not API uses. A CBOM should still mention them, and none of the three tools does.

### paseto
| site | prism | v | source |
|---|---|---|---|
| lib/help/crypto_worker.js:96 | HMAC-SHA-384 | C | `crypto.createHmac('sha384', key)` |
| lib/v1/sign.js:2 | RSA-PSS | C | `constants: { RSA_PKCS1_PSS_PADDING: padding, ...}` |
| crypto_worker.js:20 | system CSPRNG | C | `crypto.randomBytes(32)` |
| test/local/v1.test.js:84 | Ed25519 | C | `crypto.generateKeyPairSync('ed25519')` |
| crypto_worker.js:101 | AES-CTR | U | `subtle.importKey('raw', key, 'AES-CTR', ...)` (the key is 256-bit) |
| crypto_worker.js:12 | HKDF | U\* | `util.promisify(crypto.hkdf)`. The calls at lines 23,24,42,43,60,61,80,81 pass `'sha384'`. |
| lib/v1/key.js:6 | unspecified algorithm | U\* | `promisify(crypto.generateKeyPair)` |
| crypto_worker.js:108 | unspecified signature | U\* | `sign: util.promisify(crypto.sign)`. The callers pass `'sha384'` (lib/v1/sign.js:46). |

Recall misses (real), all through promisified aliases:
- **RSA-2048**: lib/v1/key.js:20, `generateKeyPair('rsa', { modulusLength: 2048 })`.
- **Ed25519 in the library**: lib/v2/key.js:76.
- **EC-P-384**: lib/v3/key.js:22.
- **HKDF-SHA-384**: crypto_worker.js:23 and the other hkdf call sites listed above.
- **RSA-PSS-SHA-384**: lib/v1/sign.js:46.

---

## Python (prism coverage "import-scoped")

### pyjwt
| site | prism | v | source |
|---|---|---|---|
| jwt/algorithms.py:865 | EC-P-256 | C | `curve_obj = SECP256R1()` |
| algorithms.py:886 | EC-secp256k1 | C | `curve_obj = SECP256K1()` |
| algorithms.py:1110 | Ed448 | C | `Ed448PublicKey.from_public_bytes(x)` |
| algorithms.py:683 | RSA-PKCS1-1.5 | C | `key.sign(msg, padding.PKCS1v15(), self.hash_alg())` |
| algorithms.py:921 / :922 | RSA-PSS / MGF1 | C | `padding.PSS(mgf=padding.MGF1(self.hash_alg()), ...)` |
| algorithms.py:766 | ECDSA | C | `key.sign(msg, ECDSA(self.hash_alg()))` |
| algorithms.py:494 | HMAC | U\* | `hmac.new(key, msg, self.hash_alg)` |
| tests/utils.py:36 | EC-P-192 | C | `backend.elliptic_curve_supported(SECP192R1())` |
| tests/keys/testkey_pkcs1.pub.pem | RSA-1024 | C | openssl: 1024-bit key |

Recall misses (real): **SHA-384 and SHA-512 are absent from the whole CBOM**.
- The hashes are class-body attributes: algorithms.py:320-322 (`SHA384: ClassVar[...] = hashlib.sha384`), :508-510 and :699-701 (`hashes.SHA384`, `hashes.SHA512`).
- So HS384/512, RS384/512, PS384/512 and ES384/512 are invisible.

### python-jose
| site | prism | v | source |
|---|---|---|---|
| jose/backends/cryptography_backend.py:507 | AES-KW | C | `aes_key_wrap(self._key, key_data, default_backend())` |
| cryptography_backend.py:93 | EC-P-256 | C | `"P-256": ec.SECP256R1,` |
| cryptography_backend.py:208 | RSA-PKCS1-1.5 | C | `RSA1_5 = padding.PKCS1v15()` |
| cryptography_backend.py:209 | RSA-OAEP-SHA-1 | C | `padding.OAEP(padding.MGF1(hashes.SHA1()), hashes.SHA1(), None)` |
| cryptography_backend.py:210 | RSA-OAEP-SHA-256 | C | `padding.OAEP(padding.MGF1(hashes.SHA256()), hashes.SHA256(), None)` |
| cryptography_backend.py:462 | AES-GCM | C | `aead.AESGCM(self._key)` |
| cryptography_backend.py:525 | SHA-384 | C | `ALG_MAP = {... hashes.SHA384(), ...}` |
| cryptography_backend.py:458 | AES | C | `algorithms.AES.block_size` |
| backends/native.py:12 | system CSPRNG | C | `os.urandom(num_bytes)` |
| cryptography_backend.py:571 | HMAC | U | `hmac.HMAC(self.prepared_key, self._hash_alg, ...)` |

Recall misses (real):
- **AES-CBC** (A128/192/256CBC-HS*): cryptography_backend.py:410-421, a `modes.CBC` / `modes.GCM` class-level table, used at :467 `Cipher(algorithms.AES(self._key), mode, ...)`.
- Class or module-level hash tables: constants.py:75-83 and cryptography_backend.py:204-206. These hashes are already listed through other sites.

### paramiko
| site | prism | v | source |
|---|---|---|---|
| paramiko/kex_ecdh_nist.py:23 | EC-P-256 | C | `curve = ec.SECP256R1()` |
| kex_ecdh_nist.py:71 | ECDH | C | `self.P.exchange(ec.ECDH(), self.Q_C)` |
| kex_mlkem.py:75 | ML-KEM-768 | C | `mlkem.MLKEM768PrivateKey.generate()` |
| kex_curve25519.py:30 | x25519 | C | `X25519PrivateKey.generate()` |
| hostkeys.py:300 | HMAC-SHA-1 | C | `HMAC(salt, b(hostname), sha1).digest()` |
| rsakey.py:144 | RSA-PKCS1-1.5 | C | `padding=padding.PKCS1v15(),` |
| ecdsakey.py:63 | SHA-512 | C | `self.hash_object = hashes.SHA512` |
| channel.py:475 | system CSPRNG | C | `os.urandom(16)` |
| ed25519key.py:120 | bcrypt | C | `bcrypt.kdf(` |
| ed25519key.py:129 | unspecified block cipher | U | `Cipher(cipher["class"](...), cipher["mode"](...))` |

Recall misses (real): **AES-128/192/256-CTR, AES-GCM, 3DES-CBC, HMAC-SHA-256, HMAC-SHA-512 and HMAC-MD5 are absent**.
- They come from the class-level tables transport.py:228-283 (`_cipher_info`: `algorithms.AES` + `modes.CTR`, `TripleDES` + `modes.CBC` at :267, `aead.AESGCM` at :273,280) and transport.py:284-293 (`_mac_info`: `sha256`, `sha512`, `md5`).
- pkey.py:129-144 is the PEM-encryption table (AES-128/256-CBC, DES-EDE3-CBC).
- pkey.py:750 `Cipher(algorithms.AES(key), ...)` uses a 32-byte key but is reported only as "AES" (U\*).
- The SSH transport ciphers, including weak 3DES and HMAC-MD5, are exactly what a CBOM is for.

---

## Name disagreements ("both" sites with same=false)
| site | CBOMkit | prism | who is right |
|---|---|---|---|
| commons-compress AES256SHA256Decoder.java:99 | AES-256-CBC | AES-256 + AES-256-CBC-NoPadding | Both correct. prism is more precise because it records the padding. |
| jjwt AesAlgorithm.java:74 | AES-128 | AES | **prism**. `keyFor(bytes)` accepts 128/192/256 at runtime, so CBOMkit's AES-128 is a default guess. |
| jjwt ConcatKDF.java:156 | AES-128 | AES | **prism**. The derived key length is a runtime value. |
| jjwt Pbes2HsAkwAlgorithm.java:130 | AES-40 | AES | **prism**. `DERIVED_KEY_BIT_LENGTH = hashBitLength / 2` gives 128/192/256. AES-40 does not exist. |
| shiro JcaCipherService.java:257 | SHA-1 (primitive drbg) | SHA1PRNG | **prism**. The code requests "SHA1PRNG". CBOMkit names the underlying hash instead. |
| paramiko kex_mlkem.py:88 (and :75) | Ed25519, Ed448, SHA-512, SHAKE256, X25519, X448 | ML-KEM-768 | **prism**. The line is `mlkem.MLKEM768PrivateKey.generate()`. CBOMkit emits six unrelated algorithms and no ML-KEM. |
| python-jose cryptography_backend.py:507 | AES-128 | AES-KW | **prism**. The line is `aes_key_wrap(self._key, ...)`, and the key size follows A128/192/256KW. CBOMkit misses the key-wrap mode and guesses the size. |

---

## Totals

### prism precision (sampled, judged against source)
| | sites | C | U (U\* resolvable) | W |
|---|---|---|---|---|
| Go (7 repos) | 58 | 51 | 6 (1) | 1 |
| Java (5) | 41 | 31 | 8 (1) | 2 |
| JS/TS (5) | 29 | 21 | 8 (4) | 0 |
| Python (3) | 30 | 27 | 3 (1) | 0 |
| **all** | **158** | **130 (82%)** | **25 (7 resolvable)** | **3 (1.9%)** |

- Not wrong: 155/158 = **98.1%**.
- Every key size checked against openssl or ssh-keygen matched (RSA-768/1024/2048/3072/4096, DSA-4096, P-256/P-521).

prism recall misses (real), by repo:
- golang-jwt: ML-DSA-44/65/87.
- jwx: everything (Go coverage absent, declared).
- codec: HMAC-SHA-1/256/384/512.
- jjwt: about 12 JCA transformation and name constants.
- shiro: AES, SHA-256/384/512, Argon2, bcrypt.
- ts-jose: Ed448, X448, secp256k1, and EC/RSA keygen in code.
- paseto: RSA-2048, Ed25519, EC-P-384, HKDF-SHA-384, RSA-PSS-SHA-384.
- pyjwt: SHA-384, SHA-512.
- python-jose: AES-CBC.
- paramiko: AES-CTR, AES-GCM, 3DES-CBC, HMAC-SHA-256/512, HMAC-MD5.
- jsonwebtoken and forge: all code (JS absent, declared).
- No misses in age, srtp, gojose, spiffe, dtls, commons-compress, commons-net or ts-uuid (one trivial re-export).

### CBOMkit (all 78 Java/Python findings judged; nothing in Go or JS)
| repo | findings | C | W |
|---|---|---|---|
| codec | 18 | 16 | 2 (extra "SHA-512" at DigestUtils.java:333,345 for SHA-512/224 and SHA-512/256) |
| commons-compress | 3 | 3 | 0 |
| commons-net | 14 | 14 | 0 |
| jjwt | 10 | 7 | 3 (AES-128 ×2, AES-40) |
| shiro | 7 | 6 | 1 (SHA-1 for SHA1PRNG) |
| pyjwt | 4 | 4 | 0 |
| paramiko | 19 | 7 | 12 (kex_mlkem.py:75,88 Ed25519/Ed448/X25519/X448/SHA-512/SHAKE256) |
| python-jose | 3 | 2 | 1 (AES-128 for key wrap) |
| **total** | **78** | **59 (75.6%)** | **19** |

- CBOMkit finds nothing correct that prism lacks: there are 0 cbomkit-only sites, and every cbomkit-only name is one of the wrong ones above.
- CBOMkit misses things that prism finds, including:
  - Sha2Crypt SHA-256 (Sha2Crypt.java:113,139).
  - jjwt OAEP, PSS, MGF1, GCM and Ed25519.
  - Nearly all of pyjwt, python-jose and paramiko: EC curves, ECDSA, PSS, OAEP, AES-GCM, ML-KEM, bcrypt.
  - All Go and JS.
- CBOMkit shares prism's misses for codec HMAC-SHA*, shiro AES, SHA-2, Argon2 and bcrypt, jjwt JCA constants, and paramiko transport ciphers.

### cdxgen 13.2.0 --include-crypto
- Algorithms: 8 findings, all correct by name, with no parameters. The JavaScript ones (jose, uuid, paseto) carry their location as a `cdx:crypto:sourceLocation` property (file:line:col) and a `cdx:crypto:sourceType` such as `js-ast:node:crypto.createHash`; the Java ones (commons-net, jjwt) have none. `cbomcmp.py` read only `evidence.occurrences` and missed these properties; checked by hand on 2026-12-09:
  - commons-net `md5`, `hmacMD5`
  - jjwt `rsa`
  - ts-jose `PBKDF2`
  - ts-uuid `md5`, `sha-1`
  - paseto `sha-384`. The paseto cdxgen JSON was regenerated after cmp/cbom.txt was written, which still says "no output".
- Every other entry has asset type "certificate", including private and public key files. Examples: age `.github/workflows/certs/uitacllc.key` (an RSA private key), golang-jwt `ec512-private.pem`, `sample_key.pub`, paramiko `test_rsa.key.pub`. These are typed wrong and carry no algorithm or size.
- Against prism, all 5 located findings match a prism asset at the same line: jose `pbes2kw.ts:44,48` PBKDF2; uuid `md5.ts:10` MD5, `sha1.ts:10` SHA-1; paseto `crypto_worker.js:96` HMAC-SHA-384 (cdxgen: `sha-384`). cdxgen's paseto `sha-384` partially covered prism's HKDF-SHA-384 gap, which is now fixed. Nothing else is new.

---

## Bug list

### prism
1. **Promisified Node crypto aliases drop call-site arguments.** `promisify(crypto.generateKeyPair|hkdf|sign)` is reported as "unspecified" at the alias line, and the literal calls are ignored. Repro: ts-jose src/runtime/node/generate.ts:10 → :61-104, ecdhes.ts:66-72; paseto lib/v1/key.js:6 → :20, v2/key.js:76, v3/key.js:22, help/crypto_worker.js:12 → :23.
2. **Java constants reaching a JCA call through a constructor, super() or enum argument are not resolved.**
   - shiro: AesCipherService.java:47,100 → AbstractSymmetricCipherService.java:56 and JcaCipherService.java:417; Sha256Hash.java:40 → AbstractHash.java:179.
   - codec: HmacAlgorithms enum → HmacUtils.java:85, 109-189.
   - jjwt: StandardKeyAlgorithms.java:37-41, GcmAesAeadAlgorithm.java:39, EcdhKeyAlgorithm.java:59, EcSignatureAlgorithm.java:128, Pbes2HsAkwAlgorithm.java:96 → JcaTemplate.java:462-528.
3. **BouncyCastle lightweight API is not modeled.** shiro Argon2Hash.java:248 (`Argon2BytesGenerator`) and BCryptHash.java:154 (`OpenBSDBCrypt.generate`).
4. **Python class-body attributes and class-level dict tables are not recorded.** pyjwt jwt/algorithms.py:320-322, 508-510, 699-701 (so SHA-384/512 are absent); paramiko transport.py:228-293 (AES-CTR, AES-GCM, 3DES, HMAC-SHA2, HMAC-MD5 are absent); python-jose cryptography_backend.py:410-421 (AES-CBC is absent).
5. **A Go file excluded by a build constraint newer than the toolchain is dropped silently, and coverage still says "complete".** golang-jwt mldsa.go:1 (`//go:build go1.27`, toolchain go1.26.3) → ML-DSA at :37,43,49,69.
6. **WebCrypto algorithm objects assigned per switch case are not tracked.** ts-jose src/runtime/browser/generate.ts:46,152 are "unspecified" although every case is a literal.
7. **A deterministic SecureRandom subclass is reported as an RNG asset.** jjwt EdwardsPublicKeyDeriver.java:62 (`ConstantRandom`).
8. **The OAEP name drops its hash in Java.** jjwt StandardKeyAlgorithms.java:43 `OAEPParameterSpec("SHA-256", ...)` is named RSA-OAEP, while Go and Python produce RSA-OAEP-SHA-256.
9. **A sentinel is reported as an asset.** dtls pkg/crypto/signaturehash/signaturehash_test.go:396 `x509.UnknownSignatureAlgorithm` → "unspecified signature".
10. **SSLSocket accessors are classified as TLS asset sites instead of operations** (70 sites). Example: commons-net FTPSClient.java:264, SMTPSClient.java:271.
11. **HostnameVerifier.verify is reported as an "X.509 certificate" asset.** commons-net FTPSClient.java:294.
12. **Value sets that are resolvable are left unspecified.**
    - gojose symmetric.go:332 PBKDF2: the hash comes from the `getPbkdf2Params` switch, while HMAC at :527 is resolved.
    - paramiko pkey.py:750 AES with a 32-byte key.
13. **A generic ECDH duplicates a specific curve.** age plugin/encode_go1.20.go:20 `pk.Curve()` → ECDH next to x25519.
14. **A re-exported Node function is not reported.** ts-uuid src/native.ts:1,3 `import { randomUUID } ...; export default { randomUUID }` (minor).

### CBOMkit
1. paramiko kex_mlkem.py:75,88: `MLKEM768PrivateKey.generate()` is reported as Ed25519, Ed448, X25519, X448, SHA-512 and SHAKE256, and ML-KEM is missing.
2. jjwt AesAlgorithm.java:74 and ConcatKDF.java:156 assume AES-128 for a runtime key length.
3. jjwt Pbes2HsAkwAlgorithm.java:130 reports AES-40, which does not exist.
4. python-jose cryptography_backend.py:507 reports `aes_key_wrap` as "AES-128" with primitive "other": it guesses the size and loses the key-wrap mode.
5. shiro JcaCipherService.java:257 reports "SHA1PRNG" as SHA-1.
6. codec DigestUtils.java:333,345 adds a spurious SHA-512 to SHA-512/224 and SHA-512/256.
7. No detection at all in Go or JS/TS (7 + 5 repos).
8. Python coverage is limited to RSA numbers objects (pyjwt algorithms.py:641; paramiko rsakey.py:79). EC, ECDSA, PSS, OAEP, AES-GCM, HMAC and hashlib are all missed.
9. jjwt: misses OAEP, PSS, MGF1, GCM and all EC/Ed use (StandardKeyAlgorithms.java:43, RsaSignatureAlgorithm.java:67-69, AesAlgorithm.java:175).

### cdxgen 13.2.0
1. Algorithm components have no parameters, and outside JavaScript no location (commons-net `hmacMD5`, jjwt `rsa`). JavaScript locations sit in a `cdx:crypto:sourceLocation` property, not in `evidence.occurrences`, where CycloneDX tools look for them.
2. Private and public key files get asset type "certificate". Examples: age .github/workflows/certs/uitacllc.key, golang-jwt test/ec512-private.pem, jsonwebtoken test/rsa-private.pem.
3. No key size or curve is recorded for key and certificate files. For example, spiffe bundle/x509bundle/testdata/cert.pem is RSA-768 and is not flagged.
4. Code detection is nearly absent: 8 algorithm names across 20 repos, and none in Go or Python code.

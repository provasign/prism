# Reference spot check: 50 random entries (seed 20261214)

For each, open the line and mark OK or WRONG (not crypto, wrong line, test file).

| # | repo | file:line | code | listed as | OK? |
|---|---|---|---|---|---|
| 1 | PKI.js | src/AuthenticatedSafe.ts:315 | `await cmsEncrypted.encrypt(currentParameters, crypto);` | PKCS#12 password-based safe encryption | |
| 2 | PKI.js | src/CertificateRevocationList.ts:575 | `return crypto.verifyWithPublicKey(this.tbsView as BufferSource, this.signatureValue, subje` | CRL signature verify | |
| 3 | PKI.js | src/CryptoEngine/CryptoEngine.ts:433 | `if (this.name.toLowerCase() === "safari") jwk.alg = "RSA-OAEP";` | JWK alg RSA-OAEP (RSA-OAEP) | |
| 4 | PKI.js | src/CryptoEngine/CryptoEngine.ts:731 | `name: "AES-KW",` | AES-192-KW | |
| 5 | PKI.js | src/CryptoEngine/CryptoEngine.ts:1849 | `const signature = await this.sign(parameters.algorithm, privateKey, data);` | sign data with private key (RSA/ECDSA/RSA-PSS) | |
| 6 | PKI.js | src/ECNamedCurves.ts:49 | `this.register("brainpoolP512r1", "1.3.36.3.3.2.8.1.1.13", 64);` | brainpoolP512r1 curve table | |
| 7 | PKI.js | src/ECPublicKey.ts:112 | `const namedCurve = ECNamedCurves.find(this.namedCurve);` | EC public key point validation by curve | |
| 8 | PKI.js | src/EnvelopedData.ts:590 | `if (!parameters.hmacHashAlgorithm) parameters.hmacHashAlgorithm = "SHA-512";` | PBKDF2 HMAC SHA-512 default | |
| 9 | PKI.js | src/OCSPRequest.ts:273 | `const signature = await crypto.signWithPrivateKey(tbs, privateKey, parameters as any);` | OCSP request signature | |
| 10 | PKI.js | src/PFX.ts:465 | `const result = await crypto.verifyDataStampedWithPassword({` | PKCS#12 HMAC MAC verify | |
| 11 | PKI.js | src/SignedCertificateTimestamp.ts:369 | `"SHA-256",` | SHA-256 for SCT signature | |
| 12 | PKI.js | src/SignedData.ts:865 | `? await crypto.verifyWithPublicKey(data, signerInfo.signature, signerCert.subjectPublicKey` | CMS signature verify (rsaEncryption with signer hash) | |
| 13 | borg | src/borg/chunkers/phte_scan.h:429 | `PH_R8(_mm512_aesenc_epi128, k[1]); PH_R8(_mm512_aesenc_epi128, k[2]); PH_R8(_mm512_aesenc_` | AES-128 rounds, VAES | |
| 14 | borg | src/borg/chunkers/rabin_aes.pyx:175 | `rng = CSPRNG(key)` | AES-256-CTR CSPRNG derives AES-128 key and polynomial | |
| 15 | borg | src/borg/crypto/key.py:438 | `if not hmac.compare_digest(id_computed, id):` | constant-time chunk id comparison | |
| 16 | borg | src/borg/legacy/crypto/key.py:49 | `salt = os.urandom(32)` | 32-byte PBKDF2 salt | |
| 17 | cloudflare-worker-jwt | src/algorithms.ts:113 | `importParams: { name: "RSA-PSS", hash: { name: "SHA-384" } },` | PS384 RSA-PSS SHA-384 salt 48 | |
| 18 | cowrie | src/cowrie/ssh/keys.py:92 | `privateKeyString = keys.Key(ecdsaKey).toString("openssh")` | ECDSA key OpenSSH serialization | |
| 19 | cryptomator | .github/workflows/mac-dmg-x64.yml:365 | `read -ra CMD_OUTPUT < <(shasum -a256 Cryptomator-*.dmg)` | SHA-256 checksum of release artifact | |
| 20 | cryptomator | src/main/java/org/cryptomator/common/settings/DeviceKey.java:112 | `var uuid = new UUID(csprng.nextLong(), csprng.nextLong());` | CSPRNG random PKCS#12 passphrase | |
| 21 | cryptomator | src/main/java/org/cryptomator/networking/SSLContextDifferentTrustStoreBase.java:26 | `SSLContext context = SSLContext.getInstance("TLS");` | TLS SSLContext (protocol 'TLS') | |
| 22 | cryptomator | src/main/java/org/cryptomator/networking/SSLContextWithPKCS12TrustStore.java:29 | `return KeyStore.getInstance(pkcs12FilePath.toFile(), new char[]{});` | PKCS#12 truststore file, empty password | |
| 23 | cryptomator | src/main/java/org/cryptomator/ui/keyloading/hub/HubKeyLoadingModule.java:55 | `var publicKey = Objects.requireNonNull(deviceKey.get()).getPublic().getEncoded();` | device P-384 public key X.509 encoding | |
| 24 | cryptomator | src/main/java/org/cryptomator/ui/keyloading/hub/HubKeyLoadingStrategy.java:73 | `return jwe.decryptMasterkey(keypair.getPrivate());` | decrypt vault masterkey with device P-384 private key | |
| 25 | django-allauth | allauth/idp/oidc/models.py:33 | `return make_password(client_secret)` | password hash of OIDC client secret (Django default hasher) | |
| 26 | django-allauth | allauth/socialaccount/providers/mailru/views.py:31 | `data["sig"] = md5(` | MD5 API signature | |
| 27 | django-allauth | allauth/socialaccount/providers/saml/utils.py:66 | `sp_config["x509cert"] = avd["x509cert"]` | SAML SP X.509 certificate config | |
| 28 | eladmin | eladmin/eladmin-modules/eladmin-tools/src/main/java/vip/eladmin/tools/service/impl/AlipayCredentialCipher.java:102 | `cipher.init(Cipher.DECRYPT_MODE, key(), new GCMParameterSpec(TAG_BITS, payload, 0, NONCE_B` | AES-GCM decrypt, 128-bit tag | |
| 29 | eladmin | eladmin/eladmin-modules/eladmin-tools/src/main/java/vip/eladmin/tools/service/impl/EmailServiceImpl.java:60 | `private static final String TLS_PROTOCOLS = "TLSv1.2 TLSv1.3";` | TLS protocols TLSv1.2 TLSv1.3 | |
| 30 | eladmin | eladmin/eladmin-modules/eladmin-tools/src/main/java/vip/eladmin/tools/utils/AlipayUtils.java:75 | `return AlipaySignature.rsaCheckV1(params,` | RSA2 (SHA256withRSA) / RSA (SHA1withRSA) signature verificat | |
| 31 | eladmin | eladmin/eladmin-system/src/main/java/vip/eladmin/system/auth/token/TokenProvider.java:77 | `jwtParser = Jwts.parserBuilder()` | JWT HS512 signature verification | |
| 32 | eladmin | eladmin/eladmin-system/src/main/java/vip/eladmin/system/controller/UserController.java:189 | `String newPass = RsaUtils.decryptByPrivateKey(RsaProperties.privateKey, passVo.getNewPass(` | RSA decrypt of new password | |
| 33 | eladmin | eladmin/eladmin-system/src/main/java/vip/eladmin/system/controller/UserController.java:191 | `if (!passwordEncoder.matches(oldPass, user.getPassword())) {` | bcrypt verification | |
| 34 | eladmin | eladmin/eladmin-system/src/main/java/vip/eladmin/system/service/impl/UserServiceImpl.java:91 | `private static final SecureRandom PASSWORD_RANDOM = new SecureRandom();` | SecureRandom for generated passwords | |
| 35 | gost | http2.go:163 | `return wrapTLSClient(conn, cfg, timeout)` | HTTP/2 client TLS handshake | |
| 36 | gost | kcp.go:303 | `blockCrypt(config.Key, config.Crypt, KCPSalt), config.DataShard, config.ParityShard)` | KCP server with block cipher from blockCrypt | |
| 37 | gost | quic.go:313 | `if _, err = io.ReadFull(rand.Reader, nonce); err != nil {` | random GCM nonce | |
| 38 | gost | resolver.go:821 | `conn = tls.Client(conn, ex.tlsConfig)` | DoT client handshake | |
| 39 | gost | ss.go:579 | `return ss.NewConn(conn, c.cipher.Copy())` | Shadowsocks stream encryption | |
| 40 | gost | ssh.go:231 | `ssh.Password(password),` | SSH password auth | |
| 41 | gost | ssh.go:529 | `signer, err := ssh.NewSignerFromKey(tlsConfig.Certificates[0].PrivateKey)` | SSH host key signer from TLS certificate private key | |
| 42 | gost | ws.go:675 | `TLSConfig:         tlsConfig,` | MWSS server TLS config | |
| 43 | next-auth | packages/core/src/lib/actions/callback/oauth/checks.ts:131 | `const code_verifier = o.generateRandomCodeVerifier()` | random PKCE code verifier | |
| 44 | oauth2-proxy | pkg/authentication/hmacauth/hmacauth.go:45 | `"ripemd160": crypto.RIPEMD160,` | HMAC digest algorithm table entry RIPEMD-160 | |
| 45 | oauth2-proxy | pkg/encryption/cipher.go:94 | `c, err := aes.NewCipher(secret)` | AES block cipher (key 16/24/32 bytes) for GCM | |
| 46 | oauth2-proxy | pkg/providers/oidc/provider_verifier.go:245 | `return oidc.NewVerifier(issuerURL, keySet, oidcConfig)` | OIDC ID token signature verifier | |
| 47 | oauth2-proxy | pkg/proxyhttp/server.go:185 | `config := &tls.Config{` | TLS server config | |
| 48 | oauth2-proxy | pkg/upstream/http.go:154 | `transport.TLSClientConfig.InsecureSkipVerify = true` | TLS certificate verification disabled for upstream | |
| 49 | oauth2-proxy | pkg/validation/providers.go:19 | `jose.RS512: {},` | supported OIDC JWS algorithm RS512 RSA PKCS1v15 SHA-512 | |
| 50 | oauth2-proxy | providers/logingov.go:131 | `signKey, err := jwt.ParseRSAPrivateKeyFromPEM(keyData)` | RSA private key PEM parse (login.gov JWT signing key, from f | |

package core

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/asn1"
	"encoding/base64"
	"encoding/binary"
	"encoding/pem"
	"math/big"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// cbomTestCert is a self-signed P-256 certificate, DER, and its key.
func cbomTestCert(t *testing.T, cn string) ([]byte, *ecdsa.PrivateKey) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{SerialNumber: big.NewInt(7), Subject: pkix.Name{CommonName: cn, Organization: []string{"Example"}},
		NotBefore: time.Date(2026, 1, 2, 0, 0, 0, 0, time.UTC), NotAfter: time.Date(2031, 1, 2, 0, 0, 0, 0, time.UTC)}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	return der, key
}

func sshField(b *bytes.Buffer, v []byte) {
	_ = binary.Write(b, binary.BigEndian, uint32(len(v)))
	b.Write(v)
}

// cbomTestJKS writes a JKS store with one trusted certificate and one
// private-key entry (the key's bytes are a placeholder: they are never
// read).
func cbomTestJKS(cert []byte) []byte {
	var b bytes.Buffer
	u4 := func(v uint32) { _ = binary.Write(&b, binary.BigEndian, v) }
	utf := func(s string) { _ = binary.Write(&b, binary.BigEndian, uint16(len(s))); b.WriteString(s) }
	u4(0xFEEDFEED)
	u4(2)
	u4(2)
	u4(2) // a trusted certificate
	utf("root")
	b.Write(make([]byte, 8))
	utf("X.509")
	u4(uint32(len(cert)))
	b.Write(cert)
	u4(1) // a private key and its chain
	utf("app")
	b.Write(make([]byte, 8))
	u4(4)
	b.Write([]byte{1, 2, 3, 4})
	u4(1)
	utf("X.509")
	u4(uint32(len(cert)))
	b.Write(cert)
	b.Write(make([]byte, 20))
	return b.Bytes()
}

func cbomMaterialLines(mats []CBOMMaterial) []string {
	var out []string
	for _, m := range mats {
		l := m.Ref + " | " + m.Name + " | " + m.Algorithm + " | " + m.Format
		if m.Encrypted {
			l += " | encrypted"
		}
		if m.SignatureAlgorithm != "" {
			l += " | " + m.SignatureAlgorithm
		}
		if m.Test {
			l += " | test"
		}
		if m.In != "" {
			l += " | in " + m.In
		}
		if m.Unread != "" {
			l += " | unread"
		}
		out = append(out, l)
	}
	return out
}

func writeCBOMFiles(t *testing.T, dir string, files map[string][]byte) {
	t.Helper()
	for name, body := range files {
		p := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, body, 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

// cbomTestFiles is a repository's worth of key material and settings.
func cbomTestFiles(t *testing.T) map[string][]byte {
	t.Helper()
	cert, ecKey := cbomTestCert(t, "example.test")
	certPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: cert})
	ecDER, _ := x509.MarshalECPrivateKey(ecKey)
	rsaKey, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	pkcs8, _ := x509.MarshalPKCS8PrivateKey(rsaKey)
	pub, _, _ := ed25519.GenerateKey(rand.Reader)
	var blob bytes.Buffer
	sshField(&blob, []byte("ssh-ed25519"))
	sshField(&blob, pub)
	// An OpenSSH private key under a cipher: its public part is in the clear.
	var ossh bytes.Buffer
	ossh.WriteString("openssh-key-v1\x00")
	sshField(&ossh, []byte("aes256-ctr"))
	sshField(&ossh, []byte("bcrypt"))
	sshField(&ossh, []byte("opts"))
	_ = binary.Write(&ossh, binary.BigEndian, uint32(1))
	sshField(&ossh, blob.Bytes())
	sshField(&ossh, []byte("ciphertext"))
	var yaml strings.Builder
	yaml.WriteString("kind: ConfigMap\ndata:\n  ca.crt: |\n")
	for _, l := range strings.Split(strings.TrimSpace(string(certPEM)), "\n") {
		yaml.WriteString("    " + l + "\n")
	}
	return map[string][]byte{
		"certs/server.pem":     certPEM,
		"certs/server.der":     cert,
		"keys/ec.pem":          pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: ecDER}),
		"keys/rsa.pem":         pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: pkcs8}),
		"keys/locked.pem":      pem.EncodeToMemory(&pem.Block{Type: "ENCRYPTED PRIVATE KEY", Bytes: []byte{0x30, 0x03, 0x02, 0x01, 0x00}}),
		"keys/id_ed25519":      pem.EncodeToMemory(&pem.Block{Type: "OPENSSH PRIVATE KEY", Bytes: ossh.Bytes()}),
		"keys/id_ed25519.pub":  []byte("ssh-ed25519 " + base64.StdEncoding.EncodeToString(blob.Bytes()) + " dev@example\n"),
		"deploy/config.yaml":   []byte(yaml.String()),
		"conf/app.jks":         cbomTestJKS(cert),
		"conf/app.p12":         {0x30, 0x82, 0x01, 0x00, 0x02, 0x01, 0x03, 0x30, 0x00, 0x00, 0x00, 0x00, 0x00},
		"src/test/trust.jks":   cbomTestJKS(cert),
		"docs/parser.go":       []byte("package docs\n\n// A PEM block starts with \"-----BEGIN CERTIFICATE-----\".\nconst begin = \"-----BEGIN \"\n"),
		"conf/nginx.conf":      []byte("server {\n    ssl_protocols TLSv1.2 TLSv1.3;\n    ssl_ciphers ECDHE-RSA-AES128-GCM-SHA256;\n    # ssl_protocols SSLv3;\n}\n"),
		"conf/httpd.conf":      []byte("SSLProtocol all -SSLv3 -TLSv1\n"),
		"conf/openssl.cnf":     []byte("[system_default_sect]\nMinProtocol = TLSv1.2\nCipherString = DEFAULT@SECLEVEL=2\n"),
		"conf/java.security":   []byte("security.provider.1=SUN\njdk.tls.disabledAlgorithms=SSLv3, RC4, \\\n    MD5withRSA\n"),
		"conf/sshd_config":     []byte("Port 22\nCiphers aes256-gcm@openssh.com\n"),
		"conf/unrelated.conf":  []byte("workers = 4\n"),
		"node_modules/x/k.pem": certPEM,
	}
}

// Keys, certificates and keystores are read from the repository's files:
// a certificate is parsed, a key is named from its public part, a JKS
// store's certificates are listed, and a store or key under a password is
// listed without its contents. scanTestRepoFiles reads every file of the
// repository, as the CBOM does after its scope is applied.
func scanTestRepoFiles(root string, noTests bool) ([]CBOMMaterial, []CBOMSetting, []cbomNamed) {
	return scanScopedFiles(root, noTests, cbomRepoFiles(root), map[string]int{})
}

func TestCBOMScanFiles(t *testing.T) {
	dir := t.TempDir()
	writeCBOMFiles(t, dir, cbomTestFiles(t))
	mats, sets, _ := scanTestRepoFiles(dir, false)
	want := []string{
		"crypto/certificate/certs/server.der | example.test | EC-P-256 | DER | ECDSA-SHA-256",
		"crypto/certificate/certs/server.pem:1 | example.test | EC-P-256 | PEM | ECDSA-SHA-256",
		"crypto/keystore/conf/app.jks | JKS keystore |  | JKS",
		"crypto/certificate/conf/app.jks#root | example.test | EC-P-256 | JKS | ECDSA-SHA-256 | in crypto/keystore/conf/app.jks",
		"crypto/private-key/conf/app.jks#app | EC-P-256 private key | EC-P-256 | JKS | encrypted | in crypto/keystore/conf/app.jks",
		"crypto/certificate/conf/app.jks#app | example.test | EC-P-256 | JKS | ECDSA-SHA-256 | in crypto/keystore/conf/app.jks",
		"crypto/keystore/conf/app.p12 | PKCS#12 keystore |  | PKCS#12 | unread",
		"crypto/certificate/deploy/config.yaml:4 | example.test | EC-P-256 | PEM | ECDSA-SHA-256",
		"crypto/private-key/keys/ec.pem:1 | EC-P-256 private key | EC-P-256 | PEM",
		"crypto/private-key/keys/id_ed25519:1 | Ed25519 private key | Ed25519 | OpenSSH | encrypted",
		"crypto/public-key/keys/id_ed25519.pub:1 | Ed25519 public key | Ed25519 | OpenSSH",
		"crypto/private-key/keys/locked.pem:1 | private key |  | PEM | encrypted | unread",
		"crypto/private-key/keys/rsa.pem:1 | RSA-2048 private key | RSA-2048 | PEM",
		"crypto/keystore/src/test/trust.jks | JKS keystore |  | JKS | test",
		"crypto/certificate/src/test/trust.jks#root | example.test | EC-P-256 | JKS | ECDSA-SHA-256 | test | in crypto/keystore/src/test/trust.jks",
		"crypto/private-key/src/test/trust.jks#app | EC-P-256 private key | EC-P-256 | JKS | encrypted | test | in crypto/keystore/src/test/trust.jks",
		"crypto/certificate/src/test/trust.jks#app | example.test | EC-P-256 | JKS | ECDSA-SHA-256 | test | in crypto/keystore/src/test/trust.jks",
	}
	if got := cbomMaterialLines(mats); strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("materials:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	for _, m := range mats {
		if m.Kind == "certificate" && (m.NotAfter != "2031-01-02T00:00:00Z" || m.Subject != "CN=example.test,O=Example" || m.Serial != "7") {
			t.Errorf("%s: subject %q serial %q until %q", m.Ref, m.Subject, m.Serial, m.NotAfter)
		}
	}
	var got []string
	for _, s := range sets {
		l := s.File + ":" + itoa(s.Line) + " " + s.Kind + " " + s.Key + " = " + s.Value + " ->"
		for _, a := range s.assets {
			l += " " + a.Name
		}
		if len(s.Rules) > 0 {
			l += " (not expanded: " + strings.Join(s.Rules, " ") + ")"
		}
		got = append(got, l)
	}
	wantSets := []string{
		"conf/httpd.conf:1 apache SSLProtocol = all -SSLv3 -TLSv1 -> TLS",
		"conf/java.security:2 java.security jdk.tls.disabledAlgorithms = SSLv3, RC4, MD5withRSA ->",
		"conf/nginx.conf:2 nginx ssl_protocols = TLSv1.2 TLSv1.3 -> TLS 1.2 TLS 1.3",
		"conf/nginx.conf:3 nginx ssl_ciphers = ECDHE-RSA-AES128-GCM-SHA256 -> TLS_ECDHE_RSA_WITH_AES_128_GCM_SHA256",
		"conf/openssl.cnf:2 openssl MinProtocol = TLSv1.2 -> TLS 1.2",
		"conf/openssl.cnf:3 openssl CipherString = DEFAULT@SECLEVEL=2 -> (not expanded: DEFAULT)",
		"conf/sshd_config:2 ssh Ciphers = aes256-gcm@openssh.com -> SSH AES-256-GCM",
	}
	if strings.Join(got, "\n") != strings.Join(wantSets, "\n") {
		t.Errorf("settings:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(wantSets, "\n"))
	}

	// --no-tests leaves test data out.
	shipped, _, _ := scanTestRepoFiles(dir, true)
	for _, m := range shipped {
		if m.Test || strings.HasPrefix(m.File, "src/test/") {
			t.Errorf("--no-tests kept %s", m.Ref)
		}
	}
}

// A key's bytes are never written: the report and the CycloneDX document
// carry what a key is, not its value.
func TestCBOMFilesInReport(t *testing.T) {
	files := cbomTestFiles(t)
	text := map[string]string{"go.mod": "module example.com/kf\n\ngo 1.26\n", "main.go": "package main\n\nfunc main() {}\n"}
	dir := cbomFixture(t, text, func(dir string) { writeCBOMFiles(t, dir, files) })
	rep, err := CBOM(context.Background(), dir, CBOMOptions{})
	if err != nil {
		t.Fatal(err)
	}
	assets := map[string]int{}
	for _, a := range rep.Assets {
		assets[a.Asset.Name] = len(a.Sites)
	}
	for name, n := range map[string]int{"EC-P-256": 10, "ECDSA-SHA-256": 7, "RSA-2048": 1, "Ed25519": 2, "TLS 1.2": 2, "TLS 1.3": 1, "TLS": 1, "SSH": 1} {
		if assets[name] != n {
			t.Errorf("asset %s: %d site(s), want %d (have %v)", name, assets[name], n, assets)
		}
	}
	bom := CycloneDXCBOM(rep, "kf", "test")
	refs := map[string]bool{}
	for _, c := range bom.Components {
		refs[c.BOMRef] = true
	}
	found := false
	for _, c := range bom.Components {
		if c.BOMRef != "crypto/certificate/certs/server.pem:1" {
			continue
		}
		found = true
		p := c.CryptoProperties.CertificateProperties
		if p == nil || p.SubjectName != "CN=example.test,O=Example" || p.NotValidAfter != "2031-01-02T00:00:00Z" ||
			p.SignatureAlgorithmRef != "crypto/algorithm/ECDSA-SHA-256" || !refs[p.SignatureAlgorithmRef] {
			t.Errorf("certificate properties: %+v", p)
		}
	}
	if !found {
		t.Error("the certificate is not a component")
	}
	for _, d := range bom.Dependencies {
		for _, r := range d.DependsOn {
			if !refs[r] {
				t.Errorf("%s depends on %s, which is no component", d.Ref, r)
			}
		}
	}
	out := FormatCBOMText(rep, "kf")
	for _, want := range []string{"key and certificate files: 7 certificate, 6 private key, 1 public key, 3 keystore", "cryptography settings: 7"} {
		if !strings.Contains(out, want) {
			t.Errorf("text output lacks %q:\n%s", want, out)
		}
	}
}

// Keys crypto/x509 does not parse are still named: an RSASSA-PSS key (an
// RSA key restricted to PSS), Ed448 and X448.
func TestCBOMOtherKeyAlgorithms(t *testing.T) {
	rk, err := rsa.GenerateKey(rand.Reader, 1024)
	if err != nil {
		t.Fatal(err)
	}
	type algID struct{ Algorithm asn1.ObjectIdentifier }
	pss, err := asn1.Marshal(struct {
		Version int
		Algo    algID
		Key     []byte
	}{0, algID{oidRSAPSS}, x509.MarshalPKCS1PrivateKey(rk)})
	if err != nil {
		t.Fatal(err)
	}
	pssPub, err := asn1.Marshal(struct {
		Algo algID
		Key  asn1.BitString
	}{algID{oidRSAPSS}, asn1.BitString{Bytes: x509.MarshalPKCS1PublicKey(&rk.PublicKey), BitLength: 8 * len(x509.MarshalPKCS1PublicKey(&rk.PublicKey))}})
	if err != nil {
		t.Fatal(err)
	}
	src := string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: pss})) +
		string(pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: pssPub})) + `-----BEGIN PRIVATE KEY-----
MEcCAQAwBQYDK2VxBDsEOahecHPQNEyMv4bfJsIS1oUeQNgdrWEz9jylEqvHvxfG
dR0+7WLaXVbClVivChjcpC94/73Txwz82w==
-----END PRIVATE KEY-----
-----BEGIN PUBLIC KEY-----
MEIwBQYDK2VvAzkAJCSr8wVBdWbLB//WTFFqKN5uAgDry4hcHH/TryLNhFHuARLG
S6Y5nNmnD03tgY16iwtSEG9LtKo=
-----END PUBLIC KEY-----
`
	var got []string
	for _, m := range cbomPEMBlocks("k.pem", []byte(src)) {
		got = append(got, m.Kind+" "+m.Algorithm+" "+itoa(m.Size)+" "+m.Unread)
	}
	want := []string{"private-key RSA-PSS-1024 1024 ", "public-key RSA-PSS-1024 1024 ", "private-key Ed448 456 ", "public-key x448 448 "}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("got:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

// TestCBOMExplicitCurveAndSSHCertificates: an EC key and certificate whose
// curve is given by explicit parameters (openssl -param_enc explicit), and
// an OpenSSH certificate (ssh-keygen -s).
func TestCBOMExplicitCurveAndSSHCertificates(t *testing.T) {
	src := `-----BEGIN EC PRIVATE KEY-----
MIIBaAIBAQQgPnu3YC0tMhAHW6jiB2/KSfubmMJmw1iODtkkFxzWhaWggfowgfcC
AQEwLAYHKoZIzj0BAQIhAP////8AAAABAAAAAAAAAAAAAAAA////////////////
MFsEIP////8AAAABAAAAAAAAAAAAAAAA///////////////8BCBaxjXYqjqT57Pr
vVV2mIa8ZR0GsMxTsPY7zjw+J9JgSwMVAMSdNgiG5wSTamZ44ROdJreBn36QBEEE
axfR8uEsQkf4vOblY6RA8ncDfYEt6zOg9KE5RdiYwpZP40Li/hp/m47n60p8D54W
K84zV2sxXs7LtkBoN79R9QIhAP////8AAAAA//////////+85vqtpxeehPO5ysL8
YyVRAgEBoUQDQgAE3nYjT2T6sJu8FlFFFm9sIFV/HrtUqvFXqGIkt8XL1RN6AWqT
k13G+UxgjzTWOo5IkAvN23M3xgK0jHsNt0OXig==
-----END EC PRIVATE KEY-----
-----BEGIN PUBLIC KEY-----
MIIBSzCCAQMGByqGSM49AgEwgfcCAQEwLAYHKoZIzj0BAQIhAP////8AAAABAAAA
AAAAAAAAAAAA////////////////MFsEIP////8AAAABAAAAAAAAAAAAAAAA////
///////////8BCBaxjXYqjqT57PrvVV2mIa8ZR0GsMxTsPY7zjw+J9JgSwMVAMSd
NgiG5wSTamZ44ROdJreBn36QBEEEaxfR8uEsQkf4vOblY6RA8ncDfYEt6zOg9KE5
RdiYwpZP40Li/hp/m47n60p8D54WK84zV2sxXs7LtkBoN79R9QIhAP////8AAAAA
//////////+85vqtpxeehPO5ysL8YyVRAgEBA0IABN52I09k+rCbvBZRRRZvbCBV
fx67VKrxV6hiJLfFy9UTegFqk5NdxvlMYI801jqOSJALzdtzN8YCtIx7DbdDl4o=
-----END PUBLIC KEY-----
-----BEGIN CERTIFICATE-----
MIICTjCCAfSgAwIBAgIUORU5NO5lb1svWM8Dx6ozYuTGM90wCgYIKoZIzj0EAwIw
EzERMA8GA1UEAwwIZXhwbGljaXQwHhcNMjYxMjA5MTU0MjAwWhcNMzYxMjA2MTU0
MjAwWjATMREwDwYDVQQDDAhleHBsaWNpdDCCAUswggEDBgcqhkjOPQIBMIH3AgEB
MCwGByqGSM49AQECIQD/////AAAAAQAAAAAAAAAAAAAAAP///////////////zBb
BCD/////AAAAAQAAAAAAAAAAAAAAAP///////////////AQgWsY12Ko6k+ez671V
dpiGvGUdBrDMU7D2O848PifSYEsDFQDEnTYIhucEk2pmeOETnSa3gZ9+kARBBGsX
0fLhLEJH+Lzm5WOkQPJ3A32BLeszoPShOUXYmMKWT+NC4v4af5uO5+tKfA+eFivO
M1drMV7Oy7ZAaDe/UfUCIQD/////AAAAAP//////////vOb6racXnoTzucrC/GMl
UQIBAQNCAATediNPZPqwm7wWUUUWb2wgVX8eu1Sq8VeoYiS3xcvVE3oBapOTXcb5
TGCPNNY6jkiQC83bczfGArSMew23Q5eKozIwMDAdBgNVHQ4EFgQUnn7CfJzZ4Xuu
5AojW5TvuvRWGaIwDwYDVR0TAQH/BAUwAwEB/zAKBggqhkjOPQQDAgNIADBFAiEA
gLN51FmPCibPA/wtG3Bh3SBluW4aoZy9BN4cw6U9BQ0CIHS2W8HqFjXdxWE2t9HZ
1CiAPHsp7Sfbb2PdN5c0I6Ou
-----END CERTIFICATE-----
`
	var got []string
	for _, m := range cbomPEMBlocks("ec.pem", []byte(src)) {
		got = append(got, m.Kind+" "+m.Algorithm+" "+itoa(m.Size)+" "+m.SignatureAlgorithm+" "+m.Name)
	}
	want := []string{
		"private-key EC-P-256 256  EC-P-256 private key",
		"public-key EC-P-256 256  EC-P-256 public key",
		"certificate EC-P-256 256 ECDSA-SHA-256 explicit",
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("got:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	certs := cbomSSHPublicKeys("user-cert.pub", []byte(`ssh-rsa-cert-v01@openssh.com AAAAHHNzaC1yc2EtY2VydC12MDFAb3BlbnNzaC5jb20AAAAgW7xgiZqkCFkZyKAahlTaK3I+15pOgfRPfsVjPL5EpQUAAAADAQABAAABAQDOkME9XJ2ZRfMvZZVkcHpxBYY8iWrlCFeXovFfS4jQJvYtPS8fLUw9WFiMolQRnO8MDD1r8wY3EdgnSBLGgprBOO4HfGuzfZYCHofdGh73UlhWx/ebZBUMfsIg8VDaqoHHbhcyqTkvFQbJtS2p65+uwWq6gdNr482ZycAqQ1rabMosTk8pH8Zlwylw5vHgjzdGEv3hU+x8So7ieH4lS8n8CjwqARtFFLb3DQ8v3ZXPJ335AlrIZFUZKk9ezmmHH6BvR2cSEuW5CRIgK3j+s6okEIqS3AqCAi7KQpSWbmD5M+XYS7/2xh0KLqjyVaN44d5WtOEVwO3hkfc1VDEKNvN9AAAAAAAAAAAAAAABAAAAAmlkAAAABQAAAAF1AAAAAAAAAAD//////////wAAAAAAAACCAAAAFXBlcm1pdC1YMTEtZm9yd2FyZGluZwAAAAAAAAAXcGVybWl0LWFnZW50LWZvcndhcmRpbmcAAAAAAAAAFnBlcm1pdC1wb3J0LWZvcndhcmRpbmcAAAAAAAAACnBlcm1pdC1wdHkAAAAAAAAADnBlcm1pdC11c2VyLXJjAAAAAAAAAAAAAAAzAAAAC3NzaC1lZDI1NTE5AAAAIN2fzyNs/d1WqocVBIS5Eh8ieM6294GcXieebpXDddT4AAAAUwAAAAtzc2gtZWQyNTUxOQAAAECh0Hmmiif73O19QGSJHHmSb90DcX03kH4Q5JYtBYfshYtodiK/4365mWqOEyrVZrm2HpuISADI0TA6JZMhbqEK u`))
	if len(certs) != 1 || certs[0].Kind != "certificate" || certs[0].Algorithm != "RSA-2048" || certs[0].Format != "OpenSSH certificate" {
		t.Errorf("OpenSSH certificate: %+v", certs)
	}
}

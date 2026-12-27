package core

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/asn1"
	"encoding/json"
	"encoding/pem"
	"math/big"
	"strings"
	"testing"
	"time"
)

// Keys and certificates are found where they are, or named as not read:
// inside JSON, after code on the line, several to a line, and in a form this
// build cannot parse. Each was missed with nothing said.
func TestCBOMKeysInsideOtherText(t *testing.T) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	der, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	private := string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}))
	template := &x509.Certificate{SerialNumber: big.NewInt(127), Subject: pkix.Name{CommonName: "unit.example"},
		NotBefore: time.Unix(0, 0), NotAfter: time.Unix(1<<31, 0)}
	certDER, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	cert := string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: certDER}))
	// The same certificate with serial number -1, which Go refuses.
	odd := bytes.Replace(certDER, []byte{2, 1, 127}, []byte{2, 1, 0xff}, 1)
	if _, err := x509.ParseCertificate(odd); err == nil {
		t.Fatal("Go parses a negative serial number now; this test needs another certificate it does not")
	}
	oddPEM := string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: odd}))
	account, err := json.MarshalIndent(map[string]string{"type": "service_account", "private_key": private, "chain": cert + cert}, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	nested, err := json.Marshal(map[string]string{"account": string(account)})
	if err != nil {
		t.Fatal(err)
	}
	one := strings.ReplaceAll(strings.TrimSpace(private), "\n", `\n`)
	for name, c := range map[string]struct {
		text string
		want string // kind:line of each
	}{
		"account.json":   {string(account), "certificate:2 certificate:2 private-key:3"},
		"nested.json":    {string(nested), "certificate:1 certificate:1 private-key:1"},
		"key.py":         {"# keys\nKEY = \"\"\"" + private + "\"\"\"\n", "private-key:2"},
		"key.go":         {"var key = []byte(`" + private + "`)\n", "private-key:1"},
		"key.js":         {"sign(\"" + one + "\", data)\n", "private-key:1"},
		"key.env":        {"KEY=\"" + one + "\"\n", "private-key:1"},
		"key.yaml":       {"tls:\n  key: |\n    " + strings.ReplaceAll(private, "\n", "\n    ") + "\n", "private-key:3"},
		"checks.go":      {"ok := strings.Contains(s, \"-----BEGIN PRIVATE KEY-----\")\nvar k = `" + private + "`\n// -----END PRIVATE KEY-----\n", "private-key:2"},
		"placeholder.js": {"const c = '-----BEGIN CERTIFICATE-----\\nTUlJQg==\\n-----END CERTIFICATE-----'\n", ""},
		"odd.pem":        {oddPEM, "certificate:1 (not read)"},
	} {
		var got []string
		for _, m := range cbomPEMBlocks(name, []byte(c.text)) {
			at := m.Kind + ":" + itoa(m.Line)
			if m.Unread != "" {
				at += " (not read)"
			} else if m.Algorithm == "" {
				t.Errorf("%s: no algorithm for %+v", name, m)
			}
			got = append(got, at)
		}
		if strings.Join(got, " ") != c.want {
			t.Errorf("%s: %v, want %s", name, got, c.want)
		}
	}

	sealed, err := asn1.Marshal(struct {
		Scheme pkix.AlgorithmIdentifier
		Data   []byte
	}{pkix.AlgorithmIdentifier{Algorithm: asn1.ObjectIdentifier{1, 2, 840, 113549, 1, 5, 13}, Parameters: asn1.RawValue{Tag: asn1.TagSequence, Class: 0, IsCompound: true}}, []byte("sealed")})
	if err != nil {
		t.Fatal(err)
	}
	if m, ok := cbomDER("sealed.p8", sealed); !ok || m.Kind != "private-key" || !m.Encrypted || m.Unread == "" {
		t.Errorf("a key stored under a password: %+v, %v", m, ok)
	}
	if m, ok := cbomDER("odd.crt", odd); !ok || m.Kind != "certificate" || m.Unread == "" {
		t.Errorf("a certificate Go cannot parse: %+v, %v", m, ok)
	}
	if m, ok := cbomDER("data.der", []byte{0x30, 3, 2, 1, 5}); ok {
		t.Errorf("other data read as a key: %+v", m)
	}
}

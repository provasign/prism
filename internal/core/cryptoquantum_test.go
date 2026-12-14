package core

import (
	"strings"
	"testing"
)

// The quantum class is a fact about the algorithm with the standard that
// states it: RSA and elliptic-curve algorithms are quantum-vulnerable with
// level 0, a FIPS parameter set has its category, a hybrid key exchange
// is named as one, and symmetric algorithms and hashes get no class.
func TestCryptoQuantumOf(t *testing.T) {
	type want struct {
		class, role, std string
		level            int // -1: none
	}
	for _, c := range []struct {
		name, prim string
		want       want
	}{
		{"RSA-2048", "pke", want{QuantumVulnerable, "key", nistIR8547, 0}},
		{"RSA", "pke", want{QuantumVulnerable, "key", nistIR8547, 0}},
		{"RSA-PKCS1-1.5", "pke", want{QuantumVulnerable, "encryption", nistIR8547, 0}},
		{"RSA-OAEP-SHA-256", "pke", want{QuantumVulnerable, "encryption", nistIR8547, 0}},
		{"RSA-PKCS1-1.5-SHA-256", "signature", want{QuantumVulnerable, "signature", nistIR8547, 0}},
		{"ECDSA-SHA-384", "signature", want{QuantumVulnerable, "signature", nistIR8547, 0}},
		{"ECDH-P-256", "key-agree", want{QuantumVulnerable, "key establishment", nistIR8547, 0}},
		{"x25519", "key-agree", want{QuantumVulnerable, "key establishment", nistIR8547, 0}},
		{"FFDH", "key-agree", want{QuantumVulnerable, "key establishment", nistIR8547, 0}},
		{"Ed25519", "signature", want{QuantumVulnerable, "signature", nistIR8547, 0}},
		{"DSA-1024", "signature", want{QuantumVulnerable, "signature", nistIR8547, 0}},
		{"EC-P-256", "other", want{QuantumVulnerable, "key", nistIR8547, 0}},
		{"ElGamal", "pke", want{QuantumVulnerable, "encryption", "", 0}},
		{"ML-KEM-768", "kem", want{QuantumPost, "key establishment", "FIPS 203", 3}},
		{"ML-KEM", "kem", want{QuantumPost, "key establishment", "FIPS 203", -1}},
		{"ML-DSA-44", "signature", want{QuantumPost, "signature", "FIPS 204", 2}},
		{"ML-DSA-87", "signature", want{QuantumPost, "signature", "FIPS 204", 5}},
		{"SLH-DSA-SHA2-128s", "signature", want{QuantumPost, "signature", "FIPS 205", 1}},
		{"SLH-DSA-SHAKE-256f", "signature", want{QuantumPost, "signature", "FIPS 205", 5}},
		{"LMS", "signature", want{QuantumPost, "signature", "NIST SP 800-208", -1}},
		{"Falcon", "signature", want{QuantumPost, "signature", "", -1}},
		{"X25519MLKEM768", "kem", want{QuantumHybrid, "key establishment", "FIPS 203, with a classical key exchange", -1}},
		{"SecP256r1MLKEM768", "kem", want{QuantumHybrid, "key establishment", "FIPS 203, with a classical key exchange", -1}},
	} {
		q, ok := CryptoQuantumOf(CryptoAsset{Type: "algorithm", Name: c.name, Primitive: c.prim})
		lv := -1
		if q.Level != nil {
			lv = *q.Level
		}
		if !ok || q.Class != c.want.class || q.Role != c.want.role || q.Standard != c.want.std || lv != c.want.level {
			t.Errorf("%s: %+v level %d, %v; want %+v", c.name, q, lv, ok, c.want)
		}
	}
	for _, n := range []string{"AES-256-GCM", "SHA-256", "HMAC-SHA-256", "ChaCha20-Poly1305", "PBKDF2", "MGF1",
		"unspecified signature", "HPKE", "system CSPRNG"} {
		if q, ok := CryptoQuantumOf(CryptoAsset{Type: "algorithm", Name: n}); ok {
			t.Errorf("%s: %+v; want no class", n, q)
		}
	}
	if _, ok := CryptoQuantumOf(CryptoAsset{Type: "protocol", Name: "TLS 1.3"}); ok {
		t.Error("a protocol is classed by its algorithms, not itself")
	}
	if q, ok := CryptoQuantumOfKey("EC-P-256"); !ok || q.Class != QuantumVulnerable || q.Role != "key" {
		t.Errorf("EC-P-256 key file: %+v, %v", q, ok)
	}
}

// The CBOM writes the class as a property and NIST's level in the
// algorithm's properties, and its text view counts the sites by role,
// never calling anything safe.
func TestCBOMQuantumOutput(t *testing.T) {
	rep := CBOMReport{Assets: []CBOMAsset{
		{Ref: "algorithm/ECDH-P-256", Asset: CryptoAsset{Type: "algorithm", Name: "ECDH-P-256", Primitive: "key-agree"},
			Sites: []CBOMSite{{File: "a.go", Line: 3}, {File: "a_test.go", Line: 4, Test: true}}},
		{Ref: "algorithm/ECDSA", Asset: CryptoAsset{Type: "algorithm", Name: "ECDSA", Primitive: "signature"},
			Sites: []CBOMSite{{File: "b.go", Line: 9}}},
		{Ref: "algorithm/ML-KEM-768", Asset: CryptoAsset{Type: "algorithm", Name: "ML-KEM-768", Primitive: "kem"},
			Sites: []CBOMSite{{File: "c.go", Line: 1}}},
		{Ref: "algorithm/AES-256-GCM", Asset: CryptoAsset{Type: "algorithm", Name: "AES-256-GCM", Primitive: "ae"},
			Sites: []CBOMSite{{File: "d.go", Line: 1}}},
	}, Materials: []CBOMMaterial{{Ref: "m1", Kind: "private-key", Name: "private key", File: "k.pem", Algorithm: "RSA-2048", Test: true}}}
	cbomQuantum(&rep)
	bom := CycloneDXCBOM(rep, "x", "test")
	level := map[string]*int{}
	prop := map[string]string{}
	for _, c := range bom.Components {
		if c.CryptoProperties != nil && c.CryptoProperties.AlgorithmProperties != nil {
			level[c.Name] = c.CryptoProperties.AlgorithmProperties.NistQuantumSecurityLevel
		}
		for _, p := range c.Properties {
			if p.Name == "prism:cbom:quantum" {
				prop[c.Name] = p.Value
			}
		}
	}
	if l := level["ECDH-P-256"]; l == nil || *l != 0 {
		t.Errorf("ECDH level %v; want 0", l)
	}
	if l := level["ML-KEM-768"]; l == nil || *l != 3 {
		t.Errorf("ML-KEM-768 level %v; want 3", l)
	}
	if l := level["AES-256-GCM"]; l != nil {
		t.Errorf("AES level %v; want none", *l)
	}
	if prop["ECDSA"] != "quantum-vulnerable (NIST IR 8547), signature" || prop["private key"] != "quantum-vulnerable (NIST IR 8547), key" {
		t.Errorf("quantum properties: %v", prop)
	}
	if _, ok := prop["AES-256-GCM"]; ok {
		t.Error("AES has a quantum property")
	}
	text := FormatCBOMText(rep, "x")
	for _, w := range []string{
		"quantum-vulnerable, as NIST IR 8547 classes RSA, DSA, DH, ECDH, ECDSA and EdDSA: 3 site(s), 1 in tests\n",
		"  key establishment  ECDH-P-256 2\n",
		"  signature          ECDSA 1\n",
		"  key/cert files     1, 1 test data\n",
		"post-quantum: ML-KEM-768 (FIPS 203) 1\n",
		"not read for these: " + cryptoQuantumNotRead + "\n",
	} {
		if !strings.Contains(text, w) {
			t.Errorf("text lacks %q:\n%s", w, text)
		}
	}
	if strings.Contains(strings.ToLower(text), "safe") {
		t.Errorf("text calls something safe:\n%s", text)
	}
	empty := FormatCBOMText(CBOMReport{}, "y")
	if !strings.Contains(empty, "quantum-vulnerable algorithms: none found in the code and files read\n") {
		t.Errorf("empty CBOM:\n%s", empty)
	}
}

// A site inside a function the call graph finds no caller for is marked,
// the innermost function decides, an exported one is told apart, and the
// text says what the graph does not see. Sites elsewhere stay unmarked.
func TestCBOMMarkUncalled(t *testing.T) {
	rep := CBOMReport{Assets: []CBOMAsset{{Ref: "algorithm/ECDSA", Asset: CryptoAsset{Type: "algorithm", Name: "ECDSA", Primitive: "signature"},
		Sites: []CBOMSite{{File: "a.go", Line: 5}, {File: "a.go", Line: 15}, {File: "a.go", Line: 30}, {File: "a_test.go", Line: 5, Test: true}}}}}
	rep.Sites = append(rep.Sites, rep.Assets[0].Sites...)
	CBOMMarkUncalled(&rep, []CBOMUncalled{
		{File: "a.go", Start: 1, End: 20, Exported: true},
		{File: "a.go", Start: 3, End: 8},
		{File: "a_test.go", Start: 1, End: 9},
	})
	got := []string{}
	for _, s := range rep.Assets[0].Sites {
		got = append(got, s.Uncalled)
	}
	want := []string{cbomNoCaller, cbomExportedCaller, "", cbomNoCaller}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("site %d: %q; want %q", i, got[i], want[i])
		}
	}
	if rep.Sites[0].Uncalled != cbomNoCaller {
		t.Errorf("report site not marked: %+v", rep.Sites[0])
	}
	text := FormatCBOMText(rep, "x")
	for _, w := range []string{
		"  outside tests, 1 in functions with no caller found in the repository, 1 in exported ones nothing in it calls\n",
		"(the call graph does not see every caller: " + cbomCallerCaveat + ")\n",
	} {
		if !strings.Contains(text, w) {
			t.Errorf("text lacks %q:\n%s", w, text)
		}
	}
	if strings.Contains(text, "unreachable") || strings.Contains(text, "dead") {
		t.Errorf("text gives a verdict:\n%s", text)
	}
}

// An OpenSSH certificate is not X.509.
func TestCDXOpenSSHCertificateFormat(t *testing.T) {
	for format, want := range map[string]string{"OpenSSH certificate": "OpenSSH", "PEM": "X.509", "DER": "X.509"} {
		p := cdxMaterialProperties(CBOMMaterial{Kind: "certificate", File: "id_rsa-cert.pub", Format: format})
		if got := p.CertificateProperties.CertificateFormat; got != want {
			t.Errorf("%s: certificateFormat %q; want %q", format, got, want)
		}
	}
}

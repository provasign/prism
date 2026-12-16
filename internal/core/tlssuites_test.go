package core

import (
	"context"
	"strings"
	"testing"
)

func suitePartNames(t *testing.T, name string) string {
	t.Helper()
	s, ok := lookupTLSSuite(name)
	if !ok {
		t.Fatalf("%s: not a suite", name)
	}
	var out []string
	for _, p := range s.parts() {
		out = append(out, p.Name+"/"+p.Primitive)
	}
	return strings.Join(out, " ")
}

func TestTLSSuiteParts(t *testing.T) {
	for name, want := range map[string]string{
		"TLS_ECDHE_RSA_WITH_AES_128_GCM_SHA256":         "ECDH/key-agree RSA/signature AES-128-GCM/ae SHA-256/hash",
		"TLS_ECDHE_ECDSA_WITH_CHACHA20_POLY1305_SHA256": "ECDH/key-agree ECDSA/signature ChaCha20-Poly1305/ae SHA-256/hash",
		"TLS_RSA_WITH_3DES_EDE_CBC_SHA":                 "RSA/pke 3DES-CBC/block-cipher HMAC-SHA-1/mac",
		"TLS_RSA_WITH_RC4_128_MD5":                      "RSA/pke RC4/stream-cipher HMAC-MD5/mac",
		"TLS_DHE_DSS_WITH_AES_256_CBC_SHA256":           "FFDH/key-agree DSA/signature AES-256-CBC/block-cipher HMAC-SHA-256/mac",
		"TLS_DHE_RSA_WITH_AES_128_CCM":                  "FFDH/key-agree RSA/signature AES-128-CCM/ae SHA-256/hash",
		"TLS_ECDHE_ECDSA_WITH_AES_128_CCM_8":            "ECDH/key-agree ECDSA/signature AES-128-CCM/ae SHA-256/hash",
		"TLS_AES_256_GCM_SHA384":                        "AES-256-GCM/ae SHA-384/hash",
		"TLS_AES_128_CCM_8_SHA256":                      "AES-128-CCM/ae SHA-256/hash",
		"TLS_PSK_WITH_AES_128_GCM_SHA256":               "AES-128-GCM/ae SHA-256/hash",
		"TLS_ECDHE_PSK_WITH_AES_128_CBC_SHA256":         "ECDH/key-agree AES-128-CBC/block-cipher HMAC-SHA-256/mac",
		"TLS_RSA_EXPORT_WITH_DES40_CBC_SHA":             "RSA/pke DES-CBC/block-cipher HMAC-SHA-1/mac",
		"TLS_DH_anon_WITH_AES_128_CBC_SHA":              "FFDH/key-agree AES-128-CBC/block-cipher HMAC-SHA-1/mac",
		"TLS_RSA_WITH_CAMELLIA_256_CBC_SHA":             "RSA/pke CAMELLIA-256-CBC/block-cipher HMAC-SHA-1/mac",
		"TLS_ECDHE_RSA_WITH_ARIA_128_GCM_SHA256":        "ECDH/key-agree RSA/signature ARIA-128-GCM/ae SHA-256/hash",
		"TLS_RSA_WITH_IDEA_CBC_SHA":                     "RSA/pke IDEA-CBC/block-cipher HMAC-SHA-1/mac",
		"TLS_RSA_WITH_SEED_CBC_SHA":                     "RSA/pke SEED-128-CBC/block-cipher HMAC-SHA-1/mac",
		"TLS_SRP_SHA_RSA_WITH_AES_128_CBC_SHA":          "RSA/signature AES-128-CBC/block-cipher HMAC-SHA-1/mac",
		"TLS_RSA_WITH_NULL_SHA256":                      "RSA/pke HMAC-SHA-256/mac",
		"TLS_SM4_GCM_SM3":                               "SM4-GCM/ae SM3/hash",
	} {
		if got := suitePartNames(t, name); got != want {
			t.Errorf("%s:\n got  %s\n want %s", name, got, want)
		}
	}
}

// Every suite in the registry reads to a key exchange or TLS 1.3, and a
// cipher.
func TestTLSSuiteTableReads(t *testing.T) {
	if len(tlsSuiteTable) < 340 {
		t.Fatalf("%d suites in the table", len(tlsSuiteTable))
	}
	for _, e := range tlsSuiteTable {
		s := parseTLSSuite(e)
		if s.Cipher == "" || !s.TLS13 && s.KeyExchange == "" {
			t.Errorf("%s: cipher %q key exchange %q", e.Name, s.Cipher, s.KeyExchange)
		}
		// The GOST suites' MAC is part of the cipher (CTR_OMAC, MGM).
		if !s.TLS13 && s.Hash == "" && !strings.Contains(s.Cipher, "CCM") && s.Cipher != "NULL" && !strings.HasPrefix(s.KeyExchange, "GOSTR") {
			t.Errorf("%s: no hash", e.Name)
		}
	}
}

func TestTLSSuiteSpellings(t *testing.T) {
	for in, want := range map[string]string{
		"SSL_RSA_WITH_RC4_128_MD5":             "TLS_RSA_WITH_RC4_128_MD5",
		"SSL_DH_anon_WITH_3DES_EDE_CBC_SHA":    "TLS_DH_anon_WITH_3DES_EDE_CBC_SHA",
		"DES-CBC3-SHA":                         "TLS_RSA_WITH_3DES_EDE_CBC_SHA",
		"ECDHE-RSA-AES128-GCM-SHA256":          "TLS_ECDHE_RSA_WITH_AES_128_GCM_SHA256",
		"ECDHE-ECDSA-CHACHA20-POLY1305":        "TLS_ECDHE_ECDSA_WITH_CHACHA20_POLY1305_SHA256",
		"AES128-SHA":                           "TLS_RSA_WITH_AES_128_CBC_SHA",
		"EDH-RSA-DES-CBC3-SHA":                 "TLS_DHE_RSA_WITH_3DES_EDE_CBC_SHA",
		"TLS13_AES_128_GCM_SHA256":             "TLS_AES_128_GCM_SHA256",
		"TLS_ECDHE_RSA_WITH_CHACHA20_POLY1305": "TLS_ECDHE_RSA_WITH_CHACHA20_POLY1305_SHA256",
	} {
		s, ok := lookupTLSSuite(in)
		if !ok || s.Name != want {
			t.Errorf("%s: got %v, want %s", in, s, want)
		}
	}
	for _, n := range []string{"TLS_FALLBACK_SCSV", "TLS_EMPTY_RENEGOTIATION_INFO_SCSV", "TLS_ERROR", "AES", "HIGH"} {
		if _, ok := lookupTLSSuite(n); ok {
			t.Errorf("%s read as a suite", n)
		}
	}
	for _, c := range goTLSSuiteConstants {
		if _, ok := lookupTLSSuite(c); !ok {
			t.Errorf("Go's %s is not a suite", c)
		}
	}
	s, _ := lookupTLSSuite("TLS_ECDHE_RSA_WITH_AES_128_GCM_SHA256")
	if id := tlsSuiteIdentifier(s); id != "0xC0,0x2F" {
		t.Errorf("identifier %s", id)
	}
}

func TestTLSSuiteWeakness(t *testing.T) {
	for name, want := range map[string]string{
		"TLS_ECDHE_RSA_WITH_AES_128_GCM_SHA256": "",
		"TLS_AES_128_GCM_SHA256":                "",
		"TLS_ECDHE_RSA_WITH_AES_128_CBC_SHA":    "", // HMAC-SHA-1 is flagged on its own asset
		"TLS_RSA_WITH_AES_128_GCM_SHA256":       "no forward secrecy",
		"TLS_RSA_WITH_3DES_EDE_CBC_SHA":         "Triple DES",
		"TLS_ECDHE_RSA_WITH_RC4_128_SHA":        "RC4 is broken",
		"TLS_RSA_WITH_NULL_SHA256":              "does not encrypt",
		"TLS_RSA_EXPORT_WITH_RC4_40_MD5":        "export",
		"TLS_DH_anon_WITH_AES_256_GCM_SHA384":   "anonymous",
		"TLS_RSA_WITH_DES_CBC_SHA":              "56-bit key",
		"TLS_SHA256_SHA256":                     "does not encrypt",
	} {
		s, _ := lookupTLSSuite(name)
		got := CryptoWeakness(s.asset())
		if want == "" && got != "" || want != "" && !strings.Contains(got, want) {
			t.Errorf("%s: weakness %q, want %q", name, got, want)
		}
	}
}

func cipherListNames(l cipherList) string {
	var out []string
	for _, a := range l.Assets {
		out = append(out, a.Name)
	}
	return strings.Join(out, " ") + " | " + strings.Join(l.Rules, " ")
}

func TestParseCipherList(t *testing.T) {
	for in, want := range map[string]string{
		"ECDHE-RSA-AES128-GCM-SHA256:DES-CBC3-SHA":                            "TLS_ECDHE_RSA_WITH_AES_128_GCM_SHA256 TLS_RSA_WITH_3DES_EDE_CBC_SHA | ",
		"ECDHE+AESGCM:!aNULL:!MD5":                                            "ECDH AES-GCM | ",
		"EECDH+HIGH:RC4:!EXPORT":                                              "ECDH RC4 | EECDH+HIGH",
		"HIGH:!aNULL:!MD5":                                                    " | HIGH",
		"DEFAULT@SECLEVEL=2":                                                  " | DEFAULT",
		"TLS_AES_256_GCM_SHA384:TLS_CHACHA20_POLY1305_SHA256":                 "TLS_AES_256_GCM_SHA384 TLS_CHACHA20_POLY1305_SHA256 | ",
		"TLS_RSA_WITH_AES_128_CBC_SHA, TLS_ECDHE_RSA_WITH_AES_256_GCM_SHA384": "TLS_RSA_WITH_AES_128_CBC_SHA TLS_ECDHE_RSA_WITH_AES_256_GCM_SHA384 | ",
		"ALL:+RC4:@STRENGTH":                                                  " | ALL",
	} {
		l, ok := parseCipherList(in)
		if !ok {
			t.Errorf("%q: not read", in)
			continue
		}
		if got := cipherListNames(l); got != want {
			t.Errorf("%q:\n got  %q\n want %q", in, got, want)
		}
	}
	for _, in := range []string{"AES/GCM/NoPadding", "hello world", "TLS_ERROR:HIGH", "aes-256-gcm", ""} {
		if _, ok := parseCipherList(in); ok {
			t.Errorf("%q read as a cipher list", in)
		}
	}
}

func namedLines(ns []cbomNamed) string {
	var out []string
	for _, n := range ns {
		l := itoa(n.Line) + ":"
		for _, a := range n.assets {
			l += " " + a.Name
		}
		if len(n.Rules) > 0 {
			l += " | " + strings.Join(n.Rules, " ")
		}
		out = append(out, l)
	}
	return strings.Join(out, "\n")
}

func TestCBOMSourceSuites(t *testing.T) {
	for _, c := range []struct{ file, src, want string }{
		{"T.java", `class T {
  static final String[] SUITES = {"TLS_AES_128_GCM_SHA256", "SSL_RSA_WITH_3DES_EDE_CBC_SHA"};
  // "TLS_RSA_WITH_RC4_128_SHA" was removed
  void f() throws Exception { Cipher.getInstance("AES"); Cipher.getInstance("AES/GCM/NoPadding"); log("TLS_ERROR"); }
}`, "2: TLS_AES_128_GCM_SHA256 TLS_RSA_WITH_3DES_EDE_CBC_SHA"},
		{"t.py", `import ssl
ctx.set_ciphers("ECDHE+AESGCM:!aNULL:DES-CBC3-SHA")
# ctx.set_ciphers("RC4")
name = "HIGH"
ctx.set_ciphers('HIGH:!aNULL')`, "2: ECDH AES-GCM TLS_RSA_WITH_3DES_EDE_CBC_SHA\n5: | HIGH"},
		{"t.js", "const o = { ciphers: 'ECDHE-RSA-AES128-GCM-SHA256:!RC4', minVersion: 'TLSv1.2' };\nconst list = [\n  'ECDHE-ECDSA-AES256-GCM-SHA384',\n];\nconst x = 'AES';",
			"1: TLS_ECDHE_RSA_WITH_AES_128_GCM_SHA256\n3: TLS_ECDHE_ECDSA_WITH_AES_256_GCM_SHA384"},
		{"P.cs", "var p = new CipherSuitesPolicy(new[] { TlsCipherSuite.TLS_AES_256_GCM_SHA384 });", "1: TLS_AES_256_GCM_SHA384"},
		{"main.rs", "let suites = vec![rustls::cipher_suite::TLS13_AES_128_GCM_SHA256];", "1: TLS_AES_128_GCM_SHA256"},
		// Go's constants are the index's; a string is read.
		{"main.go", "var s = []uint16{tls.TLS_RSA_WITH_RC4_128_SHA}\nvar n = \"TLS_RSA_WITH_RC4_128_SHA\"", "2: TLS_RSA_WITH_RC4_128_SHA"},
		{"README.md", `"TLS_RSA_WITH_RC4_128_SHA"`, ""},
	} {
		got := namedLines(cbomSourceSuites(c.file, strings.ToLower(c.file[strings.LastIndex(c.file, "."):]), []byte(c.src)))
		if got != c.want {
			t.Errorf("%s:\n got  %q\n want %q", c.file, got, c.want)
		}
	}
}

func TestCBOMSuiteData(t *testing.T) {
	table := `NAMES = {
    "NULL-MD5": "TLS_RSA_WITH_NULL_MD5",
    "RC4-SHA": "TLS_RSA_WITH_RC4_128_SHA",
    "DES-CBC3-SHA": "TLS_RSA_WITH_3DES_EDE_CBC_SHA",
}
SIZES = {"TLS_RSA_WITH_RC4_128_SHA": 128}
ctx.set_ciphers("DES-CBC3-SHA")`
	tests := `def test_scan():
    configured = [
        "ECDHE-RSA-AES128-SHA",
    ]
    expected_ciphers = {
        "TLS_RSA_WITH_RC4_128_SHA",
        "TLS_RSA_WITH_3DES_EDE_CBC_SHA",
    }
    assert names == {"TLS_RSA_WITH_RC4_128_SHA"}`
	for _, c := range []struct {
		file, src string
		test      bool
		want      string
	}{
		// A mapping table is dropped; one entry, and a cipher list set, are not.
		// A list of suites, two to a line, is not a table.
		{"Suites.java", "String[] S = {\n  \"TLS_RSA_WITH_RC4_128_SHA\", \"TLS_AES_128_GCM_SHA256\",\n  \"TLS_RSA_WITH_RC4_128_SHA\", \"TLS_AES_128_GCM_SHA256\",\n  \"TLS_RSA_WITH_RC4_128_SHA\", \"TLS_AES_128_GCM_SHA256\",\n};", false,
			"2: TLS_RSA_WITH_RC4_128_SHA TLS_AES_128_GCM_SHA256\n3: TLS_RSA_WITH_RC4_128_SHA TLS_AES_128_GCM_SHA256\n4: TLS_RSA_WITH_RC4_128_SHA TLS_AES_128_GCM_SHA256"},
		{"names.py", table, false, "6: TLS_RSA_WITH_RC4_128_SHA\n7: TLS_RSA_WITH_3DES_EDE_CBC_SHA"},
		// In a test, expected values are dropped; a list it configures is not.
		{"test_scan.py", tests, true, "3: TLS_ECDHE_RSA_WITH_AES_128_CBC_SHA"},
		// The same lines outside test code are kept.
		{"scan.py", tests, false, "3: TLS_ECDHE_RSA_WITH_AES_128_CBC_SHA\n6: TLS_RSA_WITH_RC4_128_SHA\n7: TLS_RSA_WITH_3DES_EDE_CBC_SHA\n9: TLS_RSA_WITH_RC4_128_SHA"},
	} {
		got := namedLines(cbomSuiteData(cbomSourceSuites(c.file, ".py", []byte(c.src)), []byte(c.src), c.test))
		if got != c.want {
			t.Errorf("%s:\n got  %q\n want %q", c.file, got, c.want)
		}
	}
}

func TestCBOMConfigSuites(t *testing.T) {
	for _, c := range []struct{ file, src, want string }{
		{"application.properties", "server.ssl.ciphers=TLS_ECDHE_RSA_WITH_AES_256_GCM_SHA384,TLS_RSA_WITH_AES_128_CBC_SHA\nencryption.cipher=AES/GCM/NoPadding\n",
			"1 server.ssl.ciphers: TLS_ECDHE_RSA_WITH_AES_256_GCM_SHA384 TLS_RSA_WITH_AES_128_CBC_SHA"},
		{"application.yml", "server:\n  ssl:\n    ciphers:\n      - TLS_AES_128_GCM_SHA256\n      - \"ECDHE-RSA-AES128-SHA\"\n    protocol: TLS\n",
			"3 ciphers: TLS_AES_128_GCM_SHA256 TLS_ECDHE_RSA_WITH_AES_128_CBC_SHA"},
		{"config.yaml", "tls:\n  cipherSuites: [TLS_ECDHE_ECDSA_WITH_AES_128_GCM_SHA256, TLS_ECDHE_RSA_WITH_AES_128_GCM_SHA256]\n",
			"2 cipherSuites: TLS_ECDHE_ECDSA_WITH_AES_128_GCM_SHA256 TLS_ECDHE_RSA_WITH_AES_128_GCM_SHA256"},
		{"kafka.properties", "ssl.cipher.suites=HIGH\n", "1 ssl.cipher.suites: | HIGH"},
		{"app.json", `{"ciphers": "TLS_AES_128_GCM_SHA256"}`, ""},
	} {
		var out []string
		for _, s := range cbomConfigSuites(c.file, c.file, []byte(c.src)) {
			l := itoa(s.Line) + " " + s.Key + ":"
			for _, a := range s.assets {
				l += " " + a.Name
			}
			if len(s.Rules) > 0 {
				l += " | " + strings.Join(s.Rules, " ")
			}
			out = append(out, l)
		}
		if got := strings.Join(out, "\n"); got != c.want {
			t.Errorf("%s:\n got  %q\n want %q", c.file, got, c.want)
		}
	}
}

func TestCycloneDXCipherSuite(t *testing.T) {
	s, _ := lookupTLSSuite("TLS_ECDHE_RSA_WITH_AES_128_GCM_SHA256")
	var rep CBOMReport
	for _, a := range tlsSuiteAssets(s.asset()) {
		rep.Assets = append(rep.Assets, CBOMAsset{Asset: a, Sites: []CBOMSite{{File: "a.java", Line: 3}}})
	}
	cbomAssignRefs(rep.Assets)
	bom := CycloneDXCBOM(rep, "x", "test")
	var cs *CDXCipherSuite
	for _, c := range bom.Components {
		if p := c.CryptoProperties.ProtocolProperties; p != nil && len(p.CipherSuites) == 1 {
			cs = &p.CipherSuites[0]
		}
	}
	if cs == nil {
		t.Fatal("no cipher suite written")
	}
	want := "crypto/algorithm/ECDH crypto/algorithm/RSA crypto/algorithm/AES-128-GCM crypto/algorithm/SHA-256"
	if got := strings.Join(cs.Algorithms, " "); got != want || strings.Join(cs.Identifiers, "") != "0xC0,0x2F" {
		t.Errorf("algorithms %q identifiers %v", got, cs.Identifiers)
	}
}

// A Go repository's suite constants, a Spring properties line and an
// nginx cipher string: each suite with its algorithms, the CycloneDX
// document pinned (and checked against the schema by tools/bomschema).
func TestCBOMGoCipherSuites(t *testing.T) {
	dir := cbomFixture(t, map[string]string{
		"go.mod": "module example.com/s\n\ngo 1.26\n",
		"s.go": `package s

import "crypto/tls"

func Config() *tls.Config {
	return &tls.Config{CipherSuites: []uint16{
		tls.TLS_ECDHE_RSA_WITH_AES_128_GCM_SHA256,
		tls.TLS_RSA_WITH_3DES_EDE_CBC_SHA,
	}}
}
`,
		"conf/application.properties": "server.ssl.ciphers=TLS_AES_256_GCM_SHA384\n",
		"conf/nginx.conf":             "ssl_ciphers ECDHE-RSA-AES128-GCM-SHA256:HIGH:!aNULL;\n",
	}, nil)
	rep, err := CBOM(context.Background(), dir, CBOMOptions{})
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, a := range rep.Assets {
		var at []string
		for _, s := range a.Sites {
			at = append(at, s.File+":"+itoa(s.Line))
		}
		got = append(got, a.Asset.Name+" "+strings.Join(at, ","))
	}
	want := []string{
		"3DES-CBC s.go:8",
		"AES-128-GCM conf/nginx.conf:1,s.go:7",
		"AES-256-GCM conf/application.properties:1",
		"ECDH conf/nginx.conf:1,s.go:7",
		"HMAC-SHA-1 s.go:8",
		"RSA s.go:8",
		"RSA conf/nginx.conf:1,s.go:7",
		"SHA-256 conf/nginx.conf:1,s.go:7",
		"SHA-384 conf/application.properties:1",
		"TLS_AES_256_GCM_SHA384 conf/application.properties:1",
		"TLS_ECDHE_RSA_WITH_AES_128_GCM_SHA256 conf/nginx.conf:1,s.go:7",
		"TLS_RSA_WITH_3DES_EDE_CBC_SHA s.go:8",
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("assets:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	if strings.Join(rep.CipherRules, " ") != "conf/nginx.conf:1 HIGH" {
		t.Errorf("rules not expanded: %v", rep.CipherRules)
	}
	checkCBOMGolden(t, "go-suites", CycloneDXCBOM(rep, "s", "test"))
}

// TLS_FALLBACK_SCSV is TLS's downgrade signal: its site names TLS, not a
// suite.
func TestTLSFallbackSCSVIsTLS(t *testing.T) {
	r, ok := classifyCrypto("go:crypto/tls#TLS_FALLBACK_SCSV")
	if !ok || r.Kind != cryptoNamed || r.Asset != tlsProtocol {
		t.Errorf("rule %+v", r)
	}
}

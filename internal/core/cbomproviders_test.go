package core

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCBOMProviderOf(t *testing.T) {
	for key, want := range map[string]string{
		"go:crypto/rsa#GenerateKey":                          "runtime go",
		"go:crypto/tls#Config.MinVersion":                    "runtime go",
		"go:golang.org/x/crypto/ssh#ParsePrivateKey":         "go golang.org/x/crypto/ssh",
		"go:github.com/golang-jwt/jwt/v5#SigningMethodRS256": "go github.com/golang-jwt/jwt/v5",
		"jvm:java.security#KeyPairGenerator.getInstance":     "runtime jdk",
		"jvm:javax.crypto.spec#GCMParameterSpec.<init>":      "runtime jdk",
		"jvm:org.bouncycastle.crypto.engines#AESEngine":      "maven org.bouncycastle",
		"jvm:com.nimbusds.jose#JWSAlgorithm.ES256":           "maven com.nimbusds nimbus-jose-jwt",
		"npm:node:crypto#createSign":                         "runtime node",
		"npm:jsonwebtoken#sign":                              "npm jsonwebtoken",
		"npm:jose/jwt/sign#SignJWT":                          "npm jose",
		"py:hashlib#sha256":                                  "runtime python-openssl",
		"py:cryptography.hazmat.primitives.hashes#SHA256":    "pypi cryptography",
		"py:jwt#encode":                                      "pypi pyjwt",
	} {
		pk, ok := cbomProviderOf(key)
		if !ok {
			t.Errorf("%s: no provider", key)
			continue
		}
		got := "runtime " + pk.runtime
		if pk.runtime == "" {
			got = strings.TrimSpace(strings.Join(append([]string{pk.eco, pk.group}, firstOf(pk.names)...), " "))
			got = strings.Join(strings.Fields(got), " ")
		}
		if got != want {
			t.Errorf("%s: got %q, want %q", key, got, want)
		}
	}
	if _, ok := cbomProviderOf("py:secrets#token_bytes"); ok {
		t.Error("Python's secrets module goes through no provider the table knows")
	}
}

func firstOf(names []string) []string {
	if len(names) == 0 {
		return nil
	}
	return names[:1]
}

func TestVersionAtLeast(t *testing.T) {
	for _, c := range []struct {
		v, min string
		want   bool
	}{
		{"1.24", "1.24", true}, {"1.24.3", "1.24", true}, {"1.23.9", "1.24", false}, {"go1.27", "1.27", true},
		{"v5.2.1", "5.3", false}, {"21", "24", false}, {"24", "24", true}, {"48.0.0", "48.0.0", true},
		{"47.0.2", "48.0.0", false}, {"1.79-rc1", "1.79", false}, {"24.6.0", "24.7.0", false},
	} {
		if got := versionAtLeast(c.v, c.min); got != c.want {
			t.Errorf("versionAtLeast(%q, %q) = %v", c.v, c.min, got)
		}
	}
}

func TestRuntimeVersions(t *testing.T) {
	root := t.TempDir()
	write := func(rel, s string) {
		p := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(s), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("go.mod", "module example.com/a\n\ngo 1.22\n")
	write("sub/go.mod", "module example.com/b\n\ngo 1.24.2\n\ntoolchain go1.25.0\n")
	write("svc/pom.xml", "<project><properties><java.version>17</java.version></properties><build><plugins><plugin>"+
		"<configuration><release>${java.version}</release></configuration></plugin></plugins></build></project>")
	write("old/pom.xml", "<project><properties><maven.compiler.source>1.8</maven.compiler.source></properties></project>")
	write("app/build.gradle.kts", "java { toolchain { languageVersion = JavaLanguageVersion.of(24) } }")
	write("lib/build.gradle", "tasks.withType(JavaCompile) {\n  options.release = 8\n}\n")
	write("plug/pom.xml", "<project><build><plugins><plugin><configuration><source>11</source><target>11</target>"+
		"</configuration></plugin><plugin><configuration><source>src/main/x</source></configuration></plugin></plugins></build></project>")
	write("web/package.json", `{"name":"w","engines":{"node":">=18.17"}}`)
	write("pinned/.nvmrc", "v24.11.1\n")
	write("pinned/package.json", `{"engines":{"node":">=20"}}`)
	rv := newRuntimeVersions(root)
	for _, c := range []struct {
		runtime, file, version string
		oldest                 bool
	}{
		{"go", "main.go", "1.22", true},
		{"go", "sub/x/y.go", "1.24.2", true},
		{"jdk", "svc/src/main/java/A.java", "17", true},
		{"jdk", "old/src/B.java", "8", true},
		{"jdk", "app/src/C.java", "24", true},
		{"jdk", "D.java", "", false},
		{"jdk", "lib/src/E.java", "8", true},
		{"jdk", "plug/F.java", "11", true},
		{"node", "web/src/index.js", "18.17", true},
		{"node", "pinned/index.js", "24.11.1", false},
	} {
		v := rv.of(c.runtime, c.file)
		if v.version != c.version || v.oldest != c.oldest {
			t.Errorf("%s %s: got %q (oldest %v) from %q, want %q (oldest %v)", c.runtime, c.file, v.version, v.oldest, v.from, c.version, c.oldest)
		}
	}
}

func TestCBOMProviderMinimum(t *testing.T) {
	root := t.TempDir()
	writeCacheFile(t, filepath.Join(root, "go.mod"), []byte("module app\n\ngo 1.26\n"))
	writeCacheFile(t, filepath.Join(root, "old/go.mod"), []byte("module old\n\ngo 1.23\n"))
	sbom := func() []SBOMComponent {
		return []SBOMComponent{{Ecosystem: "go", Name: "golang.org/x/crypto", Version: "v0.61.0", Ref: "pkg:golang/golang.org/x/crypto@v0.61.0"}}
	}
	site := func(file string) CBOMSite {
		return CBOMSite{File: file, Decision: "asset", Key: "go:golang.org/x/crypto/ssh#ParsePrivateKey"}
	}
	newer, older := site("file.go"), site("old/file.go")
	for _, tc := range []struct {
		sites []CBOMSite
		want  string
	}{
		{[]CBOMSite{newer}, pqOffered}, {[]CBOMSite{older}, pqUnknown},
		{[]CBOMSite{newer, older}, pqUnknown}, {[]CBOMSite{older, newer}, pqUnknown},
	} {
		rep := CBOMReport{Sites: tc.sites}
		cbomProviders(&rep, root, sbom)
		if len(rep.Providers) != 1 || len(rep.Providers[0].PostQuantum) != 1 {
			t.Fatalf("unexpected providers %+v", rep.Providers)
		}
		p := rep.Providers[0]
		if p.PostQuantum[0].Status != tc.want || !strings.Contains(p.PostQuantum[0].Offers, "Go 1.24") ||
			(tc.want == pqUnknown && !strings.Contains(p.Note, "old/go.mod")) {
			t.Errorf("%+v", p)
		}
	}
}

func TestCBOMProviders(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "go.mod"), []byte("module m\n\ngo 1.23\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	rsa := CBOMAsset{Ref: "crypto/algorithm/RSA", Asset: CryptoAsset{Type: "algorithm", Name: "RSA"},
		Quantum: &CryptoQuantum{Class: QuantumVulnerable}}
	aes := CBOMAsset{Ref: "crypto/algorithm/AES", Asset: CryptoAsset{Type: "algorithm", Name: "AES"}}
	site := func(key, file, asset string) CBOMSite {
		return CBOMSite{Key: key, File: file, Line: 1, Decision: "asset", Asset: asset}
	}
	rep := CBOMReport{Assets: []CBOMAsset{rsa, aes}, Sites: []CBOMSite{
		site("go:crypto/rsa#GenerateKey", "a.go", rsa.Ref),
		site("go:crypto/aes#NewCipher", "b.go", aes.Ref),
		site("npm:jsonwebtoken#sign", "web/x.js", rsa.Ref),
		site("jvm:org.bouncycastle.crypto.engines#RSAEngine", "svc/A.java", rsa.Ref),
		site("py:jwt#encode", "p.py", rsa.Ref),
		{Key: "go:crypto/rsa#PublicKey.Size", File: "c.go", Decision: "operation"},
	}}
	rep.Assets[0].Sites = []CBOMSite{rep.Sites[0]}
	calls := 0
	cbomProviders(&rep, root, func() []SBOMComponent {
		calls++
		return []SBOMComponent{
			{Ref: "pkg:npm/%40types/jsonwebtoken@9.0.1", Ecosystem: "npm", Group: "@types", Name: "jsonwebtoken", Version: "9.0.1", Scopes: []string{"web"}},
			{Ref: "pkg:npm/jsonwebtoken@9.0.2", Ecosystem: "npm", Name: "jsonwebtoken", Version: "9.0.2", Scopes: []string{"web"}},
			{Ref: "pkg:maven/org.bouncycastle/bcpkix-jdk18on@1.78", Ecosystem: "maven", Group: "org.bouncycastle", Name: "bcpkix-jdk18on", Version: "1.78", Scopes: []string{"svc"}},
			{Ref: "pkg:maven/org.bouncycastle/bcprov-jdk18on@1.78", Ecosystem: "maven", Group: "org.bouncycastle", Name: "bcprov-jdk18on", Version: "1.78", Scopes: []string{"svc"}},
		}
	})
	if calls != 1 {
		t.Errorf("the SBOM was read %d times, want once", calls)
	}
	by := map[string]CBOMProvider{}
	for _, p := range rep.Providers {
		by[p.Ref] = p
	}
	g := by["runtime:go@1.23"]
	if g.Sites != 2 || g.QuantumVulnerable != 1 || len(g.PostQuantum) != 4 || g.PostQuantum[0].Status != pqLater {
		t.Errorf("Go provider: %+v", g)
	}
	if j := by["pkg:npm/jsonwebtoken@9.0.2"]; j.Sites != 1 || j.Note != pqNotInTable {
		t.Errorf("jsonwebtoken, not @types/jsonwebtoken, at 9.0.2 with no table entry: %+v", rep.Providers)
	}
	bc := by["pkg:maven/org.bouncycastle/bcprov-jdk18on@1.78"]
	if bc.Sites != 1 || len(bc.PostQuantum) != 1 || bc.PostQuantum[0].Status != pqLater {
		t.Errorf("Bouncy Castle: the provider jar at 1.78, ML-KEM from 1.79: %+v", bc)
	}
	if p := by["pypi:pyjwt"]; p.Sites != 1 || !strings.Contains(p.Note, "not in the SBOM") {
		t.Errorf("PyJWT, absent from the SBOM: %+v", p)
	}
	if rep.Sites[0].Provider != "runtime:go@1.23" || rep.Assets[0].Sites[0].Provider != "runtime:go@1.23" {
		t.Errorf("the site and the asset's copy of it name their provider: %+v / %+v", rep.Sites[0], rep.Assets[0].Sites[0])
	}
	if rep.Sites[5].Provider != "" {
		t.Error("an operation site is not counted")
	}
	if rep.Providers[0].QuantumVulnerable < rep.Providers[len(rep.Providers)-1].QuantumVulnerable {
		t.Error("providers are listed by quantum-vulnerable sites, most first")
	}

	bom := CycloneDXCBOM(rep, "m", "test")
	found := false
	for _, d := range bom.Dependencies {
		if d.Ref == "runtime:go@1.23" {
			found = len(d.Provides) == 2
		}
	}
	if !found {
		t.Errorf("the Go runtime provides RSA and AES: %+v", bom.Dependencies)
	}
	text := FormatCBOMText(rep, "m")
	for _, want := range []string{"Go 1.23 or later: 2 site(s), 1 quantum-vulnerable", "ML-KEM (crypto/mlkem) from 1.24: not in 1.23"} {
		if !strings.Contains(text, want) {
			t.Errorf("text lacks %q:\n%s", want, text)
		}
	}
}

func TestCBOMProvidersNoPackageNoSBOM(t *testing.T) {
	rep := CBOMReport{Sites: []CBOMSite{{Key: "go:crypto/sha256#Sum256", File: "a.go", Decision: "asset", Asset: "x"}}}
	cbomProviders(&rep, t.TempDir(), func() []SBOMComponent {
		t.Error("the SBOM is not read when no site goes through a package")
		return nil
	})
	if len(rep.Providers) != 1 || rep.Providers[0].Version != "" || rep.Providers[0].PostQuantum[0].Status != pqUnknown {
		t.Errorf("Go with no go.mod: version not stated: %+v", rep.Providers)
	}
}

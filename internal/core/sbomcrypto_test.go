package core

import (
	"strings"
	"testing"
)

// The CBOM's package providers mark the SBOM components with the same ref;
// a runtime is counted apart, and a package the SBOM lacks is named.
func TestMarkSBOMCrypto(t *testing.T) {
	rep := SBOMReport{Components: []SBOMComponent{
		{Ref: "pkg:npm/jose@6.2.19", Ecosystem: "npm", Name: "jose", Version: "6.2.19", Evidence: "locked"},
		{Ref: "pkg:npm/left-pad@1.3.0", Ecosystem: "npm", Name: "left-pad", Version: "1.3.0", Evidence: "locked"},
	}}
	cb := CBOMReport{
		Assets: []CBOMAsset{
			{Ref: "a-rsa", Asset: CryptoAsset{Type: "algorithm", Name: "RSA-PKCS1-1.5-SHA-256"}},
			{Ref: "a-ec", Asset: CryptoAsset{Type: "algorithm", Name: "ECDSA-P-256-SHA-256"}},
		},
		Providers: []CBOMProvider{
			{Ref: "runtime:node@24", Kind: "runtime", Name: "Node.js", Version: "24", Sites: 7},
			{Ref: "pkg:npm/jose@6.2.19", Kind: "package", Ecosystem: "npm", Name: "jose", Version: "6.2.19", Sites: 5, QuantumVulnerable: 5,
				Assets: []string{"a-rsa", "a-ec"}, Note: pqNotInTable},
			{Ref: "maven:org.bouncycastle", Kind: "package", Name: "Bouncy Castle", Group: "org.bouncycastle", Sites: 2,
				Note: "not in the SBOM: its version is not known"},
		},
	}
	MarkSBOMCrypto(&rep, cb)
	jose, pad := rep.Components[0].Crypto, rep.Components[1].Crypto
	if jose == nil || jose.Sites != 5 || jose.QuantumVulnerable != 5 || strings.Join(jose.Assets, ",") != "ECDSA-P-256-SHA-256,RSA-PKCS1-1.5-SHA-256" {
		t.Fatalf("jose: %+v", jose)
	}
	if pad != nil {
		t.Errorf("left-pad marked: %+v", pad)
	}
	s := rep.Crypto
	if s == nil || s.Packages != 1 || s.Sites != 5 || s.Quantum != 5 || s.RuntimeSites != 7 || len(s.NotInSBOM) != 1 || s.NotInSBOM[0] != "Bouncy Castle (2 site(s))" {
		t.Fatalf("summary: %+v", s)
	}

	text := FormatSBOMText(rep, "app")
	for _, want := range []string{
		"cryptography: 5 crypto site(s) in the code go through 1 package(s) listed here (marked crypto), 5 quantum-vulnerable; 7 go through a runtime (not an SBOM package); not in this SBOM: Bouncy Castle (2 site(s)) (prism cbom)",
		"crypto: 5 site(s), 5 quantum-vulnerable",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("text lacks %q:\n%s", want, text)
		}
	}
	if strings.Count(text, "crypto: ") != 1 {
		t.Errorf("only jose's line is marked:\n%s", text)
	}

	bom := CycloneDXSBOM(rep, "app", "test")
	props := map[string][]string{}
	for _, c := range bom.Components {
		for _, p := range c.Properties {
			if strings.HasPrefix(p.Name, "prism:crypto:") {
				props[c.Name+" "+p.Name] = append(props[c.Name+" "+p.Name], p.Value)
			}
		}
	}
	if got := props["jose prism:crypto:sites"]; len(got) != 1 || got[0] != "5" {
		t.Errorf("jose sites: %v", props)
	}
	if got := props["jose prism:crypto:asset"]; len(got) != 2 {
		t.Errorf("jose assets: %v", props)
	}
	if len(props["left-pad prism:crypto:sites"]) != 0 {
		t.Errorf("left-pad has crypto properties: %v", props)
	}
	found := false
	for _, p := range bom.Metadata.Properties {
		found = found || (p.Name == "prism:crypto:not-in-sbom" && p.Value == "Bouncy Castle (2 site(s))")
	}
	if !found {
		t.Errorf("metadata lacks the package not in the SBOM: %+v", bom.Metadata.Properties)
	}
}

// Without --crypto the SBOM says nothing about cryptography.
func TestSBOMWithoutCrypto(t *testing.T) {
	rep := SBOMReport{Components: []SBOMComponent{{Ref: "pkg:npm/jose@6.2.19", Ecosystem: "npm", Name: "jose", Version: "6.2.19"}}}
	if text := FormatSBOMText(rep, "app"); strings.Contains(text, "crypto") {
		t.Errorf("text mentions crypto:\n%s", text)
	}
	for _, c := range CycloneDXSBOM(rep, "app", "test").Components {
		for _, p := range c.Properties {
			if strings.HasPrefix(p.Name, "prism:crypto:") {
				t.Errorf("property %s without --crypto", p.Name)
			}
		}
	}
}

// A given SBOM is used, not read again.
func TestCBOMProvidersGivenSBOM(t *testing.T) {
	called := false
	rep := CBOMReport{Sites: []CBOMSite{{Decision: "asset", Key: "npm:jsonwebtoken#sign", File: "a.js", Asset: "a1"}}}
	comps := []SBOMComponent{{Ref: "pkg:npm/jsonwebtoken@9.0.0", Ecosystem: "npm", Name: "jsonwebtoken", Version: "9.0.0", Scopes: []string{"."}}}
	cbomProviders(&rep, t.TempDir(), func() []SBOMComponent { called = true; return comps })
	if !called || len(rep.Providers) != 1 || rep.Providers[0].Ecosystem != "npm" || rep.Providers[0].Ref != comps[0].Ref {
		t.Errorf("providers: %+v", rep.Providers)
	}
}

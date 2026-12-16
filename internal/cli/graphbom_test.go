package cli

import (
	"strings"
	"testing"
	"time"

	"github.com/provasign/prism/v2/internal/core"
	"github.com/provasign/prism/v2/internal/graphui"
	"github.com/provasign/prism/v2/internal/grove"
)

func TestGraphSBOMData(t *testing.T) {
	rep := core.SBOMReport{Components: []core.SBOMComponent{
		{Ecosystem: "maven", Group: "com.google.guava", Name: "guava", Version: "33.0", Evidence: grove.EvidenceLocked, Licenses: []string{"Apache-2.0"}},
		{Ecosystem: "npm", Group: "@types", Name: "node", Version: "20.1", Evidence: grove.EvidenceDeclared},
		{Ecosystem: "go", Name: "example.com/own", Local: true},
	}, NotRead: []grove.SkippedDir{{Dir: "testdata", Reason: "test fixture"}}}
	d := sbomData(rep, nil)
	g := d.Libraries[graphui.LibraryKey("maven", "com.google.guava:guava", "33.0")]
	if g == nil || len(g.Issues) != 0 {
		t.Errorf("guava: %+v", g)
	}
	n := d.Libraries[graphui.LibraryKey("npm", "@types/node", "20.1")]
	if n == nil || len(n.Issues) != 2 {
		t.Errorf("@types/node: %+v", n)
	}
	if o := d.Libraries[graphui.LibraryKey("go", "example.com/own", "")]; o == nil || len(o.Issues) != 0 {
		t.Errorf("a local module has no issues: %+v", o)
	}
	if len(d.NotRead) != 1 || d.NotRead[0] != "testdata: test fixture" {
		t.Errorf("not read: %v", d.NotRead)
	}
}

func TestGraphCryptoData(t *testing.T) {
	rep := core.CBOMReport{
		Assets: []core.CBOMAsset{
			{Ref: "r2", Asset: core.CryptoAsset{Type: "algorithm", Name: "SHA-256"}},
			{Ref: "r1", Asset: core.CryptoAsset{Type: "algorithm", Name: "RSA-1024", Params: "1024"},
				Sites: []core.CBOMSite{{File: "k.go", Line: 3, Fn: "keygen"}}},
		},
		Materials: []core.CBOMMaterial{
			{Kind: "certificate", File: "old.pem", Algorithm: "EC-P-256", NotAfter: "2020-01-01T00:00:00Z"},
			{Kind: "private-key", File: "k.pem", Algorithm: "RSA-1024"},
			{Kind: "certificate", File: "ok.pem", Algorithm: "EC-P-256", NotAfter: "2099-01-01T00:00:00Z"},
		},
	}
	d := cryptoData(rep, nil, time.Date(2026, 12, 9, 0, 0, 0, 0, time.UTC))
	if d.Assets[0].Name != "RSA-1024" || d.Assets[0].Weak == "" || d.Assets[0].Detail != "size 1024" || len(d.Assets[0].Sites) != 1 {
		t.Errorf("assets: %+v", d.Assets)
	}
	if d.Assets[1].Weak != "" {
		t.Errorf("SHA-256 is weak: %+v", d.Assets[1])
	}
	if d.Materials[0].Weak != "expired 2020-01-01" || d.Materials[1].Weak == "" || d.Materials[2].Weak != "" {
		t.Errorf("materials: %+v", d.Materials)
	}

	rep.Providers = []core.CBOMProvider{
		{Ref: "runtime:jdk@17", Kind: "runtime", Name: "JDK", Version: "17", Oldest: true, Sites: 4, QuantumVulnerable: 2,
			PostQuantum: []core.CBOMPostQuantum{{Offers: "ML-KEM", Since: "24", Status: "later", Source: "JEP 496"}}},
		{Ref: "pkg:maven/org.bouncycastle/bcprov-jdk18on@1.80", Kind: "package", Ecosystem: "maven", Group: "org.bouncycastle", Name: "bcprov-jdk18on", Version: "1.80", Sites: 1,
			Assets: []string{"r1", "r2"}},
	}
	d = cryptoData(rep, nil, time.Date(2026, 12, 9, 0, 0, 0, 0, time.UTC))
	if len(d.Providers) != 2 || d.Providers[0].Version != "17 or later" || d.Providers[1].Name != "org.bouncycastle:bcprov-jdk18on" {
		t.Fatalf("providers: %+v", d.Providers)
	}
	if p := d.Providers[1]; p.Library != "pp:maven|org.bouncycastle:bcprov-jdk18on|1.80" || strings.Join(p.Assets, ",") != "RSA-1024,SHA-256" {
		t.Errorf("package provider's library and assets: %+v", p)
	}
	if d.Providers[0].Library != "" {
		t.Errorf("a runtime has a library node: %+v", d.Providers[0])
	}
	if got := d.Providers[0].PostQuantum; len(got) != 1 || !strings.Contains(got[0], "not in 17, the oldest version the build allows") {
		t.Errorf("JDK post-quantum line: %v", got)
	}
}

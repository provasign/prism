package core

import (
	"fmt"
	"sort"
	"strconv"
	"strings"
)

// The SBOM side of the CBOM's providers (cbomproviders.go): each package
// the repository's own code calls for cryptography is marked in the SBOM,
// with how many crypto sites go through it, which assets, and what its
// version offers for post-quantum cryptography.

// SBOMCrypto is what the CBOM says about one SBOM package.
type SBOMCrypto struct {
	// Sites: the crypto sites in the repository's code that go through
	// the package; QuantumVulnerable: those of a quantum-vulnerable asset.
	Sites             int `json:"sites"`
	QuantumVulnerable int `json:"quantumVulnerable"`
	// Assets: the algorithms, protocols and key material named there.
	Assets      []string          `json:"assets,omitempty"`
	PostQuantum []CBOMPostQuantum `json:"postQuantum,omitempty"`
	Note        string            `json:"note,omitempty"`
	// Text: PostQuantum as sentences.
	Text []string `json:"postQuantumText,omitempty"`
}

// SBOMCryptoSummary says the SBOM was matched against the CBOM, and which
// packages the code calls for cryptography are not in the SBOM.
type SBOMCryptoSummary struct {
	Complete        bool     `json:"complete"`
	Incomplete      string   `json:"incomplete,omitempty"`
	NotCounted      string   `json:"notCounted,omitempty"`
	Unclassified    []string `json:"unclassified,omitempty"`
	QuantumNotRead  string   `json:"quantumNotRead,omitempty"`
	NoTests         bool     `json:"noTests,omitempty"`
	Locations       int      `json:"locations"` // distinct file, line, column triples
	UnmatchedSites  int      `json:"unmatchedSites"`
	UnresolvedSites int      `json:"unresolvedSites"`
	Packages        int      `json:"packages"`
	Sites           int      `json:"sites"`
	Quantum         int      `json:"quantumVulnerable"`
	NotInSBOM       []string `json:"notInSBOM,omitempty"`
	// RuntimeSites: the crypto sites that go through a runtime (Go, the
	// JDK, Node.js, Python's OpenSSL), which is not an SBOM package.
	RuntimeSites int `json:"runtimeSites"`
}

// MarkSBOMCrypto marks each SBOM component the CBOM ties crypto sites to.
// A provider is matched to a component by its ref, which cbomProviders
// takes from the SBOM; runtimes are not SBOM components and are skipped.
func MarkSBOMCrypto(rep *SBOMReport, cb CBOMReport) {
	names := map[string]string{}
	unresolved := map[string]bool{}
	for _, a := range cb.Assets {
		names[a.Ref] = a.Asset.Name
		unresolved[a.Ref] = a.Asset.Unresolved
	}
	idx := map[string]int{}
	for i, c := range rep.Components {
		idx[c.Ref] = i
		rep.Components[i].Crypto = nil
	}
	sum := &SBOMCryptoSummary{Complete: cb.Complete, Incomplete: cb.Incomplete, NotCounted: cb.NotCounted, Unclassified: cb.Unclassified, QuantumNotRead: cb.QuantumNotRead, NoTests: cb.NoTests}
	places := map[cbomPos]bool{}
	for _, site := range cb.Sites {
		if site.Decision != "asset" {
			continue
		}
		places[cbomPos{site.File, site.Line, site.Col}] = true
		if site.Provider == "" {
			sum.UnmatchedSites++
		}
		if unresolved[site.Asset] {
			sum.UnresolvedSites++
		}
	}
	sum.Locations = len(places)
	for _, p := range cb.Providers {
		if p.Kind != "package" {
			sum.RuntimeSites += p.Sites
			continue
		}
		i, ok := idx[p.Ref]
		if !ok {
			sum.UnmatchedSites += p.Sites
			name := p.Name
			if p.Group != "" && p.Name != "Bouncy Castle" {
				name = p.Group + ":" + p.Name
			}
			sum.NotInSBOM = append(sum.NotInSBOM, fmt.Sprintf("%s (%d site(s))", name, p.Sites))
			continue
		}
		x := &SBOMCrypto{Sites: p.Sites, QuantumVulnerable: p.QuantumVulnerable, PostQuantum: p.PostQuantum, Note: p.Note}
		for _, r := range p.Assets {
			if n := names[r]; n != "" && !containsFold(x.Assets, n) {
				x.Assets = append(x.Assets, n)
			}
		}
		sort.Strings(x.Assets)
		for _, q := range p.PostQuantum {
			x.Text = append(x.Text, pqText(q, p))
		}
		rep.Components[i].Crypto = x
		sum.Packages++
		sum.Sites += p.Sites
		sum.Quantum += p.QuantumVulnerable
	}
	rep.Crypto = sum
}

func containsFold(list []string, s string) bool {
	for _, x := range list {
		if strings.EqualFold(x, s) {
			return true
		}
	}
	return false
}

// sbomCryptoText is the SBOM text's summary line, empty when the CBOM was
// not read.
func sbomCryptoText(rep SBOMReport) string {
	s := rep.Crypto
	if s == nil {
		return ""
	}
	var line string
	if s.Packages == 0 {
		line = "cryptography: no matching package identified in the analyzed sites"
	} else {
		line = fmt.Sprintf("cryptography: %d crypto site(s) in the code go through %d package(s) listed here (marked crypto), %d quantum-vulnerable", s.Sites, s.Packages, s.Quantum)
	}
	if s.RuntimeSites > 0 {
		line += fmt.Sprintf("; %d go through a runtime (not an SBOM package)", s.RuntimeSites)
	}
	if len(s.NotInSBOM) > 0 {
		line += "; not in this SBOM: " + strings.Join(s.NotInSBOM, ", ")
	}
	line += " (prism cbom)\n"
	line += fmt.Sprintf("  %d distinct locations, %d unmatched asset occurrences, %d unresolved. Site totals count asset occurrences.\n", s.Locations, s.UnmatchedSites, s.UnresolvedSites)
	if !s.Complete {
		line += "  partial crypto coverage " + s.Incomplete + "\n"
	}
	if s.NoTests {
		line += "  test and example sites excluded\n"
	}
	if s.NotCounted != "" {
		line += "  " + s.NotCounted + "\n"
	}
	if len(s.Unclassified) > 0 {
		line += "  unclassified " + strings.Join(s.Unclassified, ", ") + "\n"
	}
	if s.QuantumNotRead != "" {
		line += "  " + s.QuantumNotRead + "\n"
	}
	return line
}

func (s *SBOMCryptoSummary) properties() []CDXProperty {
	var props []CDXProperty
	add := func(key string, v any) {
		if text := fmt.Sprint(v); text != "" {
			props = append(props, CDXProperty{Name: "prism:crypto:" + key, Value: text})
		}
	}
	add("complete", s.Complete)
	add("incomplete", s.Incomplete)
	add("not-counted", s.NotCounted)
	add("no-tests", s.NoTests)
	add("unclassified", strings.Join(s.Unclassified, " "))
	add("quantum-not-read", s.QuantumNotRead)
	add("locations", s.Locations)
	add("package-sites", s.Sites)
	add("runtime-sites", s.RuntimeSites)
	add("unmatched-sites", s.UnmatchedSites)
	add("unresolved-sites", s.UnresolvedSites)
	for _, name := range s.NotInSBOM {
		add("not-in-sbom", name)
	}
	return props
}

// sbomCryptoFlag is a package line's crypto mark in the SBOM text.
func sbomCryptoFlag(c SBOMComponent) string {
	if c.Crypto == nil {
		return ""
	}
	f := "  crypto: " + strconv.Itoa(c.Crypto.Sites) + " site(s)"
	if c.Crypto.QuantumVulnerable > 0 {
		f += ", " + strconv.Itoa(c.Crypto.QuantumVulnerable) + " quantum-vulnerable"
	}
	return f
}

// cdxSBOMCryptoProps are a marked package's CycloneDX properties.
func cdxSBOMCryptoProps(c SBOMComponent) []CDXProperty {
	x := c.Crypto
	if x == nil {
		return nil
	}
	out := []CDXProperty{
		{Name: "prism:crypto:sites", Value: strconv.Itoa(x.Sites)},
		{Name: "prism:crypto:quantum-vulnerable-sites", Value: strconv.Itoa(x.QuantumVulnerable)},
	}
	for _, a := range x.Assets {
		out = append(out, CDXProperty{Name: "prism:crypto:asset", Value: a})
	}
	for _, t := range x.Text {
		out = append(out, CDXProperty{Name: "prism:crypto:post-quantum", Value: t})
	}
	if x.Note != "" {
		out = append(out, CDXProperty{Name: "prism:crypto:note", Value: x.Note})
	}
	return out
}

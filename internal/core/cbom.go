package core

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"

	"github.com/provasign/prism/v2/internal/grove"
)

// A cryptography bill of materials: every cryptographic asset the
// repository's own code names, with each place it names it. The sites are
// grove's records of references into the cryptography APIs (cryptoScope),
// classified by cryptocatalog.go.

// CBOMOptions narrows the CBOM.
type CBOMOptions struct {
	// NoTests leaves out sites in test files.
	NoTests bool
}

// CBOMSite is one reference into a cryptography API and what the catalog
// decided about it.
type CBOMSite struct {
	Key  string   `json:"key"`
	File string   `json:"file"`
	Line int      `json:"line"`
	Col  int      `json:"col,omitempty"`
	From string   `json:"from,omitempty"`
	Args []string `json:"args,omitempty"`
	Test bool     `json:"test,omitempty"`
	// Decision: asset, operation, not-asset or unclassified.
	Decision string `json:"decision"`
	// Asset: the asset's bom-ref (Decision asset).
	Asset string `json:"asset,omitempty"`
	// Fn: the cryptoFunction the site performs, if the catalog knows it.
	Fn string `json:"fn,omitempty"`
	// Why: for operation and not-asset, the catalog's reason.
	Why string `json:"why,omitempty"`

	asset CryptoAsset
}

// CBOMAsset is one asset and the sites that name it.
type CBOMAsset struct {
	Ref       string      `json:"ref"`
	Asset     CryptoAsset `json:"asset"`
	Functions []string    `json:"functions,omitempty"`
	Sites     []CBOMSite  `json:"sites"`
}

// CBOMReport is the classified inventory a CBOM is written from.
type CBOMReport struct {
	Assets []CBOMAsset `json:"assets"`
	// Sites: every reference in the cryptography scope, each with its
	// decision, in file order.
	Sites        []CBOMSite     `json:"sites"`
	Operations   int            `json:"operations"`
	NotAssets    int            `json:"notAssets"`
	Unclassified []string       `json:"unclassified,omitempty"` // keys
	Coverage     []DepsCoverage `json:"coverage"`
	// Complete: every source language present is one whose cryptography
	// references are recorded in full (Go, Java, JavaScript/TypeScript),
	// and its compiler pass completed.
	Complete   bool   `json:"complete"`
	Incomplete string `json:"incomplete,omitempty"`
}

// cbomLanguages are the languages whose cryptography references grove
// records in full: measured against compiler oracles (grove-eval crypto).
var cbomLanguages = map[string]bool{"go": true, "java": true, "typescript": true, "javascript": true}

// CBOM classifies every reference the index records into a cryptography
// API.
// StaleIndexError: the index was written by a different resolver version
// than this build's; `prism index` rewrites it.
type StaleIndexError struct{ Have, Want string }

func (e *StaleIndexError) Error() string {
	have := e.Have
	if have == "" {
		have = "an unrecorded version"
	}
	return "the index was written by resolver " + have + ", not this build's " + e.Want +
		"; its records may lack sites this build finds. Run `prism index` to rewrite it"
}

func CBOM(ctx context.Context, root string, opts CBOMOptions) (CBOMReport, error) {
	rep := CBOMReport{Assets: []CBOMAsset{}, Sites: []CBOMSite{}}
	// The sites are the index's records: an index another resolver version
	// wrote may lack records this one makes (an older engine recorded
	// fewer cryptography sites), and a CBOM from it would miss them
	// without saying so.
	state, err := grove.ReadIndexState(ctx, root)
	if err != nil {
		return rep, err
	}
	if state.Resolver != grove.ResolverVersion {
		return rep, &StaleIndexError{Have: state.Resolver, Want: grove.ResolverVersion}
	}
	caps, err := grove.ReadCapabilityRefs(ctx, root)
	if err != nil {
		return rep, err
	}
	ext, imports, err := grove.ReadAllExternalRefs(ctx, root)
	if err != nil {
		return rep, err
	}
	rep.Coverage, _ = depsCoverageOf(ctx, root, imports)
	rep.Complete, rep.Incomplete = cbomComplete(rep.Coverage)

	type assetEntry struct {
		asset CBOMAsset
		fns   map[string]bool
	}
	assets := map[CryptoAsset]*assetEntry{}
	unclassified := map[string]bool{}
	for _, r := range append(caps, ext...) {
		if !cryptoScope(r.Key) {
			continue
		}
		test := isTestFilePath(r.File)
		if test && opts.NoTests {
			continue
		}
		s := CBOMSite{Key: r.Key, File: r.File, Line: r.Line, Col: r.Col, From: r.From, Args: r.Args, Test: test}
		rule, ok := classifyCrypto(r.Key)
		switch {
		case !ok:
			s.Decision = "unclassified"
			unclassified[r.Key] = true
		case rule.Kind == cryptoOperation:
			s.Decision, s.Why = "operation", rule.Why
			rep.Operations++
		case rule.Kind == cryptoNotAsset:
			s.Decision, s.Why = "not-asset", rule.Why
			rep.NotAssets++
		default:
			a := rule.Asset
			if rule.Kind == cryptoByArg && rule.Arg < len(r.Args) && r.Args[rule.Arg] != "" {
				if parsed, ok := rule.Parse(r.Args[rule.Arg]); ok {
					a = parsed
				} else {
					// A constant the catalog does not know: named as
					// written, of the family's primitive.
					a.Name, a.Unresolved = r.Args[rule.Arg], false
				}
			}
			s.Decision, s.Fn, s.asset = "asset", rule.Fn, a
			e := assets[a]
			if e == nil {
				e = &assetEntry{asset: CBOMAsset{Asset: a}, fns: map[string]bool{}}
				assets[a] = e
			}
			if rule.Fn != "" {
				e.fns[rule.Fn] = true
			}
			e.asset.Sites = append(e.asset.Sites, s)
		}
		rep.Sites = append(rep.Sites, s)
	}
	for _, e := range assets {
		for fn := range e.fns {
			e.asset.Functions = append(e.asset.Functions, fn)
		}
		sort.Strings(e.asset.Functions)
		sortCBOMSites(e.asset.Sites)
		rep.Assets = append(rep.Assets, e.asset)
	}
	sort.Slice(rep.Assets, func(i, j int) bool { return cryptoAssetLess(rep.Assets[i].Asset, rep.Assets[j].Asset) })
	cbomAssignRefs(rep.Assets)
	ref := map[CryptoAsset]string{}
	for i := range rep.Assets {
		ref[rep.Assets[i].Asset] = rep.Assets[i].Ref
		for j := range rep.Assets[i].Sites {
			rep.Assets[i].Sites[j].Asset = rep.Assets[i].Ref
		}
	}
	sortCBOMSites(rep.Sites)
	for i := range rep.Sites {
		if rep.Sites[i].Decision == "asset" {
			rep.Sites[i].Asset = ref[rep.Sites[i].asset]
		}
	}
	for k := range unclassified {
		rep.Unclassified = append(rep.Unclassified, k)
	}
	sort.Strings(rep.Unclassified)
	return rep, nil
}

func cbomComplete(cov []DepsCoverage) (bool, string) {
	var gaps []string
	for _, c := range cov {
		if c.Files == 0 {
			continue
		}
		switch {
		case !cbomLanguages[c.Language]:
			gaps = append(gaps, c.Language+" (cryptography references not read)")
		case c.State != "complete":
			gaps = append(gaps, c.Language+" ("+c.State+")")
		}
	}
	if len(gaps) == 0 {
		return true, ""
	}
	return false, strings.Join(gaps, ", ")
}

func sortCBOMSites(sites []CBOMSite) {
	sort.SliceStable(sites, func(i, j int) bool {
		a, b := sites[i], sites[j]
		if a.File != b.File {
			return a.File < b.File
		}
		if a.Line != b.Line {
			return a.Line < b.Line
		}
		if a.Col != b.Col {
			return a.Col < b.Col
		}
		return a.Key < b.Key
	})
}

func cryptoAssetLess(a, b CryptoAsset) bool {
	ka, _ := json.Marshal(a)
	kb, _ := json.Marshal(b)
	if a.Type != b.Type {
		return a.Type < b.Type
	}
	if a.Name != b.Name {
		return a.Name < b.Name
	}
	return string(ka) < string(kb)
}

// cbomAssignRefs gives each asset a bom-ref from its type and name; two
// assets of one name (AES-CBC padded two ways) are told apart by their
// order, which is stable.
func cbomAssignRefs(assets []CBOMAsset) {
	seen := map[string]int{}
	for i := range assets {
		a := assets[i].Asset
		ref := "crypto/" + a.Type + "/" + a.Name
		seen[ref]++
		if n := seen[ref]; n > 1 {
			ref += fmt.Sprintf("#%d", n)
		}
		assets[i].Ref = ref
	}
}

// cryptoSymbol writes a key as its API's name: "javax.crypto.Cipher.getInstance",
// "crypto/sha256.New", "node:crypto.createHash".
func cryptoSymbol(key string) string {
	_, rest, _ := strings.Cut(key, ":")
	return strings.Replace(rest, "#", ".", 1)
}

// CycloneDXCBOM writes the report as a CycloneDX 1.6 CBOM: a
// cryptographic-asset component per asset, each site an occurrence.
func CycloneDXCBOM(rep CBOMReport, name, toolVersion string) CDXBOM {
	bom := newCDXBOM(name, toolVersion)
	var refs []string
	for _, a := range rep.Assets {
		c := CDXComponent{Type: "cryptographic-asset", BOMRef: a.Ref, Name: a.Asset.Name,
			CryptoProperties: cdxCryptoProperties(a), Evidence: &CDXEvidence{}}
		for _, s := range a.Sites {
			ctx := s.From
			if cdxAnyArg(s.Args) {
				js, _ := json.Marshal(s.Args)
				ctx = strings.TrimSpace(ctx + " arguments: " + string(js))
			}
			c.Evidence.Occurrences = append(c.Evidence.Occurrences, CDXOccurrence{Location: s.File, Line: s.Line,
				Offset: s.Col, Symbol: cryptoSymbol(s.Key), AdditionalContext: ctx})
		}
		if a.Asset.Unresolved {
			c.Properties = append(c.Properties, CDXProperty{Name: "prism:algorithm", Value: "not determined at these sites"})
		}
		bom.Components = append(bom.Components, c)
		refs = append(refs, a.Ref)
	}
	bom.Dependencies = append(bom.Dependencies, CDXDependency{Ref: cdxRootRef, DependsOn: refs})
	for _, r := range refs {
		bom.Dependencies = append(bom.Dependencies, CDXDependency{Ref: r})
	}
	// The repository's own references are all here; cryptography inside
	// its dependencies is not read.
	agg := "incomplete_first_party_only"
	if !rep.Complete {
		agg = "incomplete"
	}
	bom.Compositions = []CDXComposition{{Aggregate: agg, Dependencies: []string{cdxRootRef}}}
	props := []CDXProperty{
		{Name: "prism:cbom:scope", Value: "the repository's own references to Go's crypto packages and golang.org/x/crypto; " +
			"the JDK's java.security, javax.crypto and javax.net.ssl; Node's crypto and tls modules and WebCrypto"},
		{Name: "prism:cbom:operation-sites", Value: fmt.Sprint(rep.Operations)},
		{Name: "prism:cbom:not-asset-sites", Value: fmt.Sprint(rep.NotAssets)},
	}
	if len(rep.Unclassified) > 0 {
		props = append(props, CDXProperty{Name: "prism:cbom:unclassified-keys", Value: strings.Join(rep.Unclassified, " ")})
	}
	if rep.Incomplete != "" {
		props = append(props, CDXProperty{Name: "prism:cbom:incomplete", Value: rep.Incomplete})
	}
	bom.Metadata.Properties = props
	return bom
}

func cdxAnyArg(args []string) bool {
	for _, a := range args {
		if a != "" {
			return true
		}
	}
	return false
}

func cdxCryptoProperties(a CBOMAsset) *CDXCryptoProperties {
	x := a.Asset
	p := &CDXCryptoProperties{AssetType: x.Type}
	switch x.Type {
	case "algorithm":
		prim := x.Primitive
		if prim == "" {
			prim = "unknown"
		}
		p.AlgorithmProperties = &CDXAlgorithmProperties{Primitive: prim, ParameterSetIdentifier: x.Params,
			Curve: x.Curve, Mode: x.Mode, Padding: x.Padding, CryptoFunctions: a.Functions}
	case "certificate":
		p.CertificateProperties = &CDXCertificateProps{CertificateFormat: "X.509"}
	case "related-crypto-material":
		p.RelatedCryptoMaterialProperties = &CDXMaterialProps{Type: x.Material}
	case "protocol":
		p.ProtocolProperties = &CDXProtocolProps{Type: x.Protocol, Version: x.Version}
	}
	return p
}

// FormatCBOMText summarizes a CBOM report for a reader.
func FormatCBOMText(rep CBOMReport, name string) string {
	var b strings.Builder
	n := 0
	for _, a := range rep.Assets {
		n += len(a.Sites)
	}
	fmt.Fprintf(&b, "%s: %d cryptographic asset(s) named at %d site(s); %d operation site(s), %d not an asset",
		name, len(rep.Assets), n, rep.Operations, rep.NotAssets)
	if len(rep.Unclassified) > 0 {
		fmt.Fprintf(&b, ", %d key(s) unclassified", len(rep.Unclassified))
	}
	b.WriteString("\n")
	if rep.Incomplete != "" {
		fmt.Fprintf(&b, "not covered: %s\n", rep.Incomplete)
	}
	for _, a := range rep.Assets {
		kind := a.Asset.Primitive
		if kind == "" {
			kind = a.Asset.Material
		}
		if kind == "" {
			kind = a.Asset.Type
		}
		fmt.Fprintf(&b, "  %-36s %-16s %d site(s)\n", a.Asset.Name, kind, len(a.Sites))
	}
	for _, k := range rep.Unclassified {
		fmt.Fprintf(&b, "  unclassified: %s\n", k)
	}
	return b.String()
}

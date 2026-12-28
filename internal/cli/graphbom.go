package cli

import (
	"context"
	"encoding/json"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/provasign/prism/v2/internal/core"
	"github.com/provasign/prism/v2/internal/graphui"
	"github.com/provasign/prism/v2/internal/grove"
	"github.com/provasign/prism/v2/internal/version"
)

// The explorer's SBOM, CBOM and library sites: the reports `prism sbom`,
// `prism cbom` and `prism deps <package> --sites` compute, offline.

func sbomOf(root string) graphui.SBOMFunc {
	return func(ctx context.Context, ask graphui.SBOMAsk) (*graphui.SBOMData, error) {
		// Nothing runs and nothing leaves the machine unless the person
		// viewing asked for it in the page.
		rep, err := core.SBOM(ctx, root, core.SBOMOptions{Resolve: ask.Resolve, Vulnerabilities: ask.Vulnerabilities})
		if err != nil {
			return nil, err
		}
		rep.Source = core.ReadBOMSource(ctx, root, true)
		doc, err := cdxJSON(core.CycloneDXSBOM(rep, filepath.Base(root), version.Version))
		if err != nil {
			return nil, err
		}
		d := sbomData(rep, doc)
		d.Asked = ask
		return d, nil
	}
}

func sbomData(rep core.SBOMReport, doc []byte) *graphui.SBOMData {
	d := &graphui.SBOMData{Complete: rep.Complete, Incomplete: rep.Incomplete, GraphIncomplete: rep.GraphIncomplete, NotCounted: rep.NotCounted,
		Components: len(rep.Components), Libraries: map[string]*graphui.LibraryInfo{}, CycloneDX: doc}
	for _, nr := range rep.NotRead {
		d.NotRead = append(d.NotRead, notReadText(nr))
	}
	d.Resolved, d.ResolveFailed = rep.Resolved, rep.ResolveFailed
	vulns := map[string][]graphui.VulnInfo{} // component ref -> its vulnerabilities
	label := map[string]string{}
	for _, c := range rep.Components {
		label[c.Ref] = graphName(c) + "@" + c.Version
	}
	for _, v := range rep.Vulnerabilities {
		for _, a := range v.Affects {
			info := graphui.VulnInfo{ID: v.ID, Aliases: v.Aliases, Severity: v.Severity, Summary: v.Summary, Fixed: a.Fixed}
			vulns[a.Ref] = append(vulns[a.Ref], info)
			info.Library = label[a.Ref]
			d.Vulnerabilities = append(d.Vulnerabilities, info)
		}
	}
	if l := rep.VulnerabilityLookup; l != nil {
		d.VulnLookup = core.VulnLookupText(l)
	}
	for _, c := range rep.Components {
		li := &graphui.LibraryInfo{PURL: c.PURL, Evidence: c.Evidence, Direct: c.Direct, Dev: c.Dev, Local: c.Local,
			Licenses: c.Licenses, Scopes: c.Scopes, Sources: c.Sources, Notes: c.Notes, Vulnerabilities: vulns[c.Ref]}
		if !c.Local && (c.Evidence == grove.EvidenceDeclared || c.Evidence == grove.EvidenceUnknown) && c.Ecosystem != "maven" {
			d.Unpinned++
		}
		if !c.Local {
			if len(li.Vulnerabilities) > 0 {
				li.Issues = append(li.Issues, graphui.IssueVulnerable)
			}
			if len(c.Licenses) == 0 {
				li.Issues = append(li.Issues, graphui.IssueNoLicense)
			}
			if c.Evidence != grove.EvidenceLocked {
				li.Issues = append(li.Issues, graphui.IssueUnlocked)
			}
		}
		d.Libraries[graphui.LibraryKey(c.Ecosystem, graphName(c), c.Version)] = li
		for _, r := range c.Replaces { // the graph draws a module by the path the code imports
			if k := graphui.LibraryKey(c.Ecosystem, r, c.Version); d.Libraries[k] == nil {
				d.Libraries[k] = li
			}
		}
	}
	return d
}

// graphName is the name the dependency graph gives a component.
func graphName(c core.SBOMComponent) string {
	switch {
	case c.Group == "":
		return c.Name
	case strings.HasPrefix(c.Group, "@"):
		return c.Group + "/" + c.Name
	}
	return c.Group + ":" + c.Name
}

func notReadText(d grove.SkippedDir) string {
	if d.Reason == "" {
		return d.Dir
	}
	return d.Dir + ": " + d.Reason
}

func cbomOf(root string, client *grove.Client) graphui.CBOMFunc {
	return func(ctx context.Context) (*graphui.CryptoData, error) {
		rep, err := core.CBOM(ctx, root, core.CBOMOptions{})
		if err != nil {
			return nil, err
		}
		cbomCallers(ctx, client, &rep)
		rep.Source = core.ReadBOMSource(ctx, root, true)
		doc, err := cdxJSON(core.CycloneDXCBOM(rep, filepath.Base(root), version.Version))
		if err != nil {
			return nil, err
		}
		return cryptoData(rep, doc, time.Now()), nil
	}
}

func cryptoData(rep core.CBOMReport, doc []byte, now time.Time) *graphui.CryptoData {
	d := &graphui.CryptoData{Complete: rep.Complete, Incomplete: rep.Incomplete, NotCounted: rep.NotCounted, Operations: rep.Operations,
		NotAssets: rep.NotAssets, Assets: []graphui.CryptoAssetInfo{}, CycloneDX: doc, QuantumNotRead: rep.QuantumNotRead,
		CallerCaveat: rep.CallerCaveat}
	assetName := map[string]string{}
	for _, a := range rep.Assets {
		assetName[a.Ref] = a.Asset.Name
	}
	for _, p := range rep.Providers {
		name, ver := p.Name, p.Version
		if p.Kind == "package" && p.Group != "" && p.Name != "Bouncy Castle" {
			name = p.Group + ":" + p.Name
		}
		if ver != "" && p.Oldest {
			ver += " or later"
		}
		cp := graphui.CryptoProvider{Name: name, Kind: p.Kind, Version: ver, VersionFrom: p.VersionFrom, Sites: p.Sites,
			QuantumVulnerable: p.QuantumVulnerable, Note: p.Note}
		for _, q := range p.PostQuantum {
			cp.PostQuantum = append(cp.PostQuantum, core.CBOMPostQuantumText(q, p))
		}
		if p.Kind == "package" && p.Ecosystem != "" {
			cp.Library = "pp:" + graphui.LibraryKey(p.Ecosystem, graphName(core.SBOMComponent{Group: p.Group, Name: p.Name}), p.Version)
		}
		for _, r := range p.Assets {
			if n := assetName[r]; n != "" && !slices.Contains(cp.Assets, n) {
				cp.Assets = append(cp.Assets, n)
			}
		}
		sort.Strings(cp.Assets)
		d.Providers = append(d.Providers, cp)
	}
	for _, a := range rep.Assets {
		x := a.Asset
		var detail []string
		for _, kv := range [][2]string{{"mode", x.Mode}, {"padding", x.Padding}, {"curve", x.Curve}, {"size", x.Params},
			{"material", x.Material}, {"protocol", x.Protocol}, {"version", x.Version}, {"algorithms", core.TLSSuiteAlgorithms(x)}} {
			if kv[1] != "" {
				detail = append(detail, kv[0]+" "+kv[1])
			}
		}
		info := graphui.CryptoAssetInfo{Ref: a.Ref, Type: x.Type, Name: x.Name, Primitive: x.Primitive,
			Detail: strings.Join(detail, " · "), Weak: core.CryptoWeakness(x), Unresolved: x.Unresolved, Sites: []graphui.CryptoSite{}}
		if q, ok := core.CryptoQuantumOf(x); ok {
			info.QuantumClass, info.Quantum, info.QuantumRole = q.Class, q.Label(), q.Role
		}
		for _, s := range a.Sites {
			info.Sites = append(info.Sites, graphui.CryptoSite{File: s.File, Line: s.Line, From: s.From, Fn: s.Fn, Via: s.Via, Test: s.Test,
				Uncalled: s.Uncalled})
		}
		d.Assets = append(d.Assets, info)
	}
	sort.SliceStable(d.Assets, func(i, j int) bool {
		a, b := d.Assets[i], d.Assets[j]
		if a.Type != b.Type {
			return a.Type < b.Type
		}
		return a.Name < b.Name
	})
	for _, m := range rep.Materials {
		x := graphui.CryptoMaterial{Kind: m.Kind, Name: m.Name, File: m.File, Line: m.Line, Format: m.Format,
			Algorithm: m.Algorithm, Subject: m.Subject, NotAfter: m.NotAfter, Encrypted: m.Encrypted, Unread: m.Unread, Test: m.Test}
		if m.Algorithm != "" {
			x.Weak = core.CryptoWeakness(core.CryptoAsset{Name: m.Algorithm})
		}
		if q, ok := core.CryptoQuantumOfKey(m.Algorithm); ok {
			x.QuantumClass, x.Quantum = q.Class, q.Label()
		}
		if x.Weak == "" && m.SignatureAlgorithm != "" {
			x.Weak = core.CryptoWeakness(core.CryptoAsset{Name: m.SignatureAlgorithm})
		}
		if x.Weak == "" && m.NotAfter != "" {
			if t, err := time.Parse(time.RFC3339, m.NotAfter); err == nil && t.Before(now) {
				x.Weak = "expired " + t.Format("2006-01-02")
			}
		}
		d.Materials = append(d.Materials, x)
	}
	for _, s := range rep.Settings {
		d.Settings = append(d.Settings, graphui.CryptoSetting{File: s.File, Line: s.Line, Kind: s.Kind, Key: s.Key, Value: s.Value, Test: s.Test})
	}
	return d
}

func cdxJSON(v core.CDXBOM) ([]byte, error) {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return nil, err
	}
	return append(b, '\n'), nil
}

// librarySitesOf answers where the code references one library, as
// `prism deps <name> --sites` does, kept to that library's version.
func librarySitesOf(root string) graphui.LibrarySitesFunc {
	return func(ctx context.Context, eco, name, ver string) ([]graphui.LibrarySite, string, error) {
		rep, err := core.Deps(ctx, root, core.DepsOptions{Package: name, Sites: true})
		if err != nil {
			return nil, "", err
		}
		exact := strings.TrimSpace(name + " " + ver)
		var out []graphui.LibrarySite
		for _, s := range rep.Sites {
			if s.Ecosystem != eco || s.Dependency != exact {
				continue
			}
			out = append(out, graphui.LibrarySite{File: s.File, Line: s.Line, From: s.From, Key: s.Key, Test: s.Test})
		}
		return out, depsSitesNote(rep, len(out)), nil
	}
}

// depsSitesNote says what limits the list: the languages whose sites are
// not recorded in full.
func depsSitesNote(rep core.DepsReport, n int) string {
	var gaps []string
	for _, c := range rep.Coverage {
		if c.State == "complete" || c.Files == 0 {
			continue
		}
		g := c.Language + ": " + c.State
		if c.Detail != "" {
			g += " (" + c.Detail + ")"
		}
		gaps = append(gaps, g)
	}
	note := strings.Join(gaps, "; ")
	if rep.Missing != "" {
		note = strings.TrimPrefix(note+"; "+rep.Missing, "; ")
	}
	if n == 0 && note == "" {
		note = "no indexed reference was attributed to this package and version"
	}
	return note
}

// cbomCallers marks the CBOM's sites in functions the call graph finds no
// caller for. Without a graph (an engine error), the sites stay unmarked
// and the report does not say they were checked.
func cbomCallers(ctx context.Context, client *grove.Client, rep *core.CBOMReport) {
	if client == nil {
		return
	}
	r, err := client.DeadCode(ctx, nil)
	if err != nil {
		return
	}
	var fns []core.CBOMUncalled
	for _, s := range r.Dead {
		fns = append(fns, core.CBOMUncalled{File: s.FilePath, Start: s.Span.Start, End: s.Span.End})
	}
	for _, s := range r.ExportedUnreferenced {
		fns = append(fns, core.CBOMUncalled{File: s.FilePath, Start: s.Span.Start, End: s.Span.End, Exported: true})
	}
	core.CBOMMarkUncalled(rep, fns)
}

package core

import (
	"context"
	"encoding/json"
	"fmt"
	"go/build/constraint"
	"go/parser"
	"go/token"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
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
	// SBOM: the SBOM's components, when the caller has them (prism sbom
	// --crypto); nil reads them when a site goes through a package.
	SBOM []SBOMComponent
}

// CBOMSite is one reference into a cryptography API and what the catalog
// decided about it.
type CBOMSite struct {
	Key  string `json:"key"`
	File string `json:"file"`
	Line int    `json:"line"`
	Col  int    `json:"col,omitempty"`
	From string `json:"from,omitempty"`
	// Args: the constant argument that named the algorithm, in its place;
	// the others are left empty (cbomShownArgs).
	Args []string `json:"args,omitempty"`
	Test bool     `json:"test,omitempty"`
	// Decision: asset, operation, not-asset, unclassified, or forwarded:
	// the call's algorithm is its function's parameter, and every caller
	// in the repository is listed with the algorithm it passes.
	Decision string `json:"decision"`
	// Asset: the asset's bom-ref (Decision asset).
	Asset string `json:"asset,omitempty"`
	// Fn: the cryptoFunction the site performs, if the catalog knows it.
	Fn string `json:"fn,omitempty"`
	// Why: for operation, not-asset and forwarded, the reason.
	Why string `json:"why,omitempty"`
	// Via: for an asset named at a caller, the call the value reaches
	// ("file:line"): the site's key is that call's API.
	Via string `json:"via,omitempty"`
	// Uncalled: the site is in a function the call graph finds no caller
	// for in the repository (CBOMMarkUncalled); empty otherwise.
	Uncalled string `json:"uncalled,omitempty"`
	// Provider: the Ref of the runtime or package the site's cryptography
	// goes through (cbomproviders.go), for an asset site.
	Provider string `json:"provider,omitempty"`

	asset CryptoAsset
}

// CBOMAsset is one asset and the sites that name it.
type CBOMAsset struct {
	Ref       string      `json:"ref"`
	Asset     CryptoAsset `json:"asset"`
	Functions []string    `json:"functions,omitempty"`
	Sites     []CBOMSite  `json:"sites"`
	// Quantum: what is known about the algorithm and quantum computers
	// (cryptoquantum.go); nil for an asset they do not class.
	Quantum *CryptoQuantum `json:"quantum,omitempty"`
}

// CBOMReport is the classified inventory a CBOM is written from.
type CBOMReport struct {
	Source   *BOMSource     `json:"source,omitempty"`
	NoTests  bool           `json:"noTests,omitempty"`
	FileGaps map[string]int `json:"fileGaps,omitempty"`
	Assets   []CBOMAsset    `json:"assets"`
	// Sites: every reference in the cryptography scope, each with its
	// decision, in file order.
	Sites        []CBOMSite `json:"sites"`
	Operations   int        `json:"operations"`
	NotAssets    int        `json:"notAssets"`
	Forwarded    int        `json:"forwarded,omitempty"`
	Unclassified []string   `json:"unclassified,omitempty"` // keys
	// Materials: the keys, certificates and keystores the repository
	// holds as files; Settings: the cryptography settings its
	// configuration files state (cbomfiles.go).
	Materials []CBOMMaterial `json:"materials,omitempty"`
	Settings  []CBOMSetting  `json:"settings,omitempty"`
	// CipherRules: cipher-string keywords the repository enables whose
	// suites depend on the OpenSSL version, so are not listed
	// ("path:line HIGH").
	CipherRules []string       `json:"cipherRules,omitempty"`
	Coverage    []DepsCoverage `json:"coverage"`
	// Complete concerns compiler coverage, classified keys and file gaps.
	// It cannot establish that all cryptography has been discovered.
	Complete   bool   `json:"complete"`
	Incomplete string `json:"incomplete,omitempty"`
	// NotCounted: the files left out of the report (bomScope), by reason.
	NotCounted string `json:"notCounted,omitempty"`
	// QuantumNotRead: what the quantum labels do not cover.
	QuantumNotRead string `json:"quantumNotRead"`
	// CallersChecked: the sites were checked against the call graph
	// (CBOMMarkUncalled); CallerCaveat says what the graph cannot see.
	CallersChecked bool   `json:"callersChecked,omitempty"`
	CallerCaveat   string `json:"callerCaveat,omitempty"`
	// Providers: the runtimes and packages the asset sites go through, at
	// the versions the build files and the SBOM state, with what each
	// offers for post-quantum cryptography.
	Providers []CBOMProvider `json:"providers,omitempty"`
}

// cbomLanguages are the languages whose cryptography references grove
// records in full: measured against compiler oracles (grove-eval crypto).
var cbomLanguages = map[string]bool{"go": true, "java": true, "typescript": true, "javascript": true}

// CBOM classifies every reference the index records into a cryptography
// API.
// StaleIndexError: the index was written by a different resolver version
// than this build's; `prism index` rewrites it.
//
// Unfinished: the last index run stopped before it was done, or is still
// going, which leaves records out just the same.
type StaleIndexError struct {
	Have, Want string
	Unfinished bool
}

func (e *StaleIndexError) Error() string {
	if e.Unfinished {
		return "the last index run is not finished, so records may be missing. Run `prism index` to finish it"
	}
	have := e.Have
	if have == "" {
		have = "an unrecorded version"
	}
	return "the index was written by resolver " + have + ", not this build's " + e.Want +
		"; its records may lack sites this build finds. Run `prism index` to rewrite it"
}

// cbomAssetEntry is an asset being collected: its sites, and the
// functions it is used for.
type cbomAssetEntry struct {
	asset CBOMAsset
	fns   map[string]bool
}

// cbomFileAssets reads the repository's files: a certificate's signature
// algorithm, a key's algorithm and a protocol version a configuration
// file enables are assets named at the file.
// It returns the files the scope leaves out, for the not-counted note.
func cbomFileAssets(rep *CBOMReport, assets map[CryptoAsset]*cbomAssetEntry, root string, noTests bool, scope *bomScope) []string {
	// A suite is named with its algorithms (tlsSuiteAssets).
	fileSite := func(named CryptoAsset, key, file string, line int, test bool) {
		for j, a := range tlsSuiteAssets(named) {
			if a.Name == "" {
				continue
			}
			x := CBOMSite{Key: key, File: file, Line: line, Test: test, Decision: "asset", asset: a}
			e := assets[a]
			if e == nil {
				e = &cbomAssetEntry{asset: CBOMAsset{Asset: a}, fns: map[string]bool{}}
				assets[a] = e
			}
			if n := len(e.asset.Sites); j > 0 && n > 0 && e.asset.Sites[n-1].File == file && e.asset.Sites[n-1].Line == line {
				continue // two suites on one line share an algorithm
			}
			e.asset.Sites = append(e.asset.Sites, x)
			rep.Sites = append(rep.Sites, x)
		}
	}
	rules := func(file string, line int, rs []string) {
		for _, r := range rs {
			rep.CipherRules = append(rep.CipherRules, file+":"+strconv.Itoa(line)+" "+r)
		}
	}
	var left, files []string
	for _, file := range cbomRepoFiles(root) {
		if scope.leftOut(file) != "" {
			left = append(left, file)
			continue
		}
		files = append(files, file)
	}
	rep.FileGaps = map[string]int{}
	var named []cbomNamed
	rep.Materials, rep.Settings, named = scanScopedFiles(root, noTests, files, rep.FileGaps)
	rep.CipherRules = nil
	for _, m := range rep.Materials {
		if m.Unread != "" {
			reason := "unread material"
			if m.Test {
				reason += " in test or example paths"
			}
			rep.FileGaps[reason]++
		}
		fileSite(m.key, "file:"+m.Kind+"#key", m.File, m.Line, m.Test)
		fileSite(m.sig, "file:"+m.Kind+"#signature", m.File, m.Line, m.Test)
	}
	for _, st := range rep.Settings {
		for _, a := range st.assets {
			fileSite(a, "file:"+st.Kind+"#"+st.Key, st.File, st.Line, st.Test)
		}
		rules(st.File, st.Line, st.Rules)
	}
	// A JOSE or SSH name a library's rule already named as the same asset,
	// on its line or in the lines of the call above it (an option of a
	// call that spans lines), is that asset, not a second one.
	indexed := map[string]bool{}
	for _, s := range rep.Sites {
		if s.Decision == "asset" && !strings.HasPrefix(s.Key, "file:") {
			indexed[s.File+"\x00"+strconv.Itoa(s.Line)+"\x00"+s.asset.Name] = true
		}
	}
	dup := func(n cbomNamed, a CryptoAsset) bool {
		for l := n.Line; l > 0 && l >= n.Line-6; l-- {
			if indexed[n.File+"\x00"+strconv.Itoa(l)+"\x00"+a.Name] {
				return true
			}
		}
		return false
	}
	for _, n := range named {
		for _, a := range n.assets {
			if (n.Key == "file:source#jose-algorithm" || n.Key == "file:source#ssh-algorithm") && dup(n, a) {
				continue
			}
			fileSite(a, n.Key, n.File, n.Line, n.Test)
		}
		rules(n.File, n.Line, n.Rules)
	}
	return left
}

func CBOM(ctx context.Context, root string, opts CBOMOptions) (CBOMReport, error) {
	rep := CBOMReport{Assets: []CBOMAsset{}, Sites: []CBOMSite{}, NoTests: opts.NoTests}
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
	if state.Unfinished {
		return rep, &StaleIndexError{Have: state.Resolver, Want: grove.ResolverVersion, Unfinished: true}
	}
	caps, err := grove.ReadCapabilityRefs(ctx, root)
	if err != nil {
		return rep, err
	}
	ext, imports, err := grove.ReadAllExternalRefs(ctx, root)
	if err != nil {
		return rep, err
	}
	var scope *bomScope
	rep.Coverage, scope, rep.NotCounted = bomCoverage(ctx, root, imports)
	caps = append(caps, cbomGoLeftOut(rep.Coverage, root, append(caps, ext...), opts.NoTests)...)
	caps = append(caps, cbomByName(rep.Coverage, root, caps, ext)...)
	rep.Complete, rep.Incomplete = cbomComplete(rep.Coverage)

	assets := map[CryptoAsset]*cbomAssetEntry{}
	unclassified := map[string]bool{}
	b := newCBOMBuild(ctx, root, opts.NoTests)
	defer b.close()
	var scoped []grove.ExternalRef
	for _, r := range append(caps, ext...) {
		if !cryptoScope(r.Key) {
			continue
		}
		if (cbomTestPath(r.File) && opts.NoTests) || scope.leftOut(r.File) != "" {
			continue
		}
		scoped = append(scoped, r)
	}
	scoped = b.pyUnread(scoped)
	for _, r := range scoped {
		b.add(r, cbomTestPath(r.File))
	}
	b.link()
	listed := map[string]bool{}
	for i, w := range b.work {
		s := w.site
		switch {
		case b.signatureOption(s):
			s.Decision, s.Why = "not-asset", "padding included in the enclosing signature"
			rep.NotAssets++
		case !w.known:
			s.Decision = "unclassified"
			unclassified[s.Key] = true
		case w.rule.Kind == cryptoOperation:
			s.Decision, s.Why = "operation", w.rule.Why
			rep.Operations++
		case w.rule.Kind == cryptoNotAsset:
			s.Decision, s.Why = "not-asset", w.rule.Why
			rep.NotAssets++
		default:
			outs := b.outcomes(i)
			fns := b.functions(i)
			if w.rule.Fn != "" {
				fns = append(fns, w.rule.Fn)
			}
			outs = cbomExpandSuites(outs)
			for _, o := range outs {
				// Cipher(algorithms.AES(k), modes.CBC(iv)): the cipher is
				// the first argument of a call that names its mode. Added
				// here, not in outcomes: the Cipher site reads this one's.
				if o.asset.Mode == "" && o.asset.Primitive == "block-cipher" && strings.HasPrefix(w.site.Key, "py:") {
					if mode, ok := b.enclosingMode(i); ok {
						o.asset, _ = withMode(o.asset, mode)
					}
				}
				x := s
				if w.rule.Kind == cryptoByArg && !o.asset.Unresolved {
					x.Args = cbomShownArgs(len(w.args), w.rule.Arg, o.value.text)
				}
				if at := o.value.at; at != nil {
					x.File, x.Line, x.Col, x.From = at.file, at.line, at.col, o.value.from
					x.Test = cbomTestPath(at.file)
					if (opts.NoTests && x.Test) || scope.leftOut(at.file) != "" {
						continue
					}
					x.Via = s.File + ":" + strconv.Itoa(s.Line)
				}
				id, _ := json.Marshal(o.asset)
				id = append(id, (x.File + "\x00" + strconv.Itoa(x.Line) + "\x00" + strconv.Itoa(x.Col) + "\x00" + x.Key)...)
				if listed[string(id)] {
					continue // two calls in one helper reached from one caller
				}
				listed[string(id)] = true
				x.Decision, x.Fn, x.asset = "asset", w.rule.Fn, o.asset
				e := assets[o.asset]
				if e == nil {
					e = &cbomAssetEntry{asset: CBOMAsset{Asset: o.asset}, fns: map[string]bool{}}
					assets[o.asset] = e
				}
				for _, fn := range fns {
					e.fns[fn] = true
				}
				e.asset.Sites = append(e.asset.Sites, x)
				rep.Sites = append(rep.Sites, x)
			}
			if !w.forwarded {
				continue
			}
			s.Decision, s.Why = "forwarded", "the algorithm is the function's parameter: each caller is listed with the one it passes"
			rep.Forwarded++
		}
		rep.Sites = append(rep.Sites, s)
	}
	cbomOperationUses(b, assets)
	if left := cbomFileAssets(&rep, assets, root, opts.NoTests, scope); len(left) > 0 {
		rep.NotCounted = scope.noteWith(left)
	}
	finalizeCBOMAssets(&rep, assets, unclassified)
	cbomQuantumAndProviders(ctx, &rep, root, opts.SBOM)
	return rep, nil
}

func finalizeCBOMAssets(rep *CBOMReport, assets map[CryptoAsset]*cbomAssetEntry, unclassified map[string]bool) {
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
	for i := range rep.Materials {
		m := &rep.Materials[i]
		m.AlgorithmRef, m.SignatureRef = ref[m.key], ref[m.sig]
	}
	for k := range unclassified {
		rep.Unclassified = append(rep.Unclassified, k)
	}
	sort.Strings(rep.Unclassified)
	var gaps []string
	for why, n := range rep.FileGaps {
		gaps = append(gaps, fmt.Sprintf("%d %s", n, why))
	}
	if len(rep.Unclassified) > 0 {
		production := make(map[string]bool)
		for _, site := range rep.Sites {
			if site.Decision == "unclassified" && !site.Test {
				production[site.Key] = true
			}
		}
		if n := len(production); n > 0 {
			gaps = append(gaps, fmt.Sprintf("%d unclassified API keys", n))
		}
		if n := len(rep.Unclassified) - len(production); n > 0 {
			gaps = append(gaps, fmt.Sprintf("%d unclassified API keys only in test or example paths", n))
		}
	}
	if len(gaps) > 0 {
		sort.Strings(gaps)
		rep.Complete = false
		rep.Incomplete = strings.TrimPrefix(rep.Incomplete+", "+strings.Join(gaps, ", "), ", ")
	}
}

// cbomQuantumAndProviders labels the assets for quantum computers and ties
// the sites to the runtimes and packages they go through, reading the
// SBOM offline (the versions the build files and lockfiles state) only
// when a site goes through a package.
func cbomQuantumAndProviders(ctx context.Context, rep *CBOMReport, root string, comps []SBOMComponent) {
	cbomQuantum(rep)
	cbomProviders(rep, root, func() []SBOMComponent {
		if comps != nil {
			return comps
		}
		sb, err := SBOM(ctx, root, SBOMOptions{})
		if err != nil {
			return nil
		}
		return sb.Components
	})
}

// cbomExpandSuites names a cipher suite with its algorithms: each is an
// outcome of the same site.
func cbomExpandSuites(outs []cbomOutcome) []cbomOutcome {
	var expanded []cbomOutcome
	for _, o := range outs {
		for _, a := range tlsSuiteAssets(o.asset) {
			x := o
			x.asset = a
			expanded = append(expanded, x)
		}
	}
	return expanded
}

// cbomGoLeftOut marks Go coverage partial when files use cryptography the
// compiler pass could not read: a standard-library package this Go
// toolchain does not have (crypto/mldsa before Go 1.27, in a file built
// only for that release), or a file its build constraint left out
// entirely. The pass records no reference into such a package, so the
// CBOM would miss its assets without saying so.
func cbomGoLeftOut(cov []DepsCoverage, root string, refs []grove.ExternalRef, noTests bool) []grove.ExternalRef {
	at := -1
	for i, c := range cov {
		if c.Language == "go" && c.State == "complete" {
			at = i
		}
	}
	if at < 0 {
		return nil
	}
	// file -> import paths its references reach.
	reached := map[string]map[string]bool{}
	for _, r := range refs {
		pkg, _, ok := strings.Cut(strings.TrimPrefix(r.Key, "go:"), "#")
		if !ok || !strings.HasPrefix(r.Key, "go:") {
			continue
		}
		if reached[r.File] == nil {
			reached[r.File] = map[string]bool{}
		}
		reached[r.File][pkg] = true
	}
	goroot := ""
	if out, err := exec.Command("go", "env", "GOROOT").Output(); err == nil {
		goroot = strings.TrimSpace(string(out))
	}
	var out []string
	var read []grove.ExternalRef
	scope := newBOMScope(root)
	dir, err := os.OpenRoot(root)
	if err != nil {
		return nil
	}
	defer dir.Close()
	for _, f := range cbomRepoFiles(root) {
		if !strings.HasSuffix(f, ".go") || (noTests && cbomTestPath(f)) || scope.leftOut(f) != "" {
			continue
		}
		if info, err := dir.Lstat(filepath.FromSlash(f)); err != nil || !info.Mode().IsRegular() {
			continue
		}
		imps, expr, ok := cbomGoCryptoImports(filepath.Join(root, f))
		if !ok {
			continue
		}
		var missing []string
		for _, p := range imps {
			if reached[f][p] || strings.Contains(strings.SplitN(p, "/", 2)[0], ".") || goroot == "" {
				continue
			}
			if _, err := os.Stat(filepath.Join(goroot, "src", filepath.FromSlash(p))); err != nil {
				missing = append(missing, p)
			}
		}
		// What the compiler pass did not read is read from the file's
		// syntax: the whole file, or the references into the packages the
		// toolchain lacks.
		lack := map[string]bool{}
		for _, p := range missing {
			lack[p] = true
		}
		switch {
		case len(missing) > 0:
			out = append(out, f+" ("+strings.Join(missing, ", ")+" not in this Go toolchain)")
			for _, r := range cbomGoFileRefs(filepath.Join(root, f), f) {
				if pkg, _, _ := strings.Cut(strings.TrimPrefix(r.Key, "go:"), "#"); lack[pkg] {
					read = append(read, r)
				}
			}
		case len(reached[f]) == 0 && expr != "":
			out = append(out, f+" (build constraint "+expr+")")
			read = append(read, cbomGoFileRefs(filepath.Join(root, f), f)...)
		}
	}
	if len(out) == 0 {
		return nil
	}
	shown := out
	if len(shown) > 5 {
		shown = append(shown[:5:5], "...")
	}
	cov[at].State = "partial"
	cov[at].Detail = strconv.Itoa(len(out)) + " file(s) using cryptography the compiler pass could not read, read through imported package names instead: " + strings.Join(shown, ", ")
	return read
}

// cbomGoCryptoImports is the cryptography packages a Go file imports, and
// its build constraint.
func cbomGoCryptoImports(file string) (imps []string, expr string, ok bool) {
	f, err := parser.ParseFile(token.NewFileSet(), file, nil, parser.ImportsOnly|parser.ParseComments)
	if err != nil {
		return nil, "", false
	}
	for _, g := range f.Comments {
		if g.Pos() >= f.Package {
			break
		}
		for _, c := range g.List {
			if constraint.IsGoBuild(c.Text) {
				if e, err := constraint.Parse(c.Text); err == nil {
					expr = e.String()
				}
			}
		}
	}
	for _, im := range f.Imports {
		if p, err := strconv.Unquote(im.Path.Value); err == nil && cryptoScope("go:"+p) {
			imps = append(imps, p)
		}
	}
	return imps, expr, len(imps) > 0
}

func cbomComplete(cov []DepsCoverage) (bool, string) {
	var gaps []string
	for _, c := range cov {
		if c.Files == 0 {
			continue
		}
		switch {
		case c.Language == "python":
			// Read, but through the names a file imports: no compiler
			// resolved them, and a name bound at run time is not seen.
			gaps = append(gaps, "python (read through imported names, not compiler-resolved)")
		case !cbomLanguages[c.Language]:
			gaps = append(gaps, c.Language+" (cryptography references not read)")
		case (c.Language == "go" || c.Language == "javascript" || c.Language == "typescript") && c.State == "partial":
			gaps = append(gaps, c.Language+" ("+c.Detail+")")
		case (c.Language == "javascript" || c.Language == "typescript") && c.State == "absent":
			// The commonest way a first run comes back without code
			// sites: say what reads them, not only that they are absent.
			gaps = append(gaps, c.Language+" (call sites not read: the TypeScript compiler pass did not run; with typescript@5 installed (npm install -g typescript@5, or GROVE_TYPESCRIPT naming one), prism index --force reads them)")
		case c.State == "absent" && c.Detail != "":
			gaps = append(gaps, c.Language+" (absent: "+c.Detail+")")
		case c.State != "complete":
			gaps = append(gaps, c.Language+" ("+c.State+")")
		}
	}
	if len(gaps) == 0 {
		return true, ""
	}
	return false, strings.Join(gaps, ", ")
}

// cbomShownArgs is a site's arguments as a reader sees them: the one that
// named the algorithm (argument named, 0-based, whose value is text), and
// the others as empty places. The rest of a crypto call's constants are the
// key, the password and the JWT secret as often as not, and this list goes
// into a file people hand on (jwt.sign(claims, "secret", ...), 2026-12-27).
func cbomShownArgs(n, named int, text string) []string {
	if text == "" || named < 0 {
		return nil
	}
	out := make([]string, max(n, named+1))
	out[named] = text
	return out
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
	refOf := map[CryptoAsset]string{}
	for _, a := range rep.Assets {
		refOf[a.Asset] = a.Ref
	}
	for _, a := range rep.Assets {
		c := CDXComponent{Type: "cryptographic-asset", BOMRef: a.Ref, Name: a.Asset.Name,
			CryptoProperties: cdxCryptoProperties(a, refOf), Evidence: &CDXEvidence{}}
		tests := 0
		for _, s := range a.Sites {
			ctx := s.From
			if cdxAnyArg(s.Args) {
				js, _ := json.Marshal(s.Args)
				ctx = strings.TrimSpace(ctx + " arguments: " + string(js))
			}
			if s.Fn != "" {
				// The component's cryptoFunctions are every site's; this
				// is the one this site performs.
				ctx = strings.TrimSpace(ctx + " function: " + s.Fn)
			}
			if s.Decision == "operation" {
				ctx = strings.TrimSpace(ctx + " uses the value made at its asset's first site")
			}
			if s.Via != "" {
				// Named here, used by the call the argument reaches.
				ctx = strings.TrimSpace(ctx + " reaches " + s.Via)
			}
			if s.Uncalled != "" {
				ctx = strings.TrimSpace(ctx + " (" + s.Uncalled + ")")
			}
			if s.Test {
				tests++
				ctx = strings.TrimSpace(ctx + " (test code)")
			}
			c.Evidence.Occurrences = append(c.Evidence.Occurrences, CDXOccurrence{Location: s.File, Line: s.Line,
				Offset: s.Col, Symbol: cryptoSymbol(s.Key), AdditionalContext: ctx})
		}
		if a.Asset.Unresolved {
			c.Properties = append(c.Properties, CDXProperty{Name: "prism:algorithm", Value: "not determined at these sites"})
		}
		if w := CryptoWeakness(a.Asset); w != "" {
			c.Properties = append(c.Properties, CDXProperty{Name: "prism:cbom:weak", Value: w})
		}
		if q, ok := CryptoQuantumOf(a.Asset); ok {
			c.Properties = append(c.Properties, CDXProperty{Name: "prism:cbom:quantum", Value: q.Label()})
			if c.CryptoProperties != nil && c.CryptoProperties.AlgorithmProperties != nil {
				c.CryptoProperties.AlgorithmProperties.NistQuantumSecurityLevel = q.Level
			}
		}
		if tests == len(a.Sites) && tests > 0 {
			// Shipped code does not use it: `prism cbom --no-tests`
			// leaves it out.
			c.Properties = append(c.Properties, CDXProperty{Name: "prism:cbom:test-only", Value: "true"})
		}
		bom.Components = append(bom.Components, c)
		refs = append(refs, a.Ref)
	}
	uses := map[string][]string{}
	for _, m := range rep.Materials {
		c := CDXComponent{Type: "cryptographic-asset", BOMRef: m.Ref, Name: m.Name, CryptoProperties: cdxMaterialProperties(m),
			Evidence: &CDXEvidence{Occurrences: []CDXOccurrence{{Location: m.File, Line: m.Line, AdditionalContext: cdxMaterialContext(m)}}}}
		if m.Format != "" {
			c.Properties = append(c.Properties, CDXProperty{Name: "prism:cbom:format", Value: m.Format})
		}
		if m.Kind == "private-key" || m.Kind == "secret-key" {
			c.Properties = append(c.Properties, CDXProperty{Name: "prism:cbom:encrypted", Value: fmt.Sprint(m.Encrypted)})
		}
		if m.Entry != "" {
			c.Properties = append(c.Properties, CDXProperty{Name: "prism:cbom:keystore-entry", Value: m.Entry})
		}
		if m.Unread != "" {
			c.Properties = append(c.Properties, CDXProperty{Name: "prism:cbom:not-read", Value: m.Unread})
		}
		if q, ok := CryptoQuantumOfKey(m.Algorithm); ok {
			c.Properties = append(c.Properties, CDXProperty{Name: "prism:cbom:quantum", Value: q.Label()})
		}
		if m.Test {
			c.Properties = append(c.Properties, CDXProperty{Name: "prism:cbom:test-only", Value: "true"})
		}
		bom.Components = append(bom.Components, c)
		refs = append(refs, m.Ref)
		for _, r := range []string{m.AlgorithmRef, m.SignatureRef} {
			if r != "" && !slices.Contains(uses[m.Ref], r) {
				uses[m.Ref] = append(uses[m.Ref], r)
			}
		}
		if m.In != "" {
			uses[m.In] = append(uses[m.In], m.Ref)
		}
	}
	// The runtimes and packages the cryptography goes through, each
	// providing the assets its sites name (CycloneDX 1.6 "provides").
	var provided []CDXDependency
	for _, p := range rep.Providers {
		bom.Components = append(bom.Components, cdxProviderComponent(p))
		refs = append(refs, p.Ref)
		provided = append(provided, CDXDependency{Ref: p.Ref, Provides: p.Assets})
	}
	bom.Dependencies = append(bom.Dependencies, CDXDependency{Ref: cdxRootRef, DependsOn: refs})
	for _, r := range refs[:len(refs)-len(provided)] {
		bom.Dependencies = append(bom.Dependencies, CDXDependency{Ref: r, DependsOn: uses[r]})
	}
	bom.Dependencies = append(bom.Dependencies, provided...)
	// The repository's own references are all here; cryptography inside
	// its dependencies is not read.
	agg := "incomplete_first_party_only"
	if !rep.Complete {
		agg = "incomplete"
	}
	bom.Compositions = []CDXComposition{{Aggregate: agg, Dependencies: []string{cdxRootRef}}}
	props := []CDXProperty{
		{Name: "prism:cbom:scope", Value: "the repository's own references to Go's crypto packages and golang.org/x/crypto; " +
			"the JDK's java.security, javax.crypto and javax.net.ssl; Node's crypto and tls modules and WebCrypto; " +
			"Python's hashlib, hmac, secrets and ssl and the cryptography, PyCryptodome, PyNaCl and bcrypt packages; " +
			"selected third-party APIs, JOSE and SSH literals, crypto commands, keys, certificates, keystores and configuration settings"},
		{Name: "prism:cbom:quantum-not-read", Value: cryptoQuantumNotRead},
		{Name: "prism:cbom:operation-sites", Value: fmt.Sprint(rep.Operations)},
		{Name: "prism:cbom:not-asset-sites", Value: fmt.Sprint(rep.NotAssets)},
	}
	if rep.NoTests {
		props = append(props, CDXProperty{Name: "prism:cbom:no-tests", Value: "true"})
	}
	if rep.Forwarded > 0 {
		props = append(props, CDXProperty{Name: "prism:cbom:forwarded-sites", Value: fmt.Sprint(rep.Forwarded)})
	}
	if len(rep.Unclassified) > 0 {
		props = append(props, CDXProperty{Name: "prism:cbom:unclassified-keys", Value: strings.Join(rep.Unclassified, " ")})
	}
	if rep.Incomplete != "" {
		props = append(props, CDXProperty{Name: "prism:cbom:incomplete", Value: rep.Incomplete})
	}
	if rep.NotCounted != "" {
		props = append(props, CDXProperty{Name: "prism:cbom:not-counted", Value: rep.NotCounted})
	}
	if rep.CallersChecked {
		props = append(props, CDXProperty{Name: "prism:cbom:caller-caveat", Value: rep.CallerCaveat})
	}
	for _, st := range rep.Settings {
		props = append(props, CDXProperty{Name: "prism:cbom:setting",
			Value: fmt.Sprintf("%s:%d %s %s = %s", st.File, st.Line, st.Kind, st.Key, st.Value)})
	}
	for _, r := range rep.CipherRules {
		props = append(props, CDXProperty{Name: "prism:cbom:cipher-rule-not-expanded", Value: r})
	}
	bom.Metadata.Properties = append(props, rep.Source.properties()...)
	return bom
}

// cdxMaterialProperties writes a key, certificate or keystore file as
// CycloneDX cryptoProperties. A key's value is never written.
func cdxMaterialProperties(m CBOMMaterial) *CDXCryptoProperties {
	if m.Kind == "certificate" {
		ext := strings.TrimPrefix(path.Ext(m.File), ".")
		if m.Entry != "" {
			ext = ""
		}
		// An OpenSSH certificate (ssh-rsa-cert-v01) is not X.509.
		format := "X.509"
		if strings.HasPrefix(m.Format, "OpenSSH") {
			format = "OpenSSH"
		}
		return &CDXCryptoProperties{AssetType: "certificate", CertificateProperties: &CDXCertificateProps{
			SubjectName: m.Subject, IssuerName: m.Issuer, NotValidBefore: m.NotBefore, NotValidAfter: m.NotAfter,
			SignatureAlgorithmRef: m.SignatureRef, CertificateFormat: format, CertificateExtension: ext}}
	}
	kind := m.Kind
	switch kind {
	case "private-key", "public-key", "secret-key":
	default:
		kind = "other" // a certificate request, parameters, a keystore
	}
	return &CDXCryptoProperties{AssetType: "related-crypto-material", RelatedCryptoMaterialProperties: &CDXMaterialProps{
		Type: kind, AlgorithmRef: m.AlgorithmRef, Size: m.Size, Format: m.Format}}
}

func cdxMaterialContext(m CBOMMaterial) string {
	parts := []string{m.Kind}
	if m.Entry != "" {
		parts = append(parts, "keystore entry "+strconv.Quote(m.Entry))
	}
	if m.Test {
		parts = append(parts, "(test code)")
	}
	return strings.Join(parts, " ")
}

func cdxAnyArg(args []string) bool {
	for _, a := range args {
		if a != "" {
			return true
		}
	}
	return false
}

// cdxPadding is a padding as CycloneDX 1.6 names it. Its list has no PSS:
// a scheme outside the list is "other", and the asset's name carries it.
func cdxPadding(p string) string {
	switch p {
	case "", "pkcs5", "pkcs7", "pkcs1v15", "oaep", "raw", "other", "unknown":
		return p
	}
	return "other"
}

func cdxCryptoProperties(a CBOMAsset, refOf map[CryptoAsset]string) *CDXCryptoProperties {
	x := a.Asset
	p := &CDXCryptoProperties{AssetType: x.Type}
	switch x.Type {
	case "algorithm":
		prim := x.Primitive
		if prim == "" {
			prim = "unknown"
		}
		mode := x.Mode
		switch mode {
		case "", "cbc", "ecb", "ccm", "gcm", "cfb", "ofb", "ctr", "other", "unknown":
		default:
			mode = "other" // e.g. AES-KW keeps its name, 1.6 has no kw mode
		}
		p.AlgorithmProperties = &CDXAlgorithmProperties{Primitive: prim, ParameterSetIdentifier: x.Params,
			Curve: x.Curve, Mode: mode, Padding: cdxPadding(x.Padding), CryptoFunctions: a.Functions}
	case "certificate":
		p.CertificateProperties = &CDXCertificateProps{CertificateFormat: "X.509"}
	case "related-crypto-material":
		p.RelatedCryptoMaterialProperties = &CDXMaterialProps{Type: x.Material}
	case "protocol":
		p.ProtocolProperties = &CDXProtocolProps{Type: x.Protocol, Version: x.Version}
		if s, ok := lookupTLSSuite(x.CipherSuite); ok {
			cs := CDXCipherSuite{Name: s.Name, Identifiers: []string{tlsSuiteIdentifier(s)}}
			for _, part := range s.parts() {
				if r := refOf[part]; r != "" {
					cs.Algorithms = append(cs.Algorithms, r)
				}
			}
			p.ProtocolProperties.CipherSuites = []CDXCipherSuite{cs}
		}
	}
	return p
}

// FormatCBOMText summarizes a CBOM report for a reader.
func FormatCBOMText(rep CBOMReport, name string) string {
	var b strings.Builder
	b.WriteString(rep.Source.text())
	n := 0
	for _, a := range rep.Assets {
		n += len(a.Sites)
	}
	fmt.Fprintf(&b, "%s: %d cryptographic asset(s) named at %d site(s); %d operation site(s), %d not an asset",
		name, len(rep.Assets), n, rep.Operations, rep.NotAssets)
	if rep.Forwarded > 0 {
		fmt.Fprintf(&b, ", %d named at their callers", rep.Forwarded)
	}
	if len(rep.Unclassified) > 0 {
		fmt.Fprintf(&b, ", %d key(s) unclassified", len(rep.Unclassified))
	}
	b.WriteString("\n")
	if rep.NoTests {
		b.WriteString("test and example sites excluded\n")
	}
	if rep.Incomplete != "" {
		fmt.Fprintf(&b, "not covered: %s\n", rep.Incomplete)
	}
	if rep.NotCounted != "" {
		fmt.Fprintf(&b, "not counted: %s\n", rep.NotCounted)
	}
	for _, a := range rep.Assets {
		kind := a.Asset.Primitive
		if kind == "" {
			kind = a.Asset.Material
		}
		if kind == "" {
			kind = a.Asset.Type
		}
		tests := 0
		for _, s := range a.Sites {
			if s.Test {
				tests++
			}
		}
		note := ""
		switch {
		case tests == len(a.Sites):
			note = ", tests only"
		case tests > 0:
			note = fmt.Sprintf(", %d in tests", tests)
		}
		fmt.Fprintf(&b, "  %-36s %-16s %d site(s)%s\n", a.Asset.Name, kind, len(a.Sites), note)
	}
	for _, k := range rep.Unclassified {
		fmt.Fprintf(&b, "  unclassified: %s\n", k)
	}
	if len(rep.Materials) > 0 {
		counts := map[string]int{}
		for _, m := range rep.Materials {
			counts[m.Kind]++
		}
		var parts []string
		for _, k := range []string{"certificate", "private-key", "public-key", "secret-key", "certificate-request", "parameters", "keystore"} {
			if counts[k] > 0 {
				parts = append(parts, fmt.Sprintf("%d %s", counts[k], strings.ReplaceAll(k, "-", " ")))
			}
		}
		fmt.Fprintf(&b, "key and certificate files: %s\n", strings.Join(parts, ", "))
		for _, m := range rep.Materials {
			at := m.File
			if m.Line > 0 {
				at += ":" + strconv.Itoa(m.Line)
			}
			if m.Entry != "" {
				at += " [" + m.Entry + "]"
			}
			var d []string
			switch m.Kind {
			case "certificate":
				d = append(d, m.Name)
				for _, v := range []string{m.Algorithm, m.SignatureAlgorithm} {
					if v != "" {
						d = append(d, v)
					}
				}
				if len(m.NotAfter) >= 10 {
					d = append(d, "valid until "+m.NotAfter[:10])
				}
			case "keystore":
				d = append(d, m.Format)
			default:
				if m.Algorithm != "" {
					d = append(d, m.Algorithm)
				}
				d = append(d, m.Format)
				if m.Kind == "private-key" || m.Kind == "secret-key" {
					if m.Encrypted {
						d = append(d, "under a password")
					} else {
						d = append(d, "not encrypted")
					}
				}
			}
			if m.Unread != "" {
				d = append(d, "not read: "+m.Unread)
			}
			if m.Test {
				d = append(d, "test data")
			}
			fmt.Fprintf(&b, "  %-44s %-19s %s\n", at, strings.ReplaceAll(m.Kind, "-", " "), strings.Join(d, ", "))
		}
	}
	if len(rep.Settings) > 0 {
		fmt.Fprintf(&b, "cryptography settings: %d\n", len(rep.Settings))
		for _, st := range rep.Settings {
			fmt.Fprintf(&b, "  %s:%d  %s %s = %s\n", st.File, st.Line, st.Kind, st.Key, st.Value)
		}
	}
	if len(rep.CipherRules) > 0 {
		fmt.Fprintf(&b, "cipher-string keywords not expanded (the suites they select depend on the OpenSSL version): %d\n", len(rep.CipherRules))
		for _, r := range rep.CipherRules {
			fmt.Fprintf(&b, "  %s\n", r)
		}
	}
	writeCBOMQuantumText(&b, rep)
	writeCBOMProvidersText(&b, rep)
	return b.String()
}

// cbomOperationUses lists a method called on a cryptographic value as an
// occurrence of the asset the value was made as: aead.Seal on the AEAD
// made by cipher.NewGCM, h.finalize() on hmac.HMAC(key, SHA256). The
// site stays an operation; it is where the asset is used.
func cbomOperationUses(b *cbomBuild, assets map[CryptoAsset]*cbomAssetEntry) {
	for _, w := range b.work {
		if !w.known || w.rule.Kind != cryptoOperation || w.recv.line == 0 {
			continue
		}
		a, ok := b.assetAt(w.recv)
		if !ok {
			continue
		}
		e := assets[a]
		if e == nil {
			continue
		}
		x := w.site
		x.Decision, x.Why, x.asset = "operation", w.rule.Why, a
		e.asset.Sites = append(e.asset.Sites, x)
	}
}

// cbomByName is the cryptography read by name where the compiler pass
// did not record it: Go the build did not load, and JavaScript and
// TypeScript calls on values the checker could not type.
func cbomByName(cov []DepsCoverage, root string, caps, ext []grove.ExternalRef) []grove.ExternalRef {
	out := cbomGoUntyped(cov, root)
	have := make([]grove.ExternalRef, 0, len(caps)+len(out)+len(ext))
	have = append(append(append(have, caps...), out...), ext...)
	js, args := cbomJSUntyped(cov, root, have)
	// A call the compiler recorded takes the arguments read by name.
	for _, refs := range [][]grove.ExternalRef{caps, ext} {
		for i := range refs {
			if a, ok := args[jsRefPlace(refs[i])]; ok && len(refs[i].Args) == 0 {
				refs[i].Args = a
			}
		}
	}
	return append(out, js...)
}

// pyUnread adds the Python reads and method calls the index does not
// record to refs.
func (b *cbomBuild) pyUnread(refs []grove.ExternalRef) []grove.ExternalRef {
	refs = append(refs, b.pyUnrecordedReads(refs)...)
	refs = append(refs, b.pyReexported(refs)...)
	return append(refs, b.pyValueCalls(refs)...)
}

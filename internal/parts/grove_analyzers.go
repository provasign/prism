package parts

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	gotoken "go/token"
	"io"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"

	"github.com/provasign/grove/pkg/backend"
	"golang.org/x/mod/modfile"
)

const (
	// allAnalyzers selects every pass a laptop runs. One whose project files
	// or tools are missing is reported in Incomplete and does not fail a job.
	allAnalyzers = "all"
	// trustedBuild marks a selection in a manifest. Results made with the
	// repository's build tools and without them differ.
	trustedBuild = "trusted:"
)

func supportedAnalyzers(names string) bool {
	if names == allAnalyzers {
		return true
	}
	list, known := strings.Split(names, ","), backend.Analyzers()
	for i, name := range list {
		if !slices.Contains(known, name) || slices.Contains(list[:i], name) {
			return false
		}
	}
	return true
}

func analyzerList(names string) []string {
	if names == allAnalyzers {
		return backend.Analyzers()
	}
	return strings.Split(names, ",")
}

// runsAnalyzer reports whether a manifest's or an option's selection
// includes the named pass.
func runsAnalyzer(selection, name string) bool {
	selection = strings.TrimPrefix(selection, trustedBuild)
	return selection != "" && slices.Contains(analyzerList(selection), name)
}

func (o Options) selection() string {
	if o.TrustBuild {
		return trustedBuild + o.Analyzers
	}
	return o.Analyzers
}

func (o Options) checkAnalyzers() error {
	switch {
	case o.Analyzers == "" && o.TrustBuild:
		return errors.New("a trusted build requires -analyzers")
	case o.Analyzers == "":
		return nil
	case !supportedAnalyzers(o.Analyzers):
		return errors.New("-analyzers takes all, or a list of " + strings.Join(backend.Analyzers(), ", "))
	case o.JavaContext != "" || o.NativeContext != "":
		return errors.New("choose Grove discovery or explicit compiler contexts")
	}
	return nil
}

// sameContent reports whether two snapshots differ in history only.
func (m Manifest) sameContent(other Manifest) bool {
	for _, x := range []*Manifest{&m, &other} {
		x.Parent = ""
		// A read manifest also carries the filters that Routing stores.
		x.Parts = slices.Clone(x.Parts)
		for i := range x.Parts {
			if p := &x.Parts[i]; p.Routing != "" {
				p.Declarations, p.References = nil, nil
			}
		}
	}
	a, _ := json.Marshal(m)
	b, _ := json.Marshal(other)
	return bytes.Equal(a, b)
}

func analyzerSuffix(names string) string { return ";grove-native/v2=" + names }

// The inventory already includes the policy, sources and screened module
// inputs. Include tool binaries and platform settings in the same cache key.
func compilerIdentity(ctx context.Context, names string) (string, error) {
	if !supportedAnalyzers(names) {
		return "", errors.New("unsupported -analyzers selection")
	}
	h := sha256.New()
	fmt.Fprintln(h, backend.Version, analyzerSuffix(names), runtime.Version(), runtime.GOOS, runtime.GOARCH)
	for _, key := range []string{"GOOS", "GOARCH", "CGO_ENABLED", "GOFLAGS", "GOWORK", "GOTOOLCHAIN", "GOROOT", "GOPATH", "GOMODCACHE", "JAVA_HOME", "GROVE_JAVA_HOME"} {
		fmt.Fprintf(h, "%s=%q\n", key, os.Getenv(key))
	}
	tools := map[string][]string{
		"go": {"go"}, "java": {"javac", "java"}, "kotlin": {"java"}, "js-ts": {"node"}, "python": {"python3", "python"}, "rust": {"cargo"},
	}
	for _, tool := range slices.Compact(slices.Sorted(func(yield func(string) bool) {
		for _, name := range analyzerList(names) {
			for _, t := range tools[name] {
				if !yield(t) {
					return
				}
			}
		}
	})) {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		file, err := exec.LookPath(tool)
		if err != nil {
			fmt.Fprintln(h, tool, "missing")
			continue
		}
		fmt.Fprintln(h, tool)
		f, err := os.Open(file)
		if err != nil {
			return "", err
		}
		_, err = io.Copy(h, f)
		f.Close()
		if err != nil {
			return "", err
		}
	}
	return fmt.Sprintf("%x", h.Sum(nil)), nil
}

// Reject local module references that would escape the disposable root.
// Materialization never copies a symlink, executable or checkout metadata.
func checkModulePaths(name string, data []byte) error {
	local := func(target string) bool {
		return !strings.ContainsAny(target, "\\:") && !path.IsAbs(target) && filepath.IsLocal(path.Join(path.Dir(name), target))
	}
	var replaces []*modfile.Replace
	switch path.Base(name) {
	case "go.mod":
		m, err := modfile.Parse(name, data, nil)
		if err != nil {
			return err
		}
		replaces = m.Replace
	case "go.work":
		w, err := modfile.ParseWork(name, data, nil)
		if err != nil {
			return err
		}
		for _, u := range w.Use {
			if !local(u.Path) {
				return errors.New("workspace use outside screened inputs")
			}
		}
		replaces = w.Replace
	}
	for _, r := range replaces {
		if r.New.Version == "" && !local(r.New.Path) {
			return errors.New("module replacement outside screened inputs")
		}
	}
	return nil
}

func materializeScreened(ctx context.Context, src *os.Root, inv inventory, dir string) ([]string, error) {
	dst, err := os.OpenRoot(dir)
	if err != nil {
		return nil, err
	}
	defer dst.Close()
	files := make([]string, 0, len(inv.Files))
	for _, item := range slices.Concat(inv.Files, inv.Support) {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		data, err := content(src, item.Path)
		if err != nil {
			return nil, err
		}
		if digest(data) != item.Hash {
			return nil, fmt.Errorf("input changed before native analysis: %s", item.Path)
		}
		if err := checkModulePaths(item.Path, data); err != nil {
			return nil, err
		}
		if err := dst.MkdirAll(path.Dir(item.Path), 0700); err != nil {
			return nil, err
		}
		if err := dst.WriteFile(item.Path, data, 0600); err != nil {
			return nil, err
		}
		files = append(files, item.Path)
	}
	return files, nil
}

// Grove can finish a pass with partial type information. Its diagnostics
// include local paths and source fragments, so publish only the analyzer's
// name and leave the reason to the builder's log. Absence of a name does not establish per-target compiler coverage.
func missingTypes(name string, diagnostics []string) string {
	phrases := map[string][]string{
		"go":    {"type-checked partially", "not type-checked", "did not fully load", "skipped:", "dependency listing failed", "go list -export failed", "go list resolved 0 package"},
		"java":  {"external types unresolved", "compile error"},
		"js-ts": {"type-analysis skipped"},
		"rust":  {"rust-analyzer pass skipped"},
	}[name]
	for _, d := range diagnostics {
		text, ok := strings.CutPrefix(d, name+": ")
		text = strings.ReplaceAll(text, "(0 compile error", "(no compile problem")
		if ok && slices.ContainsFunc(phrases, func(p string) bool { return strings.Contains(text, p) }) {
			return strings.Join(strings.Fields(text), " ")
		}
	}
	return ""
}

var quotedText = regexp.MustCompile(`"(?:[^"\\]|\\.)*"?`)

// note adds a reason to what happened. A compiler can quote a literal of a
// withheld file, and a job's log has more readers than the file.
func note(what, why string) string {
	why = quotedText.ReplaceAllString(why, `"…"`)
	if why == "" || unsafeContent("note.txt", []byte(why)) || unsafeContent("note.go", []byte(why)) {
		return what
	}
	return what + ": " + why
}

// analyze runs the selected passes. Without trust they see a private copy of
// the admitted files and no build tool of the repository runs. With it they
// run in the checkout, and Grove drops what they say about withheld files.
func (inv inventory) analyze(ctx context.Context, root *os.Root, symbols []backend.Symbol, opt Options) (backend.NativePass, error) {
	names := analyzerList(opt.Analyzers)
	if opt.TrustBuild {
		dir, err := filepath.EvalSymlinks(root.Name())
		if err != nil {
			return backend.NativePass{}, err
		}
		// Leave no index directory behind in a checkout that had none.
		if _, err := root.Lstat(".grove"); errors.Is(err, os.ErrNotExist) {
			defer root.RemoveAll(".grove")
		}
		files := make([]string, 0, len(inv.Files))
		for _, f := range inv.Files {
			files = append(files, f.Path)
		}
		return backend.AnalyzeCheckout(ctx, dir, symbols, files, names)
	}
	dir, err := os.MkdirTemp("", "prism-native-")
	if err != nil {
		return backend.NativePass{}, err
	}
	defer os.RemoveAll(dir)
	dir, err = filepath.EvalSymlinks(dir)
	if err != nil {
		return backend.NativePass{}, err
	}
	files, err := materializeScreened(ctx, root, inv, dir)
	if err != nil {
		return backend.NativePass{}, err
	}
	return backend.AnalyzeScreened(ctx, dir, symbols, files, names)
}

func (st state) nativePlan(ctx context.Context, root *os.Root, inv inventory, opt Options, plan *backend.Resolution, r *Result) (dictionary, error) {
	var empty dictionary
	pass, err := inv.analyze(ctx, root, plan.Symbols, opt)
	if err != nil {
		return empty, fmt.Errorf("%w (%s)", err, strings.Join(pass.Diagnostics, ", "))
	}
	r.Incomplete, r.Partial, r.Notes = nil, nil, nil
	for _, name := range slices.Sorted(slices.Values(analyzerList(opt.Analyzers))) {
		if slices.Contains(pass.Incomplete, name) {
			if opt.Analyzers != allAnalyzers {
				return empty, errors.New(note("analyzer "+name+" did not finish", pass.Reasons[name]))
			}
			r.Incomplete = append(r.Incomplete, name)
			r.Notes = append(r.Notes, note("analyzer "+name+" did not finish", pass.Reasons[name]))
		} else if why := missingTypes(name, pass.Diagnostics); why != "" {
			r.Partial = append(r.Partial, name)
			r.Notes = append(r.Notes, note("analyzer "+name+" lacks some types", why))
		}
	}
	records := make(map[string]*record, len(inv.Files))
	for _, u := range st {
		for i := range u.Files {
			r := &u.Files[i]
			records[r.Source.Path] = r
		}
	}
	for _, sym := range pass.Declared {
		record := records[sym.FilePath]
		if record == nil {
			return empty, errors.New("missing compiler symbol owner")
		}
		record.Symbols = append(record.Symbols, sym)
	}
	symbols, dict, err := st.symbols()
	if err != nil {
		return empty, err
	}
	plan.Symbols = symbols
	pass.Apply(plan)
	return dict, nil
}

// Grove names a Go interface method by appending #Method to the interface
// ID, without emitting a separate symbol. Materialize only compiler-owned
// membership edges, after resolution so these never become parser facts.
// As in Grove's member lookup, the span identifies the declaring interface.
// The parser calls a type defined from another interface a plain type.
func (st state) registerGoMethods(edges []backend.Edge, d dictionary) error {
	type owner struct {
		file *record
		sym  *backend.Symbol
	}
	interfaces := map[string]owner{}
	for _, u := range st {
		for i := range u.Files {
			f := &u.Files[i]
			for j := range f.Symbols {
				s := &f.Symbols[j]
				if s.Language == "go" && s.Kind != "function" && s.Kind != "method" {
					interfaces[s.ID] = owner{f, s}
				}
			}
		}
	}
	for _, e := range edges {
		if e.Type != "contains" || e.Source != "native" || e.Reason != "method-set" || d.encode[e.To] != "" {
			continue
		}
		o, ok := interfaces[e.From]
		method, anchored := strings.CutPrefix(e.To, e.From+"#")
		if !ok || !anchored || !gotoken.IsIdentifier(method) || method == "_" {
			return fmt.Errorf("invalid Go interface member %q", e.To)
		}
		s := o.sym
		member := backend.Symbol{
			ID: e.To, FilePath: s.FilePath, BlobSHA: s.BlobSHA, Language: s.Language,
			Name: method, QualifiedName: s.Name + "." + method, ParentSymbol: s.Name,
			Kind: "method", Span: s.Span,
		}
		k := token(member)
		if d.decode[k] != "" {
			return fmt.Errorf("duplicate Go interface member %q", k)
		}
		o.file.Symbols = append(o.file.Symbols, member)
		d.encode[e.To], d.decode[k], d.owner[e.To] = k, e.To, d.owner[e.From]
	}
	return nil
}

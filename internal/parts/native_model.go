package parts

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"runtime"
	"slices"
	"strings"

	"github.com/provasign/grove/pkg/backend"
)

const typedEngine = ";go-ts-calls/v1"

type nativeTask = backend.CompileTarget
type nativeConfig struct {
	Version int          `json:"version"`
	Targets []nativeTask `json:"targets"`
}
type nativeModel struct {
	excludedTargets int
	goKeys          map[string]goKey
	compilers       map[string]string
	archives        map[string]goArchive
	compiler        *backend.ExplicitCompiler
	ID, Node, TS    string
	Tasks           []nativeTask
	Inputs, Hashes  map[string]string
}
type NativeTarget struct {
	Go                            *goKey `json:",omitempty"`
	Name, Language, Input, Object string
	Files                         int
}
type NativeSnapshot struct {
	AmbiguousSites                         int    `json:",omitempty"`
	Mapping                                int    `json:",omitempty"`
	LocalObject                            string `json:",omitempty"`
	LocalNames                             filter `json:",omitempty"`
	LocalSymbols                           int    `json:",omitempty"`
	locals                                 []Definition
	Context                                string
	Targets                                []NativeTarget
	Structural                             map[string]string `json:",omitempty"`
	CoveredFiles, CallSites, UnmappedSites int
}
type NativeUpdate struct {
	ExcludedTargets                                      int `json:",omitempty"`
	AmbiguousSites                                       int `json:",omitempty"`
	LocalSymbols                                         int `json:",omitempty"`
	Recompiled, Reused                                   []string
	CheckedFiles, CoveredFiles, CallSites, UnmappedSites int
}

func (n *NativeSnapshot) report(rebuilt map[string]bool) *NativeUpdate {
	r := &NativeUpdate{CallSites: n.CallSites, UnmappedSites: n.UnmappedSites, CoveredFiles: n.CoveredFiles}
	r.LocalSymbols = n.LocalSymbols
	r.AmbiguousSites = n.AmbiguousSites
	for _, t := range n.Targets {
		if rebuilt[t.Name] {
			r.Recompiled = append(r.Recompiled, t.Name)
			r.CheckedFiles += t.Files
		} else {
			r.Reused = append(r.Reused, t.Name)
		}
	}
	return r
}

func (m Manifest) validateNative() error {
	for _, names := range [][]string{m.Incomplete, m.Partial} {
		for i, name := range names {
			if !runsAnalyzer(m.Analyzers, name) || !slices.Contains(backend.Analyzers(), name) || i > 0 && names[i-1] >= name {
				return errors.New("incomplete analysis by an analyzer that did not run")
			}
		}
	}
	if m.Analyzers != "" {
		var ok bool
		m.Engine, ok = strings.CutSuffix(m.Engine, analyzerSuffix(m.Analyzers))
		if !ok || m.Java != nil || m.Native != nil || !supportedAnalyzers(strings.TrimPrefix(m.Analyzers, trustedBuild)) {
			return errors.New("invalid Grove analyzer metadata")
		}
	}

	n := m.Native
	if n == nil {
		return m.validateEngine()
	}
	var ok bool
	m.Engine, ok = strings.CutSuffix(m.Engine, typedEngine)
	if !ok || !valid(n.Context) || len(n.Targets) == 0 {
		return errors.New("invalid native model")
	}
	if n.Mapping < 0 || n.Mapping > 1 || n.LocalSymbols < 0 ||
		n.LocalSymbols == 0 && (n.LocalObject != "" || len(n.LocalNames) != 0) ||
		n.LocalSymbols > 0 && (n.Mapping == 0 || !valid(n.LocalObject) || len(n.LocalNames) != max(32, n.LocalSymbols*2)) {
		return errors.New("invalid native symbol directory")
	}
	seen := map[string]bool{}
	files := 0
	for _, t := range n.Targets {
		if t.Name == "" || seen[t.Name] || t.Files < 1 || !valid(t.Input) || !valid(t.Object) || (t.Language != "go" && t.Language != "typescript" && !isLLVM(t.Language)) {
			return errors.New("invalid native target")
		}
		seen[t.Name] = true
		if t.Go != nil && (t.Language != "go" || !valid(t.Go.Source) || !valid(t.Go.Declarations)) {
			return errors.New("invalid Go declaration key")
		}
		files += t.Files
	}
	if n.CoveredFiles != files || n.CallSites < 0 || n.UnmappedSites < 0 || n.AmbiguousSites < 0 {
		return errors.New("invalid native coverage")
	}
	for _, id := range n.Structural {
		if !valid(id) {
			return errors.New("invalid native baseline")
		}
	}
	return m.validateEngine()
}

func readNativeModel(ctx context.Context, dir, file string, inv inventory) (*nativeModel, error) {
	if file == "" {
		return nil, nil
	}
	b, e := os.ReadFile(file)
	if e != nil {
		return nil, e
	}
	var cfg nativeConfig
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	if e = dec.Decode(&cfg); e != nil {
		return nil, e
	}
	if cfg.Version != 1 || len(cfg.Targets) == 0 || dec.Decode(new(any)) != io.EOF {
		return nil, errors.New("expected native model version 1 with targets")
	}
	all := map[string]string{}
	for _, f := range inv.Files {
		all[f.Path] = f.Hash
	}
	m := &nativeModel{Inputs: map[string]string{}, Hashes: map[string]string{}, goKeys: map[string]goKey{}}
	if e := m.screenTargets(&cfg, inv); e != nil {
		return nil, e
	}
	if e := m.validateBuildInputs(ctx, dir, cfg); e != nil {
		return nil, e
	}
	tool := map[string]string{"go": strings.Join([]string{runtime.Version(), runtime.GOOS, runtime.GOARCH, runtime.GOROOT()}, "/")}
	packages := map[string]bool{}
	m.compilers = map[string]string{}
	tasks := map[string]nativeTask{}
	for _, t := range cfg.Targets {
		if unsafeContent("context.txt", []byte(t.Ambient)) || knownToken.MatchString(t.Name) {
			return nil, errors.New("native compiler metadata failed screening")
		}
		if t.Name == "" || len(t.Files) == 0 || tasks[t.Name].Name != "" {
			return nil, fmt.Errorf("invalid or duplicate native target %q", t.Name)
		}
		if t.Project != "" && (t.Language != "typescript" || t.Inputs[t.Project] == "" || t.Ambient != "") {
			return nil, fmt.Errorf("invalid project for %s", t.Name)
		}
		if !isLLVM(t.Language) && (t.Entry != "" || len(t.Headers)+len(t.Includes) != 0) {
			return nil, fmt.Errorf("unexpected compiler fields on %s", t.Name)
		}
		switch t.Language {
		case "rust", "c", "cpp":
			if e = m.selectCompiler(ctx, dir, t, tool); e != nil {
				return nil, e
			}
		case "go":
			if !fs.ValidPath(t.Package) || t.Package == "." || packages[t.Package] || t.Ambient != "" {
				return nil, fmt.Errorf("invalid Go package for %s", t.Name)
			}
			packages[t.Package] = true
		case "typescript":
			if t.Package != "" {
				return nil, errors.New("package applies only to Go")
			}
			if m.TS == "" {
				var id string
				m.Node, m.TS, id, e = tsTools(ctx)
				if e != nil {
					return nil, e
				}
				tool["typescript"] = id
			}
		default:
			return nil, fmt.Errorf("unsupported compiler %q", t.Language)
		}
		for _, f := range t.Files {
			if !fs.ValidPath(f) || all[f] == "" || m.Hashes[f] != "" {
				return nil, fmt.Errorf("missing or overlapping compiler input %s", f)
			}
			if isLLVM(t.Language) {
				if !llvmSource(t.Language, path.Ext(f)) {
					return nil, fmt.Errorf("invalid %s source %s", t.Language, f)
				}
			} else if t.Language == "go" {
				if path.Ext(f) != ".go" || path.Dir(t.Files[0]) != path.Dir(f) {
					return nil, fmt.Errorf("expected one Go package directory for %s", t.Name)
				}
			} else if !slices.Contains([]string{".ts", ".tsx", ".js", ".jsx", ".cts", ".mts", ".cjs", ".mjs"}, path.Ext(f)) {
				return nil, fmt.Errorf("invalid TS input %s", f)
			}
			m.Hashes[f] = all[f]
		}
		tasks[t.Name] = t
	}
	visiting := map[string]bool{}
	var visit func(nativeTask) error
	visit = func(t nativeTask) error {
		if visiting[t.Name] {
			return fmt.Errorf("native dependency cycle at %s", t.Name)
		}
		if m.Inputs[t.Name] != "" {
			return nil
		}
		visiting[t.Name] = true
		spec, _ := json.Marshal(t)
		key := []string{typedEngine, tool[t.Language], string(spec)}
		for _, f := range slices.Concat(t.Files, t.Headers) {
			key = append(key, m.Hashes[f])
		}
		if t.Language == "go" {
			m.goKeys[t.Name] = goKey{Source: javaDigest(key)}
		}
		for _, d := range t.Depends {
			dep, ok := tasks[d]
			if !ok || dep.Language != t.Language || (dep.Project == "") != (t.Project == "") || dep.GoPlatform != t.GoPlatform {
				return fmt.Errorf("invalid dependency %s of %s", d, t.Name)
			}
			if e := visit(dep); e != nil {
				return e
			}
			key = append(key, m.Inputs[d])
		}
		visiting[t.Name] = false
		m.Tasks = append(m.Tasks, t)
		m.Inputs[t.Name] = javaDigest(key)
		return nil
	}
	for _, t := range cfg.Targets {
		if e := visit(t); e != nil {
			return nil, e
		}
	}
	var ordered []string
	for _, t := range m.Tasks {
		ordered = append(ordered, m.Inputs[t.Name])
	}
	m.ID = javaDigest(ordered)
	return m, nil
}

func tsTools(ctx context.Context) (string, string, string, error) {
	node, e := exec.LookPath("node")
	if e != nil {
		return "", "", "", e
	}
	js := os.Getenv("PRISM_PARTS_TYPESCRIPT")
	if js == "" {
		exe, e := os.Executable()
		if e != nil {
			return "", "", "", e
		}
		js = filepath.Join(filepath.Dir(exe), "node_modules", "typescript", "lib", "typescript.js")
	}
	if !filepath.IsAbs(js) {
		return "", "", "", errors.New("PRISM_PARTS_TYPESCRIPT must be an absolute typescript.js path")
	}
	libs, e := filepath.Glob(filepath.Join(filepath.Dir(js), "lib*.d.ts"))
	if e != nil || len(libs) == 0 {
		return "", "", "", errors.New("missing TypeScript installation, set PRISM_PARTS_TYPESCRIPT to lib/typescript.js")
	}
	id := []string{digest([]byte(tsProgram))}
	for _, file := range append(libs, node, js) {
		if e := ctx.Err(); e != nil {
			return "", "", "", e
		}
		b, e := os.ReadFile(file)
		if e != nil {
			return "", "", "", e
		}
		id = append(id, filepath.Base(file), digest(b))
	}
	return node, js, javaDigest(id), nil
}

func (m *nativeModel) closure(t nativeTask) []nativeTask {
	chosen := map[string]bool{t.Name: true}
	for _, v := range slices.Backward(m.Tasks) {
		if chosen[v.Name] {
			for _, d := range v.Depends {
				chosen[d] = true
			}
		}
	}
	var out []nativeTask
	for _, v := range m.Tasks {
		if chosen[v.Name] {
			out = append(out, v)
		}
	}
	return out
}

// Do not type-check a partial package or let a dependent consume a stale
// export. Only explicitly excluded inputs can prune targets. Missing files,
// unknown dependencies and malformed models remain errors.
func (m *nativeModel) screenTargets(cfg *nativeConfig, inv inventory) error {
	blocked := map[string]bool{}
	users := map[string][]string{}
	names := map[string]bool{}
	for _, t := range cfg.Targets {
		if t.Name == "" || names[t.Name] || len(t.Files) == 0 {
			return errors.New("invalid or duplicate native target")
		}
		names[t.Name] = true
		for _, dep := range t.Depends {
			users[dep] = append(users[dep], t.Name)
		}
		for _, file := range t.Files {
			if !fs.ValidPath(file) || file == "." {
				return errors.New("invalid native source path")
			}
			if inv.excludedSource(file) {
				blocked[t.Name] = true
			}
		}
	}
	var queue []string
	for name := range blocked {
		queue = append(queue, name)
	}
	for len(queue) > 0 {
		first := queue[0]
		queue = queue[1:]
		for _, dep := range users[first] {
			if !blocked[dep] {
				blocked[dep] = true
				queue = append(queue, dep)
			}
		}
	}
	m.excludedTargets = len(blocked)
	if len(cfg.Targets) == len(blocked) {
		return errors.New("native compiler model has no safe targets after screening")
	}
	cfg.Targets = slices.DeleteFunc(cfg.Targets, func(t nativeTask) bool { return blocked[t.Name] })
	return nil
}

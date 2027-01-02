package parts

import (
	"archive/zip"
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/provasign/prism/v2/internal/parts/budget"
)

//go:embed internal/javac/PartsCompiler.java
var javaSource []byte

const javaEngine = structuralEngine + ";javac-calls/v2"
const legacyJavaEngine = structuralEngine + ";javac-calls/v1"

const previousEngine = "grove/v0.75.0;structural/v1"
const previousEngine752 = "grove/v0.75.2;structural/v1"
const previousEngine757 = "grove/v0.75.7;structural/v1"
const previousEngine753 = "grove/v0.75.3;structural/v1"

// Engine epochs identify opaque extractor and resolver builds. Their labels
// are not ordered. Only the exact running pair is eligible for reuse. The
// structural and compiler wire formats are checked independently.
var groveEpochs = regexp.MustCompile(`^grove/extractor=(\d{4}-\d{2}-\d{2})\.[0-9]+;resolver=(\d{4}-\d{2}-\d{2})-language-graph-v[0-9]+(?:-[a-zA-Z0-9]+)*;structural/v1$`)

func validGroveEngine(base string) bool {
	switch base {
	case structuralEngine, previousEngine, previousEngine752, previousEngine753, previousEngine757:
		return true
	}
	dates := groveEpochs.FindStringSubmatch(base)
	if dates == nil {
		return false
	}
	for _, date := range dates[1:] {
		if _, err := time.Parse(time.DateOnly, date); err != nil {
			return false
		}
	}
	return true
}

func (m Manifest) engineBase() string {
	base, _, _ := strings.Cut(m.Engine, ";javac-calls/")
	base, _, _ = strings.Cut(base, ";grove-native/")
	return strings.TrimSuffix(base, typedEngine)
}

func (m Manifest) needsEngineUpgrade() bool {
	return m.Engine != "" && m.engineBase() != structuralEngine
}

func (m Manifest) currentEngine() string {
	name := structuralEngine
	if m.Analyzers != "" {
		return name + analyzerSuffix(m.Analyzers)
	}
	if m.Java != nil {
		name = javaEngine
	}
	if m.Native != nil {
		name += typedEngine
	}
	return name
}

// JavaSnapshot holds only immutable object references and coverage metadata.
// Structural contains the original link object for each part changed by javac.
// It prevents feeding already suppressed candidates into the next structural delta.
type JavaSnapshot struct {
	Context, Toolchain                                                         string
	Targets                                                                    []JavaTarget
	Structural                                                                 map[string]string `json:",omitempty"`
	JavaFiles, CoveredFiles, Methods, MatchedMethods, CallSites, UnmappedSites int
}

type JavaTarget struct {
	Task, Input, Surface, Object string
	Files                        int
}

type JavaUpdate struct {
	ClassCacheHits                                                   int      `json:",omitempty"`
	RematerializedFiles                                              int      `json:",omitempty"`
	SupportTasks                                                     int      `json:",omitempty"`
	Rematerialized                                                   []string `json:",omitempty"`
	ExcludedTasks                                                    int      `json:",omitempty"`
	Recompiled, Reused                                               []string
	CompiledFiles, CoveredFiles, JavaFiles, CallSites, UnmappedSites int
}

func (j *JavaSnapshot) reused() *JavaUpdate {
	u := &JavaUpdate{CoveredFiles: j.CoveredFiles, JavaFiles: j.JavaFiles, CallSites: j.CallSites, UnmappedSites: j.UnmappedSites}
	for _, t := range j.Targets {
		u.Reused = append(u.Reused, t.Task)
	}
	return u
}

func (m Manifest) validateEngine() error {
	j := m.Java
	base, version, java := strings.Cut(m.Engine, ";javac-calls/")
	if !validGroveEngine(base) || java != (j != nil) || java && version != "v1" && version != "v2" ||
		version == "v2" && (base == previousEngine || base == previousEngine752) {
		return errors.New("incompatible or malformed engine or compiler metadata")
	}
	if j == nil {
		return nil
	}
	if !valid(j.Context) || j.Toolchain == "" || len(j.Targets) == 0 {
		return errors.New("incompatible or malformed engine or compiler metadata")
	}
	seen := map[string]bool{}
	total := 0
	for _, t := range j.Targets {
		if t.Task == "" || seen[t.Task] || t.Files <= 0 || !valid(t.Input) || !valid(t.Object) || !valid(t.Surface) {
			return errors.New("invalid Java target")
		}
		seen[t.Task] = true
		total += t.Files
	}
	if total != j.CoveredFiles || total > j.JavaFiles {
		return errors.New("invalid Java coverage")
	}
	for _, k := range j.Structural {
		if !valid(k) {
			return errors.New("invalid structural object")
		}
	}
	return nil
}

type javaEntry struct {
	Task, Jar string
	Module    bool `json:",omitempty"`
}
type javaTask struct {
	BinarySupport       *javaSupport `json:"binarySupport,omitempty"`
	Task                string
	Release, JDK        int
	Flags, Files, Roots []string
	Classpath           []javaEntry
	StripPreview        bool `json:",omitempty"`
}
type javaExport struct {
	Version int
	Gradle  string
	Inputs  map[string]string
	Targets []javaTask
}
type javaModel struct {
	supportKeys                   map[string]string
	support                       map[string]map[string]bool
	tasks                         map[string]javaTask
	excludedTasks                 int
	ID, Toolchain, Home, Compiler string
	Order                         []javaTask
	Hashes, Jars                  map[string]string
	JavaFiles                     int
}

func javaDigest(v any) string {
	data, err := json.Marshal(v)
	if err != nil {
		panic(err)
	} // only structs, strings, numbers and slices
	return digest(data)
}

func jarDigest(name string) (string, error) {
	volume := filepath.VolumeName(name)
	if !filepath.IsAbs(name) || !strings.HasSuffix(name, ".jar") ||
		volume != "" && (len(volume) != 2 || volume[1] != ':') ||
		strings.ContainsAny(name[len(volume):], ":\r\n"+string(os.PathListSeparator)) {
		return "", fmt.Errorf("need an absolute local jar path: %q", name)
	}
	f, e := os.Open(name)
	if e != nil {
		return "", e
	}
	defer f.Close()
	st, e := f.Stat()
	if e != nil {
		return "", e
	}
	if !st.Mode().IsRegular() {
		return "", fmt.Errorf("invalid jar: %q", name)
	}
	// javac follows manifest Class-Path entries outside the exported list.
	// That would make a downstream change invisible to the cache key.
	z, err := zip.NewReader(f, st.Size())
	if err != nil {
		return "", fmt.Errorf("read jar %s: %w", name, err)
	}
	for _, item := range z.File {
		if !strings.EqualFold(item.Name, "META-INF/MANIFEST.MF") {
			continue
		}
		r, err := item.Open()
		if err != nil {
			return "", err
		}
		scan := bufio.NewScanner(r)
		for scan.Scan() {
			field, _, _ := strings.Cut(scan.Text(), ":")
			if strings.EqualFold(field, "Class-Path") {
				r.Close()
				return "", fmt.Errorf("unsupported implicit manifest Class-Path in %s", name)
			}
		}
		r.Close()
		if err = scan.Err(); err != nil {
			return "", err
		}
	}
	h := sha256.New()
	if _, e = io.Copy(h, f); e != nil {
		return "", e
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

var moduleVersionFlag = regexp.MustCompile(`^--module-version=[0-9][a-zA-Z0-9._+-]*$`)

// Never select commands, arbitrary compiler switches or annotation processors
// from a repository. The exported classpath must come from a trusted build.
func readJavaModel(ctx context.Context, dir, name string, inv inventory) (*javaModel, error) {
	if name == "" {
		return nil, nil
	}
	b, err := os.ReadFile(name)
	if err != nil {
		return nil, err
	}
	var x javaExport
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	if err = dec.Decode(&x); err != nil {
		return nil, fmt.Errorf("Java context: %w", err)
	}
	if dec.Decode(new(any)) != io.EOF || x.Version != 1 || len(x.Targets) == 0 {
		return nil, errors.New("invalid or empty Java context v1")
	}
	m := &javaModel{Hashes: map[string]string{}, Jars: map[string]string{}}
	home := os.Getenv("JAVA_HOME")
	if !filepath.IsAbs(home) {
		return nil, errors.New("set JAVA_HOME to a local JDK 17 or newer")
	}
	if m.Home, err = filepath.EvalSymlinks(home); err != nil {
		return nil, err
	}
	probe := exec.CommandContext(ctx, filepath.Join(m.Home, "bin", "javac"), "-version")
	probe.Env = []string{"JAVA_HOME=" + m.Home, "LANG=en_US.UTF-8", "PATH=" + os.Getenv("PATH")}
	version, err := budget.Java(ctx, probe, true)
	if err != nil {
		return nil, fmt.Errorf("javac version: %w: %s", err, version)
	}
	m.Toolchain = strings.TrimSpace(string(version))
	var feature int
	if _, err = fmt.Sscanf(m.Toolchain, "javac %d", &feature); err != nil || feature < 17 {
		return nil, fmt.Errorf("unsupported javac version %q", version)
	}
	release, err := os.ReadFile(filepath.Join(m.Home, "release"))
	if err != nil {
		return nil, err
	}
	m.Compiler = javaDigest([]string{javaEngine, digest(javaSource), m.Toolchain, digest(release)})
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	for p, h := range x.Inputs {
		if !fs.ValidPath(p) || !valid(h) {
			return nil, fmt.Errorf("invalid Gradle input %q", p)
		}
		data, e := root.ReadFile(p)
		if e != nil || digest(data) != h {
			return nil, fmt.Errorf("Gradle input %s changed, re-export -java-context", p)
		}
	}
	for _, f := range inv.Files {
		if strings.HasSuffix(f.Path, ".java") {
			m.JavaFiles++
			m.Hashes[f.Path] = f.Hash
		}
	}
	blocked := map[string]bool{}
	if err := m.validateTargets(x, inv, feature, blocked); err != nil {
		return nil, err
	}
	tasks := m.tasks
	visited := map[string]bool{}
	var visit func(string) error
	visit = func(name string) error {
		if done, ok := visited[name]; ok {
			if !done {
				return fmt.Errorf("cycle at Java task %s", name)
			}
			return nil
		}
		t, ok := tasks[name]
		if !ok {
			return fmt.Errorf("missing Java task %s", name)
		}
		visited[name] = false
		var pins []string
		if t.BinarySupport != nil {
			pins = append(pins, javaDigest([]any{t.BinarySupport.SHA256, m.support[name]}))
		}
		for _, cp := range t.Classpath {
			if cp.Task != "" {
				if e := visit(cp.Task); e != nil {
					return e
				}
				if blocked[cp.Task] {
					blocked[name] = true
				}
				if pin := m.supportKeys[cp.Task]; pin != "" {
					pins = append(pins, pin)
				}
			}
		}
		// Do not feed a partial source set or a stale dependency to javac.
		if !blocked[name] {
			if len(pins) > 0 {
				m.supportKeys[name] = javaDigest(pins)
			}
			m.Order = append(m.Order, t)
		}
		visited[name] = true
		return nil
	}
	for _, t := range x.Targets {
		if e := visit(t.Task); e != nil {
			return nil, e
		}
	}
	if len(m.Order) == 0 {
		return nil, errors.New("screening left no complete Java tasks, use a safe model or a separate structural store")
	}
	m.excludedTasks = len(blocked)
	m.ID = javaDigest([]any{x, m.Compiler, m.Jars, blocked})
	if len(m.support) > 0 {
		m.ID = javaDigest([]any{m.ID, m.supportKeys})
	}
	return m, nil
}

func (m *javaModel) validateTargets(x javaExport, inv inventory, feature int, blocked map[string]bool) error {
	tasks := map[string]javaTask{}
	m.support = map[string]map[string]bool{}
	m.tasks = tasks
	m.supportKeys = map[string]string{}
	claimed := map[string]string{}
	roots := map[string]bool{}
	for _, t := range x.Targets {
		if knownToken.MatchString(t.Task) {
			return errors.New("Java task name failed screening")
		}
		if t.Task == "" || tasks[t.Task].Task != "" || len(t.Files) == 0 || len(t.Roots) == 0 {
			return fmt.Errorf("empty or duplicate Java task %q", t.Task)
		}
		if t.JDK != feature || t.Release < 7 || t.Release > feature {
			return fmt.Errorf("Java task %s needs JDK %d release %d, found %s", t.Task, t.JDK, t.Release, m.Toolchain)
		}
		for _, flag := range t.Flags {
			if flag == "--enable-preview" && t.Release == feature || flag == "--add-modules=ALL-MODULE-PATH" && t.Release >= 9 {
				continue
			}
			if flag != "-proc:none" && flag != "-parameters" && flag != "-Werror" && flag != "-deprecation" && flag != "-nowarn" && !strings.HasPrefix(flag, "-Xlint") && flag != "-Xdoclint:all" && flag != "-Xdoclint:-missing" && !moduleVersionFlag.MatchString(flag) {
				return fmt.Errorf("unsupported javac option %q", flag)
			}
		}
		for _, r := range t.Roots {
			if !fs.ValidPath(r) {
				return fmt.Errorf("invalid source root %q", r)
			}
			roots[r] = true
		}
		modular := false
		if t.StripPreview && !slices.Contains(t.Flags, "--enable-preview") {
			return fmt.Errorf("preview post-processing requires a preview task %s", t.Task)
		}
		var admitted, excluded []string
		for _, p := range t.Files {
			inside := false
			for _, r := range t.Roots {
				if r == "." || strings.HasPrefix(p, r+"/") {
					inside = true
					break
				}
			}
			if !inside {
				return fmt.Errorf("Java source %s outside declared roots of %s", p, t.Task)
			}
			if filepath.Base(p) == "module-info.java" {
				if modular || t.Release < 9 {
					return fmt.Errorf("need one Java 9+ module per task %s", t.Task)
				}
				modular = true
			}
			if !fs.ValidPath(p) || strings.ContainsAny(p, "\r\n\t") || (m.Hashes[p] == "" && !inv.excludedSource(p)) {
				return fmt.Errorf("missing, excluded or unsupported source %q, re-export -java-context", p)
			}
			if claimed[p] != "" {
				return fmt.Errorf("Java source %s belongs to both %s and %s", p, claimed[p], t.Task)
			}
			claimed[p] = t.Task
			if inv.excludedSource(p) {
				excluded = append(excluded, p)
			} else {
				admitted = append(admitted, p)
			}
		}
		if len(excluded) == 0 {
			t.BinarySupport = nil
		} else if t.BinarySupport == nil || len(admitted) == 0 {
			blocked[t.Task] = true
		} else {
			if err := m.validateSupport(t, excluded); err != nil {
				return fmt.Errorf("binary support for %s: %w", t.Task, err)
			}
			t.Files = admitted
		}
		for _, item := range t.Classpath {
			if item.Module && !modular && !slices.Contains(t.Flags, "--add-modules=ALL-MODULE-PATH") {
				return fmt.Errorf("module path without module-info.java in %s", t.Task)
			}
			if (item.Task == "") == (item.Jar == "") {
				return fmt.Errorf("invalid classpath entry for %s", t.Task)
			}
			if item.Jar != "" && m.Jars[item.Jar] == "" {
				h, e := jarDigest(item.Jar)
				if e != nil {
					return e
				}
				m.Jars[item.Jar] = h
			}
		}
		tasks[t.Task] = t
	}
	for p := range m.Hashes {
		if claimed[p] != "" {
			continue
		}
		for d := filepath.Dir(p); ; d = filepath.Dir(d) {
			if roots[d] {
				return fmt.Errorf("unlisted Java source %s, re-export -java-context", p)
			}
			if d == "." {
				break
			}
		}
	}
	for _, p := range inv.Skipped {
		if !strings.HasSuffix(p, ".java") {
			continue
		}
		for d := filepath.Dir(p); ; d = filepath.Dir(d) {
			if roots[d] {
				return fmt.Errorf("oversized Java source in compile scope: %s", p)
			}
			if d == "." {
				break
			}
		}
	}
	return nil
}

func (m *javaModel) key(t javaTask, done map[string]JavaTarget) string {
	values := []string{m.Compiler, javaDigest(t)}
	if pin := m.supportKeys[t.Task]; pin != "" {
		values = append(values, pin)
	}
	for _, p := range t.Files {
		values = append(values, m.Hashes[p])
	}
	for _, cp := range t.Classpath {
		if cp.Task != "" {
			values = append(values, done[cp.Task].Surface)
		} else {
			values = append(values, m.Jars[cp.Jar])
		}
	}
	return javaDigest(values)
}

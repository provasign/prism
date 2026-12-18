package core

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"encoding/xml"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"unicode"

	"github.com/google/licensecheck"

	"github.com/provasign/prism/v2/internal/grove"
)

// Licenses come from the package's own metadata on this machine: the
// lockfile when it records them (package-lock.json, composer.lock), else
// the copy the package manager installed or cached (node_modules, the
// npm, pnpm and yarn caches, the Go module cache, Cargo's registry, the
// NuGet and Maven caches, a Python virtual environment). Nothing is
// fetched unless the caller asks (SBOMOptions.FetchLicenses). A license file is identified
// with licensecheck; one it does not recognize is left out, with a note.
// Each entry is an SPDX id, an SPDX expression, or a name; several entries
// are several licenses the package states, their relation unstated.

// licenseReader caches the files many packages share.
type licenseReader struct {
	root     string
	home     string
	lockJSON map[string]map[string]json.RawMessage
	caches   *npmCaches
	// resolved: the licenses a lockfile recorded for a package that
	// --resolve asked a package manager about (that lockfile is gone).
	resolved map[string][]string
	// Every installation of this name and version must have a public origin.
	npmPublic map[string]bool
}

func (lr *licenseReader) recordNPM(d grove.ResolvedDependency) {
	k := d.Name + "@" + d.Version
	if public, seen := lr.npmPublic[k]; seen && !public {
		return
	}
	entry := lr.caches.entry(lr, d.Source, d.Path, d.Name, d.Version)
	lr.npmPublic[k] = publicNPMOrigin(entry.resolved)
}

func licenseKey(d grove.ResolvedDependency) string {
	return d.Ecosystem + "\x00" + d.Name + "\x00" + d.Version
}

func newLicenseReader(root string) *licenseReader {
	home, _ := os.UserHomeDir()
	return &licenseReader{root: root, home: home, lockJSON: map[string]map[string]json.RawMessage{},
		caches: defaultNPMCaches(root, home)}
}

// licensesOf returns the dependency's licenses and, when none could be
// read, why.
func (lr *licenseReader) licensesOf(d grove.ResolvedDependency) ([]string, string) {
	if d.Local || d.Version == "" {
		return nil, ""
	}
	if l := lr.resolved[licenseKey(d)]; len(l) > 0 {
		return l, ""
	}
	unit := filepath.Join(lr.root, filepath.FromSlash(d.Scope))
	switch d.Ecosystem {
	case "npm":
		return lr.npm(d, unit)
	case "go":
		return lr.goModule(d.Name, d.Version)
	case "cargo":
		return lr.cargo(d.Name, d.Version)
	case "composer":
		return lr.composer(d)
	case "nuget":
		return lr.nuget(d.Name, d.Version)
	case "pypi":
		return lr.python(d.Name, d.Version, unit)
	case "swift":
		return lr.swift(d, unit)
	case "cocoapods":
		return lr.pod(d.Name, d.Version, unit)
	case "conan", "vcpkg":
		return nil, "license: not read for " + d.Ecosystem + " packages"
	case "github", "generic":
		return nil, "license: not read for a project CMake fetches"
	}
	return nil, ""
}

// lock reads a JSON lockfile's top-level object once.
func (lr *licenseReader) lock(source string) map[string]json.RawMessage {
	if m, ok := lr.lockJSON[source]; ok {
		return m
	}
	var m map[string]json.RawMessage
	if data, err := os.ReadFile(filepath.Join(lr.root, filepath.FromSlash(source))); err == nil {
		_ = json.Unmarshal(data, &m)
	}
	lr.lockJSON[source] = m
	return m
}

func (lr *licenseReader) npm(d grove.ResolvedDependency, unit string) ([]string, string) {
	if strings.HasSuffix(d.Source, "package-lock.json") && d.Path != "" {
		var pkgs map[string]json.RawMessage
		if json.Unmarshal(lr.lock(d.Source)["packages"], &pkgs) == nil {
			if l := npmLicenses(pkgs[d.Path]); len(l) > 0 {
				return l, ""
			}
		}
	}
	// pnpm and yarn locks record no licenses: the installed copy, at its
	// install path, hoisted, or in pnpm's store.
	var cands []string
	if d.Path != "" {
		cands = append(cands, filepath.Join(unit, filepath.FromSlash(d.Path)))
	}
	cands = append(cands, filepath.Join(unit, "node_modules", d.Name), filepath.Join(lr.root, "node_modules", d.Name))
	for _, base := range []string{unit, lr.root} {
		store, _ := filepath.Glob(filepath.Join(base, "node_modules", ".pnpm", strings.ReplaceAll(d.Name, "/", "+")+"@"+d.Version+"*", "node_modules", d.Name))
		cands = append(cands, store...)
	}
	for _, dir := range cands {
		data, err := os.ReadFile(filepath.Join(dir, "package.json"))
		if err != nil {
			continue
		}
		var v struct {
			Version string `json:"version"`
		}
		if json.Unmarshal(data, &v) != nil || v.Version != d.Version {
			continue
		}
		if l := npmLicenses(data); len(l) > 0 {
			return l, ""
		}
		return nil, "license: the package states none"
	}
	if data := lr.caches.manifest(lr, d, unit); data != nil {
		if l := npmLicenses(data); len(l) > 0 {
			return l, ""
		}
		return nil, "license: the package states none"
	}
	return nil, "license: not recorded in the lockfile, and the package is neither installed nor in a package manager's cache here"
}

// npmLicenses reads package.json's license (an SPDX expression, or the
// older {type} object) or the older licenses list.
func npmLicenses(data []byte) []string {
	var pkg struct {
		License  json.RawMessage `json:"license"`
		Licenses json.RawMessage `json:"licenses"`
	}
	if json.Unmarshal(data, &pkg) != nil {
		return nil
	}
	var s string
	if json.Unmarshal(pkg.License, &s) == nil && strings.TrimSpace(s) != "" {
		return []string{spdxTrimOuter(s)}
	}
	var obj struct {
		Type string `json:"type"`
	}
	if json.Unmarshal(pkg.License, &obj) == nil && obj.Type != "" {
		return []string{obj.Type}
	}
	var list []struct {
		Type string `json:"type"`
	}
	if json.Unmarshal(pkg.Licenses, &list) == nil {
		// npm's documentation rewrites the old list as an OR expression.
		var types []string
		for _, l := range list {
			if t := strings.TrimSpace(l.Type); t != "" {
				types = append(types, t)
			}
		}
		switch len(types) {
		case 0:
			return nil
		case 1:
			return types
		}
		return []string{strings.Join(types, " OR ")}
	}
	if json.Unmarshal(pkg.Licenses, &s) == nil && strings.TrimSpace(s) != "" {
		return []string{strings.TrimSpace(s)}
	}
	return nil
}

// goModCache is GOMODCACHE as the go command defaults it.
func (lr *licenseReader) goModCache() string {
	if c := os.Getenv("GOMODCACHE"); c != "" {
		return c
	}
	if p := os.Getenv("GOPATH"); p != "" {
		return filepath.Join(filepath.SplitList(p)[0], "pkg", "mod")
	}
	return filepath.Join(lr.home, "go", "pkg", "mod")
}

// goEscape is the module cache's case encoding: an upper-case letter is
// "!" and its lower case.
func goEscape(s string) string {
	var b strings.Builder
	for _, r := range s {
		if unicode.IsUpper(r) {
			b.WriteByte('!')
			r = unicode.ToLower(r)
		}
		b.WriteRune(r)
	}
	return b.String()
}

func (lr *licenseReader) goModule(path, version string) ([]string, string) {
	dir := filepath.Join(lr.goModCache(), filepath.FromSlash(goEscape(path))+"@"+goEscape(version))
	if _, err := os.Stat(dir); err != nil {
		return nil, "license: the module is not in the Go module cache"
	}
	return licenseFiles(dir)
}

var licenseFileRe = regexp.MustCompile(`(?i)^(licen[cs]e|copying|unlicense)([-._][^/]*)?$`)

// licenseFiles identifies the license files in a package's directory and
// below it: a file in a subdirectory covers that part of the package, a
// vendored or forked package, and is listed too, with a note naming it;
// one under testdata is named in a note and not counted.
func licenseFiles(dir string) ([]string, string) {
	if _, err := os.Stat(dir); err != nil {
		return nil, "license: the package's files are not readable"
	}
	var ids, unknown, below, testOnly []string
	found := 0
	_ = filepath.WalkDir(dir, func(p string, e os.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if e.IsDir() {
			if p != dir && strings.HasPrefix(e.Name(), ".") {
				return filepath.SkipDir
			}
			return nil
		}
		if !licenseFileRe.MatchString(e.Name()) {
			return nil
		}
		rel, _ := filepath.Rel(dir, p)
		rel = filepath.ToSlash(rel)
		got := classifyLicense(p)
		if rel == "testdata" || strings.HasPrefix(rel, "testdata/") || strings.Contains(rel, "/testdata/") {
			// Test data: not built into anything; named, not counted.
			if len(got) == 0 {
				got = []string{"not recognized"}
			}
			testOnly = append(testOnly, rel+" "+strings.Join(got, ", "))
			return nil
		}
		found++
		if len(got) == 0 {
			unknown = append(unknown, rel)
		}
		if len(got) > 0 && strings.Contains(rel, "/") {
			below = append(below, rel+" "+strings.Join(got, ", "))
		}
		for _, id := range got {
			ids = appendUnique(ids, id)
		}
		return nil
	})
	var notes []string
	if len(below) > 0 {
		notes = append(notes, "license: in subdirectories: "+strings.Join(below, "; "))
	}
	if len(unknown) > 0 {
		// Never drop a license file silently: one not recognized may be
		// another license the package is under.
		notes = append(notes, "license: not recognized by licensecheck: "+strings.Join(unknown, ", "))
	}
	if len(testOnly) > 0 {
		notes = append(notes, "license: in test data, not counted: "+strings.Join(testOnly, "; "))
	}
	if found == 0 {
		notes = append([]string{"license: the package has no license file"}, notes...)
	}
	return ids, strings.Join(notes, "; ")
}

// classifyLicense names the licenses a file's text is, when they cover
// most of it.
func classifyLicense(file string) []string {
	data, err := os.ReadFile(file)
	if err != nil || len(data) == 0 {
		return nil
	}
	if len(data) > 1<<20 {
		data = data[:1<<20]
	}
	cov := licensecheck.Scan(data)
	if cov.Percent < 75 {
		return nil
	}
	var ids []string
	for _, m := range cov.Match {
		if m.ID != "" {
			ids = appendUnique(ids, m.ID)
		}
	}
	return ids
}

var cargoLicenseRe = regexp.MustCompile(`(?m)^\s*license\s*=\s*"([^"]*)"`)
var cargoLicenseFileRe = regexp.MustCompile(`(?m)^\s*license-file\s*=\s*"([^"]*)"`)

func (lr *licenseReader) cargo(name, version string) ([]string, string) {
	home := os.Getenv("CARGO_HOME")
	if home == "" {
		home = filepath.Join(lr.home, ".cargo")
	}
	dirs, _ := filepath.Glob(filepath.Join(home, "registry", "src", "*", name+"-"+version))
	sort.Strings(dirs)
	for _, dir := range dirs {
		data, err := os.ReadFile(filepath.Join(dir, "Cargo.toml"))
		if err != nil {
			continue
		}
		pkg := tomlSection(string(data), "package")
		if m := cargoLicenseRe.FindStringSubmatch(pkg); m != nil && strings.TrimSpace(m[1]) != "" {
			// "MIT/Apache-2.0": Cargo's older way of writing OR.
			return []string{strings.Join(strings.Split(strings.TrimSpace(m[1]), "/"), " OR ")}, ""
		}
		if m := cargoLicenseFileRe.FindStringSubmatch(pkg); m != nil {
			if ids := classifyLicense(filepath.Join(dir, filepath.FromSlash(m[1]))); len(ids) > 0 {
				return ids, ""
			}
			return nil, "license: the license file is not one licensecheck recognizes"
		}
		return nil, "license: the crate states none"
	}
	return nil, "license: the crate is not in Cargo's registry cache"
}

// tomlSection is the text of a TOML table, up to the next table header.
func tomlSection(s, table string) string {
	start := regexp.MustCompile(`(?m)^\s*\[` + regexp.QuoteMeta(table) + `\]\s*$`).FindStringIndex(s)
	if start == nil {
		return ""
	}
	rest := s[start[1]:]
	if next := regexp.MustCompile(`(?m)^\s*\[`).FindStringIndex(rest); next != nil {
		rest = rest[:next[0]]
	}
	return rest
}

func (lr *licenseReader) composer(d grove.ResolvedDependency) ([]string, string) {
	lock := lr.lock(d.Source)
	for _, key := range []string{"packages", "packages-dev"} {
		var pkgs []struct {
			Name    string   `json:"name"`
			License []string `json:"license"`
		}
		if json.Unmarshal(lock[key], &pkgs) != nil {
			continue
		}
		for _, p := range pkgs {
			if p.Name != d.Name {
				continue
			}
			switch len(p.License) {
			case 0:
				return nil, "license: the package states none"
			case 1:
				return []string{p.License[0]}, ""
			}
			// Composer's list is a choice: "the user can choose".
			parts := make([]string, len(p.License))
			for i, l := range p.License {
				parts[i] = l
				if strings.ContainsAny(l, " ") {
					parts[i] = "(" + l + ")"
				}
			}
			return []string{strings.Join(parts, " OR ")}, ""
		}
	}
	return nil, "license: not in composer.lock"
}

func (lr *licenseReader) nuget(name, version string) ([]string, string) {
	root := os.Getenv("NUGET_PACKAGES")
	if root == "" {
		root = filepath.Join(lr.home, ".nuget", "packages")
	}
	id := strings.ToLower(name)
	dir := filepath.Join(root, id, strings.ToLower(version))
	data, err := os.ReadFile(filepath.Join(dir, id+".nuspec"))
	if err != nil {
		return nil, "license: the package is not in the NuGet cache"
	}
	var spec struct {
		License struct {
			Type  string `xml:"type,attr"`
			Value string `xml:",chardata"`
		} `xml:"metadata>license"`
		LicenseURL string `xml:"metadata>licenseUrl"`
	}
	if xml.Unmarshal(data, &spec) != nil {
		return nil, "license: the package's .nuspec is not readable"
	}
	v := strings.TrimSpace(spec.License.Value)
	switch {
	case spec.License.Type == "expression" && v != "":
		return []string{v}, ""
	case spec.License.Type == "file" && v != "":
		if ids := classifyLicense(filepath.Join(dir, filepath.FromSlash(v))); len(ids) > 0 {
			return ids, ""
		}
		return nil, "license: the license file is not one licensecheck recognizes"
	}
	if u := strings.TrimSpace(spec.LicenseURL); u != "" {
		if id := spdxFromName("", u); id != "" {
			return []string{id}, ""
		}
		return nil, "license: stated only as a link, " + u
	}
	return nil, "license: the package states none"
}

func (lr *licenseReader) python(name, version, unit string) ([]string, string) {
	want := pyDistName(name) + "-" + version + ".dist-info"
	var infos []string
	for _, venv := range []string{".venv", "venv"} {
		m, _ := filepath.Glob(filepath.Join(unit, venv, "lib", "python*", "site-packages", "*.dist-info"))
		infos = append(infos, m...)
		m, _ = filepath.Glob(filepath.Join(unit, venv, "Lib", "site-packages", "*.dist-info"))
		infos = append(infos, m...)
	}
	for _, info := range infos {
		if strings.EqualFold(pyDistName(strings.TrimSuffix(filepath.Base(info), "-"+version+".dist-info"))+"-"+version+".dist-info", want) {
			return pythonLicenses(info)
		}
	}
	return nil, "license: the package is not installed in the repository's virtual environment"
}

// pyDistName is a distribution name as dist-info directories spell it.
func pyDistName(n string) string {
	return strings.ToLower(regexp.MustCompile(`[-_.]+`).ReplaceAllString(n, "_"))
}

// pythonLicenses reads an installed distribution's metadata: its
// License-Expression (PEP 639), else a License field that is an SPDX id,
// else its license files, else the License field or the license
// classifiers as names.
func pythonLicenses(info string) ([]string, string) {
	data, err := os.ReadFile(filepath.Join(info, "METADATA"))
	if err != nil {
		return nil, "license: the package's metadata is not readable"
	}
	head, _, _ := strings.Cut(string(data), "\n\n") // the body is the long description
	var expr, field string
	var classifiers []string
	for _, line := range strings.Split(head, "\n") {
		k, v, ok := strings.Cut(line, ": ")
		if !ok {
			continue
		}
		v = strings.TrimSpace(v)
		switch k {
		case "License-Expression":
			expr = v
		case "License":
			field = v
		case "Classifier":
			if c, ok := strings.CutPrefix(v, "License :: "); ok {
				parts := strings.Split(c, " :: ")
				classifiers = appendUnique(classifiers, parts[len(parts)-1])
			}
		}
	}
	switch {
	case expr != "":
		return []string{spdxTrimOuter(expr)}, ""
	case spdxLicenseIDs[field] || spdxExpression(field):
		return []string{field}, ""
	}
	ids, note := licenseFiles(info)
	if note == "license: the package has no license file" {
		note = ""
	}
	if len(ids) > 0 {
		return ids, note
	}
	if field != "" && len(field) <= 80 && !strings.Contains(field, "\n") {
		if id := spdxFromName(field, ""); id != "" {
			field = id
		}
		return []string{field}, note
	}
	if len(classifiers) > 0 {
		var out []string
		for _, c := range classifiers {
			if id := spdxFromName(c, ""); id != "" {
				c = id
			}
			out = appendUnique(out, c)
		}
		return out, note
	}
	if note != "" {
		return nil, note
	}
	return nil, "license: the package states none"
}

// pomFile is what the license walk reads of a POM.
type pomFile struct {
	Parent struct {
		GroupID    string `xml:"groupId"`
		ArtifactID string `xml:"artifactId"`
		Version    string `xml:"version"`
	} `xml:"parent"`
	Licenses []struct {
		Name string `xml:"name"`
		URL  string `xml:"url"`
	} `xml:"licenses>license"`
}

// parsePOM reads a POM in the encodings POMs declare: UTF-8, and the
// single-byte ISO-8859-1 and windows-1252 (many Apache parent POMs).
func parsePOM(data []byte) (pomFile, error) {
	var pom pomFile
	dec := xml.NewDecoder(bytes.NewReader(data))
	dec.CharsetReader = pomCharsetReader
	err := dec.Decode(&pom)
	return pom, err
}

// pomCharsetReader reads the encodings POMs declare besides UTF-8.
func pomCharsetReader(charset string, in io.Reader) (io.Reader, error) {
	switch strings.ToLower(charset) {
	case "utf-8", "utf8", "us-ascii", "ascii":
		return in, nil
	case "iso-8859-1", "iso8859-1", "latin1", "latin-1", "windows-1252", "cp1252":
		b, err := io.ReadAll(in)
		if err != nil {
			return nil, err
		}
		// Each byte is the code point (windows-1252's 0x80-0x9F
		// differ only in punctuation, never in what is read here).
		r := make([]rune, len(b))
		for i, c := range b {
			r[i] = rune(c)
		}
		return strings.NewReader(string(r)), nil
	}
	return nil, fmt.Errorf("encoding %q", charset)
}

// jarLicenses reads a jar's licenses from its POM: the copy inside the jar,
// else the .pom beside it; a POM stating none inherits its parent's, which
// is read from the local Maven repository or Gradle's cache the jar is in,
// else the default ones (Maven's model: a child's licenses replace its
// parent's).
func (lr *licenseReader) jarLicenses(jar, group, artifact, version string) ([]string, string) {
	var data []byte
	if group != "" && artifact != "" {
		if zr, err := zip.OpenReader(jar); err == nil {
			for _, f := range zr.File {
				if f.Name == "META-INF/maven/"+group+"/"+artifact+"/pom.xml" {
					if rc, err := f.Open(); err == nil {
						data, _ = io.ReadAll(io.LimitReader(rc, 4<<20))
						rc.Close()
					}
					break
				}
			}
			zr.Close()
		}
	}
	if data == nil {
		data, _ = os.ReadFile(strings.TrimSuffix(jar, ".jar") + ".pom")
	}
	repos := lr.pomRepositories(jar, group, artifact, version)
	if data == nil && group != "" && artifact != "" && version != "" {
		// Gradle's cache keeps the POM in another hash directory than the
		// jar (files-2.1/g/a/v/<sha1>/a-v.pom).
		for _, r := range repos {
			if data = r(group, artifact, version); data != nil {
				break
			}
		}
	}
	if data == nil {
		return nil, "license: the jar has no POM"
	}
	seen := map[string]bool{}
	for depth := 0; depth < 16; depth++ {
		pom, err := parsePOM(data)
		if err != nil {
			return nil, "license: a POM is not readable: " + err.Error()
		}
		if len(pom.Licenses) > 0 {
			var out []string
			for _, l := range pom.Licenses {
				n := strings.TrimSpace(l.Name)
				if id := spdxFromName(n, l.URL); id != "" {
					n = id
				}
				if strings.Contains(n, "${") {
					return nil, "license: named by a property, " + n
				}
				if n == "" {
					n = strings.TrimSpace(l.URL)
				}
				out = appendUnique(out, n)
			}
			return out, ""
		}
		p := pom.Parent
		if p.ArtifactID == "" {
			return nil, "license: the POM and its parents state none"
		}
		coord := p.GroupID + ":" + p.ArtifactID + ":" + p.Version
		if strings.Contains(coord, "${") || p.GroupID == "" || p.Version == "" {
			return nil, "license: the parent POM's coordinates are not literal, " + coord
		}
		if seen[coord] {
			return nil, "license: the parent POMs form a cycle at " + coord
		}
		seen[coord] = true
		data = nil
		for _, r := range repos {
			if b := r(p.GroupID, p.ArtifactID, p.Version); b != nil {
				data = b
				break
			}
		}
		if data == nil {
			return nil, "license: parent POM " + coord + " is not in the local Maven repository or Gradle cache"
		}
	}
	return nil, "license: the parent POM chain is deeper than 16"
}

// pomRepositories are the places a parent POM is looked up: the Maven
// repository or Gradle cache the jar itself is in, then the defaults.
func (lr *licenseReader) pomRepositories(jar, group, artifact, version string) []func(g, a, v string) []byte {
	maven := func(root string) func(g, a, v string) []byte {
		return func(g, a, v string) []byte {
			b, _ := os.ReadFile(filepath.Join(root, filepath.FromSlash(strings.ReplaceAll(g, ".", "/")), a, v, a+"-"+v+".pom"))
			return b
		}
	}
	gradle := func(root string) func(g, a, v string) []byte {
		return func(g, a, v string) []byte {
			m, _ := filepath.Glob(filepath.Join(root, g, a, v, "*", a+"-"+v+".pom"))
			sort.Strings(m)
			for _, f := range m {
				if b, err := os.ReadFile(f); err == nil {
					return b
				}
			}
			return nil
		}
	}
	var out []func(g, a, v string) []byte
	slash := filepath.ToSlash(jar)
	if group != "" && artifact != "" && version != "" {
		if i := strings.Index(slash, "/"+strings.ReplaceAll(group, ".", "/")+"/"+artifact+"/"+version+"/"); i > 0 {
			out = append(out, maven(filepath.FromSlash(slash[:i])))
		}
		if i := strings.Index(slash, "/files-2.1/"+group+"/"+artifact+"/"+version+"/"); i > 0 {
			out = append(out, gradle(filepath.FromSlash(slash[:i+len("/files-2.1")])))
		}
	}
	gradleHome := os.Getenv("GRADLE_USER_HOME")
	if gradleHome == "" {
		gradleHome = filepath.Join(lr.home, ".gradle")
	}
	return append(out, maven(filepath.Join(lr.home, ".m2", "repository")),
		gradle(filepath.Join(gradleHome, "caches", "modules-2", "files-2.1")))
}

var spdxLower = func() map[string]string {
	m := make(map[string]string, len(spdxLicenseIDs))
	for id := range spdxLicenseIDs {
		m[strings.ToLower(id)] = id
	}
	return m
}()

// spdxFromName maps the license names and URLs packages commonly state to
// an SPDX id; "" when it is not one of those. The URL is tried first: it
// varies less than the name.
func spdxFromName(name, url string) string {
	if spdxLicenseIDs[name] {
		return name
	}
	u := strings.ToLower(strings.TrimSpace(url))
	u = strings.TrimSuffix(strings.TrimSuffix(strings.TrimSuffix(u, "/"), ".txt"), ".php")
	u = strings.TrimSuffix(strings.TrimSuffix(u, ".html"), ".htm")
	for _, p := range []struct{ frag, id string }{
		{"apache.org/licenses/license-2.0", "Apache-2.0"},
		{"eclipse.org/legal/epl-v20", "EPL-2.0"}, {"eclipse.org/legal/epl-2.0", "EPL-2.0"},
		{"eclipse.org/legal/epl-v10", "EPL-1.0"}, {"eclipse.org/org/documents/epl-v10", "EPL-1.0"},
		{"eclipse.org/org/documents/edl-v10", "BSD-3-Clause"},
		{"mozilla.org/mpl/2.0", "MPL-2.0"},
	} {
		if strings.Contains(u, p.frag) {
			return p.id
		}
	}
	// A GPL-family link does not say "only" or "or later": not mapped.
	for _, prefix := range []string{"opensource.org/licenses/", "spdx.org/licenses/", "licenses.nuget.org/"} {
		if i := strings.Index(u, prefix); i >= 0 {
			if id, ok := spdxLower[u[i+len(prefix):]]; ok {
				return id
			}
			if u[i+len(prefix):] == "mit-license" {
				return "MIT"
			}
		}
	}
	n := strings.ToLower(strings.Join(strings.Fields(strings.NewReplacer("(", " ", ")", " ").Replace(name)), " "))
	if id, ok := spdxLower[n]; ok {
		return id
	}
	switch n {
	case "apache license, version 2.0", "the apache software license, version 2.0", "apache license 2.0", "apache 2.0",
		"apache 2", "apache license version 2.0", "the apache license, version 2.0", "asl 2.0", "asl, version 2",
		"apache software license - version 2.0", "apache software license 2.0", "apache software license, version 2.0",
		"apache license, version 2", "apache-2", "apache license v2.0", "apache v2", "apache license 2":
		return "Apache-2.0"
	case "mit license", "the mit license", "the mit license mit", "mit license mit":
		return "MIT"
	case "isc license iscl":
		return "ISC"
	case "mozilla public license 2.0 mpl 2.0":
		return "MPL-2.0"
	case "eclipse public license - v 2.0", "eclipse public license 2.0", "epl 2.0", "eclipse public license v2.0", "eclipse public license - version 2.0":
		return "EPL-2.0"
	case "eclipse public license - v 1.0", "eclipse public license 1.0", "epl 1.0", "eclipse public license v1.0", "eclipse public license - version 1.0":
		return "EPL-1.0"
	case "bsd 3-clause license", "the bsd 3-clause license", "new bsd license", "revised bsd license", "bsd 3-clause", "3-clause bsd license", "the new bsd license", "bsd-3-clause license":
		return "BSD-3-Clause"
	case "bsd 2-clause license", "the bsd 2-clause license", "simplified bsd license", "bsd 2-clause", "2-clause bsd license", "bsd-2-clause license":
		return "BSD-2-Clause"
	case "mozilla public license 2.0", "mozilla public license, version 2.0", "mpl 2.0":
		return "MPL-2.0"
	case "the unlicense", "unlicense":
		return "Unlicense"
	case "isc license":
		return "ISC"
	case "cc0", "cc0 1.0 universal", "public domain, per creative commons cc0":
		return "CC0-1.0"
	}
	return spdxFamilyName(n)
}

var (
	reGNUName = regexp.MustCompile(`^(?:the )?(?:gnu )?(lesser |library )?(affero )?(general public license|gpl|lgpl|agpl)(?: license)?,?\s*(?:-\s*)?(?:v|version\s*|-)?\s*(\d)(?:\.(\d))?(\+|\s*or later|\s*or any later version|\s*or \(at your option\) any later version|\s*only)?(?:\s*(?:with|w/|\+)\s*(.+))?$`)
	reMPLName = regexp.MustCompile(`^(?:mozilla public license|mpl),?\s*(?:v|version\s*)?\s*(\d\.\d)$`)
	reOFLName = regexp.MustCompile(`^(?:sil )?(?:open font license|openfont|ofl)[\s,-]*(?:v|version\s*)?\s*(\d\.\d)$`)
)

// spdxFamilyName maps a GNU, MPL or OFL license named by family and
// version (LGPL 2.1, GPL2 w/ CPE, GNU Lesser General Public License
// Version 3, MPL 1.1, Openfont-1.1). A GNU name that says neither "only"
// nor "or later" is SPDX's deprecated id for the version (LGPL-2.1), which
// says just that. n is lower case.
func spdxFamilyName(n string) string {
	if m := reMPLName.FindStringSubmatch(n); m != nil && spdxLicenseIDs["MPL-"+m[1]] {
		return "MPL-" + m[1]
	}
	if m := reOFLName.FindStringSubmatch(n); m != nil && spdxLicenseIDs["OFL-"+m[1]] {
		return "OFL-" + m[1]
	}
	m := reGNUName.FindStringSubmatch(n)
	if m == nil {
		return ""
	}
	family := "GPL"
	switch {
	case m[2] != "" || m[3] == "agpl":
		family = "AGPL"
	case m[1] != "" || m[3] == "lgpl":
		family = "LGPL"
	}
	minor := m[5]
	if minor == "" {
		minor = "0"
	}
	id := family + "-" + m[4] + "." + minor
	switch s := strings.TrimSpace(m[6]); {
	case s == "only":
		id += "-only"
	case s != "":
		id += "-or-later"
	}
	if !spdxLicenseIDs[id] {
		return ""
	}
	switch e := m[7]; {
	case e == "":
		return id
	case strings.Contains(e, "classpath") || strings.TrimSpace(e) == "cpe":
		return id + " WITH Classpath-exception-2.0"
	case strings.Contains(e, "universal foss"):
		return id + " WITH Universal-FOSS-exception-1.0"
	}
	return ""
}

// spdxTrimOuter drops parentheses around a whole expression: (MIT OR
// CC0-1.0) is MIT OR CC0-1.0.
func spdxTrimOuter(s string) string {
	for {
		s = strings.TrimSpace(s)
		if len(s) < 2 || s[0] != '(' || s[len(s)-1] != ')' {
			return s
		}
		depth := 0
		for i, r := range s {
			switch r {
			case '(':
				depth++
			case ')':
				depth--
			}
			if depth == 0 && i < len(s)-1 {
				return s // the first group closes before the end: (A) OR (B)
			}
		}
		s = s[1 : len(s)-1]
	}
}

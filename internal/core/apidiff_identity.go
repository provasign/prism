package core

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"encoding/xml"
	"os"
	"path"
	"regexp"
	"strings"
)

// A package's identity is how importers name it: a Go module path, an npm
// package name, Maven coordinates, a crate or Python project name. Changing
// it breaks every importer even when no exported symbol changes (Prism
// v2.0.0's move to github.com/provasign/prism/v2 changed no symbol), so
// api-diff reports it as a breaking change of its own kind.

// apiIdentityManifests maps a manifest's file name to what it names and how
// to read that name.
var apiIdentityManifests = map[string]struct {
	what  string
	parse func([]byte) string
}{
	"go.mod":         {"Go module path", goModulePath},
	"package.json":   {"npm package name", npmPackageName},
	"pom.xml":        {"Maven coordinates", mavenCoordinates},
	"Cargo.toml":     {"crate name", func(b []byte) string { return tomlSectionString(b, "package", "name") }},
	"pyproject.toml": {"Python project name", pyprojectName},
}

// identities compares the identity each changed manifest declares at base with
// the one in the working tree. A manifest new since base or one that declares
// no identity on either side is not a change.
func (d *apiDiffer) identities(ctx context.Context, files []string) {
	for _, f := range files {
		m, ok := apiIdentityManifests[path.Base(f)]
		if !ok {
			continue
		}
		abs, _, err := safePathWithinRoot(d.h.Root, f)
		if err != nil {
			continue
		}
		now, err := os.ReadFile(abs)
		if err != nil {
			continue
		}
		old, err := d.diff.git.show(ctx, f)
		if err != nil {
			d.res.Unverified = append(d.res.Unverified, err.Error())
			continue
		}
		before, after := m.parse(old), m.parse(now)
		if before == "" || after == "" || before == after {
			continue
		}
		d.res.Breaking = append(d.res.Breaking, APIChange{Kind: "identity", Symbol: m.what, File: f, Before: before, After: after})
	}
}

var goModuleLine = regexp.MustCompile(`(?m)^\s*module\s+"?([^\s"/]+[^\s"]*)"?\s*(//.*)?$`)

func goModulePath(b []byte) string {
	if m := goModuleLine.FindSubmatch(b); m != nil {
		return string(m[1])
	}
	return ""
}

func npmPackageName(b []byte) string {
	var p struct {
		Name string `json:"name"`
	}
	if json.Unmarshal(b, &p) != nil {
		return ""
	}
	return p.Name
}

// mavenCoordinates is groupId:artifactId; a module that inherits its groupId
// from <parent> takes the parent's.
func mavenCoordinates(b []byte) string {
	var p struct {
		GroupID    string `xml:"groupId"`
		ArtifactID string `xml:"artifactId"`
		Parent     struct {
			GroupID string `xml:"groupId"`
		} `xml:"parent"`
	}
	if len(b) == 0 || xml.Unmarshal(b, &p) != nil || p.ArtifactID == "" {
		return ""
	}
	g := strings.TrimSpace(p.GroupID)
	if g == "" {
		g = strings.TrimSpace(p.Parent.GroupID)
	}
	return g + ":" + strings.TrimSpace(p.ArtifactID)
}

func pyprojectName(b []byte) string {
	if n := tomlSectionString(b, "project", "name"); n != "" {
		return n
	}
	return tomlSectionString(b, "tool.poetry", "name")
}

// tomlSectionString reads `key = "value"` directly under [section]. It is
// enough for a manifest's name; it is not a TOML parser.
func tomlSectionString(b []byte, section, key string) string {
	in := false
	sc := bufio.NewScanner(bytes.NewReader(b))
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if strings.HasPrefix(line, "[") {
			in = strings.Trim(line, "[] \t") == section
			continue
		}
		if !in {
			continue
		}
		k, v, ok := strings.Cut(line, "=")
		if !ok || strings.TrimSpace(k) != key {
			continue
		}
		v = strings.TrimSpace(v)
		if i := strings.Index(v, "#"); i > 0 && (v[0] != '"' && v[0] != '\'') {
			v = strings.TrimSpace(v[:i])
		}
		if len(v) >= 2 && (v[0] == '"' || v[0] == '\'') {
			if j := strings.IndexByte(v[1:], v[0]); j >= 0 {
				return v[1 : j+1]
			}
		}
		return ""
	}
	return ""
}

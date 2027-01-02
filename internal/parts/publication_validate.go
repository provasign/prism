package parts

import (
	"errors"
	"io/fs"
	"path"
	"regexp"
	"strings"

	"github.com/provasign/grove/pkg/backend"
)

func publicName(name string) bool {
	return name != "" && !strings.ContainsAny(name, "\x00\t\r\n\\") && !strings.HasPrefix(name, "/") && !strings.Contains(name, "../") && !knownToken.MatchString(name)
}

func (v *publicationView) allowed(name string) bool {
	if len(name) > 4096 || !fs.ValidPath(name) || name == "." || strings.ContainsAny(name, "\\:\x00\r\n\t") {
		return false
	}
	for p := name; p != "."; p = path.Dir(p) {
		if v.rules.deny(p, p != name) {
			return false
		}
	}
	return true
}

func validateMetadata(m Manifest) error {
	previous := ""
	for _, p := range m.Parts {
		if !publicName(p.Name) || p.Name <= previous || p.Files < 1 || p.Files > maxObject || p.Symbols < 0 || p.Symbols > maxObject || p.Edges < 0 || p.Edges > maxObject {
			return errors.New("invalid public part metadata")
		}
		previous = p.Name
	}
	if j := m.Java; j != nil {
		if !publicName(j.Toolchain) || j.JavaFiles < 0 || j.JavaFiles > maxObject {
			return errors.New("invalid Java metadata")
		}
		for _, t := range j.Targets {
			if !publicName(t.Task) || t.Files > maxObject {
				return errors.New("invalid Java task")
			}
		}
	}
	if n := m.Native; n != nil {
		if n.LocalSymbols > maxObject {
			return errors.New("invalid local symbol count")
		}
		for _, t := range n.Targets {
			if !publicName(t.Name) || t.Files > maxObject {
				return errors.New("invalid native task")
			}
		}
	}
	return nil
}

var position = regexp.MustCompile(`^[1-9][0-9]{0,9}:[1-9][0-9]{0,9}$`)

func (v *publicationView) validateRecords(out any) error {
	switch data := out.(type) {
	case *[]textFile:
		for _, f := range *data {
			if !v.allowed(f.Path) || int64(len(f.Data)) > backend.MaxFile {
				return errors.New("excluded or oversized text record")
			}
		}
	case *[]record:
		prev := ""
		for _, f := range *data {
			if !v.allowed(f.Source.Path) || f.Source.Path <= prev {
				return errors.New("excluded or unordered source record")
			}
			prev = f.Source.Path
			for _, sym := range f.Symbols {
				if sym.FilePath != f.Source.Path || !strings.HasPrefix(sym.ID, sym.FilePath+"::") ||
					sym.BlobSHA == "" || !strings.Contains(sym.ID, "@"+sym.BlobSHA) ||
					sym.Name == "" || sym.Kind == "" || sym.Language == "" || sym.Span.Start < 1 || sym.Span.End < sym.Span.Start {
					return errors.New("invalid public symbol")
				}
			}
		}
	case *[]backend.Edge:
		for _, e := range *data {
			if e.From == "" || e.To == "" || e.Confidence < 0 || e.Confidence > 1 {
				return errors.New("invalid public link")
			}
			switch e.Type {
			case "defines", "imports", "calls", "extends", "implements", "uses-type", "tests", "contains",
				"overrides", "reads", "writes", "redefines", "binds-dataset":
			default:
				if !backend.Marker(e.Type) {
					return errors.New("unknown public link kind")
				}
			}
			if strings.HasPrefix(e.To, "raw:") && !strings.HasPrefix(e.To, "raw:import:") && !strings.HasPrefix(e.To, "raw:file:") {
				return errors.New("invalid raw link target")
			}
			if file, ok := strings.CutPrefix(e.To, "raw:file:"); ok && !v.allowed(file) {
				return errors.New("link to an excluded file")
			}
		}
	case *[]Definition:
		for _, d := range *data {
			if !v.allowed(d.File) || d.ID == "" || d.Name == "" || d.Line <= 0 {
				return errors.New("invalid public local")
			}
		}
	case *javaOutput:
		for _, slot := range data.Slots {
			if slot != "" && !v.javaTasks[slot] {
				return errors.New("invalid Java slot")
			}
		}
		for line := range strings.Lines(string(data.Facts)) {
			row := strings.SplitN(strings.TrimSuffix(line, "\n"), "\t", 6)
			if len(row) != 5 || !strings.HasSuffix(line, "\n") || !position.MatchString(row[2]) || !strings.Contains(row[3], "#") || row[4] == "" || strings.ContainsAny(line, "\x00\r") {
				return errors.New("malformed Java record")
			}
			if row[0] == "D" && !v.allowed(row[1]) || row[0] == "C" && !strings.Contains(row[1], "#") {
				return errors.New("invalid Java record owner")
			}
		}
	}
	return nil
}

func (v *publicationView) validateNative(a nativeEvidence) error {
	for _, c := range a.Calls {
		if !position.MatchString(c.Pos) {
			return errors.New("invalid native call position")
		}
		for _, loc := range []nativeLoc{c.From, c.To} {
			if !v.allowed(loc.File) || loc.Name == "" || loc.Line < 1 || loc.LocalColumn < 0 {
				return errors.New("invalid native location")
			}
		}
	}
	return nil
}

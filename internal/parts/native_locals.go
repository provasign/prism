package parts

import (
	"fmt"
	"path"
	"regexp"
	"strings"
)

// Debug information identifies C++ specializations by their instantiated
// names. Recover an ordinary source identifier only for a balanced suffix.
// Operators, anonymous lambdas and qualified spellings are deliberately left
// alone. The mapper still requires a unique symbol in the same file and span.
var plainIdentifier = regexp.MustCompile("^[a-zA-Z_][a-zA-Z0-9_]*$")

func cppLocation(file string) bool {
	switch path.Ext(file) {
	case ".cpp", ".cc", ".cxx", ".C", ".h", ".hpp", ".hxx", ".hh", ".inl":
		return true
	}
	return false
}

func sourceName(loc nativeLoc) string {
	if !cppLocation(loc.File) {
		return loc.Name
	}
	base, tail, ok := strings.Cut(loc.Name, "<")
	if !ok || !plainIdentifier.MatchString(base) || base == "operator" {
		return loc.Name
	}
	depth := 1
	for i, r := range tail {
		switch r {
		case '<':
			depth++
		case '>':
			depth--
		}
		if depth == 0 && i != len(tail)-1 {
			return loc.Name
		}
	}
	if depth != 0 {
		return loc.Name
	}
	return base
}

func localDefinition(part string, loc nativeLoc) (Definition, bool) {
	lang := "typescript"
	switch path.Ext(loc.File) {
	case ".js", ".jsx", ".cjs", ".mjs":
		lang = "javascript"
	case ".ts", ".tsx", ".cts", ".mts":
	default:
		return Definition{}, false
	}
	d := Definition{File: loc.File, Part: part, Name: loc.Name, Line: loc.Line, Language: lang, Kind: "function"}
	d.ID = fmt.Sprintf("local:%s::%s@%d:%d", loc.File, loc.Name, loc.Line, loc.LocalColumn)
	return d, true
}

// Keep local declarations outside structural extraction packs. They exist only
// for this overlay and need no language toolchain on a pinned replica.
func (s *Store) localDefinitions(n *NativeSnapshot) ([]Definition, error) {
	if n == nil || n.LocalObject == "" {
		return nil, nil
	}
	var defs []Definition
	if err := s.unpack(n.LocalObject, &defs); err != nil {
		return nil, err
	}
	if len(defs) != n.LocalSymbols {
		return nil, fmt.Errorf("incorrect local symbol count")
	}
	return defs, nil
}

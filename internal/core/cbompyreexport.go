package core

import (
	"regexp"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/provasign/prism/v2/internal/grove"
)

// Python modules a repository re-exports: one of its own modules imports a
// cryptography module (often only for type checkers, binding it lazily at
// run time) and other files import the name from there:
//
//	# allauth/core/internal/deferred.py
//	if TYPE_CHECKING:
//	    import jwt
//	else:
//	    jwt = LazyModule("jwt")
//
//	# elsewhere
//	from allauth.core.internal.deferred import jwt
//	jwt.encode(claims, key, algorithm="RS256")
//
// The index resolves jwt to the repository's module and records no call
// into PyJWT; these calls are read by name, as calls into the module the
// re-exporting file imports.

var rePyImportName = regexp.MustCompile(`^\s*import\s+([A-Za-z_][A-Za-z0-9_]*)(?:\s+as\s+([A-Za-z_][A-Za-z0-9_]*))?\s*(?:#.*)?$`)

// pyReexported returns the calls into re-exported cryptography modules the
// index did not record.
func (b *cbomBuild) pyReexported(refs []grove.ExternalRef) []grove.ExternalRef {
	if b.flow == nil {
		b.flow = newCBOMFlow(b)
	}
	files := b.pythonFiles()
	if len(files) == 0 {
		return nil
	}
	// module path -> file, with and without a leading src/ directory.
	byModule := map[string]string{}
	for _, f := range files {
		m := strings.TrimSuffix(strings.TrimSuffix(f, ".py"), "/__init__")
		m = strings.ReplaceAll(m, "/", ".")
		byModule[m] = f
		if rest, ok := strings.CutPrefix(m, "src."); ok {
			byModule[rest] = f
		}
	}
	// file -> the cryptography modules it binds by a plain import (name ->
	// module).
	exported := map[string]map[string]string{}
	exports := func(f string) map[string]string {
		if e, ok := exported[f]; ok {
			return e
		}
		e := map[string]string{}
		for _, l := range b.flow.source(f) {
			m := rePyImportName.FindStringSubmatch(string(l))
			if m == nil || !pyCryptoModules[m[1]] && !josePy[m[1]] {
				continue
			}
			local := m[1]
			if m[2] != "" {
				local = m[2]
			}
			e[local] = m[1]
		}
		exported[f] = e
		return e
	}
	have := map[string]bool{}
	for _, r := range refs {
		if strings.HasPrefix(r.Key, "py:") {
			have[r.File+"\x00"+strconv.Itoa(r.Line)+"\x00"+cryptoRuleKey(r.Key)] = true
		}
	}
	var out []grove.ExternalRef
	for _, file := range files {
		if b.noTests && cbomTestPath(file) {
			continue
		}
		lines := b.flow.source(file)
		local := map[string]string{} // a name this file imported -> the cryptography module it is
		for i := 0; i < len(lines); i++ {
			m := rePyFromImport.FindStringSubmatch(string(lines[i]))
			if m == nil {
				continue
			}
			src, ok := byModule[m[1]]
			if !ok || src == file {
				continue
			}
			names := m[2]
			if strings.Contains(names, "(") {
				for !strings.Contains(names, ")") && i+1 < len(lines) {
					i++
					names += " " + string(lines[i])
				}
			}
			for _, part := range strings.Split(strings.NewReplacer("(", " ", ")", " ", "\\", " ").Replace(names), ",") {
				f := strings.Fields(strings.SplitN(part, "#", 2)[0])
				name, as := "", ""
				switch {
				case len(f) == 1:
					name, as = f[0], f[0]
				case len(f) >= 3 && f[1] == "as":
					name, as = f[0], f[2]
				}
				if mod, ok := exports(src)[name]; ok {
					local[as] = mod
				}
			}
		}
		if len(local) == 0 {
			continue
		}
		code := pyCodeLines(lines)
		for i, l := range code {
			for _, loc := range rePyNameChain.FindAllStringIndex(l, -1) {
				if loc[0] > 0 && (l[loc[0]-1] == '.' || identRune(rune(l[loc[0]-1]))) {
					continue
				}
				if !strings.HasPrefix(strings.TrimLeft(l[loc[1]:], " \t"), "(") {
					continue
				}
				head, rest, ok := strings.Cut(l[loc[0]:loc[1]], ".")
				mod := local[head]
				if !ok || mod == "" {
					continue
				}
				key := "py:" + mod + "#" + rest
				if !cryptoScope(key) {
					continue
				}
				if _, known := classifyCrypto(key); !known {
					continue
				}
				line := i + 1
				k := file + "\x00" + strconv.Itoa(line) + "\x00" + cryptoRuleKey(key)
				if have[k] {
					continue
				}
				have[k] = true
				attr := rest[strings.LastIndexByte(rest, '.')+1:] // the called name: where its arguments are read
				col := utf8.RuneCountInString(l[:loc[1]-len(attr)]) + 1
				from, _ := b.pyScopeAt(file, line)
				out = append(out, grove.ExternalRef{Key: key, File: file, Line: line, Col: col, From: from})
			}
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].File != out[j].File {
			return out[i].File < out[j].File
		}
		return out[i].Line < out[j].Line
	})
	return out
}

// pythonFiles: the repository's Python files.
func (b *cbomBuild) pythonFiles() []string {
	if b.pyFiles == nil {
		b.pyFiles = []string{}
		for _, f := range cbomRepoFiles(b.root) {
			if strings.HasSuffix(f, ".py") && (!b.noTests || !cbomTestPath(f)) && (b.scope == nil || b.scope.leftOut(f) == "") {
				b.pyFiles = append(b.pyFiles, f)
			}
		}
	}
	return b.pyFiles
}

// Package sensitive names the files whose contents Prism does not hand to
// an agent unless asked: credentials, keys, environment files (SEC-03).
// A search still reports a match in them (path and line), so a text search
// keeps ripgrep's semantics; only the line text is withheld.
package sensitive

import (
	"path"
	"slices"
	"strings"
	"sync"

	"github.com/provasign/prism/v2/internal/config"
)

// Defaults are matched against the base name, case-insensitively.
var Defaults = []string{
	".env", ".env.*", "*.env", "*.pem", "*.key", "id_rsa*", "id_dsa*", "id_ecdsa*", "id_ed25519*",
	"*.p12", "*.pfx", "*.jks", "*.keystore", ".npmrc", ".pypirc", ".netrc", "_netrc",
	"credentials", "credentials.*", "secrets.*", "*.secret", ".htpasswd", "*.kdbx",
}

var (
	mu    sync.RWMutex
	extra []string
	named = map[string]func(rel string) bool{} // by repository
)

// Add appends patterns from prism.yaml (sensitive_paths:). Additive only:
// a repository cannot remove a default.
func Add(patterns ...string) {
	mu.Lock()
	defer mu.Unlock()
	for _, p := range patterns {
		if p = strings.TrimSpace(p); p != "" && !slices.Contains(extra, p) {
			extra = append(extra, p)
		}
	}
}

// AddRepo adds the files that the settings in the folders of the repository at
// root name. internal/policy reads those, and depends on this package.
func AddRepo(root string, names func(rel string) bool) {
	mu.Lock()
	defer mu.Unlock()
	if named[root] == nil {
		named[root] = names
	}
}

// Match reports whether a repository path is sensitive.
func Match(rel string) bool { return ByDefault(rel) || Named(rel) }

// Named is Match without the names that are sensitive by themselves. Of a file
// that somebody names no text is shown, code or not. By its name alone
// secrets.go is sensitive too, and yet a question about one of its functions
// is answered with the function.
func Named(rel string) bool {
	mu.RLock()
	defer mu.RUnlock()
	if MatchAny(rel, extra) {
		return true
	}
	for _, names := range named {
		if names(rel) {
			return true
		}
	}
	return false
}

// ByDefault is Match without the patterns of anybody's settings.
func ByDefault(rel string) bool {
	base := strings.ToLower(path.Base(strings.ReplaceAll(rel, "\\", "/")))
	switch base {
	case ".env.example", ".env.sample", ".env.template":
		return false // templates carry no secrets by convention
	}
	return slices.ContainsFunc(Defaults, func(p string) bool { ok, _ := path.Match(p, base); return ok })
}

// MatchAny is Match with patterns of one's own, which mean what they mean in
// a .gitignore (see config.MatchPathPattern). What somebody names is sensitive, a template
// too.
func MatchAny(rel string, patterns []string) bool {
	if len(patterns) == 0 {
		return false
	}
	rel = strings.TrimPrefix(path.Clean("/"+strings.ReplaceAll(rel, "\\", "/")), "/")
	return slices.ContainsFunc(patterns, func(text string) bool { return config.MatchPathPattern(text, rel) })
}

// Withheld is the text that replaces a sensitive line or file.
const Withheld = "[withheld: sensitive file; read or search with --include-sensitive (MCP include_sensitive=true) shows it]"

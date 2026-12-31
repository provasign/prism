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

// Match reports whether a repository path is sensitive.
func Match(rel string) bool {
	mu.RLock()
	defer mu.RUnlock()
	return ByDefault(rel) || MatchAny(rel, extra)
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
const Withheld = "[withheld: sensitive file; --include-sensitive (MCP include_sensitive=true) shows it]"

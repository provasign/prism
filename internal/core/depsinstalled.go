package core

import (
	"encoding/json"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"github.com/provasign/prism/v2/internal/grove"
)

// The TypeScript pass records a reference site only where it resolves the
// import to an installed package. A declared npm dependency that a file
// imports but that is not installed (no node_modules/<name> in the file's
// directory or above it) records no sites, so the language's sites are
// partial, not complete.

// npmPackageOf is the package an import specifier names ("" for a
// relative, absolute or node: one).
func npmPackageOf(spec string) string {
	if spec == "" || strings.HasPrefix(spec, ".") || strings.HasPrefix(spec, "/") || strings.Contains(spec, ":") {
		return ""
	}
	parts := strings.SplitN(spec, "/", 3)
	if strings.HasPrefix(spec, "@") {
		if len(parts) < 2 {
			return ""
		}
		return parts[0] + "/" + parts[1]
	}
	return parts[0]
}

// jsNotInstalled lists, per coverage language (javascript, typescript),
// the declared npm packages its files import that are not installed.
func jsNotInstalled(root string, imports map[string][]string, declared map[string]bool) map[string][]string {
	if len(declared) == 0 {
		return nil
	}
	for _, pnp := range []string{".pnp.cjs", ".pnp.js"} {
		if _, err := os.Stat(filepath.Join(root, pnp)); err == nil {
			return nil // Yarn Plug'n'Play: no node_modules to look for
		}
	}
	seen := map[[2]string]bool{} // dir, package -> installed
	installed := func(dir, pkg string) bool {
		for d := dir; ; d = path.Dir(d) {
			k := [2]string{d, pkg}
			if v, ok := seen[k]; ok {
				return v
			}
			ok := false
			for _, p := range []string{pkg, "@types/" + typesName(pkg)} {
				if _, err := os.Stat(filepath.Join(root, filepath.FromSlash(d), "node_modules", filepath.FromSlash(p))); err == nil {
					ok = true
					break
				}
			}
			if ok || d == "." || d == "/" || d == "" {
				seen[k] = ok
				return ok
			}
		}
	}
	missing := map[string]map[string]bool{}
	for f, specs := range imports {
		l, ok := depsLanguage[strings.ToLower(path.Ext(f))]
		if !ok || l[1] != "js-ts" {
			continue
		}
		for _, s := range specs {
			pkg := npmPackageOf(s)
			if pkg == "" || !declared[pkg] || installed(path.Dir(f), pkg) {
				continue
			}
			if missing[l[0]] == nil {
				missing[l[0]] = map[string]bool{}
			}
			missing[l[0]][pkg] = true
		}
	}
	out := map[string][]string{}
	for lang, set := range missing {
		for p := range set {
			out[lang] = append(out[lang], p)
		}
		sort.Strings(out[lang])
	}
	return out
}

// typesName is the @types package name for pkg (@scope/x -> scope__x).
func typesName(pkg string) string {
	if s, p, ok := strings.Cut(strings.TrimPrefix(pkg, "@"), "/"); ok && strings.HasPrefix(pkg, "@") {
		return s + "__" + p
	}
	return pkg
}

// notInstalledDetail says which packages are missing, naming the first few.
func notInstalledDetail(pkgs []string) string {
	names := pkgs
	more := ""
	if len(names) > 5 {
		names, more = names[:5], " and "+strconv.Itoa(len(pkgs)-5)+" more"
	}
	noun := "packages are"
	if len(pkgs) == 1 {
		noun = "package is"
	}
	return strconv.Itoa(len(pkgs)) + " imported " + noun + " not installed (no node_modules): references into " +
		strings.Join(names, ", ") + more + " are not recorded; install the packages, then re-index"
}

// markNotInstalled turns a complete JavaScript or TypeScript coverage row
// partial when its files import declared packages that are not installed.
func markNotInstalled(root string, cov []DepsCoverage, imports map[string][]string) {
	need := false
	for _, c := range cov {
		if (c.Language == "javascript" || c.Language == "typescript") && c.State == "complete" {
			need = true
		}
	}
	if !need {
		return
	}
	declared := map[string]bool{}
	for _, d := range grove.ResolvedDependencies(root) {
		if d.Ecosystem == "npm" && !d.Local {
			declared[d.Name] = true
		}
	}
	// The repository's own packages (a workspace's, a monorepo's) are not
	// dependencies: the package.json of any directory holding indexed
	// files, or above one, names one.
	dirs := map[string]bool{}
	for f := range imports {
		for d := path.Dir(f); !dirs[d]; d = path.Dir(d) {
			dirs[d] = true
			if d == "." || d == "/" {
				break
			}
		}
	}
	for dir := range dirs {
		if name := packageJSONName(filepath.Join(root, filepath.FromSlash(dir), "package.json")); name != "" {
			delete(declared, name)
		}
	}
	missing := jsNotInstalled(root, imports, declared)
	for i, c := range cov {
		if pkgs := missing[c.Language]; len(pkgs) > 0 && c.State == "complete" {
			cov[i].State = "partial"
			cov[i].Detail = strings.TrimPrefix(c.Detail+"; "+notInstalledDetail(pkgs), "; ")
		}
	}
}

// packageJSONName is the "name" a package.json declares.
func packageJSONName(file string) string {
	b, err := os.ReadFile(file)
	if err != nil {
		return ""
	}
	var p struct {
		Name string `json:"name"`
	}
	if json.Unmarshal(b, &p) != nil {
		return ""
	}
	return p.Name
}

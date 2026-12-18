package core

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"

	_ "modernc.org/sqlite" // pnpm 11's store index

	"github.com/provasign/prism/v2/internal/grove"
)

// An npm package that is not installed is read from the package manager's
// cache on this machine: yarn's unpacked copies and zips, pnpm's
// content-addressed store, npm's tarball cache. Every copy is checked: its
// package.json must state the dependency's name and version.

// npmCaches are the cache directories, each "" or absent when the
// manager was never used here.
type npmCaches struct {
	npm  string   // npm's cache directory (holds _cacache)
	pnpm []string // pnpm store directories (each holds v3, v10 or v11)
	yarn []string // yarn classic cache directories (each holds v6)
	zips []string // yarn berry cache directories (hold *.zip)

	pnpm10 map[string]map[string]string       // store -> "name@version" -> index file
	locks  map[string]map[string]npmLockEntry // lockfile -> "name@version" -> its entry
}

func defaultNPMCaches(root, home string) *npmCaches {
	env := func(k, fallback string) string {
		if v := os.Getenv(k); v != "" {
			return v
		}
		return fallback
	}
	c := &npmCaches{pnpm10: map[string]map[string]string{}, locks: map[string]map[string]npmLockEntry{}}
	local := os.Getenv("LOCALAPPDATA")
	switch {
	case os.Getenv("npm_config_cache") != "":
		c.npm = os.Getenv("npm_config_cache")
	case runtime.GOOS == "windows" && local != "":
		c.npm = filepath.Join(local, "npm-cache")
	default:
		c.npm = filepath.Join(home, ".npm")
	}
	data := env("XDG_DATA_HOME", filepath.Join(home, ".local", "share"))
	cache := env("XDG_CACHE_HOME", filepath.Join(home, ".cache"))
	c.pnpm = []string{filepath.Join(root, ".pnpm-store"), filepath.Join(data, "pnpm", "store"),
		filepath.Join(home, "Library", "pnpm", "store")}
	if h := os.Getenv("PNPM_HOME"); h != "" {
		c.pnpm = append(c.pnpm, filepath.Join(h, "store"))
	}
	if d := os.Getenv("npm_config_store_dir"); d != "" {
		c.pnpm = append(c.pnpm, d) // pnpm's store-dir setting
	}
	c.yarn = []string{filepath.Join(cache, "yarn"), filepath.Join(home, "Library", "Caches", "Yarn")}
	if f := os.Getenv("YARN_CACHE_FOLDER"); f != "" {
		c.yarn = append(c.yarn, f)
	}
	c.zips = []string{filepath.Join(root, ".yarn", "cache"), filepath.Join(home, ".yarn", "berry", "cache")}
	if local != "" {
		c.pnpm = append(c.pnpm, filepath.Join(local, "pnpm", "store"))
		c.yarn = append(c.yarn, filepath.Join(local, "Yarn", "Cache"))
		c.zips = append(c.zips, filepath.Join(local, "Yarn", "Berry", "cache"))
	}
	return c
}

// npmManifestIs reports a package.json that states name and version.
func npmManifestIs(data []byte, name, version string) bool {
	var v struct {
		Name    string `json:"name"`
		Version string `json:"version"`
	}
	return json.Unmarshal(data, &v) == nil && v.Name == name && v.Version == version
}

// manifest returns the cached package.json of a dependency, nil when no
// cache on this machine holds the package.
func (c *npmCaches) manifest(lr *licenseReader, d grove.ResolvedDependency, unit string) []byte {
	ok := func(data []byte, err error) bool { return err == nil && npmManifestIs(data, d.Name, d.Version) }
	flat := strings.ReplaceAll(d.Name, "/", "-")
	// yarn classic keeps each package unpacked.
	for _, dir := range c.yarn {
		found, _ := filepath.Glob(filepath.Join(dir, "v*", "npm-"+flat+"-"+d.Version+"-*", "node_modules", filepath.FromSlash(d.Name), "package.json"))
		for _, f := range found {
			if data, err := os.ReadFile(f); ok(data, err) {
				return data
			}
		}
	}
	// yarn 2 and later keep each package as a zip, in the project or the
	// user's cache.
	for _, dir := range append([]string{filepath.Join(unit, ".yarn", "cache")}, c.zips...) {
		found, _ := filepath.Glob(filepath.Join(dir, flat+"-npm-"+d.Version+"-*.zip"))
		for _, f := range found {
			if data, err := zipFile(f, "node_modules/"+d.Name+"/package.json"); ok(data, err) {
				return data
			}
		}
	}
	integrity := c.integrity(lr, d)
	for _, store := range c.pnpm {
		if data := c.pnpmManifest(store, d, integrity); ok(data, nil) {
			return data
		}
	}
	if sum := sha512Hex(integrity); sum != "" && c.npm != "" {
		tgz := filepath.Join(c.npm, "_cacache", "content-v2", "sha512", sum[:2], sum[2:4], sum[4:])
		if data, err := tarballManifest(tgz); ok(data, err) {
			return data
		}
	}
	return nil
}

// sha512Hex is an integrity string's sha512 digest in hex ("" when it
// states none).
func sha512Hex(integrity string) string {
	for _, part := range strings.Fields(integrity) {
		b64, ok := strings.CutPrefix(part, "sha512-")
		if !ok {
			continue
		}
		raw, err := base64.StdEncoding.DecodeString(b64)
		if err != nil || len(raw) != 64 {
			continue
		}
		return hex.EncodeToString(raw)
	}
	return ""
}

func zipFile(archive, name string) ([]byte, error) {
	z, err := zip.OpenReader(archive)
	if err != nil {
		return nil, err
	}
	defer z.Close()
	f, err := z.Open(name)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return io.ReadAll(io.LimitReader(f, 4<<20))
}

// tarballManifest reads package.json from an npm tarball: the file one
// directory down, whatever the directory is named.
func tarballManifest(tgz string) ([]byte, error) {
	f, err := os.Open(tgz)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	gz, err := gzip.NewReader(f)
	if err != nil {
		return nil, err
	}
	tr := tar.NewReader(gz)
	for {
		h, err := tr.Next()
		if err != nil {
			return nil, err
		}
		if parts := strings.Split(h.Name, "/"); len(parts) == 2 && parts[1] == "package.json" {
			return io.ReadAll(io.LimitReader(tr, 4<<20))
		}
	}
}

var (
	rePnpmKey     = regexp.MustCompile(`^  '?/?((?:@[^/@'\s]+/)?[^/@'\s]+)[@/]([^'()_:\s]+)[^:]*'?:\s*$`)
	reIntegrity   = regexp.MustCompile(`integrity:?\s+"?(sha512-[A-Za-z0-9+/=]+)`)
	reResolved    = regexp.MustCompile(`(?:resolved|tarball):?\s+"?(https?://[^"\s,}#]+)`)
	reYarnVersion = regexp.MustCompile(`^  version:?\s+"?([^"\s]+)"?\s*$`)
)

// npmLockEntry is what a lockfile records of where a package's tarball
// is and what it hashes to.
type npmLockEntry struct{ integrity, resolved string }

// integrity returns the tarball integrity the dependency's lockfile
// records ("" when it records none: yarn 2's checksum is of its own zip).
func (c *npmCaches) integrity(lr *licenseReader, d grove.ResolvedDependency) string {
	return c.entry(lr, d.Source, d.Path, d.Name, d.Version).integrity
}

// entry reads a package's lockfile entry: package-lock.json by install
// path, pnpm-lock.yaml and yarn.lock by name and version.
func (c *npmCaches) entry(lr *licenseReader, source, installPath, name, version string) npmLockEntry {
	if entries, ok := c.locks[source]; ok && strings.HasSuffix(source, "package-lock.json") {
		return entries[installPath]
	}
	if strings.HasSuffix(source, "package-lock.json") {
		var pkgs map[string]struct {
			Integrity string `json:"integrity"`
			Resolved  string `json:"resolved"`
		}
		entries := map[string]npmLockEntry{}
		if json.Unmarshal(lr.lock(source)["packages"], &pkgs) == nil {
			for p, e := range pkgs {
				entries[p] = npmLockEntry{e.Integrity, e.Resolved}
			}
		}
		c.locks[source] = entries
		return entries[installPath]
	}
	m, ok := c.locks[source]
	if !ok {
		m = map[string]npmLockEntry{}
		data, _ := os.ReadFile(filepath.Join(lr.root, filepath.FromSlash(source)))
		lines := strings.Split(string(data), "\n")
		set := func(key, l string) {
			e := m[key]
			if g := reIntegrity.FindStringSubmatch(l); g != nil && e.integrity == "" {
				e.integrity = g[1]
			}
			if g := reResolved.FindStringSubmatch(l); g != nil {
				// Duplicate yarn selectors can resolve the same version from
				// different registries. A private origin wins in either order.
				if e.resolved == "" || !publicNPMOrigin(g[1]) {
					e.resolved = g[1]
				}
			}
			if e != (npmLockEntry{}) {
				m[key] = e
			}
		}
		switch {
		case strings.HasSuffix(source, "pnpm-lock.yaml"):
			key := ""
			for _, l := range lines {
				if g := rePnpmKey.FindStringSubmatch(l); g != nil {
					key = g[1] + "@" + g[2]
				} else if l != "" && !strings.HasPrefix(l, " ") {
					key = "" // another top-level section
				} else if key != "" {
					set(key, l)
				}
			}
		case strings.HasSuffix(source, "yarn.lock"):
			pkg, ver := "", ""
			for _, l := range lines {
				switch {
				case l != "" && !strings.HasPrefix(l, " ") && !strings.HasPrefix(l, "#"):
					// "@scope/a@^1.0.0", "a@npm:^1": the name is before the
					// range's @.
					spec := strings.Trim(strings.SplitN(strings.TrimSuffix(strings.TrimSpace(l), ":"), ",", 2)[0], `"`)
					pkg, ver = "", ""
					if i := strings.LastIndex(spec, "@"); i > 0 {
						pkg = spec[:i]
					}
				case pkg != "":
					if g := reYarnVersion.FindStringSubmatch(l); g != nil {
						ver = g[1]
					} else if ver != "" {
						set(pkg+"@"+ver, l)
					}
				}
			}
		}
		c.locks[source] = m
	}
	return m[name+"@"+version]
}

// pnpmManifest reads a package.json out of a pnpm store. The store's
// layout changed with pnpm's versions: v3 indexes each tarball by its
// integrity in a JSON file beside the content, v10 in a JSON file named
// for the package, v11 in a SQLite table.
func (c *npmCaches) pnpmManifest(store string, d grove.ResolvedDependency, integrity string) []byte {
	id := d.Name + "@" + d.Version
	content := func(base, fileIntegrity string) []byte {
		sum := sha512Hex(fileIntegrity)
		if sum == "" {
			return nil
		}
		data, _ := os.ReadFile(filepath.Join(base, "files", sum[:2], sum[2:]))
		return data
	}
	fromIndex := func(base, index string) []byte {
		raw, err := os.ReadFile(index)
		if err != nil {
			return nil
		}
		var idx struct {
			Files map[string]struct {
				Integrity string `json:"integrity"`
			} `json:"files"`
		}
		if json.Unmarshal(raw, &idx) != nil {
			return nil
		}
		return content(base, idx.Files["package.json"].Integrity)
	}
	if sum := sha512Hex(integrity); sum != "" {
		base := filepath.Join(store, "v3")
		if data := fromIndex(base, filepath.Join(base, "files", sum[:2], sum[2:]+"-index.json")); data != nil {
			return data
		}
	}
	base := filepath.Join(store, "v10")
	byID, seen := c.pnpm10[base]
	if !seen {
		byID = map[string]string{}
		_ = filepath.WalkDir(filepath.Join(base, "index"), func(p string, e fs.DirEntry, err error) error {
			if err != nil || e.IsDir() {
				return nil
			}
			// <hash>-<name, / as +>@<version>.json
			if _, rest, ok := strings.Cut(strings.TrimSuffix(e.Name(), ".json"), "-"); ok {
				byID[strings.ReplaceAll(rest, "+", "/")] = p
			}
			return nil
		})
		c.pnpm10[base] = byID
	}
	if index := byID[id]; index != "" {
		if data := fromIndex(base, index); data != nil {
			return data
		}
	}
	base = filepath.Join(store, "v11")
	if _, err := os.Stat(filepath.Join(base, "index.db")); err != nil || integrity == "" {
		return nil
	}
	db, err := sql.Open("sqlite", "file:"+filepath.ToSlash(filepath.Join(base, "index.db"))+"?mode=ro&immutable=1")
	if err != nil {
		return nil
	}
	defer db.Close()
	var blob []byte
	if db.QueryRow("SELECT data FROM package_index WHERE key = ?", integrity+"\t"+id).Scan(&blob) != nil {
		return nil
	}
	// The row is a packed record of the package's files; a file's entry is
	// its name, then its sha512 digest as a 128-character string. Whatever
	// is read here is checked by the caller against the name and version.
	at := bytes.Index(blob, []byte("\xacpackage.json"))
	if at < 0 {
		return nil
	}
	rest := blob[at+len("\xacpackage.json"):]
	mark := bytes.Index(rest, []byte{0xd9, 0x80})
	if mark < 0 || mark > 16 || len(rest) < mark+2+128 {
		return nil
	}
	sum := string(rest[mark+2 : mark+2+128])
	if _, err := hex.DecodeString(sum); err != nil {
		return nil
	}
	data, _ := os.ReadFile(filepath.Join(base, "files", sum[:2], sum[2:]))
	return data
}

package core

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha512"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"testing"

	"github.com/provasign/prism/v2/internal/grove"
)

func npmTestManifest(name, version, license string) []byte {
	return []byte(`{"name":"` + name + `","version":"` + version + `","license":"` + license + `"}`)
}

func sha512Of(data []byte) (integrity, sum string) {
	h := sha512.Sum512(data)
	return "sha512-" + base64.StdEncoding.EncodeToString(h[:]), hex.EncodeToString(h[:])
}

func writeCacheFile(t *testing.T, path string, data []byte) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatal(err)
	}
}

// A package that is not installed has its license read from the package
// manager's cache: yarn's unpacked copies and zips, each layout of pnpm's
// store, npm's tarball cache. A cached copy of another version is not the
// dependency's.
func TestNPMLicensesFromCaches(t *testing.T) {
	root, home := t.TempDir(), t.TempDir()
	c := &npmCaches{npm: filepath.Join(home, "npm"), pnpm: []string{filepath.Join(home, "pnpm")},
		yarn: []string{filepath.Join(home, "yarn")}, zips: []string{filepath.Join(home, "berry")},
		pnpm10: map[string]map[string]string{}, locks: map[string]map[string]npmLockEntry{}}
	lr := newLicenseReader(root)
	lr.caches = c

	// yarn classic: unpacked.
	writeCacheFile(t, filepath.Join(home, "yarn", "v6", "npm-@scope-classic-1.0.0-abc-integrity", "node_modules", "@scope", "classic", "package.json"),
		npmTestManifest("@scope/classic", "1.0.0", "MIT"))
	// The same package at another version only.
	writeCacheFile(t, filepath.Join(home, "yarn", "v6", "npm-stale-1.0.0-abc-integrity", "node_modules", "stale", "package.json"),
		npmTestManifest("stale", "0.9.0", "MIT"))

	// yarn 2+: a zip.
	var zbuf bytes.Buffer
	zw := zip.NewWriter(&zbuf)
	f, _ := zw.Create("node_modules/@scope/berry/package.json")
	_, _ = f.Write(npmTestManifest("@scope/berry", "2.0.0", "ISC"))
	_ = zw.Close()
	writeCacheFile(t, filepath.Join(home, "berry", "@scope-berry-npm-2.0.0-0123456789-abcdef0123.zip"), zbuf.Bytes())

	// pnpm v3: an index named for the tarball's integrity.
	tarInt3, tarSum3 := sha512Of([]byte("tarball of v3"))
	m3 := npmTestManifest("store3", "3.0.0", "BSD-3-Clause")
	fileInt3, fileSum3 := sha512Of(m3)
	writeCacheFile(t, filepath.Join(home, "pnpm", "v3", "files", tarSum3[:2], tarSum3[2:]+"-index.json"),
		[]byte(`{"files":{"package.json":{"integrity":"`+fileInt3+`","mode":420,"size":10}}}`))
	writeCacheFile(t, filepath.Join(home, "pnpm", "v3", "files", fileSum3[:2], fileSum3[2:]), m3)

	// pnpm v10: an index named for the package.
	m10 := npmTestManifest("@scope/store10", "10.0.0", "Apache-2.0")
	fileInt10, fileSum10 := sha512Of(m10)
	writeCacheFile(t, filepath.Join(home, "pnpm", "v10", "index", "ab", strings.Repeat("c", 62)+"-@scope+store10@10.0.0.json"),
		[]byte(`{"name":"@scope/store10","version":"10.0.0","files":{"package.json":{"integrity":"`+fileInt10+`"}}}`))
	writeCacheFile(t, filepath.Join(home, "pnpm", "v10", "files", fileSum10[:2], fileSum10[2:]), m10)

	// pnpm v11: a SQLite table of packed records.
	tarInt11, _ := sha512Of([]byte("tarball of v11"))
	m11 := npmTestManifest("store11", "11.0.0", "0BSD")
	_, fileSum11 := sha512Of(m11)
	writeCacheFile(t, filepath.Join(home, "pnpm", "v11", "files", fileSum11[:2], fileSum11[2:]), m11)
	db, err := sql.Open("sqlite", filepath.Join(home, "pnpm", "v11", "index.db"))
	if err != nil {
		t.Fatal(err)
	}
	blob := append([]byte("\xd4\x72\x40\x95\xa4algo\xa8index.js\x43\xd9\x80"+strings.Repeat("0", 128)+"\xcd\x01\xa4\xacpackage.json\x43\xd9\x80"), fileSum11...)
	if _, err := db.Exec(`CREATE TABLE package_index (key TEXT PRIMARY KEY, data BLOB NOT NULL) WITHOUT ROWID`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO package_index VALUES (?, ?)`, tarInt11+"\tstore11@11.0.0", blob); err != nil {
		t.Fatal(err)
	}
	_ = db.Close()

	// npm: the tarball, by the lockfile's integrity.
	var tbuf bytes.Buffer
	gz := gzip.NewWriter(&tbuf)
	tw := tar.NewWriter(gz)
	mt := npmTestManifest("tarred", "4.0.0", "(MIT OR Apache-2.0)")
	_ = tw.WriteHeader(&tar.Header{Name: "package/lib/package.json", Mode: 0o644, Size: 2})
	_, _ = tw.Write([]byte("{}"))
	_ = tw.WriteHeader(&tar.Header{Name: "package/package.json", Mode: 0o644, Size: int64(len(mt))})
	_, _ = tw.Write(mt)
	_ = tw.Close()
	_ = gz.Close()
	tarInt, tarSum := sha512Of(tbuf.Bytes())
	writeCacheFile(t, filepath.Join(home, "npm", "_cacache", "content-v2", "sha512", tarSum[:2], tarSum[2:4], tarSum[4:]), tbuf.Bytes())

	writeCacheFile(t, filepath.Join(root, "pnpm-lock.yaml"), []byte("lockfileVersion: '9.0'\n\npackages:\n\n"+
		"  store3@3.0.0:\n    resolution: {integrity: "+tarInt3+"}\n\n"+
		"  '@scope/store10@10.0.0':\n    resolution: {integrity: sha512-unused}\n\n"+
		"  store11@11.0.0(peer@1.0.0):\n    resolution: {integrity: "+tarInt11+"}\n\n"+
		"snapshots:\n\n  store3@3.0.0: {}\n"))
	writeCacheFile(t, filepath.Join(root, "yarn.lock"), []byte("# yarn lockfile v1\n\n\n"+
		"\"tarred@^4.0.0\", tarred@^4:\n  version \"4.0.0\"\n  resolved \"https://registry.yarnpkg.com/tarred/-/tarred-4.0.0.tgz#abc\"\n  integrity "+tarInt+"\n\n"+
		"stale@^1.0.0:\n  version \"1.0.0\"\n  integrity sha512-unused\n"))

	for _, tc := range []struct{ name, version, source, want, note string }{
		{"@scope/classic", "1.0.0", "yarn.lock", "MIT", ""},
		{"@scope/berry", "2.0.0", "yarn.lock", "ISC", ""},
		{"store3", "3.0.0", "pnpm-lock.yaml", "BSD-3-Clause", ""},
		{"@scope/store10", "10.0.0", "pnpm-lock.yaml", "Apache-2.0", ""},
		{"store11", "11.0.0", "pnpm-lock.yaml", "0BSD", ""},
		{"tarred", "4.0.0", "yarn.lock", "MIT OR Apache-2.0", ""},
		{"stale", "1.0.0", "yarn.lock", "", "neither installed nor in a package manager's cache"},
		{"absent", "1.0.0", "pnpm-lock.yaml", "", "neither installed nor in a package manager's cache"},
	} {
		got, note := lr.licensesOf(grove.ResolvedDependency{Ecosystem: "npm", Name: tc.name, Version: tc.version, Source: tc.source})
		if strings.Join(got, ",") != tc.want || !strings.Contains(note, tc.note) || (tc.note == "" && note != "") {
			t.Errorf("%s@%s: licenses %v, note %q; want %q, note containing %q", tc.name, tc.version, got, note, tc.want, tc.note)
		}
	}
}

// With FetchLicenses, a package whose license is not on this machine is
// looked up; a package built from a directory, one that already has a
// license, and an npm package from a private registry are not asked
// about.
func TestFetchLicenses(t *testing.T) {
	var asked []string
	var mu sync.Mutex
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		asked = append(asked, r.URL.EscapedPath())
		mu.Unlock()
		switch r.URL.EscapedPath() {
		case "/v3/systems/NPM/packages/%40scope%2Fpub/versions/1.0.0":
			_, _ = w.Write([]byte(`{"licenses":["MIT"]}`))
		case "/v3/systems/MAVEN/packages/org.example%3Alib/versions/2.0":
			_, _ = w.Write([]byte(`{"licenses":["Apache-2.0","non-standard"]}`))
		case "/v3/systems/GO/packages/example.com%2Fmod/versions/v1.2.3":
			_, _ = w.Write([]byte(`{"licenses":[]}`))
		default:
			http.Error(w, "version not found", http.StatusNotFound)
		}
	}))
	defer srv.Close()
	root := t.TempDir()
	writeCacheFile(t, filepath.Join(root, "yarn.lock"), []byte("# yarn lockfile v1\n\n\n"+
		"\"@scope/pub@^1.0.0\":\n  version \"1.0.0\"\n  resolved \"https://registry.yarnpkg.com/@scope/pub/-/pub-1.0.0.tgz#abc\"\n  integrity sha512-x\n\n"+
		"\"@corp/internal@^1.0.0\":\n  version \"1.0.0\"\n  resolved \"https://npm.corp.example/@corp/internal/-/internal-1.0.0.tgz#abc\"\n  integrity sha512-y\n"))
	lr := newLicenseReader(root)
	comps := []*SBOMComponent{
		{Ref: "a", Ecosystem: "npm", Group: "@scope", Name: "pub", Version: "1.0.0", Sources: []string{"yarn.lock"},
			Notes: []string{"license: not recorded in the lockfile", "another note"}},
		{Ref: "b", Ecosystem: "npm", Group: "@corp", Name: "internal", Version: "1.0.0", Sources: []string{"yarn.lock"}},
		{Ref: "c", Ecosystem: "maven", Group: "org.example", Name: "lib", Version: "2.0"},
		{Ref: "d", Ecosystem: "go", Name: "example.com/mod", Version: "v1.2.3"},
		{Ref: "e", Ecosystem: "pypi", Name: "unknown-dist", Version: "9.9"},
		{Ref: "f", Ecosystem: "npm", Name: "has-one", Version: "1.0.0", Licenses: []string{"ISC"}},
		{Ref: "g", Ecosystem: "go", Name: "example.com/local", Version: "v0.0.0", Local: true},
		{Ref: "h", Ecosystem: "composer", Name: "vendor/pkg", Version: "1.0.0"},
	}
	if failed := fetchLicenses(context.Background(), lr, srv.URL, comps); failed != "" {
		t.Fatalf("lookup failed: %s", failed)
	}
	var got []string
	for _, c := range comps {
		got = append(got, c.Ref+" "+strings.Join(c.Licenses, ",")+" | "+strings.Join(c.Notes, " ; "))
	}
	want := []string{
		"a MIT | another note ; license: from deps.dev, not from this machine",
		"b  | license: private or unknown npm origin; not looked up",
		"c Apache-2.0 | license: from deps.dev, not from this machine",
		"d  | license: deps.dev states none for this version",
		"e  | license: deps.dev does not know this version",
		"f ISC | ",
		"g  | ",
		"h  | ",
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("components:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	sort.Strings(asked)
	wantAsked := []string{"/v3/systems/GO/packages/example.com%2Fmod/versions/v1.2.3", "/v3/systems/MAVEN/packages/org.example%3Alib/versions/2.0",
		"/v3/systems/NPM/packages/%40scope%2Fpub/versions/1.0.0", "/v3/systems/PYPI/packages/unknown-dist/versions/9.9"}
	if strings.Join(asked, "\n") != strings.Join(wantAsked, "\n") {
		t.Errorf("asked:\n%s\nwant:\n%s", strings.Join(asked, "\n"), strings.Join(wantAsked, "\n"))
	}

	// A service that does not answer is reported, once, and nothing is
	// invented.
	srv.Close()
	down := []*SBOMComponent{{Ref: "a", Ecosystem: "npm", Group: "@scope", Name: "pub", Version: "1.0.0", Sources: []string{"yarn.lock"}}}
	if failed := fetchLicenses(context.Background(), lr, srv.URL, down); !strings.Contains(failed, "license lookup failed") || len(down[0].Licenses) != 0 {
		t.Errorf("a dead service: %q, licenses %v", failed, down[0].Licenses)
	}
}

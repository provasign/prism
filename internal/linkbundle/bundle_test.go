package linkbundle

import (
	"bytes"
	"encoding/json"
	"testing"

	groveeng "github.com/provasign/grove/pkg/grove"
)

// A requirement satisfied by a local directory (a Go replace, go.work, npm
// file:) carries the exporting machine's absolute path in Grove's manifest
// data. The uploaded bundle keeps only that it was local.
func TestUploadRequiresDropMachineLocalParts(t *testing.T) {
	got := uploadRequires([]groveeng.ManifestRequire{
		{Manifest: "go.mod", Ecosystem: "go", Name: "example.com/lib", Version: "v0.1.0",
			LocalPath: "/home/runner/work/lib", Evidence: "go.mod:7 replace example.com/lib => ../lib (required v0.1.0)"},
		{Manifest: "go.mod", Ecosystem: "go", Name: "example.com/dep", Version: "v1.2.0"},
		{Manifest: "go.work", Ecosystem: "go", Name: "example.com/sibling", LocalPath: "/home/runner/work/sibling",
			Evidence: "go.work:3 use /home/runner/work/sibling", CoMember: true},
	})
	b, _ := json.Marshal(got)
	for _, leak := range []string{"/home/runner", "replace", "evidence", "localPath", "sibling"} {
		if bytes.Contains(b, []byte(leak)) {
			t.Fatalf("uploaded requires contain %q: %s", leak, b)
		}
	}
	if len(got) != 2 || !got[0].Local || got[1].Local {
		t.Fatalf("requires = %+v; want lib (local) and dep (not local), no go.work co-member", got)
	}
}

// The packages of an upload read as they did when the bundle held Grove's
// own type: a server of any version takes them.
func TestUploadPackagesKeepTheirJSON(t *testing.T) {
	for _, in := range [][]groveeng.ManifestPackage{
		nil, {}, {{Dir: "app", Ecosystem: "npm", Name: "web", Version: "1.0.0", Manifest: "app/package.json"}, {Ecosystem: "go", Name: "example.com/lib", Manifest: "go.mod"}},
	} {
		want, _ := json.Marshal(in)
		if got, _ := json.Marshal(uploadPackages(in)); !bytes.Equal(got, want) {
			t.Errorf("packages = %s, want %s", got, want)
		}
	}
}

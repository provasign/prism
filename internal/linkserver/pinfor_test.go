package linkserver

import "testing"

// A Go key under two required modules belongs to the longer module path,
// whichever the bundle lists first.
func TestPinForLongestModulePath(t *testing.T) {
	b := Bundle{Requires: []Require{
		{Ecosystem: "go", Name: "example.com/a", Version: "v1.0.0"},
		{Ecosystem: "go", Name: "example.com/a/b", Version: "v1.2.0"},
	}}
	for key, want := range map[string]string{
		"go:example.com/a/b/pkg#F": "example.com/a/b v1.2.0",
		"go:example.com/a/x#F":     "example.com/a v1.0.0",
		"go:example.com/ab#F":      "",
	} {
		if got := pinFor(b, []string{key}, nil); got != want {
			t.Errorf("pinFor(%s) = %q, want %q", key, got, want)
		}
	}
}

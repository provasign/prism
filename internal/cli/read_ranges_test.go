package cli

import (
	"strings"
	"testing"
)

// path:N-M gives each file its own line range in one read (CLI-01): a
// declaration, its caller and its test at known lines.
func TestReadPerFileRanges(t *testing.T) {
	dir := setupCLIProject(t)
	writeCLIFile(t, dir, "a.go", "package main\n\n// one\nfunc alpha() {}\n\n// two\nfunc gamma() {}\n")
	writeCLIFile(t, dir, "b.go", "package main\n\nfunc beta() {}\n\nfunc delta() {}\n")
	writeCLIFile(t, dir, "c_test.go", "package main\n\nimport \"testing\"\n\nfunc TestAlpha(t *testing.T) { alpha() }\n")
	out := captureStdout(func() {
		if rc := cmdRead([]string{"a.go:6-7", "b.go:3-3", "c_test.go:5", "--dir", dir}); rc != 0 {
			t.Fatalf("rc=%d", rc)
		}
	})
	for _, want := range []string{"func gamma()", "func beta()", "func TestAlpha"} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q:\n%s", want, out)
		}
	}
	for _, unwanted := range []string{"func alpha() {}", "func delta()"} {
		if strings.Contains(out, unwanted) {
			t.Errorf("%q is outside its file's range:\n%s", unwanted, out)
		}
	}
	// One file with a range is the single-file read.
	out = captureStdout(func() {
		if rc := cmdRead([]string{"a.go:4-4", "--dir", dir}); rc != 0 {
			t.Fatalf("single rc=%d", rc)
		}
	})
	if !strings.Contains(out, "func alpha()") || strings.Contains(out, "func gamma()") {
		t.Errorf("single-file range:\n%s", out)
	}
}

func TestReadPerFileRangeErrors(t *testing.T) {
	dir := setupCLIProject(t)
	writeCLIFile(t, dir, "a.go", "package main\n")
	for _, args := range [][]string{
		{"a.go:5-2", "--dir", dir},                // backwards
		{"a.go:0-2", "--dir", dir},                // lines start at 1
		{"a.go:1-2", "--from", "1", "--dir", dir}, // both forms
	} {
		if rc := cmdRead(args); rc != 2 {
			t.Errorf("%v: rc=%d, want 2", args, rc)
		}
	}
}

// A file whose name holds a colon is read as named, never as a range.
func TestReadColonFileName(t *testing.T) {
	dir := setupCLIProject(t)
	writeCLIFile(t, dir, "notes:12", "colon-named file\n")
	out := captureStdout(func() {
		if rc := cmdRead([]string{"notes:12", "--dir", dir}); rc != 0 {
			t.Fatalf("rc=%d", rc)
		}
	})
	if !strings.Contains(out, "colon-named file") {
		t.Errorf("colon file not read as a path:\n%s", out)
	}
}

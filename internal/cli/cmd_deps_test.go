package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Review acceptance test: deps is a read. It answers from the index as
// written and runs no build tool, even after a build file changed.
func TestDepsReadsTheIndexOffline(t *testing.T) {
	noMaven(t)
	base, _ := filepath.EvalSymlinks(t.TempDir())
	t.Setenv("PRISM_STATE_DIR", filepath.Join(base, "state"))
	repo := filepath.Join(base, "repo")
	writeCLIFile(t, repo, "pom.xml", "<project><modelVersion>4.0.0</modelVersion><groupId>a</groupId><artifactId>b</artifactId><version>1</version></project>\n")
	writeCLIFile(t, repo, "src/main/java/a/A.java", "package a;\n\npublic class A {}\n")

	// No index: say so, build none.
	t.Chdir(repo)
	if rc := cmdDeps(nil); rc != exitUsage {
		t.Fatalf("deps without an index rc=%d, want %d", rc, exitUsage)
	}
	if _, err := os.Stat(filepath.Join(repo, ".grove")); err == nil {
		t.Fatal("deps created an index")
	}

	if rc := cmdIndex([]string{repo, "--allow-heuristic"}); rc != 0 && rc != exitDegraded {
		t.Fatalf("index rc=%d", rc)
	}
	// A Maven on PATH that records being run, and a pom changed since.
	bin := filepath.Join(base, "bin")
	marker := filepath.Join(base, "mvn-ran")
	writeCLIFile(t, bin, "mvn", "#!/bin/sh\ntouch '"+marker+"'\nexit 1\n")
	if err := os.Chmod(filepath.Join(bin, "mvn"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	writeCLIFile(t, repo, "pom.xml", "<project><modelVersion>4.0.0</modelVersion><groupId>a</groupId><artifactId>b</artifactId><version>2</version></project>\n")

	for _, args := range [][]string{nil, {"--capabilities"}} {
		out := captureStdout(func() {
			if rc := cmdDeps(args); rc != 0 {
				t.Fatalf("deps %v rc=%d", args, rc)
			}
		})
		if strings.TrimSpace(out) == "" {
			t.Errorf("deps %v printed nothing", args)
		}
	}
	if _, err := os.Stat(marker); err == nil {
		t.Fatal("deps ran Maven")
	}
}

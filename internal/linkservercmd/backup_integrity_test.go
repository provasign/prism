package linkservercmd

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/provasign/prism/v2/internal/linkserver"
)

func TestBackupContinuesAfterDigestMismatch(t *testing.T) {
	src, dst := t.TempDir(), t.TempDir()
	store, err := linkserver.Open(src)
	if err != nil {
		t.Fatal(err)
	}
	for _, repo := range []string{"a", "b", "c"} {
		if err := store.Put(linkserver.Bundle{Repo: repo, SHA: "c1", Ref: "main"}); err != nil {
			t.Fatal(err)
		}
	}
	files, err := filepath.Glob(filepath.Join(src, "a", "c1=*.json"))
	if err != nil || len(files) != 1 {
		t.Fatalf("bundle paths %v: %v", files, err)
	}
	if err := os.WriteFile(files[0], []byte("{}"), 0600); err != nil {
		t.Fatal(err)
	}
	if rc := admin("backup", []string{"--dir", src, "--to", dst}); rc != 1 {
		t.Fatalf("backup exit %d", rc)
	}
	backup, err := linkserver.Open(dst)
	if err != nil {
		t.Fatal(err)
	}
	var repos []string
	for _, r := range backup.Repos() {
		repos = append(repos, r.Repo)
	}
	if strings.Join(repos, ",") != "b,c" {
		t.Fatalf("backed up %v", repos)
	}
}

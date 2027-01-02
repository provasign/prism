package parts

import (
	"os"
	"path/filepath"
	"testing"
)

func TestCheckpointThenSync(t *testing.T) {
	s, dir := setup(t)
	replica, _ := setup(t)
	ctx := t.Context()
	opt := Options{Check: true}
	write(t, dir, "one.go", "package demo\nfunc First(){}")
	first := update(t, s, dir, opt)
	write(t, dir, "one.go", "package demo\nfunc Second(){}")
	second := update(t, s, dir, opt)
	write(t, dir, "one.go", "package demo\nfunc Third(){}")
	third := update(t, s, dir, opt)
	got, err := s.Checkpoint(ctx, replica, second.Snapshot)
	must(t, err)
	if got.Revisions != 1 || got.Snapshot != second.Snapshot || got.Bytes == 0 {
		t.Fatal(got)
	}
	if _, err := os.Stat(filepath.Join(replica.dir, first.Snapshot)); !os.IsNotExist(err) {
		t.Fatal("copied historical manifest", err)
	}
	must(t, replica.Verify(ctx, "", "", Options{}))
	again, err := s.Checkpoint(ctx, replica, second.Snapshot)
	must(t, err)
	if again.Bytes != 0 || again.Revisions != 0 {
		t.Fatal(again)
	}
	if _, err := s.Checkpoint(ctx, replica, third.Snapshot); err == nil {
		t.Fatal("replaced live replica")
	}
	delta, err := s.Sync(ctx, replica, "")
	must(t, err)
	if delta.Revisions != 1 || delta.Snapshot != third.Snapshot {
		t.Fatal(delta)
	}
	must(t, replica.Verify(ctx, "", dir, opt))
	must(t, replica.Verify(ctx, second.Snapshot, "", opt))
	if _, err := s.Sync(ctx, replica, first.Snapshot); err == nil {
		t.Fatal("rolled back replica")
	}
}

func TestCheckpointRejectsCorruption(t *testing.T) {
	s, dir := setup(t)
	dest, _ := setup(t)
	write(t, dir, "one.go", "package demo\nfunc First(){}")
	update(t, s, dir, Options{})
	_, m, e := s.Snapshot("")
	must(t, e)
	must(t, os.WriteFile(filepath.Join(s.dir, m.Parts[0].Facts), []byte("bad"), 0600))
	if _, err := s.Checkpoint(t.Context(), dest, ""); err == nil {
		t.Fatal("copied invalid object")
	}
	head, e := dest.head()
	must(t, e)
	if head != "" {
		t.Fatal("published invalid head")
	}
}

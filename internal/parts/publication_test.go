package parts

import (
	"os"
	"path/filepath"
	"testing"
)

func assertNoTransfer(t *testing.T, dest *Store, tr Transfer, err error) {
	t.Helper()
	if err == nil || tr.Objects != 0 || tr.Bytes != 0 {
		t.Fatalf("expected preflight rejection, got %+v, %v", tr, err)
	}
	entries, e := os.ReadDir(dest.dir)
	if os.IsNotExist(e) {
		return
	}
	must(t, e)
	for _, entry := range entries {
		if entry.Name() != "LOCK" {
			t.Fatal("wrote to rejected replica", entry.Name())
		}
	}
}

func TestJavaPublicationBoundary(t *testing.T) {
	ctx := t.Context()
	s, dir := setup(t)
	write(t, dir, "Main.java", "class Main {}")
	before := update(t, s, dir, Options{})
	_, m, err := s.Snapshot("")
	must(t, err)
	task := JavaTarget{Task: "main", Input: digest([]byte("input")), Surface: digest([]byte("api")), Files: 1}
	type class struct {
		Name  string
		Bytes []byte
	}
	bad, err := s.pack(struct {
		Task, Input, Surface string
		Classes              []class
	}{task.Task, task.Input, task.Surface, []class{{"Main.class", []byte("private fixture")}}})
	must(t, err)
	task.Object = bad
	m.Java = &JavaSnapshot{Context: task.Input, Toolchain: "javac 21", Targets: []JavaTarget{task}, JavaFiles: 1, CoveredFiles: 1}
	m.Parent, m.Engine = before.Snapshot, legacyJavaEngine
	legacy, err := s.publish(m, nil)
	must(t, err)
	dest, _ := setup(t)
	tr, err := s.Checkpoint(ctx, dest, legacy)
	assertNoTransfer(t, dest, tr, err)
	// Even a new-engine manifest cannot smuggle the old encoded target.
	m.Engine, m.Parent = javaEngine, legacy
	mixed, err := s.publish(m, nil)
	must(t, err)
	tr, err = s.Checkpoint(ctx, dest, mixed)
	assertNoTransfer(t, dest, tr, err)
	m.Parent = mixed
	m.Java.Targets[0].Object, err = s.pack(javaOutput{Task: task.Task, Input: task.Input, Surface: task.Surface})
	must(t, err)
	safe, err := s.publish(m, nil)
	must(t, err)
	tr, err = s.Sync(ctx, dest, safe)
	assertNoTransfer(t, dest, tr, err)
	_, err = s.Checkpoint(ctx, dest, safe)
	must(t, err)
	for _, key := range []string{bad, legacy, mixed} {
		if _, err := os.Stat(filepath.Join(dest.dir, key)); !os.IsNotExist(err) {
			t.Fatal("checkpoint included unsafe history")
		}
	}
	// A previously populated legacy receiver requires a fresh destination.
	old, _ := setup(t)
	must(t, os.MkdirAll(old.dir, 0700))
	data, err := s.read(legacy)
	must(t, err)
	_, err = old.put(data)
	must(t, err)
	must(t, old.atomic("CURRENT", []byte(legacy)))
	if _, err := s.Sync(ctx, old, safe); err == nil {
		t.Fatal("accepted legacy receiver")
	}
}

func TestNativePublicationBoundary(t *testing.T) {
	s, dir := setup(t)
	write(t, dir, "main.go", "package app\nfunc Run(){}")
	opt := compilerOptions(t, nativeTask{Name: "app", Language: "go", Package: "example.test/app", Files: []string{"main.go"}})
	original := update(t, s, dir, opt)
	_, m, err := s.Snapshot("")
	must(t, err)
	target := &m.Native.Targets[0]
	b, err := s.read(target.Object)
	must(t, err)
	target.Object, err = s.put(append(b[:len(b)-1], []byte(`,"Bytecode":"private fixture"}`)...))
	must(t, err)
	m.Parent = original.Snapshot
	_, err = s.publish(m, nil)
	must(t, err)
	dest, _ := setup(t)
	tr, err := s.Sync(t.Context(), dest, "")
	assertNoTransfer(t, dest, tr, err)
}

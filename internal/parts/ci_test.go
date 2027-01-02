package parts

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
)

func ciOutput(t *testing.T) string { t.Helper(); return filepath.Join(t.TempDir(), "upload") }

func ciTree(t *testing.T, n int) string {
	t.Helper()
	dir := t.TempDir()
	write(t, dir, "lib/helpers.py", "def helper(): return 7\n")
	write(t, dir, "app/code.go", fmt.Sprintf("package app\nfunc value() int { return %d }\nfunc action() int { return value() }\n", n))
	return dir
}

func seedCI(t *testing.T) (*Store, *Store, CIResult) {
	t.Helper()
	cache, _ := setup(t)
	target := newReceiver(t, "demo", "")
	to := ciOutput(t)
	first, err := cache.CI(t.Context(), ciTree(t, 1), to, CIOptions{Repository: "demo", Checkpoint: true})
	must(t, err)
	if first.Unchanged || first.Index.Mode != "full" || first.Index.Parsed != 2 || first.Snapshot == first.Index.Snapshot {
		t.Fatal(first)
	}
	got, err := target.Receive(t.Context(), to, "demo", 2)
	must(t, err)
	if got != first.Transfer {
		t.Fatal(got, first)
	}
	return cache, target, first
}

func TestCIPortable(t *testing.T) {
	ctx := t.Context()
	src, server, seed := seedCI(t)
	cache, _ := setup(t)
	// Copy just the named generation to simulate restoration by the CI host.
	original := filepath.Join(src.dir, seed.CacheKey)
	must(t, os.CopyFS(filepath.Join(cache.dir, seed.CacheKey), os.DirFS(original)))
	entries, err := os.ReadDir(original)
	must(t, err)
	for _, e := range entries {
		if !valid(e.Name()) && e.Name() != "CHECKPOINT" {
			t.Fatal("unexpected exported file", e.Name())
		}
	}
	cfg := CIOptions{Repository: "demo", Base: seed.Snapshot, Options: Options{Check: true}}
	idle := ciOutput(t)
	same, err := cache.CI(ctx, ciTree(t, 1), idle, cfg)
	must(t, err)
	if !same.Unchanged || same.Snapshot != seed.Snapshot || same.Index.Mode != "reuse" || same.Objects != 0 {
		t.Fatal(same)
	}
	if _, err = os.Stat(idle); !os.IsNotExist(err) {
		t.Fatal("spurious upload")
	}
	to := ciOutput(t)
	updated, err := cache.CI(ctx, ciTree(t, 2), to, cfg)
	must(t, err)
	// Extraction is incremental even when a small graph needs full linking.
	if updated.Index.Parsed != 1 || updated.Index.Files != 2 || !updated.Index.Checked || updated.Objects >= seed.Objects {
		t.Fatal(updated)
	}
	if _, err = os.Stat(filepath.Join(cache.dir, updated.CacheKey, seed.Index.Snapshot)); !os.IsNotExist(err) {
		t.Fatal("copied history")
	}
	if _, err = os.Stat(filepath.Join(to, "CHECKPOINT")); !os.IsNotExist(err) {
		t.Fatal("private metadata in publication")
	}
	got, err := server.Receive(ctx, to, "demo", 2)
	must(t, err)
	if got != updated.Transfer {
		t.Fatal(got)
	}
	for _, id := range []string{seed.Snapshot, updated.Snapshot} {
		reader, err := server.Published(ctx, "demo", id)
		must(t, err)
		must(t, reader.Verify(ctx, id, "", Options{}))
	}
	// A normal local builder still rejects a different checkout.
	local, _ := setup(t)
	_, err = local.Index(ctx, ciTree(t, 1), Options{})
	must(t, err)
	if _, err = local.Index(ctx, ciTree(t, 2), Options{}); err == nil {
		t.Fatal("ordinary path check bypassed")
	}
}

func TestCIRecovery(t *testing.T) {
	ctx := t.Context()
	cache, server, seed := seedCI(t)
	if _, err := server.CIBase(ctx, "foreign"); !errors.Is(err, os.ErrPermission) {
		t.Fatal(err)
	}
	recovery, err := server.CIBase(ctx, "demo")
	must(t, err)
	cfg := CIOptions{Repository: "demo", Base: seed.Snapshot}
	dir := ciTree(t, 2)
	missing, _ := setup(t)
	reject := func(db *Store, opt CIOptions) {
		t.Helper()
		to := ciOutput(t)
		if _, err := db.CI(ctx, dir, to, opt); err == nil {
			t.Fatal("accepted bad checkpoint or recovery data")
		}
		if _, err := os.Stat(to); !os.IsNotExist(err) {
			t.Fatal("left visible upload")
		}
	}
	reject(missing, cfg)
	generation := &Store{dir: filepath.Join(cache.dir, seed.CacheKey)}
	record, err := generation.ciRecord("demo", seed.Snapshot)
	must(t, err)
	for id := range record.Objects {
		must(t, generation.atomic(id, []byte("damaged object")))
		break
	}
	reject(cache, cfg)
	must(t, generation.atomic("CHECKPOINT", []byte("incomplete")))
	reject(cache, cfg)
	bad := recovery
	bad.Manifest.Inventory = digest([]byte("tampered"))
	cfg.Recovery = &bad
	reject(missing, cfg)
	cfg.Recovery = &recovery
	cfg.Repository = "foreign"
	reject(missing, cfg)
	cfg.Repository = "demo"
	cfg.Base = digest([]byte("stale"))
	reject(missing, cfg)
	cfg.Base = seed.Snapshot
	to := ciOutput(t)
	result, err := missing.CI(ctx, dir, to, cfg)
	must(t, err)
	if result.Index.Mode != "full" || result.Index.Parsed != 2 || result.Objects >= seed.Objects {
		t.Fatal(result)
	}
	accepted, err := server.Receive(ctx, to, "demo", 2)
	must(t, err)
	if accepted != result.Transfer {
		t.Fatal(accepted)
	}
	cfg.Recovery = nil
	cfg.Base = accepted.Snapshot
	next := ciOutput(t)
	delta, err := missing.CI(ctx, ciTree(t, 3), next, cfg)
	must(t, err)
	if delta.Index.Parsed != 1 {
		t.Fatal(delta)
	}
	_, err = server.Receive(ctx, next, "demo", 2)
	must(t, err)
}

func TestCIRechecksContentAndPolicy(t *testing.T) {
	cache, server, seed := seedCI(t)
	ctx := t.Context()
	tree := ciTree(t, 1)
	cfg := CIOptions{Repository: "demo", Base: seed.Snapshot}
	// Keep name, length and mtime. Only the content digest changes.
	path := filepath.Join(tree, "lib/helpers.py")
	info, err := os.Stat(path)
	must(t, err)
	sensitive := "# token=" + strings.Repeat("x", int(info.Size())-9) + "\n"
	must(t, os.WriteFile(path, []byte(sensitive), 0600))
	must(t, os.Chtimes(path, info.ModTime(), info.ModTime()))
	out := ciOutput(t)
	next, err := cache.CI(ctx, tree, out, cfg)
	must(t, err)
	if next.Unchanged || next.Index.Files != 1 || next.Index.Excluded < 1 || next.Index.Deleted != 1 {
		t.Fatal(next)
	}
	_, err = server.Receive(ctx, negotiateCI(t, server, out, next), "demo", 2)
	must(t, err)
	db, err := server.Published(ctx, "demo", "")
	must(t, err)
	must(t, db.Verify(ctx, "", "", Options{}))
}

func TestCIInvalidCacheSelector(t *testing.T) {
	cache, server, _ := seedCI(t)
	ctx := t.Context()
	p, err := server.CIPlan(ctx, "demo", "")
	must(t, err)
	p.CacheKey = "../other"
	if _, err = cache.CI(ctx, ciTree(t, 1), ciOutput(t), CIOptions{Repository: "demo", Plan: &p}); err == nil {
		t.Fatal("unrelated cache selector")
	}
}

func TestCIConcurrent(t *testing.T) {
	cache, server, first := seedCI(t)
	cfg := CIOptions{Repository: "demo", Base: first.Snapshot}
	ctx := t.Context()
	dirs := []string{ciTree(t, 2), ciTree(t, 3), ciTree(t, 2)}
	outputs := []string{ciOutput(t), ciOutput(t), ciOutput(t)}
	var results [3]CIResult
	var errs [3]error
	var wg sync.WaitGroup
	for i := range dirs {
		wg.Go(func() { results[i], errs[i] = cache.CI(ctx, dirs[i], outputs[i], cfg) })
	}
	wg.Wait()
	for _, err := range errs {
		must(t, err)
	}
	if results[0].Snapshot != results[2].Snapshot || results[0].Snapshot == results[1].Snapshot {
		t.Fatal(results)
	}
	_, err := server.Receive(ctx, outputs[0], "demo", 2)
	must(t, err)
	if _, err = server.Receive(ctx, outputs[1], "demo", 2); err == nil || !strings.Contains(err.Error(), "stale") {
		t.Fatal(err)
	}
	retry, err := server.Receive(ctx, outputs[2], "demo", 2)
	must(t, err)
	if retry.Revisions != 0 {
		t.Fatal(retry)
	}
	cfg.Base = results[0].Snapshot
	same, err := cache.CI(ctx, ciTree(t, 2), ciOutput(t), cfg)
	must(t, err)
	if !same.Unchanged {
		t.Fatal(same)
	}
}

func TestCIPagedRecovery(t *testing.T) {
	ctx := t.Context()
	src, dir := setup(t)
	for i := range 160 {
		write(t, dir, fmt.Sprintf("dir%03d/file.py", i), fmt.Sprintf("def target%d(): return 1\n", i))
	}
	update(t, src, dir, Options{})
	server, id := seedReceiver(t, src)
	base, err := server.CIBase(ctx, "demo")
	must(t, err)
	raw, err := json.Marshal(base.Manifest)
	must(t, err)
	if len(raw) <= inlineLimit {
		t.Fatal("fixture needs pages")
	}
	write(t, dir, "dir025/file.py", "def target25(): return 2\n")
	cache, _ := setup(t)
	to := ciOutput(t)
	r, err := cache.CI(ctx, dir, to, CIOptions{Repository: "demo", Base: id, Recovery: &base})
	must(t, err)
	if len(r.Offer) < 3 {
		t.Fatal("missing changed manifest pages")
	}
	offer := negotiateCI(t, server, to, r)
	got, err := server.Receive(ctx, offer, "demo", 2)
	must(t, err)
	if got.Snapshot != r.Snapshot {
		t.Fatal(got)
	}
	reader, err := server.Published(ctx, "demo", "")
	must(t, err)
	must(t, reader.Verify(ctx, "", "", Options{}))
}

func TestCIGuards(t *testing.T) {
	cache, _, seed := seedCI(t)
	ctx := t.Context()
	dir := ciTree(t, 2)
	cfg := CIOptions{Repository: "demo", Base: seed.Snapshot}
	for _, opt := range []CIOptions{{Repository: "demo"}, {Repository: "demo", Base: seed.Snapshot, Checkpoint: true}, {Repository: "demo", Base: "bad"}, {Repository: "../escape", Checkpoint: true}, {Repository: "demo", Checkpoint: true, Recovery: &CIBase{}}} {
		if _, err := cache.CI(ctx, dir, ciOutput(t), opt); err == nil {
			t.Fatal(opt)
		}
	}
	for _, out := range []string{filepath.Join(dir, "bundle"), filepath.Join(cache.dir, "bundle"), t.TempDir()} {
		if _, err := cache.CI(ctx, dir, out, cfg); err == nil {
			t.Fatal(out)
		}
	}
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := cache.CI(cancelled, dir, ciOutput(t), cfg); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	write(t, dir, ".prismignore", "lib/\n")
	if _, err := cache.CI(ctx, dir, ciOutput(t), cfg); err == nil {
		t.Fatal("different screening policy")
	}
	entries, err := os.ReadDir(filepath.Dir(filepath.Join(cache.dir, seed.CacheKey)))
	must(t, err)
	if len(entries) != 1 || !slices.ContainsFunc(entries, func(e os.DirEntry) bool { return e.Name() == seed.Snapshot }) {
		t.Fatal(entries)
	}
}

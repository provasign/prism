package parts

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// Simulate a process exit after installation of the new immutable root
// and before the single ACCEPTED rename. No production crash hooks.
type resetCrashContext struct {
	context.Context
	file string
}

func (c resetCrashContext) Err() error {
	if _, err := os.Stat(c.file); err == nil {
		os.Exit(73)
	}
	return c.Context.Err()
}
func TestPolicyResetCrash(t *testing.T) {
	if serverDir := os.Getenv("PARTS_TEST_CRASH_RECEIVER"); serverDir != "" {
		server, err := Open(serverDir)
		must(t, err)
		ctx := resetCrashContext{t.Context(), filepath.Join(serverDir, "objects", "public-"+os.Getenv("PARTS_TEST_NEW"))}
		_, err = server.ResetPolicy(ctx, os.Getenv("PARTS_TEST_UPLOAD"), "demo", os.Getenv("PARTS_TEST_OLD"), 2)
		t.Fatalf("did not crash: %v", err)
	}
	ctx := t.Context()
	_, server, seed := seedCI(t)
	cache, tree := setup(t)
	write(t, tree, "ok.go", "package p\nfunc Changed(){}\n")
	write(t, tree, ".prismignore", "private/\n")
	write(t, server.dir, ".prismignore", "private/\n")
	upload := ciOutput(t)
	fresh, err := cache.CI(ctx, tree, upload, CIOptions{Repository: "demo", Checkpoint: true})
	must(t, err)
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestPolicyResetCrash$")
	cmd.Env = append(os.Environ(), "PARTS_TEST_CRASH_RECEIVER="+server.dir, "PARTS_TEST_UPLOAD="+upload, "PARTS_TEST_OLD="+seed.Snapshot, "PARTS_TEST_NEW="+fresh.Snapshot)
	out, err := cmd.CombinedOutput()
	var exit *exec.ExitError
	if !errors.As(err, &exit) || exit.ExitCode() != 73 {
		t.Fatalf("%v %s", err, out)
	}
	current, err := server.ResetBase(ctx, "demo")
	must(t, err)
	if current != seed.Snapshot {
		t.Fatal("partial commit", current)
	}
	for _, id := range []string{"", seed.Snapshot, fresh.Snapshot} {
		if _, err := server.Published(ctx, "demo", id); err == nil {
			t.Fatal("served during interrupted reset", id)
		}
	}
	_, err = server.ResetPolicy(ctx, upload, "demo", current, 2)
	must(t, err)
	got, err := server.Scrub(ctx, "demo", 2, true)
	must(t, err)
	if got.Revisions != 1 || got.Snapshot != fresh.Snapshot {
		t.Fatal(got)
	}
}

func TestPolicyResetConcurrent(t *testing.T) {
	ctx := t.Context()
	_, server, seed := seedCI(t)
	type proposal struct{ dir, id string }
	var options []proposal
	for i := range 2 {
		cache, _ := setup(t)
		dir := ciOutput(t)
		r, err := cache.CI(ctx, ciTree(t, i+10), dir, CIOptions{Repository: "demo", Checkpoint: true})
		must(t, err)
		options = append(options, proposal{dir, r.Snapshot})
	}
	start := make(chan struct{})
	results := make(chan string, 2)
	for _, x := range options {
		go func() {
			<-start
			_, err := server.ResetPolicy(ctx, x.dir, "demo", seed.Snapshot, 2)
			if err != nil {
				results <- ""
			} else {
				results <- x.id
			}
		}()
	}
	close(start)
	a, b := <-results, <-results
	if (a == "") == (b == "") {
		t.Fatal("expected one winner", a, b)
	}
	head, err := server.ResetBase(ctx, "demo")
	must(t, err)
	if head != a+b {
		t.Fatal(head)
	}
	for _, x := range options {
		if _, err = server.ResetPolicy(ctx, x.dir, "demo", seed.Snapshot, 2); err == nil {
			t.Fatal("stale reset")
		}
	}
}

func TestPolicyResetSensitivePaths(t *testing.T) {
	ctx := t.Context()
	cache, tree := setup(t)
	server := newReceiver(t, "demo", "")
	write(t, tree, "ok.go", "package p\nfunc Visible(){}\n")
	write(t, tree, "payroll/pay.go", "package pay\nfunc PayrollMarker(){}\n")
	seed := ciOutput(t)
	first, err := cache.CI(ctx, tree, seed, CIOptions{Repository: "demo", Checkpoint: true})
	must(t, err)
	_, err = server.Receive(ctx, seed, "demo", 2)
	must(t, err)
	pinned, err := server.Published(ctx, "demo", first.Snapshot)
	must(t, err)
	matches, err := pinned.Search(ctx, "", "PayrollMarker", "", 10)
	must(t, err)
	if len(matches.Matches) == 0 {
		t.Fatal("missing fixture")
	}
	write(t, tree, "ok.go", "package p\nfunc Visible(){}\nfunc More(){}\n")
	child := ciOutput(t)
	second, err := cache.CI(ctx, tree, child, CIOptions{Repository: "demo", Base: first.Snapshot})
	must(t, err)
	_, err = server.Receive(ctx, child, "demo", 2)
	must(t, err)
	_, _, err = pinned.Snapshot("")
	must(t, err)
	const setting = "sensitive_paths:\n  - payroll/**\n"
	write(t, tree, "prism.yaml", setting)
	delta := ciOutput(t)
	_, err = cache.CI(ctx, tree, delta, CIOptions{Repository: "demo", Base: second.Snapshot})
	must(t, err)
	if _, err = server.Receive(ctx, delta, "demo", 2); err == nil {
		t.Fatal("ordinary delta changed sensitive policy")
	}
	// No manual policy change on the receiver. Reopening it must not
	// resurrect the previous head or any ancestor.
	reopened, err := Open(server.dir)
	must(t, err)
	for _, key := range []string{"", first.Snapshot, second.Snapshot} {
		if _, e := reopened.Published(ctx, "demo", key); !errors.Is(e, os.ErrPermission) {
			t.Fatalf("old ID reachable: %s, %v", key, e)
		}
	}
	if _, e := pinned.Search(ctx, "", "PayrollMarker", "", 10); !errors.Is(e, os.ErrPermission) {
		t.Fatal("stale reader", e)
	}
	// A trusted administrator tightens the receiver independently of CI.
	write(t, server.dir, "prism.yaml", setting)
	if _, err = server.CIPlan(ctx, "demo", ""); err == nil {
		t.Fatal("issued a stale plan")
	}
	if _, err = server.CIBase(ctx, "demo"); err == nil {
		t.Fatal("exported revoked history")
	}
	if _, err = pinned.Search(ctx, "", "PayrollMarker", "", 10); err == nil {
		t.Fatal("open reader kept access")
	}
	token, err := server.ResetBase(ctx, "demo")
	must(t, err)
	if token != second.Snapshot {
		t.Fatal(token)
	}
	untrusted := ciOutput(t)
	other, dir := setup(t)
	write(t, dir, "payroll/pay.go", "package pay\nfunc NotAllowed(){}\n")
	_, err = other.CI(ctx, dir, untrusted, CIOptions{Repository: "demo", Checkpoint: true})
	must(t, err)
	if _, err = server.ResetPolicy(ctx, untrusted, "demo", token, 2); err == nil {
		t.Fatal("trusted upload's path policy")
	}
	bundle := ciOutput(t)
	current, err := cache.CI(ctx, tree, bundle, CIOptions{Repository: "demo", Checkpoint: true})
	must(t, err)
	if _, err = server.Receive(ctx, bundle, "demo", 2); err == nil {
		t.Fatal("ordinary upload reset history")
	}
	if _, err = server.ResetPolicy(ctx, child, "demo", token, 2); err == nil {
		t.Fatal("reset accepted delta")
	}
	_, err = server.ResetPolicy(ctx, bundle, "demo", token, 2)
	must(t, err)
	for _, id := range []string{first.Snapshot, second.Snapshot} {
		if _, err := server.Published(ctx, "demo", id); err == nil {
			t.Fatal("retired ID served")
		}
		if _, err := os.Stat(filepath.Join(server.dir, "objects", "public-"+id)); err != nil {
			t.Fatal("retired object lost", err)
		}
	}
	if _, _, err = pinned.Snapshot(""); err == nil {
		t.Fatal("pin survived reset")
	}
	fresh, err := server.Published(ctx, "demo", "")
	must(t, err)
	matches, err = fresh.Search(ctx, "", "PayrollMarker", "", 10)
	must(t, err)
	if len(matches.Matches) != 0 {
		t.Fatal("leak")
	}
	plan, err := server.CIPlan(ctx, "demo", "")
	must(t, err)
	if plan.Base != current.Snapshot {
		t.Fatal(plan)
	}
	write(t, tree, "ok.go", "package p\nfunc Later(){}\n")
	follow := ciOutput(t)
	_, err = cache.CI(ctx, tree, follow, CIOptions{Repository: "demo", Plan: &plan})
	must(t, err)
	_, err = server.Receive(ctx, follow, "demo", 2)
	must(t, err)
	if _, err = server.ResetPolicy(ctx, seed, "demo", current.Snapshot, 2); err == nil {
		t.Fatal("replayed reset")
	}
}

func TestPolicyResetScreeningVersion(t *testing.T) {
	ctx := t.Context()
	server := newReceiver(t, "demo", "")
	cache, tree := setup(t)
	write(t, tree, "ok.go", "package p\nfunc Public(){}\n")
	upload := ciOutput(t)
	// Use an actual worker with an older built-in policy identifier.
	tmp := t.TempDir()
	src, err := filepath.Abs("privacy.go")
	must(t, err)
	original, err := os.ReadFile(src)
	must(t, err)
	alt := filepath.Join(tmp, "privacy.go")
	must(t, os.WriteFile(alt, []byte(strings.Replace(string(original), screeningVersion, "screen-2", 1)), 0600))
	spec, err := json.Marshal(map[string]map[string]string{"Replace": {src: alt}})
	must(t, err)
	overlay := filepath.Join(tmp, "overlay.json")
	must(t, os.WriteFile(overlay, spec, 0600))
	old := filepath.Join(tmp, "old-ci.exe")
	run := func(exe string, args ...string) {
		t.Helper()
		out, e := exec.CommandContext(ctx, exe, args...).CombinedOutput()
		if e != nil {
			t.Fatalf("%v %s", e, out)
		}
	}
	run("go", "build", "-overlay", overlay, "-o", old, "../../cmd/prism-ci")
	run(old, "ci", "-checkpoint", "-store", cache.dir, "-repo", tree, "-repository", "demo", "-to", upload)
	run(old, "receive", "-store", server.dir, "-repository", "demo", "-from", upload)
	prior, err := server.ResetBase(ctx, "demo")
	must(t, err)
	if _, err = server.Published(ctx, "demo", prior); err == nil {
		t.Fatal("screen-2 data served")
	}
	// A pre-reset-protocol receiver stored only the ID.
	write(t, filepath.Join(server.dir, "objects"), "ACCEPTED", prior+"\n")
	base, err := server.ResetBase(ctx, "demo")
	must(t, err)
	if base != prior {
		t.Fatal(base)
	}
	if _, err = server.Published(ctx, "demo", ""); err == nil {
		t.Fatal("legacy policy served")
	}
	next := ciOutput(t)
	result, err := cache.CI(ctx, tree, next, CIOptions{Repository: "demo", Checkpoint: true})
	must(t, err)
	if _, err = server.Receive(ctx, next, "demo", 2); err == nil {
		t.Fatal("implicit reset")
	}
	_, err = server.ResetPolicy(ctx, next, "demo", prior, 2)
	must(t, err)
	if _, err = server.Published(ctx, "demo", prior); err == nil {
		t.Fatal("old ID served")
	}
	head, err := server.CIBase(ctx, "demo")
	must(t, err)
	if head.Snapshot != result.Snapshot || head.Manifest.Parent != "" {
		t.Fatal(head)
	}
}

func TestPolicySuspendsOnCIOffer(t *testing.T) {
	ctx := t.Context()
	cache, server, seed := seedCI(t)
	tree := ciTree(t, 1)
	write(t, tree, "prism.yaml", "sensitive_paths: lib/**\n")
	cfg, err := server.CIPlan(ctx, "demo", "")
	must(t, err)
	dir := ciOutput(t)
	next, err := cache.CI(ctx, tree, dir, CIOptions{Repository: "demo", Plan: &cfg})
	must(t, err)
	offer := t.TempDir()
	offerFiles(t, dir, offer, next.Offer)
	if _, e := server.CIPlan(ctx, "demo", offer); e == nil || !strings.Contains(e.Error(), "suspended") {
		t.Fatal(e)
	}
	if _, e := server.Published(ctx, "demo", seed.Snapshot); !errors.Is(e, os.ErrPermission) {
		t.Fatal(e)
	}
	if _, e := server.CIBase(ctx, "demo"); !errors.Is(e, os.ErrPermission) {
		t.Fatal(e)
	}
	old, err := server.ResetBase(ctx, "demo")
	must(t, err)
	if old != seed.Snapshot {
		t.Fatal(old)
	}
	full := ciOutput(t)
	_, err = cache.CI(ctx, tree, full, CIOptions{Repository: "demo", Checkpoint: true})
	must(t, err)
	_, err = server.ResetPolicy(ctx, full, "demo", old, 2)
	must(t, err)
	db, err := server.Published(ctx, "demo", "")
	must(t, err)
	got, err := db.Search(ctx, "", "helper", "", 10)
	must(t, err)
	if len(got.Matches) > 0 {
		t.Fatal("held source returned after reset")
	}
}

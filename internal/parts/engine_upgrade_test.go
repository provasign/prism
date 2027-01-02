package parts

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/provasign/grove/pkg/backend"
)

func TestEngineMetadata(t *testing.T) {
	// The current version bypasses historical parsing. Check the entire
	// name directly so it will still be readable after the next upgrade.
	if !groveEpochs.MatchString(backend.Version) {
		t.Fatalf("unrecognized Grove engine naming scheme %q", backend.Version)
	}

	const old = "grove/extractor=2026-12-31.1;resolver=2026-12-31-language-graph-v85-test;structural/v1"
	_, resolver, ok := strings.Cut(backend.Version, ";resolver=")
	if !ok {
		t.Fatal(backend.Version)
	}
	for _, name := range []string{old, "grove/extractor=2026-12-31.1;resolver=" + resolver} {
		m := Manifest{Engine: name}
		must(t, m.validateNative())
		if !m.needsEngineUpgrade() {
			t.Fatal(name)
		}
	}
	for _, name := range []string{"", old + ";", old + typedEngine, old + ";javac-calls/v2", strings.Replace(old, "12-31", "13-31", 1), strings.Replace(old, "v85", "v?", 1), strings.Replace(old, ";resolver=", ";unknown=", 1), strings.TrimSuffix(old, "v1") + "v2"} {
		if (Manifest{Engine: name}).validateNative() == nil {
			t.Errorf("accepted malformed engine %q", name)
		}
	}
}

// Build an older writer without mutating the module cache or global versions.
// Only the resolver epoch changes. Its receipts, digests and publications
// are produced through the same CLI as a real upgrade.
func TestCIEngineUpgrade(t *testing.T) {
	if testing.Short() {
		t.Skip("builds a second prism-ci")
	}
	ctx := t.Context()
	tmp := t.TempDir()
	run := func(args ...string) []byte {
		t.Helper()
		b, err := exec.CommandContext(ctx, args[0], args[1:]...).CombinedOutput()
		if err != nil {
			t.Fatalf("%s: %v: %s", args[0], err, b)
		}
		return b
	}
	// Replace the Prism alias, since Go forbids overlays under GOMODCACHE.
	original, err := filepath.Abs("index.go")
	must(t, err)
	file, err := os.ReadFile(original)
	must(t, err)
	extractor, _, ok := strings.Cut(backend.Version, ";resolver=")
	if !ok {
		t.Fatal(backend.Version)
	}
	prior := extractor + ";resolver=2026-12-31-language-graph-v85-test;structural/v1"
	const declaration = "const structuralEngine = "
	fixture := strings.Replace(string(file), declaration+"backend.Version", declaration+strconv.Quote(prior), 1)
	if fixture == string(file) {
		t.Fatal("missing structural engine declaration")
	}
	alt := filepath.Join(tmp, "index.go")
	must(t, os.WriteFile(alt, []byte(fixture), 0600))
	mapping, err := json.Marshal(map[string]map[string]string{"Replace": {original: alt}})
	must(t, err)
	overlay := filepath.Join(tmp, "overlay.json")
	must(t, os.WriteFile(overlay, mapping, 0600))
	old := filepath.Join(tmp, "old-ci.exe")
	run("go", "build", "-overlay", overlay, "-o", old, "../../cmd/prism-ci")

	for _, models := range []string{"structural", "go", "java", "both"} {
		t.Run(models, func(t *testing.T) {
			cache, dir := setup(t)
			write(t, dir, "x.go", "package x\nfunc Add() int {return 1}\nfunc Start() int {return Add()}\n")
			out := ciOutput(t)
			args := []string{old, "ci", "-store", cache.dir, "-repository", "demo", "-checkpoint", "-resolver", "-repo", dir, "-to", out}
			opt := Options{Resolver: true}
			if models == "go" || models == "both" {
				opt = compilerOptions(t, nativeTask{Name: "g", Language: "go", Package: "example.test/x", Files: []string{"x.go"}})
				opt.Check = false
				args = append(args, "-native-context", opt.NativeContext)
			}
			if models == "java" || models == "both" {
				version := requireJava(t)
				write(t, dir, "Example.java", "public class Example {\n static int pick(){return 1;}\n static int run(){return pick();}\n}\n")
				opt.JavaContext = filepath.Join(t.TempDir(), "java.json")
				writeJavaModel(t, opt.JavaContext, javaExport{Version: 1, Targets: []javaTask{{Task: "j", Files: []string{"Example.java"}, Roots: []string{"."}, JDK: version, Release: 17}}})
				args = append(args, "-java-context", opt.JavaContext)
			}
			run(args...)
			reject := newReceiver(t, "demo", "")
			if _, err := reject.Receive(ctx, out, "demo", 2); err == nil || !strings.Contains(err.Error(), "current engine") {
				t.Fatalf("old upload: %v", err)
			}
			for _, mode := range []string{"warm", "recover"} {
				t.Run(mode, func(t *testing.T) {
					server := newReceiver(t, "demo", "")
					run(old, "receive", "-store", server.dir, "-repository", "demo", "-from", out)
					prior, err := server.CIBase(ctx, "demo")
					must(t, err)
					cfg := CIOptions{Repository: "demo", Base: prior.Snapshot, Options: opt}
					job := cache
					if mode == "recover" {
						job, _ = setup(t)
						cfg.Recovery = &prior
					}
					if opt.NativeContext != "" || opt.JavaContext != "" {
						bad := cfg
						bad.Options = Options{}
						if _, e := job.CI(ctx, dir, ciOutput(t), bad); e == nil {
							t.Fatal("dropped model")
						}
					}
					to := ciOutput(t)
					next, err := job.CI(ctx, dir, to, cfg)
					must(t, err)
					r := next.Index
					if r.Mode != "full" || r.Parsed != r.Files || r.Parsed == 0 || r.Resolver.Cache != "built" || r.Resolver.PagesRead != 0 || r.Resolver.FactPacksRead != 0 {
						t.Fatal(r, r.Resolver)
					}
					if opt.JavaContext != "" && (r.Java == nil || len(r.Java.Recompiled) != 1 || r.Java.ClassCacheHits != 0) {
						t.Fatal(r.Java)
					}
					if opt.NativeContext != "" && (r.Native == nil || len(r.Native.Recompiled) != 1) {
						t.Fatal(r.Native)
					}
					_, err = server.Receive(ctx, to, "demo", 2)
					must(t, err)
					head, err := server.CIBase(ctx, "demo")
					must(t, err)
					if head.Manifest.Parent != prior.Snapshot || head.Manifest.Engine != head.Manifest.currentEngine() || head.Snapshot != next.Snapshot {
						t.Fatal(head)
					}
					for _, id := range []string{prior.Snapshot, next.Snapshot} {
						db, err := server.Published(ctx, "demo", id)
						must(t, err)
						must(t, db.Verify(ctx, "", "", Options{}))
						if len(callers(t, db, "", "Add")) != 1 {
							t.Fatal(id)
						}
						if opt.JavaContext != "" && len(callers(t, db, "", "Example.pick")) != 1 {
							t.Fatal(id)
						}
					}
				})
			}
		})
	}
}

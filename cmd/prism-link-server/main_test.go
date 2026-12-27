package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// The server is the part an operator reviews and exposes to a network. It is
// the standard library and these packages: a parser, the index's database or
// any other module in it is a mistake in what one of them imports.
func TestServerLinksNoEngine(t *testing.T) {
	const module = "github.com/provasign/prism/v2/"
	allowed := map[string]bool{"cmd/prism-link-server": true, "internal/linkservercmd": true, "internal/linkserver": true,
		"internal/boundary": true, "internal/flagiter": true, "internal/version": true}
	cmd := exec.Command("go", "list", "-deps", "-f", "{{if not .Standard}}{{.ImportPath}}{{end}}", ".")
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("go list: %v", err)
	}
	for _, p := range strings.Fields(string(out)) {
		if own, ok := strings.CutPrefix(p, module); !ok || !allowed[own] {
			t.Errorf("prism-link-server links %s", p)
		}
	}
}

// Built without a C compiler, as the image is, it runs under its own name
// and still takes the arguments that used to follow `prism`.
func TestServerProgram(t *testing.T) {
	bin := filepath.Join(t.TempDir(), "prism-link-server")
	if runtime.GOOS == "windows" {
		bin += ".exe"
	}
	build := exec.Command("go", "build", "-o", bin, ".")
	build.Env = append(os.Environ(), "CGO_ENABLED=0")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build: %v\n%s", err, out)
	}
	run := func(args ...string) string {
		t.Helper()
		out, err := exec.Command(bin, args...).CombinedOutput()
		if err != nil {
			t.Fatalf("%v: %v\n%s", args, err, out)
		}
		return string(out)
	}
	for _, args := range [][]string{{"help"}, {"--help"}, {"link-server", "help"}} {
		out := run(args...)
		if !strings.Contains(out, "  prism-link-server token create ") || strings.Contains(out, "prism link-server") {
			t.Errorf("%v names the wrong program:\n%s", args, out)
		}
	}
	if out := run("--version"); !strings.HasPrefix(out, "prism-link-server ") {
		t.Errorf("--version = %q", out)
	}
	store, tokens := t.TempDir(), filepath.Join(t.TempDir(), "tokens.json")
	if out := run("check", "--dir", store); !strings.Contains(out, "0 repositories, 0 bundles, 0 problems") {
		t.Errorf("check = %q", out)
	}
	run("token", "create", "--tokens", tokens, "--name", "ci", "--read", "*")
	if out := run("link-server", "token", "list", "--tokens", tokens); !strings.Contains(out, "ci") {
		t.Errorf("token list = %q", out)
	}
	out, err := exec.Command(bin, "--dir", store, "--nope").CombinedOutput()
	if err == nil || !strings.Contains(string(out), "see prism-link-server help") {
		t.Errorf("unknown flag: %v %q", err, out)
	}
	out, err = exec.Command(bin, "--dir", store).CombinedOutput()
	if err == nil || !strings.Contains(string(out), "prism-link-server token create") {
		t.Errorf("no credentials: %v %q", err, out)
	}
}

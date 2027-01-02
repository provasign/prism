package parts

import (
	"os"
	"path/filepath"
	"testing"
)

func TestSensitivePathsPublication(t *testing.T) {
	ctx := t.Context()
	s, root := setup(t)
	const marker = "PayrollOnlySentinel"
	write(t, root, "public.go", "package p\nfunc PublicRoute(){}\n")
	write(t, root, "payroll/pay.go", "package payroll\nfunc "+marker+"(){}\n")
	write(t, root, "unit/internal.go", "package unit\nfunc "+marker+"Unit(){}\n")
	first := update(t, s, root, Options{})
	write(t, root, "prism.yaml", "sensitive_paths:\n  - payroll/**\n")
	write(t, root, "unit/prism.yml", "sensitive_paths: internal.go\n")
	next := update(t, s, root, Options{})
	if first.Snapshot == next.Snapshot || next.Files != 1 {
		t.Fatal(next)
	}
	view, err := os.OpenRoot(root)
	must(t, err)
	defer view.Close()
	if _, err := screenedInput(view, "payroll/pay.go"); err == nil {
		t.Fatal("compiler accepted held input")
	}
	receiver := newReceiver(t, "demo", "")
	bundle, _ := staged(t, s, "demo", next.Snapshot, "")
	_, err = receiver.Receive(ctx, bundle.dir, "demo", 2)
	must(t, err)
	db, err := receiver.Published(ctx, "demo", "")
	must(t, err)
	for _, term := range []string{marker, "sensitive_paths", "PublicRoute"} {
		result, err := db.Search(ctx, "", term, "", 10)
		must(t, err)
		if (len(result.Matches) > 0) != (term == "PublicRoute") {
			t.Fatalf("%s returned %d matches", term, len(result.Matches))
		}
	}
}

func TestSensitivePathsCI(t *testing.T) {
	ctx := t.Context()
	cache, tree := setup(t)
	receiver := newReceiver(t, "demo", "")
	write(t, tree, "prism.yaml", "sensitive_paths:\n  - payroll/**\n")
	write(t, tree, "payroll/pay.go", "package payroll\nfunc HiddenSalary(){}\n")
	write(t, tree, "show.go", "package show\nfunc Show(){}\n")
	for i := range 2 {
		plan, err := receiver.CIPlan(ctx, "demo", "")
		must(t, err)
		upload := filepath.Join(t.TempDir(), "bundle")
		result, err := cache.CI(ctx, tree, upload, CIOptions{Repository: "demo", Plan: &plan})
		must(t, err)
		if result.Index.Files != 1 || result.Unchanged != (i == 1) {
			t.Fatal(result)
		}
		if i == 0 {
			_, err = receiver.Receive(ctx, upload, "demo", 2)
			must(t, err)
		}
	}
	pub, err := receiver.Published(ctx, "demo", "")
	must(t, err)
	got, err := pub.Search(ctx, "", "HiddenSalary", "", 5)
	must(t, err)
	if len(got.Matches) > 0 {
		t.Fatal("published held source")
	}
}

func TestScreenedNativeDependencyClosure(t *testing.T) {
	s, dir := setup(t)
	var targets []nativeTask
	for _, name := range []string{"held", "client", "independent"} {
		f := name + "/a.go"
		write(t, dir, f, "package "+name+"\nfunc Work(){}\n")
		targets = append(targets, nativeTask{Name: name, Language: "go", Package: "example.org/" + name, Files: []string{f}})
	}
	targets[1].Depends = []string{"held"}
	write(t, dir, "prism.yaml", "sensitive_paths: held/**\n")
	opt := compilerOptions(t, targets...)
	for range 2 {
		r := update(t, s, dir, opt)
		if r.Native == nil || r.Native.ExcludedTargets != 2 || r.Native.CoveredFiles != 1 || r.Files != 2 {
			t.Fatalf("%+v", r.Native)
		}
	}
	if _, err := s.Index(t.Context(), dir, compilerOptions(t, targets[:2]...)); err == nil {
		t.Fatal("silently dropped all compiler coverage")
	}
}

func TestScreeningSourceContexts(t *testing.T) {
	for _, body := range []string{
		"// a parameter reduced to a token:\nfunc f(){}",
		"limit.allow(\"token:\"+p.ID)",
		"key := []string{\"secret\", \"token\", \"password\"}",
		"req.Header.Set(\"Authorization\", \"Bearer \"+value)",
		"x := Config{Token: os.Getenv(\"AUTH_KEY\")}",
		"spec := map[string]string{\"Authorization\":\"Bearer \"+value}",
	} {
		if unsafeContent("example.go", []byte(body)) {
			t.Errorf("excluded %q", body)
		}
	}
	for _, body := range []string{
		"const password = \"example-value\"",
		"req.Header.Set(\"Authorization\", \"Bearer sample-value\")",
		"// apiKey: sample-value",
		"var k = \"https://person:sample-value@host\"",
		"cfg := Config{Token: \"sample-value\"}",
	} {
		if !unsafeContent("example.go", []byte(body)) {
			t.Errorf("missed %q", body)
		}
	}
	if unsafeContent("go.mod", []byte("require example.org/demo v0.0.0-20261210221507-d305aa4f6a17")) {
		t.Fatal("pseudo-version timestamp was treated as a card")
	}
	if !unsafeContent("go.mod", []byte("// 4111 1111 1111 1111")) {
		t.Fatal("ignored unrelated card number")
	}
}

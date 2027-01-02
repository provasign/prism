package parts

import (
	"os"
	"path/filepath"
	"slices"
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

func TestScreeningCredentialContexts(t *testing.T) {
	for _, tc := range []struct{ name, body string }{
		{"x.go", `os.Setenv("DB_PASSWORD", "hunter2horse")`},
		{"x.go", `m["password"] = "hunter2horse"`},
		{"x.py", `os.environ['DB_PASSWORD'] = 'hunter2horse'`},
		{"x.go", `var dbPassword string = "hunter2horse"`},
		{"X.java", `System.setProperty("javax.net.ssl.keyStorePassword", "hunter2horse")`},
		{"x.go", `// token = 9f8a7b6c5d4e3f2a for staging`},
		{"x.go", `// staging password = correcthorse`},
		{"x.go", `// password: correcthorse for the staging box`},
		{"x.go", `login(user, password, "correcthorse")`},
		{"x.html", `<p>password: correcthorse</p>`},
		{"x.go", `[]string{"password", "hunter2horse"}`},
		{"x.go", `flag.String("api-key", "9f8a7b6c5d4e3f2a", "key")`},
		{"x.go", `login(user, password, "hunter2horse")`},
		{"x.go", `// staging password = hunter2horse`},
		{"x.go", `// password: hunter2horse for the staging box`},
		{"x.py", `os.environ.setdefault('SECRET_KEY', 'hunter2horse')`},
		{"X.java", `props.setProperty("db.password", "hunter2horse")`},
		{"x.go", "data := \x60" + `{"kind": "Secret", "data": {"p":"aHVudGVyMg=="}}` + "\x60"},
		{"x.html", `<p>password: hunter2horse</p>`},
		{"x.go", `data := "{\"kind\":\"Secret\",\"data\":{\"p\":\"aHVudGVyMg==\"}}"`},
	} {
		if !unsafeContent(tc.name, []byte(tc.body)) {
			t.Errorf("missed %s fixture %q", tc.name, tc.body)
		}
	}
	for _, body := range []string{
		`os.Setenv("DB_PASSWORD", os.Getenv("OTHER"))`,
		`flag.String("api-key", "", "read from environment")`,
		`[]string{"password", "token", "secret"}`,
		`props.setProperty("db.password", supplied)`,
		`{"kind":"SecretRef"}`,
		`m["password"] = os.Getenv("PASSWORD")`,
		`var dbPassword string = getPassword()`,
		`System.setProperty("javax.net.ssl.keyStorePassword", supplied)`,
		`login(user, password, next)`,
		`// token = identifier for parser`,
		`[]string{"password", "salt", "method"}`,
		`// stored under a password: the value is read at runtime`,
		`strings.ReplaceAll(text, password, "***")`,
	} {
		if unsafeContent("x.go", []byte(body)) {
			t.Errorf("false positive %q", body)
		}
	}
}

// Compare an unchanged checkout against a private inventory created by a
// previous binary. Report paths only, never the matched bytes.
func TestScreeningChangeInventory(t *testing.T) {
	dir := os.Getenv("PRISM_PARTS_SCREENING_BASE")
	if dir == "" {
		t.Skip("set PRISM_PARTS_SCREENING_BASE to a previous private store")
	}
	db, err := Open(dir)
	must(t, err)
	_, m, err := db.Snapshot("")
	must(t, err)
	inv, err := scan(t.Context(), m.Repository, Options{})
	must(t, err)
	var withheld []string
	for _, part := range m.Parts {
		var files []textFile
		must(t, db.unpack(part.Text, &files))
		for _, f := range files {
			if inv.excludedSource(f.Path) {
				withheld = append(withheld, f.Path)
			}
		}
	}
	slices.Sort(withheld)
	t.Logf("newly withheld (%d) %q", len(withheld), withheld)
}

func TestOrdinaryCredentialReferences(t *testing.T) {
	for _, x := range []struct{ file, code string }{
		{"a.ts", "const f = () => ({ password: userPassword })"},
		{"a.ts", "const f = () => ({ token: auth.v2 })"},
		{"a.php", "$this->password = $password"},
		{"a.php", "$this->token = $token"},
		{"a.c", "u->password = newpasswd"},
		{"a.ts", "// Password: required for login"},
		{"a.py", "# password: optional"},
	} {
		if unsafeContent(x.file, []byte(x.code)) {
			t.Errorf("excluded %s: %s", x.file, x.code)
		}
	}
}

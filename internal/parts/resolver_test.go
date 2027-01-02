package parts

import (
	"bytes"
	"compress/flate"
	"encoding/gob"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/provasign/grove/pkg/backend"
)

// Distinct valid byte encodings of a compiler object must compare equal.
// Differing facts, candidates or metadata must still fail verification.
func TestCompilerComparisonAcrossEncodings(t *testing.T) {
	stored, _ := setup(t)
	fresh, _ := setup(t)
	must(t, os.MkdirAll(stored.dir, 0700))
	must(t, os.MkdirAll(fresh.dir, 0700))
	alternate := func(v any) string {
		t.Helper()
		var buf bytes.Buffer
		z, err := flate.NewWriter(&buf, flate.NoCompression)
		must(t, err)
		must(t, gob.NewEncoder(z).Encode(v))
		must(t, z.Close())
		key, err := fresh.put(buf.Bytes())
		must(t, err)
		return key
	}
	output := javaOutput{Task: "lib", Facts: []byte("binding")}
	edges := []backend.Edge{{From: "client", To: "lib", Type: "calls"}}
	obj, err := stored.pack(output)
	must(t, err)
	links, err := stored.pack(edges)
	must(t, err)
	have := &JavaSnapshot{Targets: []JavaTarget{{Task: "lib", Object: obj}}, Structural: map[string]string{"app": links}}
	want := &JavaSnapshot{Targets: []JavaTarget{{Task: "lib", Object: alternate(output)}}, Structural: map[string]string{"app": alternate(edges)}}
	if obj == want.Targets[0].Object || links == want.Structural["app"] {
		t.Fatal("expected different encodings")
	}
	must(t, stored.compareCompiler(have, fresh, want))
	want.CallSites++
	if stored.compareCompiler(have, fresh, want) == nil {
		t.Fatal("accepted wrong coverage")
	}
	want.CallSites--
	edges[0].To = "different"
	want.Structural["app"] = alternate(edges)
	if stored.compareCompiler(have, fresh, want) == nil {
		t.Fatal("accepted wrong structural candidate")
	}
	edges[0].To = "lib"
	want.Structural["app"] = alternate(edges)
	output.Facts = []byte("different")
	want.Targets[0].Object = alternate(output)
	if stored.compareCompiler(have, fresh, want) == nil {
		t.Fatal("accepted wrong compiler evidence")
	}
}

func TestResolverSeries(t *testing.T) {
	db, dir := setup(t)
	standard, _ := setup(t)
	replica, _ := setup(t)
	opt := Options{Resolver: true, Check: true, Modules: []string{"app", "lib", "other", "python"}}
	const file = "lib/src/main/java/pkg/Api.java"
	const api = "package pkg;\npublic class Api {\n public static int left(){ return 1; }\n public static int right(){ return 2; }\n public static int run(){ return left(); }\n}\n"
	const client = "package consumer;\nimport pkg.Api;\nclass Use {\n int go(){return Api.run();}\n}\n"
	const caller = "app/src/main/java/consumer/Use.java"
	write(t, dir, file, api)
	write(t, dir, caller, client)
	write(t, dir, "python/main.py", "def test():\n    print('Hello')\n")
	// The untouched part has an external routing object. Its manifest encoding
	// must remain identical even when its links were never materialized.
	var other strings.Builder
	other.WriteString("class Other {\n")
	for i := 0; i < 250; i++ {
		fmt.Fprintf(&other, "int f%d(){return f0();}\n", i)
	}
	write(t, dir, "other/Other.java", other.String()+"}\n")
	var original string
	step := func(expected string) Result {
		t.Helper()
		reopened, e := Open(db.dir)
		must(t, e)
		got := update(t, reopened, dir, opt)
		control := opt
		control.Resolver = false
		plain := update(t, standard, dir, control)
		if got.Snapshot != plain.Snapshot || !got.Checked || got.Mode != expected {
			t.Fatalf("mode %s, got %+v cache %+v control %+v", expected, got, got.Resolver, plain)
		}
		_, e = reopened.Sync(t.Context(), replica, "")
		must(t, e)
		must(t, replica.Verify(t.Context(), "", dir, opt))
		if got.Mode == "scoped" && (got.Resolver.Cache != "hit" || got.Resolver.LinkPacksRead >= got.Parts || got.Resolver.Files < 1) {
			t.Fatal(got.Resolver)
		}
		return got
	}
	first := step("full")
	original = first.Snapshot
	if first.Resolver.Cache != "built" {
		t.Fatal(first)
	}
	if r := step("reuse"); r.Resolver.Cache != "hit" {
		t.Fatal(r)
	}
	// An access edit reconsiders unedited callers, even with no prior link.
	hidden := strings.Replace(api, "public static int run", "private static int run", 1)
	write(t, dir, file, hidden)
	if r := step("scoped"); r.Resolver.Files != 2 {
		t.Fatal(r.Resolver)
	}
	write(t, dir, file, api)
	step("scoped")
	body := strings.Replace(api, "return left()", "return right()", 1)
	write(t, dir, file, body)
	if r := step("scoped"); r.Resolver.Files != 1 || r.Resolver.LinkPacksRead != 1 {
		t.Fatal(r.Resolver)
	}
	if len(callers(t, replica, original, "Api.left")) == 0 || len(callers(t, replica, "", "Api.right")) == 0 {
		t.Fatal("lost call after body change")
	}
	// Grow an earlier method, shifting two other declarations and the call
	// in run. Compare both directions with ordinary resolution and -check.
	multiline := strings.Replace(body, "return 1;", "\n right();\n return 1;", 1)
	write(t, dir, file, multiline)
	step("scoped")
	write(t, dir, file, body)
	step("scoped")
	// Two files in one revision, one body and one visibility change.
	write(t, dir, file, hidden)
	write(t, dir, caller, strings.Replace(client, "Api.run", "Api.left", 1))
	step("scoped")
	oldCache, e := os.ReadFile(filepath.Join(db.dir, resolverFile))
	must(t, e)
	write(t, dir, file, strings.Replace(api, "class Api {", "class Api {\n int extra(){return 1;}", 1))
	if r := step("full"); r.Resolver.Cache != "built" {
		t.Fatal(r)
	}
	write(t, db.dir, resolverFile, string(oldCache))
	if r := step("reuse"); r.Resolver.Cache != "built" {
		t.Fatal("stale cache accepted")
	}
	write(t, db.dir, resolverFile, "truncated")
	write(t, dir, file, api)
	if r := step("full"); r.Resolver.Cache != "built" {
		t.Fatal("broken cache accepted")
	}
	write(t, dir, file, strings.Replace(api, "package pkg;", "package pkg; import other.Other;", 1))
	if r := step("full"); r.Resolver.Cache != "built" {
		t.Fatal(r)
	}
	write(t, dir, "other/New.java", "class New {}")
	step("full")
	must(t, os.Remove(filepath.Join(dir, "other/New.java")))
	step("full")
	opt.Buckets = 7
	step("full")
}

func TestResolverDispatch(t *testing.T) {
	s, dir := setup(t)
	write(t, dir, "iface/demo/Op.java", "package demo; public interface Op { int invoke(); }")
	write(t, dir, "impl/demo/Task.java", "package demo; public class Task implements Op { public int invoke(){return 1;} }")
	const caller = "package demo;\nclass Client {\n int call(Op op){return op.invoke();}\n}\n"
	write(t, dir, "caller/demo/Client.java", caller)
	o := Options{Resolver: true, Check: true}
	update(t, s, dir, o)
	write(t, dir, "caller/demo/Client.java", strings.Replace(caller, "return op", "return 100+op", 1))
	if r := update(t, s, dir, o); r.Mode != "scoped" {
		t.Fatal(r.Resolver)
	}
}

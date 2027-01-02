package parts

import (
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestJavaSelectiveLinks(t *testing.T) {
	version := requireJava(t)
	store, dir := setup(t)
	const provider = "provider/api/Choice.java"
	const client = "client/front/View.java"
	const isolated = "isolated/other/Other.java"
	const api = "package api;\npublic class Choice {\n public static int choose(Number n){return 1;}\n public static int choose(Integer n){return 2;}\n}\n"
	const app = "package front;\nimport api.Choice;\nclass View {\n int run(){return Choice.choose(Integer.valueOf(2));}\n}\n"
	write(t, dir, provider, api)
	write(t, dir, client, app)
	write(t, dir, isolated, "package other;\nclass Other {\n int one(){return 1;}\n int two(){return one();}\n}\n")
	model := javaExport{Version: 1, Targets: []javaTask{
		{Task: "provider", Files: []string{provider}, Roots: []string{"provider"}, JDK: version, Release: 17},
		{Task: "client", Files: []string{client}, Roots: []string{"client"}, JDK: version, Release: 17, Classpath: []javaEntry{{Task: "provider"}}},
		{Task: "isolated", Files: []string{isolated}, Roots: []string{"isolated"}, JDK: version, Release: 17},
	}}
	opt := Options{JavaContext: filepath.Join(t.TempDir(), "java.json"), Resolver: true, Modules: []string{"provider", "client", "isolated"}}
	writeJavaModel(t, opt.JavaContext, model)
	start := update(t, store, dir, opt)
	ref := func(key string) string {
		list := callers(t, store, key, "Choice.choose")
		if len(list) != 1 || list[0].Source != "native" {
			t.Fatal(list)
		}
		return list[0].To
	}
	original := ref("")
	opt.Check = true
	write(t, dir, client, strings.Replace(app, "return Choice", "return 3 + Choice", 1))
	body := update(t, store, dir, opt)
	if body.Mode != "scoped" || body.Resolver.LinkPacksRead != 1 || !body.Checked || !slices.Equal(body.Java.Recompiled, []string{"client"}) {
		t.Fatalf("%+v %+v", body, body.Resolver)
	}
	_, first, e := store.Snapshot(start.Snapshot)
	must(t, e)
	_, second, e := store.Snapshot(body.Snapshot)
	must(t, e)
	if first.Java.Structural["isolated"] == "" || first.Java.Structural["isolated"] != second.Java.Structural["isolated"] {
		t.Fatal("lost untouched structural candidates")
	}
	write(t, dir, provider, strings.Replace(api, "public static int choose(Integer", "private static int choose(Integer", 1))
	hide := update(t, store, dir, opt)
	if hide.Mode != "scoped" || !hide.Checked || !slices.Contains(hide.LinksChanged, "client") || ref("") == original || ref(start.Snapshot) != original {
		t.Fatalf("%+v %+v", hide, hide.Resolver)
	}
	// A roster change forces ordinary resolution and restores every deferred candidate.
	write(t, dir, provider, strings.Replace(api, "public static int choose(Integer n){return 2;}", "", 1))
	wide := update(t, store, dir, opt)
	if wide.Mode == "scoped" || wide.Resolver.LinkPacksRead != 3 || !wide.Checked {
		t.Fatalf("%+v %+v", wide, wide.Resolver)
	}
}

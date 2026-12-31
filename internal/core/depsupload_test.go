package core

import (
	"archive/zip"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"testing"

	"github.com/provasign/prism/v2/internal/grove"
	"github.com/provasign/prism/v2/internal/linkbundle"
	"github.com/provasign/prism/v2/internal/linkserver"
	"github.com/provasign/prism/v2/internal/testtool"
)

// fixtureJavac finds a working javac: $JAVA_HOME, macOS java_home, then
// PATH (macOS's /usr/bin stub left out).
func fixtureJavac(t *testing.T) string {
	t.Helper()
	var homes []string
	if h := os.Getenv("JAVA_HOME"); h != "" {
		homes = append(homes, h)
	}
	if runtime.GOOS == "darwin" {
		if out, err := exec.Command("/usr/libexec/java_home").Output(); err == nil {
			homes = append(homes, strings.TrimSpace(string(out)))
		}
		homes = append(homes, "/opt/homebrew/opt/openjdk", "/usr/local/opt/openjdk")
	}
	for _, h := range homes {
		j := filepath.Join(h, "bin", "javac")
		if exec.Command(j, "-version").Run() == nil {
			return j
		}
	}
	if j, err := exec.LookPath("javac"); err == nil && !strings.HasPrefix(j, "/usr/bin/") && exec.Command(j, "-version").Run() == nil {
		return j
	}
	t.Skip("no JDK")
	return ""
}

// fixtureJar compiles srcs into a Maven-layout jar and pom under repo.
func fixtureJar(t *testing.T, javac, repo, group, artifact, version string, srcs map[string]string) {
	t.Helper()
	src, classes := t.TempDir(), t.TempDir()
	var files []string
	for p, body := range srcs {
		depsWrite(t, src, p, body)
		files = append(files, filepath.Join(src, p))
	}
	if out, err := exec.Command(javac, append([]string{"--release", "11", "-d", classes}, files...)...).CombinedOutput(); err != nil {
		t.Fatalf("javac: %v\n%s", err, out)
	}
	dir := filepath.Join(repo, strings.ReplaceAll(group, ".", "/"), artifact, version)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	f, err := os.Create(filepath.Join(dir, artifact+"-"+version+".jar"))
	if err != nil {
		t.Fatal(err)
	}
	zw := zip.NewWriter(f)
	var entries []string
	filepath.Walk(classes, func(p string, info os.FileInfo, err error) error {
		if err == nil && !info.IsDir() {
			entries = append(entries, p)
		}
		return nil
	})
	sort.Strings(entries)
	for _, p := range entries {
		rel, _ := filepath.Rel(classes, p)
		w, _ := zw.Create(filepath.ToSlash(rel))
		b, _ := os.ReadFile(p)
		w.Write(b)
	}
	w, _ := zw.Create("META-INF/maven/" + group + "/" + artifact + "/pom.properties")
	w.Write([]byte("groupId=" + group + "\nartifactId=" + artifact + "\nversion=" + version + "\n"))
	zw.Close()
	f.Close()
	depsWrite(t, dir, artifact+"-"+version+".pom", "<project><modelVersion>4.0.0</modelVersion><groupId>"+group+"</groupId><artifactId>"+
		artifact+"</artifactId><version>"+version+"</version></project>\n")
}

// Milestone fixture: a mixed-version upload (two Maven modules against
// codec 1.0 and 2.0) answers the same from the link server as locally:
// sites, versions, evidence and coverage, with the producer's jars and
// checkout gone.
func TestMixedVersionUploadMatchesLocal(t *testing.T) {
	javac := fixtureJavac(t)
	if _, err := exec.LookPath("mvn"); err != nil {
		t.Skip("mvn not on PATH")
	}
	home, _ := os.UserHomeDir()
	user := filepath.Join(home, ".m2", "repository")
	if _, err := os.Stat(filepath.Join(user, "org", "apache", "maven", "plugins", "maven-dependency-plugin")); err != nil {
		t.Skip("maven-dependency-plugin is not in the local Maven repository")
	}
	local := t.TempDir()
	entries, _ := os.ReadDir(user)
	for _, e := range entries {
		if e.Name() != "example" {
			if err := os.Symlink(filepath.Join(user, e.Name()), filepath.Join(local, e.Name())); err != nil {
				t.Skip("symlinks unavailable")
			}
		}
	}
	codec := map[string]string{"example/lib/Codec.java": "package example.lib;\n\npublic class Codec {\n  public static int parse(String s) { return 1; }\n}\n"}
	fixtureJar(t, javac, local, "example.lib", "codec", "1.0", codec)
	fixtureJar(t, javac, local, "example.lib", "codec", "2.0", codec)

	app, _ := filepath.EvalSymlinks(t.TempDir())
	pom := func(artifact, packaging, body string) string {
		return "<project><modelVersion>4.0.0</modelVersion><groupId>example.app</groupId><artifactId>" + artifact +
			"</artifactId><version>1.0</version><packaging>" + packaging + "</packaging>" + body + "</project>\n"
	}
	dep := func(v string) string {
		return "<dependencies><dependency><groupId>example.lib</groupId><artifactId>codec</artifactId><version>" + v + "</version></dependency></dependencies>"
	}
	depsWrite(t, app, ".mvn/maven.config", "-Dmaven.repo.local="+local+"\n")
	depsWrite(t, app, "pom.xml", pom("parent", "pom", "<modules><module>a</module><module>b</module></modules>"))
	depsWrite(t, app, "a/pom.xml", pom("a", "jar", dep("1.0")))
	depsWrite(t, app, "b/pom.xml", pom("b", "jar", dep("2.0")))
	depsWrite(t, app, "a/src/main/java/a/A.java", "package a;\n\nimport example.lib.Codec;\n\npublic class A {\n  public int f() { return Codec.parse(\"x\"); }\n}\n")
	depsWrite(t, app, "b/src/main/java/b/B.java", "package b;\n\nimport example.lib.Codec;\n\npublic class B {\n  public int f() { return Codec.parse(\"y\") + Codec.parse(\"z\"); }\n}\n")

	gc := grove.NewClient().WithTokenFromDir(app)
	if err := gc.EnsureRunning(t.Context()); err != nil {
		t.Fatalf("grove ensure: %v", err)
	}
	ctx := context.Background()
	if _, err := gc.Index(ctx, app); err != nil {
		t.Fatalf("index: %v", err)
	}
	gc.Shutdown()
	const key = "jvm:example.lib#Codec.parse"
	rep, err := Deps(ctx, app, DepsOptions{Symbol: key, Sites: true})
	if err != nil {
		t.Fatal(err)
	}
	localSites := map[string]string{}
	for _, s := range rep.Sites {
		localSites[s.File+":"+strconv.Itoa(s.Line)+":"+strconv.Itoa(s.Col)] = s.Dependency + " " + s.Evidence
	}
	versions := map[string]int{}
	for site, v := range localSites {
		versions[strings.SplitN(site, ":", 2)[0]+" "+v]++
	}
	if len(localSites) != 3 || versions["a/src/main/java/a/A.java example.lib:codec 1.0 locked"] != 1 ||
		versions["b/src/main/java/b/B.java example.lib:codec 2.0 locked"] != 2 {
		t.Fatalf("local sites = %v", localSites)
	}

	b, err := linkbundle.BuildAttributed(ctx, app, "example.org/app", "main", TrackedAttribution)
	if err != nil {
		t.Fatal(err)
	}
	b.SHA = "0123abc"
	store, err := linkserver.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Put(b); err != nil {
		t.Fatal(err)
	}
	// The producer's jars and checkout are gone.
	if err := os.RemoveAll(filepath.Join(local, "example")); err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(app); err != nil {
		t.Fatal(err)
	}
	resp := store.Consumers(linkserver.ConsumersRequest{Keys: []string{key}})
	if len(resp.Repos) != 1 {
		t.Fatalf("answer = %+v", resp)
	}
	r := resp.Repos[0]
	remote := map[string]string{}
	for _, s := range r.Sites {
		v := ""
		if s.Dep > 0 && s.Dep <= len(r.Dependencies) {
			d := r.Dependencies[s.Dep-1]
			v = strings.TrimSpace(d.Name+" "+d.Version) + " " + d.Evidence
		}
		remote[s.File+":"+strconv.Itoa(s.Line)+":"+strconv.Itoa(s.Col)] = v
	}
	for site, want := range localSites {
		if remote[site] != want {
			t.Errorf("%s: server %q, local %q", site, remote[site], want)
		}
	}
	if len(remote) != len(localSites) {
		t.Errorf("server sites %v, local %v", remote, localSites)
	}
	for i, c := range rep.Coverage {
		if i >= len(r.Coverage) || r.Coverage[i].Language != c.Language || r.Coverage[i].State != c.State || r.Coverage[i].Detail != c.Detail {
			t.Errorf("coverage: server %+v, local %+v", r.Coverage, rep.Coverage)
			break
		}
	}
}

// What only untracked build files say is in no part of a bundle: not in the
// names, not in the keys, not in the dependencies.
func TestBundleSaysNothingOfUntrackedBuildFiles(t *testing.T) {
	testtool.Require(t, "git")
	root, _ := filepath.EvalSymlinks(t.TempDir())
	depsWrite(t, root, "app.js", "import { left } from 'left';\nimport { b } from './web/b.js';\nexport function info() { return left(b()); }\n")
	depsWrite(t, root, "web/b.js", "export function b() { return 1; }\n")
	for _, args := range [][]string{{"init", "-q"}, {"add", "."}} {
		if out, err := exec.Command("git", append([]string{"-C", root}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("%v %s", err, out)
		}
	}
	depsWrite(t, root, "package.json", `{"name":"onlyhere","version":"7.7.7","dependencies":{"onlyhere-dep":"1.0.0","left":"npm:onlyhere-fork@1.0.0"}}`)
	depsWrite(t, root, "package-lock.json", `{"name":"onlyhere","lockfileVersion":3,"packages":{"":{"name":"onlyhere","dependencies":{"onlyhere-dep":"1.0.0"}},"node_modules/onlyhere-dep":{"version":"1.0.0"},"node_modules/left":{"name":"onlyhere-fork","version":"1.0.0"}}}`)
	depsWrite(t, root, "web/package.json", `{"name":"onlyhere-web"}`)
	depsWrite(t, root, "mine.js", "import x from 'onlyhere-import';\nexport function onlyhereFn() { return x(); }\n")
	bundle := func() string {
		t.Helper()
		gc := grove.NewClient().WithTokenFromDir(root)
		if err := gc.EnsureRunning(t.Context()); err != nil {
			t.Fatalf("grove ensure: %v", err)
		}
		defer gc.Shutdown()
		if _, err := gc.Index(t.Context(), root); err != nil {
			t.Fatalf("index: %v", err)
		}
		b, err := linkbundle.BuildAttributed(t.Context(), root, "example.org/app", "main", TrackedAttribution)
		if err != nil {
			t.Fatal(err)
		}
		data, err := json.Marshal(b)
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}
	if s := bundle(); strings.Contains(s, "onlyhere") {
		t.Errorf("bundle: %s", s)
	}
	if out, err := exec.Command("git", "-C", root, "add", ".").CombinedOutput(); err != nil {
		t.Fatalf("%v %s", err, out)
	}
	s := bundle()
	for _, want := range []string{`"npm:onlyhere#info"`, `"npm:onlyhere-web#b"`, `"npm:onlyhere#onlyhereFn"`, `"name":"onlyhere-dep"`} {
		if !strings.Contains(s, want) {
			t.Errorf("tracked, and no %s in %s", want, s)
		}
	}
}

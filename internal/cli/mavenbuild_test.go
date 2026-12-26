package cli

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/provasign/prism/v2/internal/linkserver"
	"github.com/provasign/prism/v2/internal/testtool"
)

// The route of a controller is on an interface that comes in a library,
// and the library is found only when the build gets its arguments: from
// prism.yaml, from the job, and a variable the job names.
func TestExportReadsRoutesOfALibraryTheBuildResolves(t *testing.T) {
	testtool.Require(t, "git")
	if runtime.GOOS == "windows" {
		t.Skip("shell stand-in for mvn")
	}
	home := javaHome()
	javac := filepath.Join(home, "bin", "javac")
	if home == "" || !fileExists(javac) {
		t.Skip("no JDK")
	}
	base, _ := filepath.EvalSymlinks(t.TempDir())
	t.Setenv("PRISM_STATE_DIR", filepath.Join(base, "state"))
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(base, "config"))
	const pkg = "org/springframework/web/bind/annotation/"
	src, classes := filepath.Join(base, "spec"), filepath.Join(base, "classes")
	for rel, text := range map[string]string{
		pkg + "GetMapping.java":       "package org.springframework.web.bind.annotation;\npublic @interface GetMapping { String[] value(); }\n",
		pkg + "RestController.java":   "package org.springframework.web.bind.annotation;\npublic @interface RestController {}\n",
		"example/spec/OrdersApi.java": "package example.spec;\nimport org.springframework.web.bind.annotation.*;\npublic interface OrdersApi { @GetMapping(\"/orders/{id}\") String getOrder(String id); }\n",
	} {
		writeCLIFile(t, src, rel, text)
	}
	if out, err := exec.Command(javac, "-d", classes, filepath.Join(src, pkg+"GetMapping.java"), filepath.Join(src, pkg+"RestController.java"),
		filepath.Join(src, "example/spec/OrdersApi.java")).CombinedOutput(); err != nil {
		t.Fatalf("javac: %v\n%s", err, out)
	}
	// It resolves only as the CI job runs it.
	mvn := `#!/bin/sh
case "$*" in *-Drevision=local*-Prelease*) ;; *) exit 1 ;; esac
[ "$REPO_TOKEN" = t0k ] || exit 1
[ -z "$OTHER_SECRET" ] || exit 1
echo '[INFO] --- dependency:3.6.1:build-classpath (default-cli) @ app ---'
echo '[INFO] Dependencies classpath:'
echo '` + classes + `'
`
	writeCLIFile(t, base, "bin/mvn", mvn)
	if err := os.Chmod(filepath.Join(base, "bin", "mvn"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", filepath.Join(base, "bin")+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("MAVEN_ARGS", "")
	t.Setenv("MAVEN_CLI_OPTS", "")
	t.Setenv("REPO_TOKEN", "t0k")
	t.Setenv("OTHER_SECRET", "s")

	dir := filepath.Join(base, "app")
	writeCLIFile(t, dir, ".gitignore", ".grove/\n.prism/\n")
	writeCLIFile(t, dir, "prism.yaml", "version: 2\nmaven_args: -Drevision=local\n")
	writeCLIFile(t, dir, "pom.xml", "<project><artifactId>app</artifactId><version>${revision}</version></project>\n")
	writeCLIFile(t, dir, "src/main/java/app/OrdersController.java", "package app;\n\nimport example.spec.OrdersApi;\nimport org.springframework.web.bind.annotation.RestController;\n\n"+
		"@RestController\npublic class OrdersController implements OrdersApi {\n  @Override\n  public String getOrder(String id) { return id; }\n}\n")
	commitAll(t, dir)
	t.Chdir(dir)
	routes := func() string {
		t.Helper()
		out := filepath.Join(base, "bundle.json")
		var rc int
		errOut := captureStderr(func() { captureStdout(func() { rc = workspaceExport(false, []string{"-o", out}) }) })
		if rc != 0 {
			t.Fatalf("export rc=%d\n%s", rc, errOut)
		}
		data, _ := os.ReadFile(out)
		var b linkserver.Bundle
		if err := json.Unmarshal(data, &b); err != nil {
			t.Fatal(err)
		}
		var found []string
		for _, d := range b.Defs {
			if d.Kind == "http-route" {
				found = append(found, d.Key+" "+d.Symbol)
			}
		}
		return strings.Join(found, ", ")
	}
	if got := routes(); got != "" {
		t.Fatalf("without the job's arguments the library is not found, and the route is not known: %s", got)
	}
	t.Setenv("PRISM_MAVEN_ARGS", "-Prelease")
	t.Setenv("PRISM_BUILD_ENV", "REPO_*")
	captureStderr(func() { captureStdout(func() { cmdIndex([]string{"--force", dir}) }) })
	if got := routes(); got != "http:GET /orders/{} jvm:app#OrdersController.getOrder" {
		t.Fatalf("routes: %q", got)
	}
}

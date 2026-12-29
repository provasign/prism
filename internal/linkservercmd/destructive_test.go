package linkservercmd

import (
	"maps"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/provasign/prism/v2/internal/linkserver"
)

func TestDestructiveScope(t *testing.T) {
	dir := t.TempDir()
	blob, err := linkserver.OpenFS(dir)
	if err != nil {
		t.Fatal(err)
	}
	s, err := linkserver.OpenStore(t.Context(), blob, linkserver.Options{})
	if err != nil {
		t.Fatal(err)
	}
	for _, repo := range []string{"app", "lib"} {
		for _, sha := range []string{"c1", "c2", "c3"} {
			if err := s.PutContext(t.Context(), linkserver.Bundle{Repo: repo, Ref: "main", SHA: sha}); err != nil {
				t.Fatal(err)
			}
		}
	}
	snapshot := func() map[string]string {
		keys, err := blob.List(t.Context(), "")
		if err != nil {
			t.Fatal(err)
		}
		out := map[string]string{}
		for _, k := range keys {
			b, _, err := blob.Get(t.Context(), k, "")
			if err != nil {
				t.Fatal(err)
			}
			out[k] = string(b)
		}
		return out
	}
	before := snapshot()
	if len(before) == 0 {
		t.Fatal("empty fixture")
	}
	for _, args := range []string{
		"delete --repo app c1", "delete --repo app -- c1", "delete --repo app --keep 1",
		"delete --repo app --to backup", "delete --repo app --from x", "delete --repo app --json",
		"delete --repo app --repo lib", "delete --repo app --sha", "delete --sha c1",
		"prune app --keep 1", "prune --keep 1 --sha c1", "prune --keep 1 --json", "prune --keep 1 --s3-path-style",
		"prune --keep 1 --azure-path-style", "prune --keep 1 --gcs-endpoint x", "prune --keep 1 --s3 s3://bucket",
	} {
		parts := strings.Fields(args)
		for _, path := range []string{filepath.Join(dir, "missing"), dir} {
			if rc := admin(parts[0], append([]string{"--dir", path}, parts[1:]...)); rc != 2 || !maps.Equal(before, snapshot()) {
				t.Fatalf("%q on %s: exit %d, expected usage error and unchanged storage", args, path, rc)
			}
		}
	}
	h := linkserver.NewServer(s, linkserver.ServerOptions{}).Handler()
	post := func(method, body string, want int) {
		t.Helper()
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest("POST", "/link/"+method, strings.NewReader(body)))
		if w.Code != want || want != 200 && !maps.Equal(before, snapshot()) {
			t.Fatalf("%s %q: %d %s, expected %d and no mutation on failure", method, body, w.Code, w.Body.String(), want)
		}
	}
	for _, body := range []string{`{"repo":"app","shaa":"c1"}`, `{"repo":"app","SHA":"c1"}`, `{"repo":"app"}{}`, `{"repo":"app"}x`, `{"repo":"app","sha":""}`, `{"repo":"app","sha":null}`, `{"repo":"app","sha":" "}`, `{"repo":"app","repo":"lib"}`, `{"repo":""}`, `{}`, `null`} {
		post("delete", body, 400)
	}
	for _, body := range []string{`{"keep":1,"repos":"app"}`, `{"keep":1} null`, `{"keep":1,"repo":""}`, `{"keep":1,"repo":" "}`, `{"keep":1,"repo":null}`, `{"keep":1,"sha":"c1"}`, `{"keep":1,"keep":2}`, `{"keep":1`} {
		post("prune", body, 400)
	}
	post("prune", `{"keep":1}`+strings.Repeat(" ", 1<<20), 413)
	post("delete", `{"repo":"app","sha":"c1"} `, 200)
	post("prune", `{"keep":2,"repo":"lib"}`, 200)
	post("prune", `{"keep":1}`, 200)
	post("delete", `{"repo":"app"}`, 200)
	if rows := s.Repos(); len(rows) != 1 || rows[0].Repo != "lib" || rows[0].Commits != 1 {
		t.Fatalf("remaining: %+v", rows)
	}
}

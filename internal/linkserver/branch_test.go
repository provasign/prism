package linkserver

import (
	"compress/gzip"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

func TestOrderedRaceAndDeletion(t *testing.T) {
	for _, action := range []string{"advance", "delete", "delete repository", "retry forward"} {
		t.Run(action, func(t *testing.T) {
			fs := mustFS(t)
			other := mustStore(t, fs, Options{})
			mustPut(t, other, oneUse("app", "first", "main"))
			hook := &atPublication{Blob: fs}
			writer := mustStore(t, hook, Options{})
			hs := httptest.NewServer(writer.Handler(""))
			defer hs.Close()
			var crossed atomic.Bool
			hook.before = func() {
				crossed.Store(true)
				var err error
				switch action {
				case "delete":
					err = other.DeleteCommit(t.Context(), "app", "first")
				case "delete repository":
					_, err = other.DeleteRepo(t.Context(), "app")
				default:
					err = other.Put(oneUse("app", "other", "main"))
				}
				if err != nil {
					t.Error(err)
				}
			}
			var observed []string
			_, _, err := PushBranch(t.Context(), hs.URL, oneUse("app", "mine", "main"), func(head string) (bool, error) {
				observed = append(observed, head)
				return head == "first" || action == "retry forward", nil
			}, nil)
			if !crossed.Load() {
				t.Fatal("missed race")
			}
			fresh := mustStore(t, fs, Options{})
			refs := fresh.refsOf("app")
			switch action {
			case "advance":
				keys, errList := fs.List(t.Context(), "app/")
				if errList != nil || len(keys) != 5 || len(refs.Reclaim)+len(refs.Uploads)+len(refs.Removing) != 0 {
					t.Fatalf("race loser left objects or marks: %v %v %+v", keys, errList, refs)
				}
				if !errors.Is(err, ErrSuperseded) || fmt.Sprint(observed) != "[first other]" || refs.Refs["main"] != "other" || refs.Latest != "other" {
					t.Fatalf("%v %v %+v", err, observed, refs)
				}
			case "retry forward":
				if err != nil || fmt.Sprint(observed) != "[first other]" || refs.Refs["main"] != "mine" {
					t.Fatalf("%v %v %+v", err, observed, refs)
				}
			default:
				if err == nil || !strings.Contains(err.Error(), "disappeared") || refs.Latest != "" || refs.Refs["main"] != "" {
					t.Fatalf("%v %+v", err, refs)
				}
				if action == "delete repository" && refs.Repo != "" {
					t.Fatal("recreated repository")
				}
			}
			sound(t, fresh)
		})
	}
}

func TestOrderedCleanupKeepsUnrelatedObservation(t *testing.T) {
	ctx := t.Context()
	fs := mustFS(t)
	other := mustStore(t, fs, Options{})
	mustPut(t, other, oneUse("app", "first", "main"))
	mustPut(t, other, oneUse("app", "base", "topic"))
	before := other.refsOf("app")
	topic := &branchState{Repo: "app", Ref: "topic", Head: "base", Generation: before.Generation}
	main := &branchState{Repo: "app", Ref: "main", Head: "first", Generation: before.Generation}
	hook := &atPublication{Blob: fs}
	writer := mustStore(t, hook, Options{})
	hook.before = func() { mustPut(t, other, oneUse("app", "winner", "main")) }
	if _, err := writer.put(ctx, oneUse("app", "loser", "main"), main, nil); !errors.Is(err, errBranchChanged) {
		t.Fatal(err)
	}
	if _, err := other.put(ctx, oneUse("app", "next", "topic"), topic, nil); err != nil {
		t.Fatalf("unrelated cleanup invalidated topic: %v", err)
	}
	if files, err := fs.List(ctx, "app/"); err != nil || len(files) != 9 {
		t.Fatalf("expected four published commits plus refs: %v %v", files, err)
	}
	fresh := mustStore(t, fs, Options{})
	if r := fresh.refsOf("app"); r.Refs["main"] != "winner" || r.Refs["topic"] != "next" {
		t.Fatal(r)
	}
	sound(t, fresh)
}

func TestOrderedClientCompatibility(t *testing.T) {
	s := mustStore(t, mustFS(t), Options{})
	h := httptest.NewServer(s.Handler(""))
	defer h.Close()
	b := oneUse("app", "new", "main")
	if _, _, err := PushBranch(t.Context(), h.URL, b, nil, nil); err != nil {
		t.Fatal(err)
	}
	if err := Push(t.Context(), h.URL, b); err != nil {
		t.Fatal(err)
	}
	if err := Push(t.Context(), h.URL, oneUse("app", "old", "main")); err == nil {
		t.Fatal("unguarded rollback")
	}
	if err := Push(t.Context(), h.URL, oneUse("app", "old", "dev")); err != nil {
		t.Fatal(err)
	}
	if got := s.refsOf("app").Refs["main"]; got != "new" {
		t.Fatal(got)
	}
	// A stale replica answers from storage. Declining the update must not
	// change latest, history, the default branch or even the refs ETag.
	stale := mustStore(t, s.blob, Options{})
	replica := httptest.NewServer(stale.Handler(""))
	defer replica.Close()
	if _, _, err := PushBranch(t.Context(), h.URL, oneUse("app", "tip", "main"), func(string) (bool, error) { return true, nil }, nil); err != nil {
		t.Fatal(err)
	}
	_, before, _ := s.readRefs(t.Context(), "app")
	_, _, err := PushBranch(t.Context(), replica.URL, b, func(held string) (bool, error) {
		if held != "tip" {
			t.Fatalf("observed stale %q", held)
		}
		return false, nil
	}, nil)
	_, after, _ := s.readRefs(t.Context(), "app")
	if !errors.Is(err, ErrSuperseded) || before != after {
		t.Fatalf("changed after skip: %v", err)
	}
}

func TestOrderedUploadCannotDowngrade(t *testing.T) {
	quickRetries(t)
	for _, tc := range []struct {
		name           string
		code, requests int
		want           string
	}{
		{"old replica", 404, 2, "404"}, {"wrong method", 405, 2, "405"}, {"format", 400, 2, "newer than this server accepts"},
		{"contention", 409, 8, "409"}, {"unconfirmed", 200, 2, "did not confirm"}, {"retry failed", 403, 4, "denied"},
		{"retry outage", 503, 7, "503"}, {"invalid probe", 0, 1, "invalid branch response"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var calls atomic.Int32
			hs := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				n := int(calls.Add(1))
				zr, err := gzip.NewReader(r.Body)
				if err != nil {
					t.Error(err)
					w.WriteHeader(400)
					return
				}
				defer zr.Close()
				var body uploadBody
				if err := json.NewDecoder(zr).Decode(&body); err != nil || body.SHA != "" || body.Order == nil || r.URL.Path != "/link/bundle" {
					t.Errorf("upload could be downgraded: %+v %v", body, err)
					w.WriteHeader(400)
					return
				}
				if tc.code == 0 {
					fmt.Fprint(w, "{}")
					return
				}
				if body.Order.Expected == nil {
					reply(w, 200, map[string]any{"branch": branchState{Repo: "app", Ref: "main", Head: "before", Generation: 10}})
					return
				}
				if body.Order.Expected.Head != "before" || body.Order.Target != "mine" {
					t.Errorf("wrong condition: %+v", body.Order)
				}
				if n == 2 && strings.HasPrefix(tc.name, "retry") {
					w.WriteHeader(409)
					return
				}
				reply(w, tc.code, map[string]string{"error": "denied: bundle format is newer than this server accepts (up to 2)"})
			}))
			defer hs.Close()
			_, _, err := PushBranch(t.Context(), hs.URL, oneUse("app", "mine", "main"), func(string) (bool, error) { return true, nil }, nil)
			if err == nil || !strings.Contains(err.Error(), tc.want) || int(calls.Load()) != tc.requests {
				t.Fatalf("%v, %d requests", err, calls.Load())
			}
		})
	}
}

func TestOrderedCheckAccounting(t *testing.T) {
	s := mustStore(t, mustFS(t), Options{})
	var audit syncBuf
	srv := NewServer(s, ServerOptions{Audit: &audit})
	hs := httptest.NewServer(srv.Handler())
	defer hs.Close()
	if _, _, err := PushBranch(t.Context(), hs.URL, oneUse("app", "c1", "main"), nil, nil); err != nil {
		t.Fatal(err)
	}
	w := httptest.NewRecorder()
	srv.OpsHandler().ServeHTTP(w, httptest.NewRequest("GET", "/metrics", nil))
	for _, want := range []string{
		`prism_link_uploads_total{result="ok"} 1`,
		`prism_link_requests_total{endpoint="upload",code="200"} 1`,
		`prism_link_requests_total{endpoint="branch_check",code="200"} 1`,
		`prism_link_request_seconds_count{endpoint="upload"} 1`,
		`prism_link_request_seconds_count{endpoint="branch_check"} 1`,
	} {
		if !strings.Contains(w.Body.String(), want+"\n") {
			t.Fatalf("missing %s in %s", want, w.Body.String())
		}
	}
	lines := strings.Split(strings.TrimSpace(audit.String()), "\n")
	if len(lines) != 2 {
		t.Fatal(lines)
	}
	for i, want := range []string{"branch_check", "upload"} {
		var row auditLine
		if err := json.Unmarshal([]byte(lines[i]), &row); err != nil || row.Endpoint != want || row.Repo != "app" || row.Status != 200 || row.Path != "/link/bundle" {
			t.Fatalf("audit %s: %v %s", want, err, lines[i])
		}
	}
	// A misleading query parameter must not let a real upload evade accounting.
	code, _ := postJSON(t, hs.URL+"/link/bundle?check=branch", "", bundleJSON("another", "c2"))
	if code != 200 || strings.Count(audit.String(), `"endpoint":"upload"`) != 2 {
		t.Fatalf("mislabeled write: %d %s", code, audit.String())
	}
}

func TestOrderedProbeScope(t *testing.T) {
	s, srv, hs, file := tokenServer(t, ServerOptions{})
	token := mustToken(t, file, TokenSpec{Name: "ci", Upload: []string{"app"}})
	t.Setenv("PRISM_LINK_TOKEN", "invalid")
	if _, _, err := PushBranch(t.Context(), hs.URL, oneUse("app", "c1", "main"), nil, nil); err == nil {
		t.Fatal("unauthenticated probe succeeded")
	}
	for _, repo := range []string{"app", "another"} {
		b, _ := json.Marshal(uploadBody{Bundle: Bundle{Repo: repo, Ref: "main"}, Order: &branchOrder{}})
		code, out := postJSON(t, hs.URL+"/link/bundle", token, string(b))
		if repo == "app" && code != 200 || repo != "app" && code != 403 || len(s.Repos()) != 0 {
			t.Fatalf("%s %d %s", repo, code, out)
		}
	}
	w := httptest.NewRecorder()
	srv.Metrics.serve(w, nil)
	for _, want := range []string{`prism_link_uploads_total{result="rejected"} 0`, `prism_link_requests_total{endpoint="branch_check",code="401"} 1`, `prism_link_requests_total{endpoint="branch_check",code="403"} 1`} {
		if !strings.Contains(w.Body.String(), want+"\n") {
			t.Fatalf("missing %s in %s", want, w.Body.String())
		}
	}
}

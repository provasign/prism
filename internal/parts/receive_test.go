package parts

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func newReceiver(t *testing.T, repo, ignore string) *Store {
	t.Helper()
	if os.Geteuid() < 0 {
		t.Skip("the receiver requires POSIX writer and reader identities")
	}
	s, err := Open(t.TempDir())
	must(t, err)
	b, err := json.Marshal(access{repo, []int{os.Geteuid()}, []int{os.Geteuid()}})
	must(t, err)
	write(t, s.dir, "access.json", string(b))
	if ignore != "" {
		write(t, s.dir, ".prismignore", ignore)
	}
	return s
}

func staged(t *testing.T, s *Store, repo, key, base string) (*Store, Transfer) {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "upload")
	tr, err := s.Stage(t.Context(), dir, repo, key, base)
	must(t, err)
	out, err := Open(dir)
	must(t, err)
	return out, tr
}

func TestPublishedHistory(t *testing.T) {
	ctx := t.Context()
	const ignore = "private/\n"
	const denied = "OmittedSyntheticMethod"
	s, tree := setup(t)
	write(t, tree, ".prismignore", ignore)
	write(t, tree, "private/module.py", "def "+denied+"(): pass\n")
	write(t, tree, "a/entry.py", "def target(): return 3\ndef caller(): return 4\n")
	// Force a paged public manifest with many unchanged, reusable parts.
	for i := range 155 {
		write(t, tree, fmt.Sprintf("p%03d/a.py", i), fmt.Sprintf("def f%d(): return 0\n", i))
	}
	old := update(t, s, tree, Options{})
	dir, first := staged(t, s, "demo", old.Snapshot, "")
	if first.Snapshot == old.Snapshot {
		t.Fatal("exposed private snapshot")
	}
	root, err := dir.read(first.Snapshot)
	must(t, err)
	var pages manifestRoot
	must(t, json.Unmarshal(root, &pages))
	if len(pages.Pages) < 2 {
		t.Fatal("expected paged manifest")
	}
	m, err := dir.readManifest(root, nil)
	must(t, err)
	if m.Repository != "demo" || m.Parent != "" {
		t.Fatal("invalid public checkpoint")
	}
	target := newReceiver(t, "demo", ignore)
	if _, err := target.Receive(ctx, dir.dir, "other", 2); !errors.Is(err, os.ErrPermission) {
		t.Fatal(err)
	}
	other := newReceiver(t, "other", ignore)
	if _, err := other.Receive(ctx, dir.dir, "other", 2); err == nil {
		t.Fatal("cross-repository seed")
	}
	if _, err := newReceiver(t, "demo", "").Receive(ctx, dir.dir, "demo", 2); err == nil {
		t.Fatal("untrusted policy")
	}
	received, err := target.Receive(ctx, dir.dir, "demo", 2)
	must(t, err)
	if received != first {
		t.Fatal(received, first)
	}
	pinned, err := target.Published(ctx, "demo", "")
	must(t, err)
	write(t, tree, "a/entry.py", "def target(): return 3\ndef caller(): return target()\n")
	next := update(t, s, tree, Options{})
	delta, second := staged(t, s, "demo", next.Snapshot, first.Snapshot)
	if second.Bytes >= first.Bytes || second.Objects >= first.Objects {
		t.Fatal("expected delta", first, second)
	}
	if _, e := s.Stage(ctx, filepath.Join(t.TempDir(), "bad"), "other", next.Snapshot, first.Snapshot); e == nil {
		t.Fatal("reused a different repo receipt")
	}
	// Interrupt before the last object arrives and retry the same bytes.
	missing := filepath.Join(delta.dir, second.Snapshot)
	saved := filepath.Join(filepath.Dir(delta.dir), "missing")
	must(t, os.Rename(missing, saved))
	if _, err := target.Receive(ctx, delta.dir, "demo", 2); err == nil {
		t.Fatal("incomplete delta")
	}
	must(t, os.Rename(saved, missing))
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := target.Receive(cancelled, delta.dir, "demo", 2); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if _, err := target.Published(ctx, "demo", second.Snapshot); err == nil {
		t.Fatal("served uncommitted ID")
	}
	before, err := target.Published(ctx, "demo", "")
	must(t, err)
	if id, _, err := before.Snapshot(""); err != nil || id != first.Snapshot {
		t.Fatal("moved head on failure", err)
	}
	received, err = target.Receive(ctx, delta.dir, "demo", 2)
	must(t, err)
	if received != second {
		t.Fatal(received, second)
	}
	retry, err := target.Receive(ctx, delta.dir, "demo", 2)
	must(t, err)
	if retry.Revisions != 0 || retry.Snapshot != second.Snapshot {
		t.Fatal(retry)
	}
	if _, err := target.Receive(ctx, dir.dir, "demo", 2); err == nil {
		t.Fatal("accepted stale head")
	}
	if _, err := pinned.Query(ctx, second.Snapshot, "target", "calls"); !errors.Is(err, os.ErrPermission) {
		t.Fatal("escaped pin")
	}
	if len(callers(t, pinned, "", "target")) != 0 {
		t.Fatal("pin advanced")
	}
	for _, id := range []string{first.Snapshot, second.Snapshot} {
		db, err := target.Published(ctx, "demo", id)
		must(t, err)
		got, m, err := db.Snapshot("")
		must(t, err)
		if got != id || id == second.Snapshot && m.Parent != first.Snapshot {
			t.Fatal("unstable public reference")
		}
		must(t, db.Verify(ctx, "", "", Options{}))
		if (len(callers(t, db, "", "target")) == 1) != (id == second.Snapshot) {
			t.Fatal("unexpected references")
		}
		text, err := db.Search(ctx, "", "return target()", "", 5)
		must(t, err)
		if (len(text.Matches) == 1) != (id == second.Snapshot) {
			t.Fatal("unexpected text")
		}
		text, err = db.Search(ctx, "", denied, "", 5)
		must(t, err)
		graph, err := db.Query(ctx, "", denied, "*")
		must(t, err)
		if len(text.Matches)+len(graph.Declarations)+len(graph.References) != 0 {
			t.Fatal("excluded synthetic value escaped")
		}
	}
	if _, err := target.Published(ctx, "other", ""); !errors.Is(err, os.ErrPermission) {
		t.Fatal("unauthorized read")
	}
	write(t, target.dir, "access.json", `{"Repository":"demo","Readers":[],"Writers":[]}`)
	if _, err := target.Published(ctx, "demo", first.Snapshot); !errors.Is(err, os.ErrPermission) {
		t.Fatal("unauthorized pin")
	}
	if _, err := target.Receive(ctx, delta.dir, "demo", 2); !errors.Is(err, os.ErrPermission) {
		t.Fatal("unauthorized retry")
	}
}

// Rewrite the manifest, filenames and envelope too. The new object is
// correctly hashed, so these cases exercise validation beyond integrity.
func rewriteStage(t *testing.T, dir *Store, id string, change func(*Manifest)) {
	t.Helper()
	b, err := dir.read(id)
	must(t, err)
	var m Manifest
	must(t, json.Unmarshal(b, &m))
	change(&m)
	must(t, os.Remove(filepath.Join(dir.dir, id)))
	id, err = dir.putManifest(m)
	must(t, err)
	h, err := json.Marshal(publication{1, "demo", m.Parent, id})
	must(t, err)
	must(t, dir.atomic("PUBLICATION", h))
}

func TestReceiverRejectsMalformedPayload(t *testing.T) {
	ctx := t.Context()
	s, tree := setup(t)
	write(t, tree, "ok.py", "def hello(): return 1\n")
	update(t, s, tree, Options{})
	for _, tc := range []string{"extra", "bad digest", "symlink", "header", "type", "trailing", "hidden", "absolute", "counts", "route", "unsafe text", "wrong repository", "parent", "unknown engine", "legacy Java"} {
		t.Run(tc, func(t *testing.T) {
			stage, tr := staged(t, s, "demo", "", "")
			dest := newReceiver(t, "demo", "")
			switch tc {
			case "extra":
				_, err := stage.put([]byte("not in manifest"))
				must(t, err)
			case "bad digest":
				write(t, stage.dir, tr.Snapshot, "{}")
			case "header":
				b, err := os.ReadFile(filepath.Join(stage.dir, "PUBLICATION"))
				must(t, err)
				write(t, stage.dir, "PUBLICATION", string(b[:len(b)-1])+`,"Version":1}`)
			case "symlink":
				name := filepath.Join(stage.dir, tr.Snapshot)
				dst := filepath.Join(t.TempDir(), "outside")
				must(t, os.Rename(name, dst))
				must(t, os.Symlink(dst, name))
			default:
				rewriteStage(t, stage, tr.Snapshot, func(m *Manifest) {
					p := &m.Parts[0]
					switch tc {
					case "wrong repository":
						m.Repository = tree
					case "counts":
						p.Edges = -1
					case "route":
						p.Declarations[0] ^= 1
					case "parent":
						m.Parent = digest([]byte("not accepted"))
					case "unknown engine":
						m.Engine = "other"
					case "legacy Java":
						m.Engine = legacyJavaEngine
						m.Java = &JavaSnapshot{}
					case "type":
						p.Facts, p.Text = p.Text, p.Facts
					default:
						b, err := stage.read(p.Text)
						must(t, err)
						switch tc {
						case "trailing":
							b = append(b, 0)
						case "hidden":
							b, err = encodePack("text", &[]struct{ Path, Data, Extra string }{{"ok.py", "def hello(): return 1\n", "unexpected"}})
						case "absolute":
							b, err = encodePack("text", &[]publicText{{"/outside", "def hello(): return 1\n"}})
						case "unsafe text":
							b, err = encodePack("text", &[]publicText{{"ok.py", "password = \"synthetic-secret-value\"\n"}})
						}
						must(t, err)
						must(t, os.Remove(filepath.Join(stage.dir, p.Text)))
						p.Text, err = stage.put(b)
						must(t, err)
					}
				})
			}
			if _, err := dest.Receive(ctx, stage.dir, "demo", 2); err == nil {
				t.Fatal("accepted malformed publication")
			}
			if _, err := dest.Published(ctx, "demo", ""); err == nil {
				t.Fatal("served rejected payload")
			}
		})
	}
}

func TestPublicationCompilerEvidence(t *testing.T) {
	s, tree := setup(t)
	write(t, tree, "main.go", "package app\nfunc Target(){}\nfunc Use(){Target()}\n")
	opt := compilerOptions(t, nativeTask{Name: "app", Language: "go", Package: "example.test/app", Files: []string{"main.go"}})
	update(t, s, tree, opt)
	stage, tr := staged(t, s, "demo", "", "")
	target := newReceiver(t, "demo", "")
	_, err := target.Receive(t.Context(), stage.dir, "demo", 1)
	must(t, err)
	db, err := target.Published(t.Context(), "demo", "")
	must(t, err)
	if got := callers(t, db, "", "Target"); len(got) != 1 || got[0].Source != "native" {
		t.Fatal(got)
	}
	rewriteStage(t, stage, tr.Snapshot, func(m *Manifest) {
		k := &m.Native.Targets[0].Object
		b, err := stage.read(*k)
		must(t, err)
		must(t, os.Remove(filepath.Join(stage.dir, *k)))
		*k, err = stage.put(append(b[:len(b)-1], []byte(`,"Extra":true}`)...))
		must(t, err)
	})
	if _, err := newReceiver(t, "demo", "").Receive(t.Context(), stage.dir, "demo", 1); err == nil {
		t.Fatal("unknown native field")
	}
}

func TestReceiverEnforcesScreening(t *testing.T) {
	// An otherwise valid publication cannot invent its own exclusions, or
	// claim the operator's policy digest without following the policy.
	s, tree := setup(t)
	write(t, tree, "hidden/code.py", "def SyntheticBlocked(): return 1\n")
	update(t, s, tree, Options{})
	dir, tr := staged(t, s, "demo", "", "")
	const rules = "hidden/\n"
	rewriteStage(t, dir, tr.Snapshot, func(m *Manifest) {
		m.Policy = digest([]byte(screeningVersion + "\n" + rules))
	})
	if _, err := newReceiver(t, "demo", rules).Receive(t.Context(), dir.dir, "demo", 1); err == nil || !strings.Contains(err.Error(), "excluded") {
		t.Fatal("expected independent path screening", err)
	}

	// Forge a coherent document pack, source hash and bitmap. Only a scan
	// of the incoming bytes can catch the synthetic credential.
	s, tree = setup(t)
	write(t, tree, "guide.md", "safe\n")
	update(t, s, tree, Options{})
	dir, tr = staged(t, s, "demo", "", "")
	rewriteStage(t, dir, tr.Snapshot, func(m *Manifest) {
		p := &m.Parts[0]
		const data = "password = synthetic-only\n"
		files := []textFile{{"guide.md", []byte(data)}}
		facts := []record{{Source: source{"guide.md", digest(files[0].Data), p.Name}}}
		replace := func(id *string, b []byte, err error) {
			must(t, err)
			must(t, os.Remove(filepath.Join(dir.dir, *id)))
			*id, err = dir.put(b)
			must(t, err)
		}
		b, err := encodePack("text", &[]publicText{{"guide.md", data}})
		replace(&p.Text, b, err)
		b, err = encodePack("facts", &facts)
		replace(&p.Facts, b, err)
		replace(&p.Grams, textGrams(files), nil)
	})
	if _, err := newReceiver(t, "demo", "").Receive(t.Context(), dir.dir, "demo", 1); err == nil || !strings.Contains(err.Error(), "screening check") {
		t.Fatal("expected independent byte screening", err)
	}
}

func TestPublicationJavaIsolation(t *testing.T) {
	version := requireJava(t)
	s, tree := setup(t)
	write(t, tree, "src/A.java", "class A { void callee(){} void caller(){callee();} }")
	model := filepath.Join(t.TempDir(), "model.json")
	writeJavaModel(t, model, javaExport{Version: 1, Targets: []javaTask{{Task: "main", Files: []string{"src/A.java"}, Roots: []string{"src"}, JDK: version, Release: 17}}})
	update(t, s, tree, Options{JavaContext: model})
	dir, tr := staged(t, s, "demo", "", "")
	raw, err := dir.read(tr.Snapshot)
	must(t, err)
	if bytes.Contains(raw, []byte(tree)) {
		t.Fatal("checkout path exposed")
	}
	dest := newReceiver(t, "demo", "")
	_, err = dest.Receive(t.Context(), dir.dir, "demo", 1)
	must(t, err)
	db, err := dest.Published(t.Context(), "demo", "")
	must(t, err)
	if got := callers(t, db, "", "callee"); len(got) != 1 || got[0].Source != "native" {
		t.Fatal(got)
	}
	rewriteStage(t, dir, tr.Snapshot, func(m *Manifest) {
		k := &m.Java.Targets[0].Object
		var out javaOutput
		must(t, db.unpack(*k, &out))
		bad := struct {
			publicJava
			Classes []byte
		}{publicJava{out.Task, out.Input, out.Surface, out.Slots, string(out.Facts)}, []byte("private")}
		b, err := encodePack("java", &bad)
		must(t, err)
		must(t, os.Remove(filepath.Join(dir.dir, *k)))
		*k, err = dir.put(b)
		must(t, err)
	})
	if _, err := newReceiver(t, "demo", "").Receive(t.Context(), dir.dir, "demo", 1); err == nil || !strings.Contains(err.Error(), "noncanonical") {
		t.Fatal("expected class field rejection", err)
	}
}

func TestReceiverRequiresPOSIXIdentity(t *testing.T) {
	if os.Geteuid() >= 0 {
		t.Skip("platform has a POSIX identity")
	}
	s, err := Open(t.TempDir())
	must(t, err)
	b, err := json.Marshal(access{"demo", []int{-1}, []int{-1}})
	must(t, err)
	write(t, s.dir, "access.json", string(b))
	for _, write := range []bool{false, true} {
		if _, _, err = s.authorize("demo", write); err != os.ErrPermission {
			t.Fatal(err)
		}
	}
}

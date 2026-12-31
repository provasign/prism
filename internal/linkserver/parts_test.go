package linkserver

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"testing"
)

// tree is a made-up repository at one commit: for each file, what a
// reading finds in it.
type tree map[string]struct {
	calls  []string // keys of library symbols it uses
	routes []string // routes it serves
}

// read is a reading of the tree: the bundle a client would upload whole.
func (tr tree) read(sha string) Bundle {
	b := Bundle{Format: FormatVersion, Repo: "example.org/app", SHA: sha, Ref: "main", Created: "2026-12-28T00:00:00Z",
		Packages: []Package{{Ecosystem: "go", Name: "example.org/app", Manifest: "go.mod"}},
		Requires: []Require{{Manifest: "go.mod", Ecosystem: "go", Name: "example.com/lib", Version: "v1.2.0"}},
		Index:    &IndexIdentity{Head: sha, Ref: "main"}}
	var files []string
	for f := range tr {
		files = append(files, f)
	}
	sort.Strings(files)
	serves := 0
	for _, f := range files {
		for i, k := range tr[f].calls {
			b.Refs = append(b.Refs, Site{Key: k, File: f, From: "handler", Line: 10 + i, Text: "lib.Call()  // " + k})
		}
		for i, r := range tr[f].routes {
			b.Defs = append(b.Defs, Def{Key: "http:" + r, Kind: "http-route", Name: r, File: f, Line: 20 + i, Via: "net/http"})
			serves++
		}
	}
	sort.SliceStable(b.Defs, func(i, j int) bool { return b.Defs[i].Key < b.Defs[j].Key })
	b.Boundaries = &BoundarySummary{Serves: serves}
	return b
}

func file(calls, routes string) struct{ calls, routes []string } {
	return struct{ calls, routes []string }{strings.Fields(calls), strings.Fields(routes)}
}

// four commits: a file changes; a file goes and one comes; and a change in
// one file (a prefix) alters the routes of another that nobody touched.
func commits() []Bundle {
	c1 := tree{
		"api/orders.go": file("go:example.com/lib#Open go:example.com/lib#Close", "GET_/orders POST_/orders"),
		"api/users.go":  file("go:example.com/lib#Open", "GET_/users"),
		"cmd/main.go":   file("go:example.com/lib#Run", ""),
		"db/store.go":   file("go:example.com/lib#Query go:example.com/lib#Exec", ""),
	}
	c2 := tree{}
	for f, v := range c1 {
		c2[f] = v
	}
	c2["db/store.go"] = file("go:example.com/lib#Query go:example.com/lib#Exec go:example.com/lib#Begin", "")
	c3 := tree{}
	for f, v := range c2 {
		c3[f] = v
	}
	delete(c3, "api/users.go")
	c3["api/accounts.go"] = file("go:example.com/lib#Open", "GET_/accounts")
	c4 := tree{}
	for f, v := range c3 {
		c4[f] = v
	}
	// cmd/main.go now mounts the API below /v2: only that file changed.
	c4["cmd/main.go"] = file("go:example.com/lib#Run go:example.com/lib#Mount", "")
	c4["api/orders.go"] = file("go:example.com/lib#Open go:example.com/lib#Close", "GET_/v2/orders POST_/v2/orders")
	c4["api/accounts.go"] = file("go:example.com/lib#Open", "GET_/v2/accounts")
	return []Bundle{c1.read("c1"), c2.read("c2"), c3.read("c3"), c4.read("c4")}
}

func storedBundle(t *testing.T, s *Store, repo, sha string) []byte {
	t.Helper()
	sl, _, err := s.place(context.Background(), repo)
	if err != nil {
		t.Fatal(err)
	}
	_, refs, err := s.place(context.Background(), repo)
	if err != nil {
		t.Fatal(err)
	}
	data, _, err := s.blob.Get(context.Background(), refs.bundle(sl, sha), "")
	if err != nil {
		t.Fatalf("stored bundle of %s: %v", sha, err)
	}
	return data
}

func always(string) (bool, error) { return true, nil }

// pushParts sends a commit as a client does whose history has the commit
// the server holds.
func pushParts(t *testing.T, url string, b Bundle) PartsResult {
	t.Helper()
	ctx := context.Background()
	res, err := PushParts(ctx, url, b, PartsPush{Reader: "test", Tree: "tree-" + b.SHA, Advance: always})
	if err != nil {
		t.Fatal(err)
	}
	return res
}

func TestSplitAndJoinGiveTheBundleBack(t *testing.T) {
	for _, b := range commits() {
		want, _ := json.Marshal(b)
		c, parts := SplitBundle(&b)
		got := JoinParts(c, parts)
		got.Repo, got.SHA, got.Ref, got.Created = b.Repo, b.SHA, b.Ref, b.Created
		if data, _ := json.Marshal(got); !bytes.Equal(data, want) {
			t.Fatalf("%s: joined\n%s\nwant\n%s", b.SHA, data, want)
		}
	}
}

// Check 1: after every commit, the server that was sent only what it lacked
// stores the bytes a server stores that was sent the whole bundle.
func TestPartsStoreWhatAWholeUploadStores(t *testing.T) {
	whole, wholeSrv := newServer(t, "")
	parts, partsSrv := newServer(t, "")
	ctx := context.Background()
	want := [][2]int{{4, 0}, {1, 3}, {1, 3}, {3, 1}} // sent, kept
	for i, b := range commits() {
		if err := Push(ctx, wholeSrv.URL, b); err != nil {
			t.Fatal(err)
		}
		res := pushParts(t, partsSrv.URL, b)
		if res.Stored == "" || res.Sent != want[i][0] || res.Kept != want[i][1] {
			t.Fatalf("%s: %+v; want %d sent and %d kept, and the branch moved", b.SHA, res, want[i][0], want[i][1])
		}
		if got, w := storedBundle(t, parts, b.Repo, b.SHA), storedBundle(t, whole, b.Repo, b.SHA); !bytes.Equal(got, w) {
			t.Fatalf("%s: from parts\n%s\nwhole\n%s", b.SHA, got, w)
		}
		if r := parts.refsOf(b.Repo); r.Refs["main"] != b.SHA || r.Latest != b.SHA {
			t.Fatalf("%s: refs %+v", b.SHA, r)
		}
	}
	// The route that moved below /v2 is answered, though its file was not
	// touched by the commit that moved it.
	if def := parts.Define("http:GET_/v2/orders"); len(def) != 1 {
		t.Fatalf("define after the prefix changed: %+v", def)
	}
	if def := parts.Define("http:GET_/orders"); len(def) != 0 {
		t.Fatalf("the route under its old path is still answered: %+v", def)
	}
	if _, _, problems, err := parts.Check(ctx); err != nil || len(problems) != 0 {
		t.Fatalf("check: %v %+v", err, problems)
	}
}

// An upload that never arrived leaves nothing to repair: the next one is
// compared with what the server holds, not with the commit before it.
func TestPartsAfterADroppedUpload(t *testing.T) {
	whole, wholeSrv := newServer(t, "")
	parts, partsSrv := newServer(t, "")
	cs := commits()
	for _, i := range []int{0, 2, 3} { // c2 is never uploaded
		if err := Push(context.Background(), wholeSrv.URL, cs[i]); err != nil {
			t.Fatal(err)
		}
		pushParts(t, partsSrv.URL, cs[i])
		if got, w := storedBundle(t, parts, cs[i].Repo, cs[i].SHA), storedBundle(t, whole, cs[i].Repo, cs[i].SHA); !bytes.Equal(got, w) {
			t.Fatalf("%s differs from a whole upload", cs[i].SHA)
		}
	}
}

// Two merges whose uploads arrive in the wrong order: the branch stays with
// the newer one, whichever client asked first.
func TestPartsInTheWrongOrder(t *testing.T) {
	s, srv := newServer(t, "")
	ctx := context.Background()
	cs := commits()
	pushParts(t, srv.URL, cs[0])
	order := map[string]int{"c1": 1, "c2": 2, "c3": 3}
	raced := false
	var asked []string
	how := func(sha string) PartsPush {
		return PartsPush{Reader: "test", Advance: func(held string) (bool, error) {
			asked = append(asked, sha+" after "+held)
			if sha == "c2" && !raced { // c3 arrives between the question and the upload
				raced = true
				pushParts(t, srv.URL, cs[2])
			}
			return order[held] < order[sha], nil
		}}
	}
	if res, err := PushParts(ctx, srv.URL, cs[1], how("c2")); !errors.Is(err, ErrSuperseded) || fmt.Sprint(asked) != "[c2 after c1 c2 after c3]" {
		t.Fatalf("c2 overtaken by c3: %+v %v, asked %v", res, err, asked)
	}
	r := s.refsOf(cs[0].Repo)
	if r.Refs["main"] != "c3" || r.Latest != "c3" || r.names("c2") {
		t.Fatalf("refs %+v; want main and latest at c3 and no c2", r)
	}
	// An upload that does not say what it was planned on is refused.
	c, parts := SplitBundle(&cs[1])
	u := partsUpload(cs[1], "", nil)
	u.Parts, u.Common, u.Expected = parts, &c, nil
	if _, err := s.PutParts(ctx, u, false, 0); err == nil || !isClientError(err) {
		t.Fatalf("without the state of the branch: %v", err)
	}
	// The other way round: the newer one finds the branch moved, and goes on.
	s, srv = newServer(t, "")
	pushParts(t, srv.URL, cs[0])
	raced = false
	res, err := PushParts(ctx, srv.URL, cs[2], PartsPush{Reader: "test", Advance: func(held string) (bool, error) {
		if !raced {
			raced = true
			pushParts(t, srv.URL, cs[1])
		}
		return order[held] < 3, nil
	}})
	if err != nil || res.Stored == "" || s.refsOf(cs[0].Repo).Refs["main"] != "c3" {
		t.Fatalf("c3 after c2 won: %+v %v", res, err)
	}
	// A whole upload that names no order does not move the branch back.
	if err := Push(ctx, srv.URL, cs[0]); err == nil || s.refsOf(cs[0].Repo).Refs["main"] != "c3" {
		t.Fatalf("an unordered upload: %v", err)
	}
	if res := pushParts(t, srv.URL, cs[2]); res.Sent != 0 {
		t.Fatalf("c3 again: %+v; want nothing sent", res)
	}
}

// The base goes between the question and the upload: the server says so,
// and the client sends everything.
func TestPartsWhenTheBaseIsGone(t *testing.T) {
	s, srv := newServer(t, "")
	ctx := context.Background()
	cs := commits()
	pushParts(t, srv.URL, cs[0])
	u := partsUpload(cs[1], "c1", nil)
	if err := s.DeleteCommit(ctx, cs[0].Repo, "c1"); err != nil {
		t.Fatal(err)
	}
	res, err := s.PutParts(ctx, u, false, 0)
	if err != nil || res.Stored != "" || res.Why == "" || len(res.Lacks) != 4 || !res.LacksCommon {
		t.Fatalf("with the base deleted: %+v %v; want everything asked for", res, err)
	}
	if res, err := PushParts(ctx, srv.URL, cs[1], PartsPush{Reader: "test", Base: "c1", Advance: always}); err != nil || res.Sent != 4 {
		t.Fatalf("client: %+v %v; want all four parts sent", res, err)
	}
	keys, _ := s.blob.List(ctx, "")
	for _, k := range keys {
		if strings.Contains(k, "/c1.") {
			t.Fatalf("the deleted commit left %s", k)
		}
	}
}

// partsUpload is the upload of b that sends the parts of the named files.
func partsUpload(b Bundle, base string, send []string) PartsUpload {
	c, parts := SplitBundle(&b)
	m := Manifest("test", "tree-"+b.SHA, c, parts)
	u := PartsUpload{Format: PartsFormat, Repo: b.Repo, SHA: b.SHA, Ref: b.Ref, Created: b.Created, Reader: "test",
		Tree: "tree-" + b.SHA, Base: base, CommonHash: m.Common, Files: m.Files, Expected: &branchState{Repo: b.Repo, Ref: b.Ref, Head: base}}
	for i := range parts {
		for _, f := range send {
			if parts[i].File == f {
				u.Parts = append(u.Parts, parts[i])
			}
		}
	}
	return u
}

// A part the upload leaves out and the base does not hold is asked for;
// nothing is stored from a guess.
func TestPartsLackingAreAskedFor(t *testing.T) {
	s, srv := newServer(t, "")
	ctx := context.Background()
	cs := commits()
	pushParts(t, srv.URL, cs[0])
	u := partsUpload(cs[3], "c1", []string{"cmd/main.go"})
	res, err := s.PutParts(ctx, u, false, 0)
	if err != nil || res.Stored != "" || fmt.Sprint(res.Lacks) != "[api/accounts.go api/orders.go db/store.go]" {
		t.Fatalf("%+v %v", res, err)
	}
	if r := s.refsOf(cs[0].Repo); r.Refs["main"] != "c1" {
		t.Fatalf("refs moved: %+v", r)
	}
}

func TestPartsThatAreNotWhatTheyAreNamed(t *testing.T) {
	s, _ := newServer(t, "")
	ctx := context.Background()
	b := commits()[0]
	c, _ := SplitBundle(&b)
	for name, spoil := range map[string]func(u *PartsUpload){
		"another fingerprint": func(u *PartsUpload) { u.Parts[0].Refs[0].Line++ },
		"a record of another file": func(u *PartsUpload) {
			u.Parts[0].Refs = append([]Site{}, u.Parts[0].Refs...)
			u.Parts[0].Refs[0].File = "api/users.go"
			u.Parts[0].Hash = u.Parts[0].hash()
			u.Files[u.Parts[0].File] = u.Parts[0].Hash
		},
		"a part nobody named":    func(u *PartsUpload) { delete(u.Files, u.Parts[0].File) },
		"no reader":              func(u *PartsUpload) { u.Reader = "" },
		"another branch's state": func(u *PartsUpload) { u.Expected.Ref = "other" },
	} {
		u := partsUpload(b, "", []string{"api/orders.go", "api/users.go", "cmd/main.go", "db/store.go"})
		u.Common = &c
		spoil(&u)
		res, err := s.PutParts(ctx, u, false, 0)
		if err == nil || !isClientError(err) {
			t.Fatalf("%s: %+v %v; want it refused as the client's error", name, res, err)
		}
	}
	if r := s.refsOf(b.Repo); r.Latest != "" {
		t.Fatalf("something was stored: %+v", r)
	}
}

// A commit with the tree of one the server holds is stored without a
// reading; one read by another reader is not.
func TestPartsOfTheSameTree(t *testing.T) {
	s, srv := newServer(t, "")
	ctx := context.Background()
	cs := commits()
	pushParts(t, srv.URL, cs[0])
	a, err := AskParts(ctx, srv.URL, PartsQuery{Repo: cs[0].Repo, Ref: "main", Reader: "test", Tree: "tree-c1"}, nil)
	if err != nil || !a.SameTree || a.Base != "c1" || a.Branch.Head != "c1" {
		t.Fatalf("ask: %+v %v", a, err)
	}
	if a, _ := AskParts(ctx, srv.URL, PartsQuery{Repo: cs[0].Repo, Ref: "main", Reader: "newer", Tree: "tree-c1"}, nil); a.SameTree || a.Base != "c1" {
		t.Fatalf("another reader: %+v", a)
	}
	same := cs[0]
	same.SHA = "c1b"
	how := PartsPush{Reader: "test", Tree: "tree-c1", Advance: always}
	res, base, err := PushSameTree(ctx, srv.URL, same, how)
	if err != nil || res.Stored == "" || res.Kept != 4 || base != "c1" || s.refsOf(same.Repo).Refs["main"] != "c1b" {
		t.Fatalf("same tree: %+v %s %v", res, base, err)
	}
	same.Index = &IndexIdentity{Head: "c1b", Ref: "main"}
	whole, wholeSrv := newServer(t, "")
	if err := Push(ctx, wholeSrv.URL, same); err != nil {
		t.Fatal(err)
	}
	if got, w := storedBundle(t, s, same.Repo, "c1b"), storedBundle(t, whole, same.Repo, "c1b"); !bytes.Equal(got, w) {
		t.Fatalf("same tree\n%s\nwhole\n%s", got, w)
	}
	same.SHA, how.Reader = "c1c", "newer"
	if res, _, err := PushSameTree(ctx, srv.URL, same, how); err != nil || res.Stored != "" {
		t.Fatalf("another reader: %+v %v; want it not stored", res, err)
	}
	// The next commit keeps the parts of the one stored without a reading.
	if res := pushParts(t, srv.URL, cs[1]); res.Sent != 1 || res.Kept != 3 {
		t.Fatalf("c2 on c1b: %+v", res)
	}
}

// A commit uploaded whole again, with other content, is no base any more:
// its fingerprints describe what was there before.
func TestPartsAfterAWholeUploadOfTheBase(t *testing.T) {
	s, srv := newServer(t, "")
	ctx := context.Background()
	cs := commits()
	pushParts(t, srv.URL, cs[0])
	other := cs[1]
	other.SHA = "c1"
	if err := Push(ctx, srv.URL, other); err != nil {
		t.Fatal(err)
	}
	a, err := AskParts(ctx, srv.URL, PartsQuery{Repo: cs[0].Repo, Ref: "main", Reader: "test"}, nil)
	if err != nil || a.Base != "" || a.Branch.Head != "c1" {
		t.Fatalf("ask: %+v %v; want no base", a, err)
	}
	if res := pushParts(t, srv.URL, cs[2]); res.Sent != 4 || res.Kept != 0 {
		t.Fatalf("c3: %+v; want everything sent", res)
	}
	keys, _ := s.blob.List(ctx, "")
	n := 0
	for _, k := range keys {
		if strings.HasSuffix(k, partsSuffix) {
			n++
		}
	}
	if n != 1 {
		t.Fatalf("%d parts objects in %v; want the one of c3", n, keys)
	}
}

// Text the server cleans is cleaned the same whether it arrives whole, in a
// part, or is kept from the base.
func TestPartsAreCleanedAsAWholeUploadIs(t *testing.T) {
	whole, wholeSrv := newServer(t, "")
	parts, partsSrv := newServer(t, "")
	ctx := context.Background()
	cs := commits()[:2]
	for i := range cs {
		for j := range cs[i].Refs {
			cs[i].Refs[j].Text = "  client.Send(\"Bearer abcdefghijklmnopqrstuvwxyz0123456789\")\t// call " + strings.Repeat("x", 600)
		}
		if err := Push(ctx, wholeSrv.URL, cs[i]); err != nil {
			t.Fatal(err)
		}
		pushParts(t, partsSrv.URL, cs[i])
		if got, w := storedBundle(t, parts, cs[i].Repo, cs[i].SHA), storedBundle(t, whole, cs[i].Repo, cs[i].SHA); !bytes.Equal(got, w) {
			t.Fatalf("%s: from parts\n%s\nwhole\n%s", cs[i].SHA, got, w)
		}
	}
}

// Retention, backup and the rights of a token treat a commit stored from
// parts as any other.
func TestPartsAndTheRestOfTheStore(t *testing.T) {
	s, srv := newServer(t, "")
	ctx := context.Background()
	cs := commits()
	for _, b := range cs {
		pushParts(t, srv.URL, b)
	}
	gone, err := s.Prune(ctx, cs[0].Repo, 2)
	if err != nil || len(gone) != 2 {
		t.Fatalf("prune: %v %v", gone, err)
	}
	keys, _ := s.blob.List(ctx, "")
	n := 0
	for _, k := range keys {
		if strings.HasSuffix(k, partsSuffix) {
			n++
		}
		if strings.Contains(k, "/c1.") || strings.Contains(k, "/c2.") {
			t.Fatalf("retention left %s", k)
		}
	}
	if n != 2 {
		t.Fatalf("%d parts objects after retention in %v; want 2", n, keys)
	}
	dst, err := OpenFS(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Copy(ctx, s.blob, dst); err != nil {
		t.Fatal(err)
	}
	copied, _ := dst.List(ctx, "")
	var stored []string
	for _, k := range keys {
		if !strings.HasPrefix(k, logPrefix) { // change markers are not copied
			stored = append(stored, k)
		}
	}
	if keys = stored; fmt.Sprint(copied) != fmt.Sprint(keys) {
		t.Fatalf("copy has %v; want %v", copied, keys)
	}
	if _, _, problems, err := s.Check(ctx); err != nil || len(problems) != 0 {
		t.Fatalf("check: %v %+v", err, problems)
	}
}

func TestPartsNeedTheRightToUpload(t *testing.T) {
	_, srv := newServer(t, "tok")
	for _, path := range []string{"/link/parts/query", "/link/parts"} {
		if code, _ := postJSON(t, srv.URL+path, "", `{"repo":"example.org/app"}`); code != http.StatusUnauthorized {
			t.Fatalf("%s without a token: %d", path, code)
		}
	}
}

// The identity of the index differs with every reading. It does not make
// the server ask for what is common again.
func TestPartsKeepWhatIsCommon(t *testing.T) {
	_, srv := newServer(t, "")
	cs := commits()
	pushParts(t, srv.URL, cs[0])
	b := cs[1]
	b.Index = &IndexIdentity{Head: b.SHA, Ref: "main", Built: "2026-12-29T01:02:03Z"}
	c, parts := SplitBundle(&b)
	a, err := AskParts(context.Background(), srv.URL, PartsQuery{Repo: b.Repo, Ref: "main", Reader: "test", Common: c.Hash(), Files: Manifest("test", "", c, parts).Files}, nil)
	if err != nil || a.LacksCommon || len(a.Lacks) != 1 {
		t.Fatalf("%+v %v; want one part lacking and what is common kept", a, err)
	}
}

// The server answers while uploads in parts arrive, and every answer is of
// one commit as a whole: never the files of one with the files of another.
func TestPartsAnswersWhileUploadsArrive(t *testing.T) {
	s, srv := newServer(t, "")
	ctx := context.Background()
	cs := commits()
	const key = "go:example.com/lib#Open"
	files := map[string]string{}
	for _, b := range cs {
		var in []string
		for _, r := range b.Refs {
			if r.Key == key {
				in = append(in, r.File)
			}
		}
		files[b.SHA] = fmt.Sprint(in)
	}
	pushParts(t, srv.URL, cs[1])
	done := make(chan error, 1)
	go func() {
		defer close(done)
		for i := 0; i < 40; i++ {
			b, base := cs[2], cs[1] // c3 and c2 in turn, each from the other's parts
			if i%2 == 1 {
				b, base = cs[1], cs[2]
			}
			if _, err := PushParts(ctx, srv.URL, b, PartsPush{Reader: "test", Base: base.SHA, Advance: always}); err != nil {
				done <- err
				return
			}
		}
	}()
	asked := 0
	for running := true; running; asked++ {
		select {
		case err := <-done:
			if err != nil {
				t.Fatal(err)
			}
			running = false
		default:
		}
		resp := s.Consumers(ConsumersRequest{Keys: []string{key}})
		if len(resp.Repos) != 1 {
			t.Fatalf("answer %d: %+v", asked, resp)
		}
		var in []string
		for _, site := range resp.Repos[0].Sites {
			in = append(in, site.File)
		}
		if want := files[resp.Repos[0].SHA]; fmt.Sprint(in) != want {
			t.Fatalf("answer %d is of commit %s with the files %v; that commit has %s", asked, resp.Repos[0].SHA, in, want)
		}
	}
	if asked < 10 {
		t.Fatalf("only %d answers while 40 uploads arrived", asked)
	}
}

// The list of fingerprints is used only with the bundle it was written for,
// and a part is kept only when it is what the list says.
func TestPartsOfAnotherBundleAreNotKept(t *testing.T) {
	ctx := context.Background()
	cs := commits()
	a, b := cs[0], cs[1]
	for name, change := range map[string]func(m *PartsManifest, other PartsManifest){
		"another commit's list": func(m *PartsManifest, other PartsManifest) { *m = other },
		"its fingerprints":      func(m *PartsManifest, other PartsManifest) { m.Files = other.Files },
		"what is common":        func(m *PartsManifest, other PartsManifest) { m.Common = "0123" },
		"a file is missing":     func(m *PartsManifest, other PartsManifest) { delete(m.Files, "cmd/main.go") },
		"the tree":              func(m *PartsManifest, other PartsManifest) { m.Tree = "tree-" + b.SHA },
	} {
		for _, signed := range []bool{false, true} {
			if name == "the tree" && signed {
				continue // a list whose sum holds is one the store wrote
			}
			s, api := newServer(t, "")
			whole, ref := newServer(t, "")
			pushParts(t, api.URL, a)
			pushParts(t, ref.URL, b)
			list := func(store *Store, b Bundle) (string, PartsManifest) {
				sl, r, err := store.place(ctx, b.Repo)
				if err != nil {
					t.Fatal(err)
				}
				key := partsKey(sl, b.SHA, r.Digests[b.SHA])
				data, _, err := store.blob.Get(ctx, key, "")
				if err != nil {
					t.Fatal(err)
				}
				var m PartsManifest
				if err := json.Unmarshal(data, &m); err != nil {
					t.Fatal(err)
				}
				return key, m
			}
			key, m := list(s, a)
			bundle := m.Bundle
			_, other := list(whole, b)
			change(&m, other)
			if signed { // a list that is wrong and says that it is right
				m.Bundle = bundle
				m.Sum = m.sum()
			}
			data, err := json.Marshal(m)
			if err != nil {
				t.Fatal(err)
			}
			if err := s.blob.Put(ctx, key, data); err != nil {
				t.Fatal(err)
			}
			same := b
			same.SHA = "c9"
			for _, push := range []func() (PartsResult, error){
				func() (PartsResult, error) { // the tree of a, under another commit
					res, _, err := PushSameTree(ctx, api.URL, same, PartsPush{Reader: "test", Tree: "tree-" + a.SHA, Advance: always})
					return res, err
				},
				func() (PartsResult, error) {
					return PushParts(ctx, api.URL, b, PartsPush{Reader: "test", Tree: "tree-" + b.SHA, Advance: always})
				},
			} {
				res, err := push()
				if err != nil {
					t.Fatalf("%s: %v", name, err)
				}
				if res.Stored == same.Repo+"@c9" {
					t.Errorf("%s, sum made anew %v: the same tree was taken from it", name, signed)
				}
			}
			if !bytes.Equal(storedBundle(t, s, b.Repo, b.SHA), storedBundle(t, whole, b.Repo, b.SHA)) {
				t.Errorf("%s, sum made anew %v: the stored commit differs from a whole upload", name, signed)
			}
		}
	}
}

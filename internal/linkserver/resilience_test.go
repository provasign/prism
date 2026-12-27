package linkserver

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func quickRetries(t *testing.T) {
	old := uploadRetries
	uploadRetries = []time.Duration{time.Millisecond, time.Millisecond, time.Millisecond}
	t.Cleanup(func() { uploadRetries = old })
}

func someBundle(repo string, refs int) Bundle {
	b := Bundle{Format: FormatVersion, Repo: repo, SHA: "c1", Ref: "main"}
	for i := range refs {
		b.Refs = append(b.Refs, Site{Key: "go:example.org/lib#F", File: fmt.Sprintf("f%d.go", i), Line: 1, Text: "lib.F(ctx)"})
	}
	return b
}

func TestUploadsAndAnswersAreCompressed(t *testing.T) {
	s, _ := newServer(t, "")
	h := s.Handler("")
	var in, out atomic.Int64
	var sent, got atomic.Value
	hs := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sent.Store(r.Header.Get("Content-Encoding"))
		in.Store(r.ContentLength)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, r)
		got.Store(rec.Header().Get("Content-Encoding"))
		out.Store(int64(rec.Body.Len()))
		for k, v := range rec.Header() {
			w.Header()[k] = v
		}
		w.WriteHeader(rec.Code)
		_, _ = w.Write(rec.Body.Bytes())
	}))
	defer hs.Close()
	b := someBundle("example.org/app", 1000)
	plain, _ := json.Marshal(b)
	if err := Push(context.Background(), hs.URL, b); err != nil {
		t.Fatal(err)
	}
	if sent.Load() != "gzip" || in.Load() > int64(len(plain))/5 {
		t.Errorf("upload sent as %q in %d bytes, %d uncompressed", sent.Load(), in.Load(), len(plain))
	}
	resp, err := AskConsumers(context.Background(), hs.URL, ConsumersRequest{Keys: []string{"go:example.org/lib#F"}})
	if err != nil || len(resp.Repos) != 1 || len(resp.Repos[0].Sites) != 1000 {
		t.Fatalf("answer: %v, %+v", err, resp.Searched)
	}
	if got.Load() != "gzip" || out.Load() > int64(len(plain))/5 {
		t.Errorf("answer sent as %q in %d bytes", got.Load(), out.Load())
	}
}

// A server from before v2.24 reads a compressed body as broken JSON.
func TestUploadToAServerThatDoesNotDecompress(t *testing.T) {
	quickRetries(t)
	var tries atomic.Int64
	hs := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		tries.Add(1)
		var b Bundle
		if err := json.NewDecoder(r.Body).Decode(&b); err != nil {
			reply(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
		reply(w, http.StatusOK, map[string]string{"stored": b.Repo})
	}))
	defer hs.Close()
	if err := Push(context.Background(), hs.URL, someBundle("example.org/app", 3)); err != nil || tries.Load() != 2 {
		t.Fatalf("%d requests, %v; want the second, uncompressed, to be taken", tries.Load(), err)
	}
}

func TestUploadLimitCountsUncompressedBytes(t *testing.T) {
	s, _ := newServer(t, "")
	hs := httptest.NewServer(NewServer(s, ServerOptions{MaxBundleBytes: 10_000}).Handler())
	defer hs.Close()
	var small bytes.Buffer
	zw := gzip.NewWriter(&small)
	_, _ = zw.Write([]byte(`{"repo":"` + strings.Repeat("a", 5_000_000) + `"}`))
	_ = zw.Close()
	post := func(enc string, body io.Reader) int {
		req, _ := http.NewRequest(http.MethodPost, hs.URL+"/link/bundle", body)
		req.Header.Set("Content-Encoding", enc)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		return resp.StatusCode
	}
	if small.Len() > 10_000 {
		t.Fatalf("%d bytes compressed: the test needs less than the limit", small.Len())
	}
	if code := post("gzip", &small); code != http.StatusRequestEntityTooLarge {
		t.Errorf("5 MB in a small body: %d, want 413", code)
	}
	if code := post("br", strings.NewReader("x")); code != http.StatusUnsupportedMediaType {
		t.Errorf("unknown encoding: %d, want 415", code)
	}
	if code := post("gzip", strings.NewReader("not gzip")); code != http.StatusBadRequest {
		t.Errorf("not gzip: %d, want 400", code)
	}
}

func TestUploadIsSentAgain(t *testing.T) {
	quickRetries(t)
	for _, tc := range []struct {
		name          string
		code, bad     int
		tries, notes  int
		wantErr       bool
		wantErrToHave string
	}{
		{"restarting", 503, 2, 3, 2, false, ""},
		{"storage", 500, 1, 2, 1, false, ""},
		{"down for good", 502, 99, 4, 3, true, "502"},
		{"refused token", 401, 99, 1, 0, true, "401"},
		{"bad bundle", 400, 99, 1, 0, true, "400"},
	} {
		tries, notes := 0, 0
		hs := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			if tries++; tries <= tc.bad {
				reply(w, tc.code, map[string]string{"error": "no"})
				return
			}
			reply(w, 200, map[string]string{})
		}))
		_, _, err := PushMap(context.Background(), hs.URL, someBundle("example.org/app", 1), func(string) { notes++ })
		hs.Close()
		if tries != tc.tries || notes != tc.notes || (err != nil) != tc.wantErr || err != nil && !strings.Contains(err.Error(), tc.wantErrToHave) {
			t.Errorf("%s: %d requests, %d notes, %v", tc.name, tries, notes, err)
		}
	}
}

func TestWhatMayPass(t *testing.T) {
	for _, tc := range []struct {
		err  error
		want bool
	}{
		{&statusError{503, ""}, true}, {&statusError{403, ""}, false}, {context.Canceled, false},
	} {
		if got := mayPass(tc.err); got != tc.want {
			t.Errorf("mayPass(%v) = %v", tc.err, got)
		}
	}
	// A certificate that is not trusted stays so.
	hs := httptest.NewTLSServer(http.NotFoundHandler())
	defer hs.Close()
	_, err := http.Get(hs.URL) //nolint:bodyclose // it fails
	if err == nil || mayPass(err) {
		t.Errorf("untrusted certificate: %v is to fail at once", err)
	}
	// A refused connection may be a restart.
	l, _ := net.Listen("tcp", "127.0.0.1:0")
	addr := l.Addr().String()
	l.Close()
	if _, err := http.Get("http://" + addr); err == nil || !mayPass(err) { //nolint:bodyclose // it fails
		t.Errorf("refused connection: %v is to be tried again", err)
	}
}

func TestAnAddressThatTimedOutIsNotAskedAgain(t *testing.T) {
	var d downServers
	timeout := &net.OpError{Op: "dial", Err: os.ErrDeadlineExceeded}
	d.note("http://a", fmt.Errorf("post: %w", timeout))
	d.note("http://b", &net.OpError{Op: "dial", Err: errors.New("connection refused")})
	if d.known("http://a") == nil || d.known("http://b") != nil {
		t.Errorf("a: %v, b: %v", d.known("http://a"), d.known("http://b"))
	}
	d.at["http://a"] = downServer{time.Now().Add(-unreachableFor), timeout}
	if err := d.known("http://a"); err != nil {
		t.Errorf("after %s: %v", unreachableFor, err)
	}
}

func TestGateKeepsToItsWeight(t *testing.T) {
	g := gate{max: 10}
	var now, most atomic.Int64
	var wg sync.WaitGroup
	for i := range 60 {
		w := int64(1 + i%14) // some heavier than the gate
		wg.Add(1)
		go func() {
			defer wg.Done()
			leave, err := g.enter(context.Background(), w)
			if err != nil {
				t.Error(err)
				return
			}
			n := now.Add(min(w, 10))
			for m := most.Load(); n > m && !most.CompareAndSwap(m, n); m = most.Load() {
			}
			time.Sleep(time.Millisecond)
			now.Add(-min(w, 10))
			leave()
		}()
	}
	wg.Wait()
	if most.Load() > 10 || g.used != 0 || len(g.queue) != 0 {
		t.Errorf("most %d, used %d, waiting %d", most.Load(), g.used, len(g.queue))
	}
	// One that gives up does not hold up the next.
	leave, _ := g.enter(context.Background(), 6)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Millisecond)
	defer cancel()
	if _, err := g.enter(ctx, 10); err == nil {
		t.Error("let in past its weight")
	}
	if l, err := g.enter(context.Background(), 4); err != nil {
		t.Error(err)
	} else {
		l()
	}
	leave()
}

// failingBlob fails every read while broken is set.
type failingBlob struct {
	Blob
	broken atomic.Bool
}

var errBroken = errors.New("storage is broken")

func (b *failingBlob) Get(ctx context.Context, key, tag string) ([]byte, string, error) {
	if b.broken.Load() {
		return nil, "", errBroken
	}
	return b.Blob.Get(ctx, key, tag)
}

func (b *failingBlob) GetRange(ctx context.Context, key string, off, n int64) ([]byte, error) {
	if b.broken.Load() {
		return nil, errBroken
	}
	return b.Blob.GetRange(ctx, key, off, n)
}

// An answer that leaves out a repository the server could not read says
// that nothing uses the symbol there. It was sent as complete.
func TestAQueryFailsWhenStorageDoes(t *testing.T) {
	fs, err := OpenFS(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	blob := &failingBlob{Blob: fs}
	s, err := OpenStore(context.Background(), blob, Options{})
	if err != nil {
		t.Fatal(err)
	}
	b := someBundle("example.org/app", 2)
	b.Defs = []Def{{Key: "go:example.org/app#G", Kind: "function", Name: "G", File: "g.go", Line: 1}}
	if err := s.Put(b); err != nil {
		t.Fatal(err)
	}
	hs := httptest.NewServer(s.Handler(""))
	defer hs.Close()
	ask := func() []error {
		_, e1 := AskConsumers(context.Background(), hs.URL, ConsumersRequest{Keys: []string{"go:example.org/lib#F"}})
		_, e2 := AskDefine(context.Background(), hs.URL, "go:example.org/app#G")
		_, _, e3 := AskDefineMany(context.Background(), hs.URL, []string{"go:example.org/app#G"})
		_, e4 := AskConsumers(context.Background(), hs.URL, ConsumersRequest{Keys: []string{"go:example.org/lib#Unused"}})
		return []error{e1, e2, e3, e4}
	}
	blob.broken.Store(true)
	for i, err := range ask() {
		// The last asks about a symbol the index knows nobody uses.
		if (err == nil) != (i == 3) || err != nil && !strings.Contains(err.Error(), "503") {
			t.Errorf("question %d while storage is down: %v", i+1, err)
		}
	}
	blob.broken.Store(false)
	for i, err := range ask() {
		if err != nil {
			t.Errorf("question %d after it is back: %v", i+1, err)
		}
	}
}

func TestHealthFollowsStorage(t *testing.T) {
	dir := t.TempDir() + "/store"
	fs, err := OpenFS(dir)
	if err != nil {
		t.Fatal(err)
	}
	s, err := OpenStore(context.Background(), fs, Options{})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go s.watch(ctx, slog.New(slog.NewTextHandler(io.Discard, nil)), 5*time.Millisecond)
	hs := httptest.NewServer(NewServer(s, ServerOptions{}).OpsHandler())
	defer hs.Close()
	want := func(alive, ready int, up string) {
		t.Helper()
		var a, r int
		var m string
		for range 400 {
			get := func(p string) (int, string) {
				resp, err := http.Get(hs.URL + p)
				if err != nil {
					t.Fatal(err)
				}
				defer resp.Body.Close()
				data, _ := io.ReadAll(resp.Body)
				return resp.StatusCode, string(data)
			}
			a, _ = get("/health")
			r, _ = get("/health?ready=1")
			if _, m = get("/metrics"); a == alive && r == ready && strings.Contains(m, "prism_link_storage_up "+up) {
				return
			}
			time.Sleep(5 * time.Millisecond)
		}
		t.Fatalf("health %d, ready %d; want %d, %d, storage_up %s", a, r, alive, ready, up)
	}
	want(200, 200, "1")
	if err := os.Rename(dir, dir+".gone"); err != nil {
		t.Skip("cannot move an open store here:", err)
	}
	want(200, 503, "0")
	if _, err := fs.List(context.Background(), ""); err == nil {
		t.Error("a store that is gone lists as empty")
	}
	if err := os.Rename(dir+".gone", dir); err != nil {
		t.Fatal(err)
	}
	want(200, 200, "1")
}

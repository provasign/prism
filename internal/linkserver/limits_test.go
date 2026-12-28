package linkserver

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"runtime"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"
)

// tokens is an Authenticator over a fixed list.
type tokens map[string]*Principal

func (f tokens) Authenticate(r *http.Request) (*Principal, error) {
	if p := f[bearer(r)]; p != nil {
		return p, nil
	}
	return nil, ErrUnauthenticated
}
func (tokens) Describe() string { return "" }

func ask(h http.Handler, tok, path, body string, hdr ...string) (int, string) {
	r := httptest.NewRequest("POST", path, strings.NewReader(body))
	r.Header.Set("Authorization", "Bearer "+tok)
	for i := 0; i+1 < len(hdr); i += 2 {
		r.Header.Add(hdr[i], hdr[i+1])
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w.Code, w.Body.String()
}

func zipped(s string) string {
	var b bytes.Buffer
	zw := gzip.NewWriter(&b)
	_, _ = zw.Write([]byte(s))
	_ = zw.Close()
	return b.String()
}

// heapPeak is the most memory fn had in use, in MB.
func heapPeak(fn func()) uint64 {
	runtime.GC()
	stop := make(chan struct{})
	var most uint64
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		for {
			var m runtime.MemStats
			runtime.ReadMemStats(&m)
			most = max(most, m.HeapAlloc)
			select {
			case <-stop:
				return
			case <-time.After(5 * time.Millisecond):
			}
		}
	}()
	fn()
	close(stop)
	wg.Wait()
	return most >> 20
}

// 57 KB on the wire took 17 GB, sent with a token that may only read.
func TestAnUploadIsMeasuredByWhatItHolds(t *testing.T) {
	h := NewServer(mustStore(t, mustFS(t), Options{}), ServerOptions{Auth: tokens{
		"reader": {ID: "r", Name: "reader", Read: []string{"x/y"}},
		"ci":     {ID: "c", Name: "ci", Upload: []string{"x/y"}},
	}}).Handler()
	head := `{"format":8,"repo":"x/y","sha":"c1","ref":"main",`
	records := zipped(head + `"defs":[{}` + strings.Repeat(",{}", 15_000_000) + `]}`)
	lines := zipped(head + `"refs":[{"key":"k","file":"f","line":1,"also":[1` + strings.Repeat(",1", 6_000_000) + `]}]}`)
	for _, tc := range []struct {
		what, tok, body string
		code            int
	}{
		{"records, with a token that may not upload", "reader", records, http.StatusForbidden},
		{"records", "ci", records, http.StatusRequestEntityTooLarge},
		{"lines of one symbol", "ci", lines, http.StatusBadRequest},
	} {
		var code int
		var out string
		peak := heapPeak(func() { code, out = ask(h, tc.tok, "/link/bundle", tc.body, "Content-Encoding", "gzip") })
		if code != tc.code || peak > 700 {
			t.Errorf("%s: %d %s, %d MB in use", tc.what, code, out, peak)
		}
	}
}

func TestTheShapeOfAnUpload(t *testing.T) {
	text := `{"a":"{,\"{,","b":[1,2,{"c":"\\"},{}]}`
	for cut := range len(text) { // however it is read
		var s shape
		_, _ = s.Write([]byte(text[:cut]))
		_, _ = s.Write([]byte(text[cut:]))
		if s.objects != 3 || s.values != 4 {
			t.Fatalf("cut at %d: %d objects, %d values", cut, s.objects, s.values)
		}
	}
	// What real uploads look like is far from the limit.
	b := heavyBundle(2000)
	data, _ := json.Marshal(b)
	var s shape
	_, _ = s.Write(data)
	if err := s.check(int64(len(data))); err != nil {
		t.Errorf("a bundle of %d references in %d bytes: %v", len(b.Refs), len(data), err)
	}
	b.Compact()
	data, _ = json.Marshal(b)
	s = shape{}
	_, _ = s.Write(data)
	if err := s.check(int64(len(data))); err != nil {
		t.Errorf("folded: %v", err)
	}
}

// A key named 40,000 times was answered 40,000 times.
func TestAKeyIsAnsweredOnce(t *testing.T) {
	s := mustStore(t, mustFS(t), Options{})
	mustPut(t, s, someBundle("example.org/app", 100))
	keys := make([]string, 300) // more than the ranges read from a keyed object
	for i := range keys {
		keys[i] = libF
	}
	if r := s.Consumers(ConsumersRequest{Keys: keys}); len(r.Repos) != 1 || len(r.Repos[0].Sites) != 100 {
		t.Errorf("%d sites, want 100", len(r.Repos[0].Sites))
	}
	h := s.Handler("")
	body, _ := json.Marshal(map[string]any{"keys": make([]string, MaxConsumerKeys+1)})
	if code, out := ask(h, "", "/link/consumers", string(body)); code != http.StatusBadRequest {
		t.Errorf("%d keys: %d %s", MaxConsumerKeys+1, code, out)
	}
}

// Folded sites are sent folded to an asker that reads them so, and written
// out for an older one up to a limit, which is said.
func TestFoldedAnswers(t *testing.T) {
	s := mustStore(t, mustFS(t), Options{})
	b := heavyBundle(1500)
	b.Compact()
	mustPut(t, s, b)
	hs := httptest.NewServer(s.Handler(""))
	defer hs.Close()
	resp, err := AskConsumers(context.Background(), hs.URL, ConsumersRequest{Keys: []string{frameworkKey}})
	if err != nil || len(resp.Repos) != 1 {
		t.Fatalf("%v %+v", err, resp)
	}
	old := s.Consumers(ConsumersRequest{Keys: []string{frameworkKey}}).Repos[0]
	got := resp.Repos[0]
	if len(got.Sites) != 7500 || fmt.Sprint(got.Sites) != fmt.Sprint(old.Sites) || fmt.Sprint(got.Dependencies) != fmt.Sprint(old.Dependencies) {
		t.Errorf("%d sites, not the %d an older asker gets", len(got.Sites), len(old.Sites))
	}
	for i := range 3 {
		b := Bundle{Format: FormatVersion, Repo: fmt.Sprint("x/", i), SHA: "c1", Ref: "main", Refs: []Site{{Key: "k", File: strings.Repeat("f", 100), Also: make([]int, 400_000)}}}
		mustPut(t, s, b)
	}
	code, out := ask(s.Handler(""), "", "/link/consumers", `{"keys":["k"]}`)
	if code != http.StatusRequestEntityTooLarge || !strings.Contains(out, "newer") {
		t.Errorf("1.2 million places for an older asker: %d %.200s", code, out)
	}
	if code, _ := ask(s.Handler(""), "", "/link/consumers", `{"keys":["k"],"folded":true}`); code != http.StatusOK {
		t.Errorf("folded: %d", code)
	}
}

// A request that asks several large things does not wait for itself, and
// gives back what it took.
func TestLargeAnswersTakeTurns(t *testing.T) {
	s := mustStore(t, mustFS(t), Options{})
	var keys []string
	b := Bundle{Format: FormatVersion, Repo: "x/app", SHA: "c1", Ref: "main"}
	for k := range 8 {
		key := fmt.Sprint("go:x/app#D", k)
		keys = append(keys, key)
		for i := range 1300 { // each symbol's are over smallAnswer
			b.Defs = append(b.Defs, Def{Key: key, Kind: "function", Name: fmt.Sprint("D", k), Signature: strings.Repeat("s", 200), File: fmt.Sprint(i, ".go")})
		}
	}
	mustPut(t, s, b)
	s.answers.max = 1300 << 10 // room for about four of the eight
	h := s.Handler("")
	body, _ := json.Marshal(map[string]any{"keys": keys})
	var wg sync.WaitGroup
	for range 6 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if code, out := ask(h, "", "/link/define", string(body)); code != 200 || strings.Count(out, `"file"`) != 8*1300 {
				t.Errorf("%d, %d declarations", code, strings.Count(out, `"file"`))
			}
		}()
	}
	wg.Wait()
	if s.answers.used != 0 || s.expansions.used != 0 {
		t.Errorf("not given back: %d, %d", s.answers.used, s.expansions.used)
	}
}

func TestGuessingIsLimited(t *testing.T) {
	asked := 0
	hook := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { asked++; w.WriteHeader(401) }))
	defer hook.Close()
	auth, err := NewWebhookAuth(WebhookConfig{URL: hook.URL, Before: tokens{"right": {ID: "a", Name: "a"}, "early": {ID: "b", Name: "b"}}})
	if err != nil {
		t.Fatal(err)
	}
	srv := NewServer(mustStore(t, mustFS(t), Options{}), ServerOptions{Auth: auth, Rate: 0.001, TrustProxy: true})
	srv.limiter.burst = 5
	h := srv.Handler()
	try := func(tok, xff string) int {
		code, _ := ask(h, tok, "/link/define", `{"key":"a"}`, "X-Forwarded-For", xff)
		return code
	}
	if code := try("early", "192.0.2.1"); code != 200 {
		t.Fatalf("a good token: %d", code)
	}
	got := map[int]int{}
	for i := range 100 { // what is before the proxy's own entry is the caller's word
		got[try(fmt.Sprint("guess", i), fmt.Sprintf("10.0.0.%d, 192.0.2.1", i))]++
	}
	if got[401] != 5 || got[429] != 95 || asked != 5 {
		t.Errorf("100 guesses: %v, the platform was asked %d times", got, asked)
	}
	if code := try("right", "192.0.2.1"); code != 429 {
		t.Errorf("the right one after them: %d; its answer tells it from the wrong ones", code)
	}
	if code := try("early", "192.0.2.1"); code != 200 {
		t.Errorf("a token in use at the same address: %d", code)
	}
	if code := try("right", "192.0.2.2"); code != 200 {
		t.Errorf("another address: %d", code)
	}
}

// Good requests cost nothing of what bad ones may use, and a token that is
// revoked counts as bad from then on.
func TestGoodTokensAreNotCounted(t *testing.T) {
	auth := tokens{"a": {ID: "a", Name: "a"}}
	srv := NewServer(mustStore(t, mustFS(t), Options{}), ServerOptions{Auth: auth, Rate: 0.001})
	srv.limiter.burst = 3
	h := srv.Handler()
	for i := range 3 {
		if code, _ := ask(h, "a", "/link/define", `{"key":"a"}`); code != 200 {
			t.Fatalf("request %d: %d", i, code)
		}
	}
	delete(auth, "a")
	got := map[int]int{}
	for range 10 {
		code, _ := ask(h, "a", "/link/define", `{"key":"a"}`)
		got[code]++
	}
	if got[401] != 3 || got[429] != 7 {
		t.Errorf("a revoked token: %v", got)
	}
}

func TestClientAddressBehindProxies(t *testing.T) {
	for _, tc := range []struct {
		hops int
		xff  []string
		want string
	}{
		{0, []string{"203.0.113.9"}, "203.0.113.9"},
		{1, []string{"spoof, 203.0.113.9"}, "203.0.113.9"},
		{1, []string{"spoof", "203.0.113.9"}, "203.0.113.9"},
		{2, []string{"spoof, 203.0.113.9, 10.0.0.1"}, "203.0.113.9"},
		{3, []string{"203.0.113.9, 10.0.0.1"}, "192.0.2.1"}, // did not pass them all
		{1, nil, "192.0.2.1"},
		{1, []string{"203.0.113.9:41234"}, "203.0.113.9"},
		{1, []string{"[2001:db8::1]:41234"}, "2001:db8::1"},
		{1, []string{"2001:db8::1"}, "2001:db8::1"},
	} {
		srv := &Server{opt: ServerOptions{TrustProxy: true, ProxyHops: tc.hops}}
		r := httptest.NewRequest("GET", "/", nil)
		for _, v := range tc.xff {
			r.Header.Add("X-Forwarded-For", v)
		}
		if got := srv.clientAddr(r); got != tc.want {
			t.Errorf("%d hops, %q: %s, want %s", tc.hops, tc.xff, got, tc.want)
		}
	}
}

// send posts an upload with a body that arrives as r gives it.
func send(ctx context.Context, h http.Handler, tok string, size int64, body io.Reader) *httptest.ResponseRecorder {
	r := httptest.NewRequest("POST", "/link/bundle", body).WithContext(ctx)
	r.ContentLength = size
	r.Header.Set("Authorization", "Bearer "+tok)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

// Uploads that wait for room give up with an answer that says to come back,
// and leave the room as it was.
func TestAnUploadThatFindsNoRoom(t *testing.T) {
	srv := NewServer(mustStore(t, mustFS(t), Options{}), ServerOptions{})
	h := srv.Handler()
	small := `{"repo":"x/y","sha":"c1"}`
	large := small + strings.Repeat(" ", 2*smallBody)
	for what, g := range map[string]*gate{"received": &srv.bodies, "in the works": &srv.uploads} {
		leave, err := g.enter(context.Background(), g.max)
		if err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
		if w := send(ctx, h, "", int64(len(large)), strings.NewReader(large)); w.Code != 503 || w.Header().Get("Retry-After") == "" {
			t.Errorf("%s: %d %s", what, w.Code, w.Body)
		}
		cancel()
		leave()
		if w := send(context.Background(), h, "", int64(len(large)), strings.NewReader(large)); w.Code != 200 {
			t.Errorf("%s, after there is room: %d %s", what, w.Code, w.Body)
		}
	}
	if srv.bodies.used != 0 || srv.uploads.used != 0 || len(srv.senders.of) != 0 {
		t.Errorf("not given back: %d, %d, %v", srv.bodies.used, srv.uploads.used, srv.senders.of)
	}
}

// Uploads that announce much and do not get on are in nobody's way but their
// sender's, and not in that of small ones at all.
func TestUploadsThatDoNotArrive(t *testing.T) {
	auth := tokens{}
	for _, n := range []string{"stuck", "other"} {
		auth[n] = &Principal{ID: n, Name: n, Upload: []string{"x/**"}}
	}
	h := NewServer(mustStore(t, mustFS(t), Options{}), ServerOptions{Auth: auth}).Handler()
	var wg sync.WaitGroup
	var pipes []*io.PipeWriter
	for range 6 {
		pr, pw := io.Pipe()
		pipes = append(pipes, pw)
		wg.Add(1)
		go func() { defer wg.Done(); send(context.Background(), h, "stuck", 64<<20, pr) }()
		go func() { _, _ = pw.Write(make([]byte, 2*smallBody)) }()
	}
	time.Sleep(50 * time.Millisecond)
	ctx, cancel := context.WithTimeout(context.Background(), bodyStall*2/3) // before the stuck ones are given up
	defer cancel()
	small := `{"repo":"x/y","sha":"c1"}`
	large := small + strings.Repeat(" ", 2*smallBody)
	for _, tc := range []struct{ tok, body string }{{"stuck", small}, {"other", small}, {"other", large}} {
		if w := send(ctx, h, tc.tok, int64(len(tc.body)), strings.NewReader(tc.body)); w.Code != 200 {
			t.Errorf("%s, %d bytes: %d %s", tc.tok, len(tc.body), w.Code, w.Body)
		}
	}
	for _, pw := range pipes {
		pw.Close()
	}
	wg.Wait()
}

// Room that is free is given, also to one whose time is up: an upload that
// was long in arriving was refused every other time.
func TestAGateThatIsOpenLetsIn(t *testing.T) {
	g := gate{max: 1}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	for range 100 {
		leave, err := g.enter(ctx, 1)
		if err != nil {
			t.Fatal(err)
		}
		leave()
	}
}

// slowTokens takes a moment for each check, as an access webhook does.
type slowTokens struct{ tokens }

func (a slowTokens) Authenticate(r *http.Request) (*Principal, error) {
	time.Sleep(20 * time.Millisecond)
	return a.tokens.Authenticate(r)
}

// Good tokens seen for the first time, many at once from one address, are
// not taken for guesses; and no more guesses than allowed get an answer when
// they come at once.
func TestTokensAtOnce(t *testing.T) {
	auth := tokens{}
	for i := range 100 {
		auth[fmt.Sprint("t", i)] = &Principal{ID: fmt.Sprint(i)}
	}
	for _, tok := range []string{"t", "guess"} {
		srv := NewServer(mustStore(t, mustFS(t), Options{}), ServerOptions{Auth: slowTokens{auth}, Rate: 0.001})
		srv.limiter.burst = 10
		h := srv.Handler()
		var wg sync.WaitGroup
		var mu sync.Mutex
		got := map[int]int{}
		for i := range 100 {
			wg.Add(1)
			go func() {
				defer wg.Done()
				code, _ := ask(h, fmt.Sprint(tok, i), "/link/define", `{"key":"a"}`)
				mu.Lock()
				got[code]++
				mu.Unlock()
			}()
		}
		wg.Wait()
		if tok == "t" && got[200] != 100 || tok == "guess" && (got[401] != 10 || got[429] != 90) {
			t.Errorf("%s: %v", tok, got)
		}
	}
}

// onTheWire serves h over TCP and returns a connection to it.
func onTheWire(t *testing.T, h http.Handler) net.Conn {
	t.Helper()
	hs := httptest.NewUnstartedServer(h)
	hs.Config.ReadTimeout, hs.Config.WriteTimeout = 5*time.Minute, 2*time.Minute // as Serve does
	hs.Start()
	c, err := net.Dial("tcp", hs.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close(); hs.Close() })
	return c
}

// An upload that stops arriving is told so, and gives its connection back.
func TestAnUploadThatStops(t *testing.T) {
	old := bodyStall
	bodyStall = 200 * time.Millisecond
	defer func() { bodyStall = old }()
	c := onTheWire(t, mustStore(t, mustFS(t), Options{}).Handler(""))
	fmt.Fprintf(c, "POST /link/bundle HTTP/1.1\r\nHost: x\r\nContent-Length: 100\r\n\r\n%s", `{"repo":"x/y"`)
	_ = c.SetReadDeadline(time.Now().Add(20 * time.Second))
	out, _ := io.ReadAll(c)
	if !strings.HasPrefix(string(out), "HTTP/1.1 503") || !strings.Contains(string(out), "stopped arriving") {
		t.Errorf("%q", out)
	}
}

// unread is a client that takes nothing of its answer until it is let go.
type unread struct {
	*httptest.ResponseRecorder
	once         sync.Once
	sending, off chan struct{}
}

func (u *unread) Write(b []byte) (int, error) {
	u.once.Do(func() { close(u.sending) })
	<-u.off
	return u.ResponseRecorder.Write(b)
}

// One who does not read an answer keeps no one else from theirs.
func TestAnAnswerNobodyReads(t *testing.T) {
	s := mustStore(t, mustFS(t), Options{})
	b := Bundle{Format: FormatVersion, Repo: "x/app", SHA: "c1", Ref: "main"}
	for i := range 6000 {
		b.Refs = append(b.Refs, Site{Key: libF, File: fmt.Sprint(i, ".go"), Text: strings.Repeat("lib.F ", 40)})
	}
	mustPut(t, s, b)
	s.answers.max = smallAnswer + 1 // room for one such answer at a time
	h := s.Handler("")
	q := `{"keys":["` + libF + `"],"folded":true}`
	u := &unread{ResponseRecorder: httptest.NewRecorder(), sending: make(chan struct{}), off: make(chan struct{})}
	first := make(chan struct{})
	go func() {
		defer close(first)
		h.ServeHTTP(u, httptest.NewRequest("POST", "/link/consumers", strings.NewReader(q)))
	}()
	defer func() { close(u.off); <-first }()
	select {
	case <-u.sending:
	case <-first:
		t.Fatalf("no answer was sent: %d", u.Code)
	}
	// The first is held until this test ends, so an answer here did not wait
	// for it, however long it took.
	if code, out := ask(h, "", "/link/consumers", q); code != 200 || len(out) <= sendPiece {
		t.Errorf("another asker: %d, %d bytes %.100s", code, len(out), out)
	}
}

// A question whose answer is over the limit is asked in parts, and the parts
// are put together.
func TestALargeQuestionIsAskedInParts(t *testing.T) {
	s := mustStore(t, mustFS(t), Options{})
	var keys []string
	for r := range 2 {
		b := Bundle{Format: FormatVersion, Repo: fmt.Sprint("x/", r), SHA: "c1", Ref: "main",
			Dependencies: []Dependency{{Ecosystem: "go", Name: "a"}, {Ecosystem: "go", Name: "b"}, {Ecosystem: "go", Name: "c"}}}
		for k := range 6 {
			key := fmt.Sprint("go:lib#K", k)
			if r == 0 {
				keys = append(keys, key)
			}
			for i := range 20 {
				b.Refs = append(b.Refs, Site{Key: key, File: fmt.Sprint(i, ".go"), Line: k, Dep: 1 + k%3})
				b.Defs = append(b.Defs, Def{Key: key, Name: fmt.Sprint("K", k), File: fmt.Sprint(i, ".go")})
			}
		}
		mustPut(t, s, b)
	}
	asked := 0
	h := s.Handler("")
	small := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked++
		data, _ := io.ReadAll(r.Body)
		if strings.Count(string(data), "go:lib#K") > 2 { // the limit of this one
			reply(w, http.StatusRequestEntityTooLarge, map[string]string{"error": "too large"})
			return
		}
		r.Body = io.NopCloser(bytes.NewReader(data))
		h.ServeHTTP(w, r)
	}))
	defer small.Close()
	whole := httptest.NewServer(h)
	defer whole.Close()
	ctx := context.Background()
	want, err := AskConsumers(ctx, whole.URL, ConsumersRequest{Keys: keys})
	if err != nil {
		t.Fatal(err)
	}
	got, err := AskConsumers(ctx, small.URL, ConsumersRequest{Keys: keys})
	if err != nil {
		t.Fatal(err)
	}
	flat := func(r ConsumersResponse) string { // each site with the dependency it goes to
		var out []string
		for _, rs := range r.Repos {
			for _, st := range rs.Sites {
				out = append(out, fmt.Sprint(rs.Repo, st.Key, st.File, st.Line, rs.Dependencies[st.Dep-1].Name))
			}
		}
		sort.Strings(out)
		return fmt.Sprint(len(r.Repos), r.Searched, out)
	}
	if flat(got) != flat(want) || asked < 5 {
		t.Errorf("in %d questions: %.300s\nwant %.300s", asked, flat(got), flat(want))
	}
	defs, many, err := AskDefineMany(ctx, small.URL, keys)
	if err != nil || !many || len(defs) != 6 || len(defs[keys[5]].Repos) != 2 {
		t.Errorf("declarations: %d keys, %v", len(defs), err)
	}
}

// The hosts of an uploaded gateway rule are cleaned and counted like the rest.
func TestHostsOfAnUploadedRule(t *testing.T) {
	s := mustStore(t, mustFS(t), Options{})
	rule := func(key string, hosts ...string) Def {
		return Def{Key: key, Kind: "http-forward", Name: "r", File: "a.yml", Line: 1, Forward: &Forward{From: "/", To: "/", Rest: true, Target: "x", Hosts: hosts, Some: true}}
	}
	mustPut(t, s, Bundle{Format: FormatVersion, Repo: "x/app", SHA: "c1", Ref: "main", Defs: []Def{
		rule("httpgw:/a", "a.example.com\x1b[31m\n", strings.Repeat("h", 5000)), rule("httpgw:/b", strings.Split(strings.Repeat("h ", 60), " ")...)}})
	for key, want := range map[string]int{"httpgw:/a": 2, "httpgw:/b": 0} {
		_, out := ask(s.Handler(""), "", "/link/define", `{"key":"`+key+`"}`)
		var got DefineAnswer
		if err := json.Unmarshal([]byte(out), &got); err != nil || len(got.Repos) != 1 {
			t.Fatalf("%v %s", err, out)
		}
		f := got.Repos[0].Defs[0].Forward
		if len(f.Hosts) != want || !f.Some {
			t.Errorf("%s: %d hosts, want %d", key, len(f.Hosts), want)
		}
		for _, h := range f.Hosts {
			if len(h) > 300 || strings.ContainsAny(h, "\x1b\n") {
				t.Errorf("%s: %.80q", key, h)
			}
		}
	}
}

// A server that cuts long lists without a word is named to who uploads.
func TestPushToAnOlderServer(t *testing.T) {
	b := someBundle("example.org/app", 1)
	b.Refs[0].Reached = make([]string, 40)
	for i := range b.Refs[0].Reached {
		b.Refs[0].Reached[i] = fmt.Sprint("http:GET /", i)
	}
	h := mustStore(t, mustFS(t), Options{}).Handler("")
	for _, old := range []bool{false, true} {
		hs := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if !old {
				h.ServeHTTP(w, r)
				return
			}
			_, _ = io.Copy(io.Discard, r.Body)
			_, _ = io.WriteString(w, `{"stored":"x"}`)
		}))
		var notes []string
		_, _, err := PushMap(context.Background(), hs.URL, b, func(n string) { notes = append(notes, n) })
		hs.Close()
		if err != nil || old != (len(notes) == 1 && strings.Contains(notes[0], "older than v2.28")) || !old && len(notes) > 0 {
			t.Errorf("old %v: %v %q", old, err, notes)
		}
	}
}

func TestWhatTheServerCutsIsCounted(t *testing.T) {
	b := someBundle("example.org/app", 1)
	d := Def{Key: "http:GET /x", Name: "GET /x", File: "a.go", Line: 1, Request: "T0", MoreTypes: 1}
	for i := range MaxDefTypes + 3 {
		d.Types = append(d.Types, DefType{Name: fmt.Sprint("T", i), Fields: make([]string, MaxTypeFields+i), More: 2})
	}
	b.Defs = []Def{d}
	if err := b.validate(); err != nil {
		t.Fatal(err)
	}
	if d := b.Defs[0]; len(d.Types) != MaxDefTypes || d.MoreTypes != 4 || len(d.Types[1].Fields) != MaxTypeFields || d.Types[0].More != 2 || d.Types[1].More != 3 {
		t.Errorf("%d types, %d more; the second has %d fields, %d more", len(d.Types), d.MoreTypes, len(d.Types[1].Fields), d.Types[1].More)
	}
}

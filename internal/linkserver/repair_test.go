package linkserver

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestRepairLegacyAndDamagedIndexes(t *testing.T) {
	for _, mode := range []string{"missing", "header", "range", "wrong repo", "legacy", "unrecorded"} {
		t.Run(mode, func(t *testing.T) {
			ctx := t.Context()
			fs := mustFS(t)
			b := generation(1)
			sha := b.SHA
			if mode == "legacy" || mode == "unrecorded" {
				data, _ := plainJSON(b)
				r := refsFile{Repo: b.Repo, Refs: map[string]string{"main": sha}, Latest: sha}
				if mode == "legacy" {
					r.Digests = map[string]string{sha: etagOf(data)}
				}
				raw, _ := json.Marshal(r)
				if err := fs.Put(ctx, bundleKey("app", sha), data); err != nil {
					t.Fatal(err)
				}
				if err := fs.Put(ctx, refsKey("app"), raw); err != nil {
					t.Fatal(err)
				}
			} else {
				mustPut(t, mustStore(t, fs, Options{}), b)
			}
			s := mustStore(t, fs, Options{})
			before := s.refsOf("app")
			key := before.bundle("app", sha)
			raw, _, err := fs.Get(ctx, key, "")
			if err != nil {
				t.Fatal(err)
			}
			ix := parseBundle(raw)
			want, tab := buildKeys(ix)
			digest := before.Digests[sha]
			if digest == "" {
				digest = etagOf(raw)
			}
			kk := keysKey("app", sha, digest)
			switch mode {
			case "missing":
				err = fs.Delete(ctx, kk)
			case "header":
				err = fs.Put(ctx, kk, []byte("broken"))
			case "wrong repo":
				wrong, _ := plainJSON(oneUse("other", sha, "main"))
				obj, _ := buildKeys(parseBundle(wrong))
				err = fs.Put(ctx, kk, obj)
			case "range":
				bad := bytes.Clone(want)
				off, _, ok := tab.find(keyHash(kindRef, libF))
				if !ok {
					t.Fatal("missing fixture key")
				}
				bad[off] = '!'
				err = fs.Put(ctx, kk, bad)
			}
			if err != nil {
				t.Fatal(err)
			}
			wantLine(t, s, "", 1)
			if got, _, _ := fs.Get(ctx, kk, ""); bytes.Equal(got, want) {
				t.Fatal("query wrote storage")
			}
			s.Warm(ctx)
			if got, _, err := fs.Get(ctx, kk, ""); err != nil || !bytes.Equal(got, want) {
				t.Fatalf("index not repaired: %v", err)
			}
			if got, _, err := fs.Get(ctx, key, ""); err != nil || !bytes.Equal(got, raw) {
				t.Fatal("repair changed the bundle")
			}
			after := s.refsOf("app")
			if after.bundle("app", sha) != key || after.Latest != sha || after.Refs["main"] != sha ||
				after.Generation != before.Generation || len(after.Uploads)+len(after.Reclaim) != 0 {
				t.Fatalf("unexpected refs: %+v", after)
			}
			fresh := mustStore(t, fs, Options{})
			fresh.Warm(ctx)
			for _, reader := range []*Store{s, fresh} {
				wantLine(t, reader, "", 1)
				if stats := reader.Stats(); stats.CachedBundles != 0 || stats.Indexed != 1 {
					t.Fatalf("still falling back to whole bundles: %+v", stats)
				}
			}
			sound(t, fresh)
		})
	}
}

type repairBlob struct {
	Blob
	writes atomic.Int32
	onPut  func(context.Context) error
}

func (b *repairBlob) Put(ctx context.Context, key string, data []byte) error {
	if strings.HasSuffix(key, ".keys") {
		b.writes.Add(1)
		if b.onPut != nil {
			if err := b.onPut(ctx); err != nil {
				return err
			}
		}
	}
	return b.Blob.Put(ctx, key, data)
}

func missingIndex(t *testing.T, fs Blob) string {
	t.Helper()
	s := mustStore(t, fs, Options{})
	mustPut(t, s, generation(1))
	kk := keysKey("app", "v1.2", s.refsOf("app").Digests["v1.2"])
	if err := fs.Delete(t.Context(), kk); err != nil {
		t.Fatal(err)
	}
	return kk
}

func TestRepairReservation(t *testing.T) {
	ctx := t.Context()
	fs := mustFS(t)
	key := missingIndex(t, fs)
	blob := &repairBlob{Blob: fs}
	a := mustStore(t, blob, Options{})
	b := mustStore(t, blob, Options{})
	other := mustStore(t, fs, Options{})
	started, release := make(chan struct{}), make(chan struct{})
	blob.onPut = func(ctx context.Context) error {
		close(started)
		select {
		case <-release:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	done := make(chan struct{})
	go func() { a.Warm(ctx); close(done) }()
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("repair did not start")
	}
	wantLine(t, a, "", 1)
	b.Warm(ctx)
	if blob.writes.Load() != 1 {
		t.Fatal("duplicate repair")
	}
	if _, err := other.Prune(ctx, "app", 1); err != nil {
		t.Fatal(err)
	}
	if err := other.DeleteCommit(ctx, "app", "v1.2"); !errors.Is(err, errBusy) {
		t.Fatalf("commit deletion crossed a repair: %v", err)
	}
	rm := other.newRemover("app")
	if done, err := rm.tryRepo(ctx, "app"); done || err != nil {
		t.Fatalf("repo deletion crossed a repair: %v %v", done, err)
	}
	backup := mustFS(t)
	if _, err := Copy(ctx, fs, backup); err != nil {
		t.Fatal(err)
	}
	wantLine(t, mustStore(t, backup, Options{}), "", 1)
	mustPut(t, other, generation(2))
	close(release)
	<-done
	b.Warm(ctx)
	if _, _, err := fs.Get(ctx, key, ""); !errors.Is(err, ErrNotFound) {
		t.Fatal("resurrected a retired digest")
	}
	if keys, _ := fs.List(ctx, "app/"); len(keys) != 3 {
		t.Fatal(keys)
	}
	wantLine(t, mustStore(t, fs, Options{}), "", 2)
	if _, err := other.DeleteRepo(ctx, "app"); err != nil {
		t.Fatal(err)
	}
}

func TestRepairRetryAndCoalescing(t *testing.T) {
	ctx := t.Context()
	fs := mustFS(t)
	kk := missingIndex(t, fs)
	blob := &repairBlob{Blob: fs}
	a, b := mustStore(t, blob, Options{}), mustStore(t, blob, Options{})
	wantLine(t, b, "", 1)
	blob.onPut = func(context.Context) error { return errInjectedWrite }
	a.Warm(ctx)
	if len(a.refsOf("app").Uploads) != 0 {
		t.Fatal("failed repair kept lease")
	}
	wantLine(t, a, "", 1)
	blob.onPut = nil
	expireRepairDelay(t, a, 30*time.Second)
	a.Warm(ctx)
	b.Warm(ctx)
	if blob.writes.Load() != 2 {
		t.Fatalf("got %d writes including failed attempt", blob.writes.Load())
	}
	if _, _, err := fs.Get(ctx, kk, ""); err != nil {
		t.Fatal(err)
	}
	for _, s := range []*Store{a, b} {
		if s.entry("app").sum.Load().tab == nil {
			t.Fatal("replica did not adopt repaired index")
		}
	}
}

func TestRepairWorkerLimit(t *testing.T) {
	ctx := t.Context()
	fs := mustFS(t)
	writer := mustStore(t, fs, Options{})
	for i := 0; i < 12; i++ {
		repo := fmt.Sprintf("r%d", i)
		mustPut(t, writer, oneUse(repo, "c1", "main"))
		if err := fs.Delete(ctx, keysKey(repo, "c1", writer.refsOf(repo).Digests["c1"])); err != nil {
			t.Fatal(err)
		}
	}
	blob := &repairBlob{Blob: fs}
	var live, peak atomic.Int32
	blob.onPut = func(context.Context) error {
		n := live.Add(1)
		defer live.Add(-1)
		for p := peak.Load(); p < n && !peak.CompareAndSwap(p, n); p = peak.Load() {
		}
		time.Sleep(time.Millisecond)
		return nil
	}
	reader := mustStore(t, blob, Options{})
	reader.Warm(ctx)
	if blob.writes.Load() != 12 || peak.Load() > repairWorkers {
		t.Fatalf("writes %d peak %d", blob.writes.Load(), peak.Load())
	}
}

func TestRepairBackgroundBranchAndCancellation(t *testing.T) {
	fs := mustFS(t)
	writer := mustStore(t, fs, Options{})
	mustPut(t, writer, generation(1))
	b := generation(2)
	b.SHA, b.Ref = "next", "topic"
	mustPut(t, writer, b)
	ctx := t.Context()
	key := keysKey("app", b.SHA, writer.refsOf("app").Digests[b.SHA])
	if err := fs.Delete(ctx, key); err != nil {
		t.Fatal(err)
	}
	started := make(chan struct{})
	blob := &repairBlob{Blob: fs, onPut: func(ctx context.Context) error {
		close(started)
		<-ctx.Done()
		return ctx.Err()
	}}
	s := mustStore(t, blob, Options{})
	s.Warm(ctx)
	if blob.writes.Load() != 0 {
		t.Fatal("startup repaired an unqueried secondary branch")
	}
	run, cancel := context.WithCancel(ctx)
	defer cancel()
	done := make(chan struct{})
	go func() { s.Run(run, 10*time.Millisecond, nil); close(done) }()
	wantLine(t, s, "topic", 2)
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("background repair did not start")
	}
	wantLine(t, s, "topic", 2)
	cancel()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("worker outlived cancellation")
	}
	if len(s.refsOf("app").Uploads) != 0 {
		t.Fatal("cancelled repair kept a reservation")
	}
	blob.onPut = nil
	s.Warm(ctx)
	if _, _, err := fs.Get(ctx, key, ""); err != nil {
		t.Fatal(err)
	}
	wantLine(t, s, "", 1)
	wantLine(t, s, "topic", 2)
}

func TestRepairRechecksSource(t *testing.T) {
	for _, action := range []string{"replace", "delete", "corrupt"} {
		t.Run(action, func(t *testing.T) {
			ctx := t.Context()
			fs := mustFS(t)
			key := missingIndex(t, fs)
			s := mustStore(t, fs, Options{})
			wantLine(t, s, "", 1) // the reader has cached a good bundle
			other := mustStore(t, fs, Options{})
			switch action {
			case "replace":
				mustPut(t, other, generation(2))
			case "delete":
				if _, err := other.DeleteRepo(ctx, "app"); err != nil {
					t.Fatal(err)
				}
			case "corrupt":
				old := other.refsOf("app").bundle("app", "v1.2")
				data, _ := plainJSON(generation(3))
				if err := fs.Put(ctx, old, data); err != nil {
					t.Fatal(err)
				}
			}
			s.Warm(ctx)
			if _, _, err := fs.Get(ctx, key, ""); !errors.Is(err, ErrNotFound) {
				t.Fatalf("repaired an obsolete or corrupt bundle: %v", err)
			}
			if action == "replace" {
				wantLine(t, s, "", 2)
			}
			if files, _ := fs.List(ctx, "app/"); action == "delete" && len(files) != 0 {
				t.Fatalf("recreated deleted repository: %v", files)
			}
		})
	}
}

func TestRepairLegacyLostReply(t *testing.T) {
	ctx := t.Context()
	fs := mustFS(t)
	data, _ := plainJSON(generation(1))
	raw, _ := json.Marshal(refsFile{Repo: "app", Latest: "v1.2", Refs: map[string]string{"main": "v1.2"}})
	for key, value := range map[string][]byte{refsKey("app"): raw, bundleKey("app", "v1.2"): data} {
		if err := fs.Put(ctx, key, value); err != nil {
			t.Fatal(err)
		}
	}
	blob := &repairBlob{Blob: fs, onPut: func(ctx context.Context) error {
		obj, _ := buildKeys(parseBundle(data))
		if err := fs.Put(ctx, keysKey("app", "v1.2", etagOf(data)), obj); err != nil {
			return err
		}
		return errInjectedWrite
	}}
	s := mustStore(t, blob, Options{})
	s.Warm(ctx)
	if files, _ := fs.List(ctx, "app/"); len(files) != 2 {
		t.Fatalf("lost reply left an unreferenced index: %v", files)
	}
	blob.onPut = nil
	expireRepairDelay(t, s, 30*time.Second)
	s.Warm(ctx)
	if s.refsOf("app").Digests["v1.2"] != etagOf(data) {
		t.Fatal("legacy retry did not publish the digest")
	}
	wantLine(t, s, "", 1)
}

// Exercise the actual scheduler without waiting for wall-clock deadlines.
func expireRepairDelay(t *testing.T, s *Store, want time.Duration) {
	t.Helper()
	count := 0
	s.repairs.Range(func(k, value any) bool {
		job := value.(repairJob)
		if job.delay != want || !job.next.After(time.Now()) {
			t.Fatalf("expected a pending retry after %s, got %+v", want, job)
		}
		job.next = time.Time{}
		s.repairs.Store(k, job)
		count++
		return true
	})
	if count != 1 {
		t.Fatalf("expected one deferred repair, got %d", count)
	}
}

func TestRepairBackoff(t *testing.T) {
	ctx := t.Context()
	fs := mustFS(t)
	key := missingIndex(t, fs)
	blob := &repairBlob{Blob: fs, onPut: func(context.Context) error { return errInjectedWrite }}
	s := mustStore(t, blob, Options{})
	var log bytes.Buffer
	s.Log = slog.New(slog.NewTextHandler(&log, nil))
	for i := range 10 {
		s.Warm(ctx)
		// Another range failure must not move the deadline forward or
		// restart the backoff, even for a job first queued by warmup.
		s.requestRepair(key, "v1.2")
		for range 20 {
			s.Warm(ctx)
		}
		if int(blob.writes.Load()) != i+1 || strings.Count(log.String(), "could not repair") != 1 {
			t.Fatalf("attempt %d: writes %d, log %s", i, blob.writes.Load(), &log)
		}
		expireRepairDelay(t, s, min(time.Hour, (30*time.Second)<<i))
	}
	blob.onPut = nil
	s.Warm(ctx)
	if s.entry("app").sum.Load().tab == nil {
		t.Fatal("retry did not repair the index")
	}
	if err := fs.Delete(ctx, key); err != nil {
		t.Fatal(err)
	}
	blob.onPut = func(context.Context) error { return errInjectedWrite }
	s.requestRepair(key, "v1.2")
	s.Warm(ctx)
	expireRepairDelay(t, s, 30*time.Second)
	if strings.Count(log.String(), "could not repair") != 2 {
		t.Fatal("a later failure should be logged again")
	}
}

type transientIndexRead struct {
	Blob
	err     error
	bundles atomic.Int32
	writes  atomic.Int32
}

func (b *transientIndexRead) GetRange(ctx context.Context, k string, off, n int64) ([]byte, error) {
	if strings.HasSuffix(k, ".keys") && b.err != nil {
		return nil, b.err
	}
	if strings.HasSuffix(k, ".json") {
		b.bundles.Add(1)
	}
	return b.Blob.GetRange(ctx, k, off, n)
}

func (b *transientIndexRead) PutIf(ctx context.Context, k string, data []byte, tag string) (string, error) {
	b.writes.Add(1)
	return b.Blob.PutIf(ctx, k, data, tag)
}

func TestRepairIgnoresTransientReads(t *testing.T) {
	for _, failure := range []error{context.Canceled, context.DeadlineExceeded, errors.New("temporary storage outage")} {
		t.Run(failure.Error(), func(t *testing.T) {
			ctx := t.Context()
			fs := mustFS(t)
			writer := mustStore(t, fs, Options{})
			b := generation(1)
			b.Defs = []Def{{Key: libF, Name: "F", Kind: "function"}}
			mustPut(t, writer, b)
			b.SHA, b.Ref = "other", "topic"
			mustPut(t, writer, b)
			blob := &transientIndexRead{Blob: fs, err: failure}
			s := mustStore(t, blob, Options{CacheBytes: 1})
			wantLine(t, s, "", 1)
			wantLine(t, s, "topic", 1)
			check := func() {
				t.Helper()
				s.repairs.Range(func(k, _ any) bool {
					t.Fatalf("queued healthy index %v", k)
					return false
				})
				blob.err = nil
				blob.bundles.Store(0)
				s.Warm(ctx)
				if blob.bundles.Load() != 0 || blob.writes.Load() != 0 {
					t.Fatalf("after recovery: %d bundle reads and %d writes", blob.bundles.Load(), blob.writes.Load())
				}
			}
			check()
			sm := s.entry("app").sum.Load()
			if sm.tab == nil {
				t.Fatal("did not recover the header after a temporary failure")
			}
			blob.err = failure
			_, sites := s.keyedSites(ctx, sm, []string{libF})
			_, head := s.keyedHead(ctx, sm)
			_, defs := s.keyedDefs(ctx, sm, libF, "")
			if sites || head || defs {
				t.Fatal("expected all three range reads to fail")
			}
			check()
			wantLine(t, s, "", 1)
		})
	}
}

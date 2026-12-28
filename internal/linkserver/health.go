package linkserver

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// errStorage is a query the store could not read everything for. An answer
// without the repositories it could not read would look complete.
var errStorage = errors.New("the server could not read its storage, so the answer would be incomplete; try again")

// reading collects what one request could not read, and holds its place in
// the queue of large answers.
type reading struct {
	first atomic.Pointer[error]

	mu      sync.Mutex
	missing map[string]bool // object keys the catalog names and the store has not
	leave   []func()
}

type readingKey struct{}

// startReading is for the span of one request. done gives back the room its
// answer took.
func startReading(ctx context.Context) (_ context.Context, r *reading, done func()) {
	r = &reading{}
	return context.WithValue(ctx, readingKey{}, r), r, r.release
}

func readingOf(ctx context.Context) *reading {
	r, _ := ctx.Value(readingKey{}).(*reading)
	return r
}

func (r *reading) release() {
	r.mu.Lock()
	leave := r.leave
	r.leave = nil
	r.mu.Unlock()
	for _, f := range leave {
		f()
	}
}

// noteReadError records that an object could not be read. One that is not
// there, or is not a bundle, is looked into (settled): it may have been
// deleted since the catalog was read, which is not a failure.
func noteReadError(ctx context.Context, key string, err error) {
	r := readingOf(ctx)
	if r == nil {
		return
	}
	if !errors.Is(err, ErrNotFound) && !errors.Is(err, errNotABundle) {
		r.fail(err)
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.missing == nil {
		r.missing = map[string]bool{}
	}
	r.missing[key] = true
}

func (r *reading) fail(err error) { r.first.CompareAndSwap(nil, &err) }

func (r *reading) takeMissing() map[string]bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	m := r.missing
	r.missing = nil
	return m
}

// settled runs a query until everything it looked for was there, or is known
// to be damaged: named by the refs as they are now, and not in the store. It
// returns how many repositories are. The answer without them used to pass
// for a complete one, and so did every answer while the storage was away.
func (s *Store) settled(ctx context.Context, query func(context.Context)) (damaged int) {
	r := readingOf(ctx)
	if r == nil {
		ctx, r, _ = startReading(ctx)
		defer r.release()
	}
	// Refs that were never readable say nothing of whose they are.
	unknown := 0
	s.badRefs.Range(func(any, any) bool { unknown++; return true })
	for try := 0; ; try++ {
		query(ctx)
		missing := r.takeMissing()
		if len(missing) == 0 || r.first.Load() != nil {
			return unknown
		}
		if err := s.present(ctx); err != nil {
			r.fail(err)
			return 0
		}
		places := map[string]bool{}
		for key := range missing {
			sl, _, _ := strings.Cut(key, "/")
			places[sl] = true
		}
		slugs := make([]string, 0, len(places))
		for sl := range places {
			slugs = append(slugs, sl)
		}
		if err := s.reread(ctx, slugs); err != nil {
			r.fail(err)
			return 0
		}
		changed := false
		for key := range missing {
			sl, _, _ := strings.Cut(key, "/")
			if e := s.entry(sl); e == nil || !liveKeys(sl, e.refs)[key] {
				changed = true
			} else {
				s.noteDamaged(key)
			}
		}
		if !changed || try == 2 {
			return len(places) + unknown
		}
		r.release()
	}
}

// noteDamaged logs an object that is missing or unreadable, once.
func (s *Store) noteDamaged(key string) {
	if _, before := s.damaged.LoadOrStore(key, true); !before && s.Log != nil {
		s.Log.Error("a stored object is missing or unreadable; upload the repository again, or delete it", "object", key)
	}
}

// couldNotRead answers the request when something could not be read.
func (srv *Server) couldNotRead(w http.ResponseWriter, c *call, r *reading) bool {
	err := r.first.Load()
	if err == nil {
		return false
	}
	switch {
	case errors.Is(*err, errAnswerTooLarge):
		c.note = "answer too large"
		reply(w, http.StatusRequestEntityTooLarge, map[string]string{"error": (*err).Error()})
		return true
	case errors.Is(*err, errAnswersBusy), errors.Is(*err, context.Canceled):
		c.note = "busy"
		w.Header().Set("Retry-After", "5")
		reply(w, http.StatusServiceUnavailable, map[string]string{"error": (*err).Error()})
		return true
	}
	srv.opt.Log.Error("storage read failed", "err", *err)
	c.note = "storage read failed"
	w.Header().Set("Retry-After", "5")
	reply(w, http.StatusServiceUnavailable, map[string]string{"error": errStorage.Error()})
	return true
}

const (
	watchEvery   = 10 * time.Second
	watchTimeout = 10 * time.Second
	// watchFailures in a row make the storage "failing"; one success ends it.
	watchFailures = 3
)

// pinger is a Blob with a test of its own.
type pinger interface {
	Ping(ctx context.Context) error
}

// errOtherDir is a store's directory that is not the one that was opened:
// below a volume that is no longer mounted is an empty directory.
var errOtherDir = errors.New("it is not the directory the server started with: is its volume mounted? If it was replaced on purpose, restart the server")

// Ping reports whether the store's directory is there, and is the one that
// was opened.
func (b *FSBlob) Ping(context.Context) error {
	st, err := os.Stat(b.dir)
	if err != nil {
		return err
	}
	if !st.IsDir() {
		return fmt.Errorf("%s is not a directory", b.dir)
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if !os.SameFile(b.opened, st) {
		return fmt.Errorf("%s: %w", b.dir, errOtherDir)
	}
	return nil
}

// adopt takes the directory as it is now for the store's.
func (b *FSBlob) adopt() {
	if st, err := statDir(b.dir); err == nil {
		b.mu.Lock()
		b.opened = st
		b.mu.Unlock()
	}
}

// statDir is os.Stat, with what os.SameFile compares read at once: on
// Windows that is otherwise left to the first comparison, by name.
func statDir(dir string) (os.FileInfo, error) {
	st, err := os.Stat(dir)
	if err == nil {
		os.SameFile(st, st)
	}
	return st, err
}

// present is an error when the storage itself is away, so that an object it
// does not have says nothing.
func (s *Store) present(ctx context.Context) error {
	if err := s.ping(ctx); err != nil {
		return fmt.Errorf("the storage is not there: %w", err)
	}
	return nil
}

func (s *Store) ping(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, watchTimeout)
	defer cancel()
	p, ok := s.blob.(pinger)
	if !ok {
		// Nothing is stored there. A read of an object that is not there would
		// not do: some servers say the same when the whole bucket is gone.
		_, err := s.blob.List(ctx, probePrefix)
		return err
	}
	err := p.Ping(ctx)
	if dir, ok := s.blob.(*FSBlob); ok && errors.Is(err, errOtherDir) && s.knows(ctx) {
		dir.adopt() // mounted again, or restored: what the catalog names is there
		return nil
	}
	return err
}

// knows reports whether the storage has the refs of one of the repositories
// in the catalog.
func (s *Store) knows(ctx context.Context) bool {
	list, _ := s.entries()
	for i, e := range list {
		if i == 50 {
			break
		}
		if _, err := s.blob.GetRange(ctx, refsKey(e.slug), 0, 1); err == nil {
			return true
		}
	}
	return false
}

// Watch tests the storage every ten seconds until ctx ends, for /health and
// /metrics.
func (s *Store) Watch(ctx context.Context, log *slog.Logger) { s.watch(ctx, log, watchEvery) }

func (s *Store) watch(ctx context.Context, log *slog.Logger, every time.Duration) {
	t := time.NewTicker(every)
	defer t.Stop()
	failures := 0
	for {
		err := s.ping(ctx)
		if ctx.Err() != nil {
			return
		}
		if err == nil {
			if s.storageDown.Swap(false) {
				log.Info("storage answers again")
			}
			failures = 0
		} else if failures++; failures == watchFailures {
			s.storageDown.Store(true)
			log.Error("storage does not answer; not ready", "err", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// health answers 200 while the process runs, so that a storage outage does
// not get it restarted. With ?ready=1 it answers 503 while the storage does
// not answer, for a readiness probe or a load balancer.
func (srv *Server) health(w http.ResponseWriter, r *http.Request) {
	code, status, storage := http.StatusOK, "ok", "ok"
	if srv.store.storageDown.Load() {
		status, storage = "degraded", "failing"
		if r.URL.Query().Get("ready") != "" {
			code = http.StatusServiceUnavailable
		}
	}
	reply(w, code, map[string]any{"status": status, "storage": storage, "service": "prism-link", "formats": AcceptedFormats()})
}

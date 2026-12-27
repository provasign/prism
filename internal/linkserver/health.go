package linkserver

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"sync/atomic"
	"time"
)

// errStorage is a query the store could not read everything for. An answer
// without the repositories it could not read would look complete.
var errStorage = errors.New("the server could not read its storage, so the answer would be incomplete; try again")

// readErrors collects what one request could not read.
type readErrors struct{ first atomic.Pointer[error] }

type readErrorsKey struct{}

func collectReadErrors(ctx context.Context) (context.Context, *readErrors) {
	e := &readErrors{}
	return context.WithValue(ctx, readErrorsKey{}, e), e
}

// noteReadError records that an object could not be read. One that is gone
// was deleted, which is not a failure.
func noteReadError(ctx context.Context, err error) {
	if e, ok := ctx.Value(readErrorsKey{}).(*readErrors); ok && !errors.Is(err, ErrNotFound) {
		e.first.CompareAndSwap(nil, &err)
	}
}

// failed answers 503 when something could not be read.
func (srv *Server) failed(w http.ResponseWriter, c *call, e *readErrors) bool {
	err := e.first.Load()
	if err == nil {
		return false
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

// pinger is a Blob with a cheaper or truer test than reading an object that
// does not exist.
type pinger interface {
	Ping(ctx context.Context) error
}

// Ping reports whether the store's directory is there.
func (b *FSBlob) Ping(context.Context) error {
	st, err := os.Stat(b.dir)
	if err == nil && !st.IsDir() {
		err = fmt.Errorf("%s is not a directory", b.dir)
	}
	return err
}

func (s *Store) ping(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, watchTimeout)
	defer cancel()
	if p, ok := s.blob.(pinger); ok {
		return p.Ping(ctx)
	}
	if _, err := s.blob.GetRange(ctx, logPrefix+"ping", 0, 1); err != nil && !errors.Is(err, ErrNotFound) {
		return err
	}
	return nil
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

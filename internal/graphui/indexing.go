package graphui

import (
	"context"
	"errors"
	"net/http"
	"sync"

	"github.com/provasign/prism/v2/internal/grove"
	"github.com/provasign/prism/v2/internal/lru"
)

// The page is served before the index is ready: a first index can take
// minutes, and a person who started `prism graph` (or opened another
// repository from the page) sees what it is doing instead of nothing.
// Until Load succeeds the server answers the page and
// /api/index-progress; everything else is 503.

// IndexProgressFunc says where the index run is.
type IndexProgressFunc func() grove.IndexProgress

// indexing is the state behind /api/index-progress.
type indexing struct {
	progress IndexProgressFunc
	pending  bool // made by NewPendingServer: no graph until Load

	mu       sync.Mutex
	failed   string        // why there is no graph to show
	polled   bool          // a page has asked for the progress
	seenFail chan struct{} // closed when a page has been told failed
}

// NewPendingServer returns a server with no graph yet. Call Load when the
// index is ready, or Fail when there is nothing to show.
func NewPendingServer(root, version string, snapshot Snapshot, reindex func(context.Context) error, impact ImpactFunc) *Server {
	s := &Server{root: root, version: version, snapshot: snapshot, reindex: reindex, impact: impact,
		impactCache: lru.New[string, map[string]any](impactCacheLimit)}
	s.idx.pending, s.idx.seenFail = true, make(chan struct{})
	return s
}

// SetIndexProgress lets the page show where an index run is.
func (s *Server) SetIndexProgress(f IndexProgressFunc) { s.idx.progress = f }

// ErrNoSymbols: the index holds no code symbols, so there is no graph.
var ErrNoSymbols = errors.New("the index holds no code symbols")

// Load reads the graph from the index and starts serving it. An index
// with no code symbols is ErrNoSymbols and nothing is served: a page is
// not shown an empty graph as if it were the repository.
func (s *Server) Load(ctx context.Context) error {
	syms, edges, err := s.snapshot(ctx)
	if err != nil {
		return err
	}
	m := BuildModel(s.root, syms, edges)
	if m.Meta().Symbols == 0 {
		return ErrNoSymbols
	}
	s.serve(m)
	return nil
}

// Fail records why there is no graph to show; the page says so.
func (s *Server) Fail(why string) {
	s.idx.mu.Lock()
	s.idx.failed = why
	s.idx.mu.Unlock()
}

// FailureShown returns a channel that is closed once a page has been told
// of the failure, and whether any page has asked for the progress at all.
func (s *Server) FailureShown() (<-chan struct{}, bool) {
	s.idx.mu.Lock()
	defer s.idx.mu.Unlock()
	return s.idx.seenFail, s.idx.polled
}

var errNotReady = errors.New("the index is being built: the graph is not ready yet")

// indexProgressView answers GET /api/index-progress: whether the graph is
// ready, and where the index run is when one is going on.
func (s *Server) indexProgressView(w http.ResponseWriter, _ *http.Request) {
	var p grove.IndexProgress
	if s.idx.progress != nil {
		p = s.idx.progress()
	}
	ready := s.Model() != nil
	s.idx.mu.Lock()
	s.idx.polled = true
	failed := s.idx.failed
	if failed != "" && s.idx.seenFail != nil {
		select {
		case <-s.idx.seenFail:
		default:
			close(s.idx.seenFail)
		}
	}
	s.idx.mu.Unlock()
	// A run that failed is not a failure here: the stored graph may still
	// load. Only Fail says there is nothing to show.
	writeJSON(w, http.StatusOK, struct {
		Ready   bool   `json:"ready"`
		Running bool   `json:"running"`
		Step    int    `json:"step"`
		Steps   int    `json:"steps"`
		Text    string `json:"text"`
		Percent int    `json:"percent"`
		Seconds int    `json:"seconds"`
		Failed  string `json:"failed,omitempty"`
	}{ready, p.Running, p.Step, p.Steps, p.Text, p.Percent, p.Seconds, failed})
}

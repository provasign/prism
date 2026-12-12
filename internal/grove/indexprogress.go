package grove

import (
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	groveeng "github.com/provasign/grove/pkg/grove"
)

// IndexProgress is where an index run is: for a person watching a first
// index, which can take minutes on a large repository.
type IndexProgress struct {
	// Running: an index run is in progress.
	Running bool `json:"running"`
	// Step of Steps: the phase's place in a run (1 listing files, 2
	// parsing, 3 storing, 4 compiler passes, 5 building edges, 6 writing
	// edges); 0 for a phase outside that order.
	Step  int `json:"step"`
	Steps int `json:"steps"`
	// Text says what the run is doing: "parsing 120 of 900 files".
	Text string `json:"text"`
	// Percent of the phase done; -1 when the phase gives no count.
	Percent int `json:"percent"`
	// Seconds since the run started.
	Seconds int `json:"seconds"`
	// Failed: why the last run stopped; "" when it finished.
	Failed string `json:"failed,omitempty"`
}

const indexSteps = 6

var indexStep = map[string]int{"walking": 1, "parsing": 2, "persisting": 3, "native": 4, "resolving": 5, "writing-edges": 6}

var (
	reCount  = regexp.MustCompile(`^(\d+)/(\d+) `)
	reNative = regexp.MustCompile(`^([^:]+): (full|incremental) pass over (\d+) file`)
	reEdges  = regexp.MustCompile(`^(\d+) edges`)
)

// indexProgressText turns the engine's phase and progress text into one
// line for a person, with the share of the phase done when it has a count.
func indexProgressText(phase, detail string) (text string, percent int) {
	percent = -1
	count := func(what string) string {
		m := reCount.FindStringSubmatch(detail)
		if m == nil {
			return what
		}
		done, _ := strconv.Atoi(m[1])
		total, _ := strconv.Atoi(m[2])
		if total > 0 {
			percent = done * 100 / total
		}
		return what + " " + m[1] + " of " + m[2]
	}
	switch phase {
	case "walking":
		return "listing files", percent
	case "parsing":
		return count("parsing files:"), percent
	case "persisting":
		return count("storing files:"), percent
	case "native":
		if m := reNative.FindStringSubmatch(detail); m != nil {
			return "compiler pass: " + m[1] + ", " + m[3] + " files", percent
		}
		return "compiler passes", percent
	case "resolving":
		// The phase builds every kind of edge; its count moves while it
		// resolves calls, the longest part.
		return count("building edges: symbols"), percent
	case "writing-edges":
		if m := reEdges.FindStringSubmatch(detail); m != nil {
			return "writing " + m[1] + " edges", percent
		}
		return "writing edges", percent
	case "vacuum":
		return "compacting the index", percent
	}
	return strings.TrimSpace(phase + " " + detail), percent
}

// indexTracker keeps the latest progress of a client's index runs and
// passes each step on.
type indexTracker struct {
	mu      sync.Mutex
	cur     IndexProgress
	started time.Time
	notify  func(IndexProgress)
}

func (t *indexTracker) on(ev groveeng.IndexProgress) {
	t.mu.Lock()
	if !t.cur.Running {
		t.started = time.Now()
	}
	p := IndexProgress{Running: true, Steps: indexSteps, Step: indexStep[ev.Phase], Seconds: int(time.Since(t.started).Seconds())}
	switch {
	case ev.Phase == "complete":
		p.Running, p.Text, p.Percent = false, "", -1
	case strings.HasPrefix(ev.Phase, "failed: "):
		p.Running, p.Percent, p.Failed = false, -1, strings.TrimPrefix(ev.Phase, "failed: ")
	default:
		p.Text, p.Percent = indexProgressText(ev.Phase, ev.Detail)
	}
	t.cur = p
	notify := t.notify
	t.mu.Unlock()
	if notify != nil {
		notify(p)
	}
}

func (t *indexTracker) state() IndexProgress {
	t.mu.Lock()
	defer t.mu.Unlock()
	p := t.cur
	if p.Running {
		p.Seconds = int(time.Since(t.started).Seconds())
	}
	return p
}

// OnIndexProgress sets a function that is told each step of every index
// run this client makes. It is called from the indexing goroutines and
// must not block. Call before EnsureRunning.
func (c *Client) OnIndexProgress(fn func(IndexProgress)) *Client {
	c.progress.mu.Lock()
	c.progress.notify = fn
	c.progress.mu.Unlock()
	return c
}

// IndexProgress is where this client's index run is now; Running is false
// when none is.
func (c *Client) IndexProgress() IndexProgress { return c.progress.state() }

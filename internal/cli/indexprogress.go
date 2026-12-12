package cli

import (
	"fmt"
	"io"
	"os"
	"sync"
	"time"

	"github.com/provasign/prism/v2/internal/grove"
)

// An index run says where it is on stderr. On a terminal one line is
// rewritten in place, from the first second on, so a delta run of a few
// hundred milliseconds stays silent. Elsewhere (a pipe, a log, an agent's
// shell) nothing is printed for the first ten seconds, then one line per
// phase and one every thirty seconds: a long first index does not look
// hung, and a short one adds nothing to the output.
//
// PRISM_NO_PROGRESS=1 turns it off.

const (
	progressQuietTTY  = 1  // seconds before the first line on a terminal
	progressQuietPipe = 10 // seconds before the first line elsewhere
	progressEveryPipe = 30 // seconds between lines of one phase elsewhere
)

type indexProgressPrinter struct {
	w     io.Writer
	tty   bool
	state func() grove.IndexProgress // the run's current state, for the ticker

	mu       sync.Mutex
	live     bool // a line is on the terminal, to be rewritten or cleared
	printed  bool // something was printed for this run
	lastStep int
	lastText string
	lastSec  int
	ticking  bool
	run      int // counts runs: a ticker of an earlier run stops
}

func newIndexProgressPrinter(w io.Writer, tty bool, state func() grove.IndexProgress) *indexProgressPrinter {
	return &indexProgressPrinter{w: w, tty: tty, state: state}
}

// processStderr is the stderr the process started with. Most commands
// replace os.Stderr with a pipe that is rewritten line by line
// (cliSpelledOutput): a line redrawn in place has no newline and would
// wait there, and the pipe is not a terminal. Progress goes to the real
// stream; it holds nothing to rewrite.
var processStderr = os.Stderr

// isTerminal reports whether f is a character device.
func isTerminal(f *os.File) bool {
	st, err := f.Stat()
	return err == nil && st.Mode()&os.ModeCharDevice != 0
}

// attachIndexProgress makes client's index runs report on stderr.
func attachIndexProgress(client *grove.Client) {
	if os.Getenv("PRISM_NO_PROGRESS") != "" {
		return
	}
	p := newIndexProgressPrinter(processStderr, isTerminal(processStderr), client.IndexProgress)
	client.OnIndexProgress(p.on)
}

func progressElapsed(sec int) string {
	if sec < 60 {
		return fmt.Sprintf("%ds", sec)
	}
	return fmt.Sprintf("%dm %02ds", sec/60, sec%60)
}

// indexProgressLine is "indexing [2/6] parsing files: 120 of 900 (13%) · 12s".
func indexProgressLine(ev grove.IndexProgress) string {
	line := "indexing"
	if ev.Step > 0 {
		line += fmt.Sprintf(" [%d/%d]", ev.Step, ev.Steps)
	}
	line += " " + ev.Text
	if ev.Percent >= 0 {
		line += fmt.Sprintf(" (%d%%)", ev.Percent)
	}
	return line + " · " + progressElapsed(ev.Seconds)
}

// on takes one step of a run. It is called from the indexing goroutines.
func (p *indexProgressPrinter) on(ev grove.IndexProgress) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if !ev.Running {
		p.finish(ev)
		return
	}
	if !p.ticking && p.state != nil {
		p.ticking = true
		p.run++
		go p.tick(p.run)
	}
	p.render(ev)
}

// render prints ev if it is due. The caller holds mu.
func (p *indexProgressPrinter) render(ev grove.IndexProgress) {
	if p.tty {
		if ev.Seconds < progressQuietTTY {
			return
		}
		line := "prism: " + indexProgressLine(ev)
		if len(line) > 110 {
			line = line[:110]
		}
		if line == p.lastText {
			return
		}
		fmt.Fprint(p.w, "\r\033[K"+line)
		p.live, p.printed, p.lastText = true, true, line
		return
	}
	if ev.Seconds < progressQuietPipe {
		return
	}
	if p.printed && ev.Step == p.lastStep && ev.Seconds-p.lastSec < progressEveryPipe {
		return
	}
	fmt.Fprintln(p.w, "prism: "+indexProgressLine(ev))
	p.printed, p.lastStep, p.lastSec = true, ev.Step, ev.Seconds
}

// finish ends a run's reporting: the terminal line is cleared, and a run
// that printed anything says how long it took.
func (p *indexProgressPrinter) finish(ev grove.IndexProgress) {
	if p.live {
		fmt.Fprint(p.w, "\r\033[K")
	}
	if p.printed && ev.Failed == "" {
		fmt.Fprintln(p.w, "prism: index ready in "+progressElapsed(ev.Seconds))
	}
	p.live, p.printed, p.lastStep, p.lastText, p.lastSec, p.ticking = false, false, 0, "", 0, false
}

// tick redraws once a second while the run goes on: a compiler pass can
// take minutes without a new step, and the elapsed time shows it is alive.
func (p *indexProgressPrinter) tick(run int) {
	t := time.NewTicker(time.Second)
	defer t.Stop()
	for range t.C {
		ev := p.state()
		p.mu.Lock()
		if !p.ticking || p.run != run || !ev.Running {
			p.mu.Unlock()
			return
		}
		p.render(ev)
		p.mu.Unlock()
	}
}

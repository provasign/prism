// Package budget provides a sampled memory stop for a single CLI command.
// It is deliberately opt-in. A process-wide GC target is not a library quota.
package budget

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"runtime/debug"
	"runtime/metrics"
	"sync"
	"syscall"
	"time"
)

const MiB = 1 << 20

var ErrLimit = errors.New("memory budget exceeded")

type key struct{}
type Guard struct {
	llvm                                                 bool
	llvmPeak                                             uint64
	node                                                 bool
	nodePeak                                             uint64
	mu                                                   sync.Mutex
	cancel                                               context.CancelCauseFunc
	stop, done                                           chan struct{}
	previous                                             int64
	limit, target, java, peak, goPeak, rssPeak, javaPeak uint64
	phase, peakPhase                                     string
	child                                                int
	sealed                                               bool
	failure                                              error
}

func From(ctx context.Context) *Guard {
	g, _ := ctx.Value(key{}).(*Guard)
	return g
}

// Start is used only at the CLI boundary. The callback terminates a CLI
// stuck in a non-interruptible parser or graph pass after cancellation.
func Start(parent context.Context, mib int64, java bool, abort func(error)) (context.Context, *Guard, error) {
	if mib <= 0 || mib > (1<<40) {
		return parent, nil, errors.New("memory-mib must be a positive integer up to 2^40")
	}
	g := &Guard{limit: uint64(mib) * MiB, phase: "startup", stop: make(chan struct{}), done: make(chan struct{})}
	if java {
		g.java = min(g.limit/5, 2048*MiB) / MiB * MiB
	}
	g.previous = debug.SetMemoryLimit(-1)
	g.target = min(uint64(g.previous), g.limit*3/4-g.java)
	ctx, cancel := context.WithCancelCause(parent)
	g.cancel = cancel
	g.sample()
	if g.failure != nil {
		cancel(g.failure)
		return parent, nil, g.failure
	}
	debug.SetMemoryLimit(int64(g.target))
	go g.watch(abort)
	return context.WithValue(ctx, key{}, g), g, nil
}

func (g *Guard) watch(abort func(error)) {
	defer close(g.done)
	tick := time.NewTicker(25 * time.Millisecond)
	defer tick.Stop()
	for {
		select {
		case <-g.stop:
			return
		case <-tick.C:
			g.mu.Lock()
			g.sample()
			err := g.failure
			g.mu.Unlock()
			if err != nil {
				select {
				case <-g.stop:
				case <-time.After(300 * time.Millisecond):
					if abort != nil {
						abort(err)
					}
				}
				return
			}
		}
	}
}

func managed() uint64 {
	s := [2]metrics.Sample{{Name: "/memory/classes/total:bytes"}, {Name: "/memory/classes/heap/released:bytes"}}
	metrics.Read(s[:])
	return s[0].Value.Uint64() - s[1].Value.Uint64()
}

func (g *Guard) sample() {
	if g.failure != nil || g.sealed {
		return
	}
	p, err := process(os.Getpid())
	if err != nil {
		g.failure = fmt.Errorf("cannot read indexer memory: %w", err)
		g.cancel(g.failure)
		return
	}
	var child usage
	if g.child != 0 {
		child, err = process(g.child)
		// Wait can reap the child between an OS sample and unregistering
		// the PID. Never report its configured heap as observed usage.
		if err != nil && !errors.Is(err, os.ErrNotExist) && !errors.Is(err, syscall.ESRCH) {
			g.failure = fmt.Errorf("cannot read compiler memory: %w", err)
			g.cancel(g.failure)
			return
		}
	}
	goBytes := managed()
	g.goPeak = max(g.goPeak, goBytes)
	g.rssPeak = max(g.rssPeak, p.rss+child.rss)
	if g.llvm {
		g.llvmPeak = max(g.llvmPeak, child.charge)
	} else if g.node {
		g.nodePeak = max(g.nodePeak, child.charge)
	} else {
		g.javaPeak = max(g.javaPeak, child.charge)
	}
	total := max(p.charge, goBytes) + child.charge
	if total > g.peak {
		g.peak = total
		g.peakPhase = g.phase
	}
	if total > g.limit {
		g.failure = fmt.Errorf("%w during %s (%.1f MiB observed, %d MiB limit, %.1f MiB Go, %.1f MiB compiler child)", ErrLimit, g.phase, float64(total)/MiB, g.limit/MiB, float64(goBytes)/MiB, float64(child.charge)/MiB)
		g.cancel(g.failure)
	}
}

func Phase(ctx context.Context, phase string) {
	if g := From(ctx); g != nil {
		g.mu.Lock()
		defer g.mu.Unlock()
		g.sample()
		g.phase = phase
	}
}

// Commit is the final synchronous sample before the atomic head change.
// An already-published index must never be reported as rejected by the guard.
func Commit(ctx context.Context) error {
	if g := From(ctx); g != nil {
		g.mu.Lock()
		defer g.mu.Unlock()
		if g.sealed {
			return nil
		}
		g.sample()
		if g.failure != nil {
			return g.failure
		}
		g.sealed = true
	}
	return context.Cause(ctx)
}

func (g *Guard) Stop() (string, error) {
	close(g.stop)
	<-g.done
	g.sample()
	debug.SetMemoryLimit(g.previous)
	g.cancel(nil)
	return fmt.Sprintf("memory MiB limit=%d go_target=%d child_heap=%d peak=%.1f rss_peak=%.1f go_peak=%.1f java_peak=%.1f node_peak=%.1f llvm_peak=%.1f peak_phase=%s",
		g.limit/MiB, g.target/MiB, g.java/MiB, float64(g.peak)/MiB, float64(g.rssPeak)/MiB, float64(g.goPeak)/MiB, float64(g.javaPeak)/MiB, float64(g.nodePeak)/MiB, float64(g.llvmPeak)/MiB, g.peakPhase), g.failure
}

// Java commands run serially in this CLI. Apply an explicit heap allowance
// to the javac driver and the separate Java compiler collector.
func Java(ctx context.Context, cmd *exec.Cmd, driver bool) ([]byte, error) {
	g := From(ctx)
	if g == nil {
		return cmd.CombinedOutput()
	}
	if g.java < 16*MiB {
		return nil, fmt.Errorf("%w: JVM heap allowance below 16 MiB", ErrLimit)
	}
	flag := fmt.Sprintf("-Xmx%dm", g.java/MiB)
	if driver {
		flag = "-J" + flag
	}
	cmd.Args = append([]string{cmd.Args[0], flag}, cmd.Args[1:]...)
	return g.collect(cmd, false, false)
}

func Node(ctx context.Context, cmd *exec.Cmd) ([]byte, error) {
	g := From(ctx)
	if g == nil {
		return cmd.Output()
	}
	if g.java < 32*MiB {
		return nil, fmt.Errorf("%w: Node old space below 32 MiB", ErrLimit)
	}
	flag := fmt.Sprintf("--max-old-space-size=%d", g.java/MiB)
	cmd.Args = append([]string{cmd.Args[0], flag}, cmd.Args[1:]...)
	return g.collect(cmd, true, false)
}

func LLVM(ctx context.Context, cmd *exec.Cmd) ([]byte, error) {
	if g := From(ctx); g != nil {
		return g.collect(cmd, false, true)
	}
	return cmd.CombinedOutput()
}

func (g *Guard) collect(cmd *exec.Cmd, node, llvm bool) ([]byte, error) {
	var buf bytes.Buffer
	cmd.Stdout = &buf
	if !node {
		cmd.Stderr = &buf
	}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	g.mu.Lock()
	g.child = cmd.Process.Pid
	g.node = node
	g.llvm = llvm
	g.sample()
	g.mu.Unlock()
	err := cmd.Wait()
	g.mu.Lock()
	g.child = 0
	g.mu.Unlock()
	return buf.Bytes(), err
}

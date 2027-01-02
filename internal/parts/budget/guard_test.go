//go:build linux || (darwin && cgo)

package budget

import (
	"context"
	"errors"
	"runtime/debug"
	"strings"
	"testing"
	"time"
)

func TestGuardSoftTargetAndStop(t *testing.T) {
	initial := debug.SetMemoryLimit(420 * MiB)
	defer debug.SetMemoryLimit(initial)
	ctx, g, e := Start(t.Context(), 1024, true, nil)
	if e != nil {
		t.Fatal(e)
	}
	Phase(ctx, "compiler")
	if debug.SetMemoryLimit(-1) != 420*MiB || g.java != 204*MiB {
		t.Error("changed stricter GC target or incorrect Java budget")
	}
	if e := Commit(ctx); e != nil {
		t.Error(e)
	}
	info, e := g.Stop()
	if e != nil || !strings.Contains(info, "go_target=420") || debug.SetMemoryLimit(-1) != 420*MiB {
		t.Fatal(e, info)
	}
}

func TestMonitorStopsStuckWork(t *testing.T) {
	forced := make(chan error, 1)
	ctx, g, e := Start(t.Context(), 1024, false, func(e error) { forced <- e })
	if e != nil {
		t.Fatal(e)
	}
	defer g.Stop()
	g.mu.Lock()
	g.limit = 1
	g.mu.Unlock()
	select {
	case e := <-forced:
		if !errors.Is(e, ErrLimit) || !errors.Is(context.Cause(ctx), ErrLimit) {
			t.Fatal(e)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("watchdog did not stop blocked work")
	}
}

func TestCommitSamplesSynchronously(t *testing.T) {
	ctx, g, e := Start(t.Context(), 1024, false, nil)
	if e != nil {
		t.Fatal(e)
	}
	g.mu.Lock()
	g.limit = 1
	g.mu.Unlock()
	if !errors.Is(Commit(ctx), ErrLimit) {
		t.Error("commit allowed after limit")
	}
	if _, e := g.Stop(); !errors.Is(e, ErrLimit) {
		t.Fatal(e)
	}
}

func TestInvalidLimits(t *testing.T) {
	for _, v := range []int64{-1, 0, 1, 1 << 41} {
		_, g, e := Start(t.Context(), v, false, nil)
		if e == nil {
			g.Stop()
			t.Fatal(v)
		}
	}
}

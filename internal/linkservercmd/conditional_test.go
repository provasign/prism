package linkservercmd

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"strings"
	"testing"

	"github.com/provasign/prism/v2/internal/linkserver"
)

type probeFault struct {
	linkserver.Blob
	refusal string
	err     error
}

func (b probeFault) PutIf(ctx context.Context, key string, data []byte, tag string) (string, error) {
	if string(data) == b.refusal {
		return "", b.err
	}
	return b.Blob.PutIf(ctx, key, data, tag)
}

func TestConditionalProbeFailure(t *testing.T) {
	ctx := t.Context()
	fs, err := linkserver.OpenFS(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for _, step := range []string{"2", "3"} {
		fault := errors.New("storage temporarily unavailable")
		blob := probeFault{Blob: fs, refusal: step, err: fault}
		err := linkserver.VerifyConditionalWrites(ctx, blob)
		if !errors.Is(err, fault) || errors.Is(err, linkserver.ErrNoConditionalWrites) {
			t.Fatalf("step %s: %v", step, err)
		}
		for _, single := range []bool{false, true} {
			ok, msg := probeStartup(t, blob, single)
			if ok || !strings.Contains(msg, fault.Error()) || strings.Contains(msg, "ignores conditional") || strings.Contains(msg, "--single-replica") {
				t.Fatalf("step %s single=%v: accepted=%v %q", step, single, ok, msg)
			}
		}
		// Only a successful write that should have been refused proves
		// the backend ignores the condition.
		blob.err = nil
		if ok, msg := probeStartup(t, blob, false); ok || !strings.Contains(msg, "--single-replica") {
			t.Fatalf("step %s: missing guidance for ignored condition: %q", step, msg)
		}
		if ok, _ := probeStartup(t, blob, true); !ok {
			t.Fatalf("step %s: explicit single replica refused", step)
		}
	}
}

func probeStartup(t *testing.T, blob linkserver.Blob, single bool) (bool, string) {
	t.Helper()
	f, err := os.CreateTemp(t.TempDir(), "startup")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	original := os.Stderr
	os.Stderr = f
	defer func() { os.Stderr = original }()
	ok := sharedStoreUsable(t.Context(), blob, single, slog.New(slog.DiscardHandler))
	msg, err := os.ReadFile(f.Name())
	if err != nil {
		t.Fatal(err)
	}
	return ok, string(msg)
}

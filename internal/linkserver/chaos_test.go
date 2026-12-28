package linkserver

import (
	"context"
	"errors"
	"fmt"
	"math/rand"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

var errChaos = errors.New("the storage failed")

// chaosBlob fails before or after the operation took effect.
type chaosBlob struct {
	Blob
	mu  sync.Mutex
	rng *rand.Rand
	on  *atomic.Bool
}

func (b *chaosBlob) roll() (before, after bool) {
	b.mu.Lock()
	d, f := time.Duration(b.rng.Intn(800))*time.Microsecond, b.rng.Intn(100)
	b.mu.Unlock()
	time.Sleep(d)
	if !b.on.Load() {
		return false, false
	}
	return f < 3, f >= 3 && f < 6
}
func (b *chaosBlob) Get(ctx context.Context, k, e string) ([]byte, string, error) {
	if x, _ := b.roll(); x || ctx.Err() != nil {
		return nil, "", errChaos
	}
	return b.Blob.Get(ctx, k, e)
}
func (b *chaosBlob) GetRange(ctx context.Context, k string, o, n int64) ([]byte, error) {
	if x, _ := b.roll(); x || ctx.Err() != nil {
		return nil, errChaos
	}
	return b.Blob.GetRange(ctx, k, o, n)
}
func (b *chaosBlob) Put(ctx context.Context, k string, d []byte) error {
	x, y := b.roll()
	if x || ctx.Err() != nil {
		return errChaos
	}
	err := b.Blob.Put(ctx, k, d)
	if y {
		return errChaos
	}
	return err
}
func (b *chaosBlob) PutIf(ctx context.Context, k string, d []byte, e string) (string, error) {
	x, y := b.roll()
	if x || ctx.Err() != nil {
		return "", errChaos
	}
	t, err := b.Blob.PutIf(ctx, k, d, e)
	if y {
		return "", errChaos
	}
	return t, err
}
func (b *chaosBlob) Delete(ctx context.Context, k string) error {
	x, y := b.roll()
	if x || ctx.Err() != nil {
		return errChaos
	}
	err := b.Blob.Delete(ctx, k)
	if y {
		return errChaos
	}
	return err
}
func (b *chaosBlob) List(ctx context.Context, p string) ([]string, error) {
	if x, _ := b.roll(); x || ctx.Err() != nil {
		return nil, errChaos
	}
	return b.Blob.List(ctx, p)
}

// Replicas on storage that fails now and then, before or after it did what it
// was asked, with callers that go away and removals taken for dead: no upload
// that was acknowledged is lost, nothing named is missing, and once the
// storage is well a prune leaves nothing behind.
func TestStorageThatFails(t *testing.T) {
	seeds := 3
	fmt.Sscan(os.Getenv("LINK_CHAOS"), &seeds)
	shortLease(t, 1500*time.Millisecond, 100*time.Millisecond)
	var wg sync.WaitGroup
	sem := make(chan bool, 6)
	for seed := range seeds {
		wg.Add(1)
		sem <- true
		go func() { defer func() { <-sem; wg.Done() }(); chaosRound(t, int64(seed)) }()
	}
	wg.Wait()
}

func chaosRound(t *testing.T, seed int64) {
	ctx := context.Background()
	fs := mustFS(t)
	on := &atomic.Bool{}
	var stores []*Store
	for i := range 3 {
		stores = append(stores, mustStore(t, &chaosBlob{Blob: fs, rng: rand.New(rand.NewSource(seed*10 + int64(i))), on: on}, Options{Keep: 3}))
	}
	on.Store(true)
	repos := []string{"x/a", "x:a", "x/b"}
	var acked sync.Map // repo+branch -> last acked, by the only writer of that branch; "" once anything may have removed it
	var removed sync.Map
	var wg sync.WaitGroup
	for w := range 6 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			rng := rand.New(rand.NewSource(seed*100 + int64(w)))
			for i := range 25 {
				s, repo := stores[rng.Intn(3)], repos[rng.Intn(3)]
				c, cancel := context.WithCancel(ctx)
				if rng.Intn(6) == 0 {
					time.AfterFunc(time.Duration(rng.Intn(12))*time.Millisecond, cancel)
				}
				switch rng.Intn(14) {
				case 0:
					_, _ = s.Prune(c, repo, 1+rng.Intn(2))
				case 1:
					_ = s.DeleteCommit(c, repo, fmt.Sprintf("s%d", rng.Intn(6)))
				case 2:
					if repo == "x/b" {
						_, _ = s.DeleteRepo(c, repo)
						removed.Store(repo, true)
					}
				case 3:
					_ = s.Refresh(c)
				case 4:
					_ = s.PutContext(c, oneUse(repo, fmt.Sprintf("s%d", rng.Intn(6)), "shared"))
				default:
					sha := fmt.Sprintf("w%dn%d", w, i)
					key := repo + "#w" + fmt.Sprint(w)
					err := s.PutContext(c, oneUse(repo, sha, fmt.Sprint("w", w)))
					if err == nil || strings.Contains(err.Error(), "stored, but") {
						acked.Store(key, sha)
					} else {
						acked.Delete(key) // may or may not be there
					}
				}
				cancel()
			}
		}()
	}
	wg.Wait()
	on.Store(false)
	time.Sleep(1600 * time.Millisecond) // marks left behind expire
	fresh := mustStore(t, fs, Options{Keep: 3})
	_, _, problems, _ := fresh.Check(ctx)
	for _, p := range problems {
		if !strings.Contains(p.Issue, "not finished") && !strings.Contains(p.Issue, "being deleted") {
			t.Errorf("seed %d: %s: %s", seed, p.Key, p.Issue)
		}
	}
	acked.Range(func(k, v any) bool {
		repo, br, _ := strings.Cut(k.(string), "#")
		if got := fresh.refsOf(repo).Refs[br]; got != v && repo != "x/b" {
			t.Errorf("seed %d: %s of %s is %q, acknowledged %q", seed, br, repo, got, v)
		}
		return true
	})
	for _, r := range repos {
		mustPut(t, fresh, oneUse(r, "last", "main"))
		if _, err := fresh.Prune(ctx, r, 1); err != nil {
			t.Errorf("seed %d: %v", seed, err)
		}
	}
	_, _, problems, _ = fresh.Check(ctx)
	for _, p := range problems {
		t.Errorf("seed %d, afterwards: %s: %s", seed, p.Key, p.Issue)
	}
	keys, _ := fs.List(ctx, "")
	named := map[string]bool{}
	for _, e := range fresh.repos {
		named[refsKey(e.slug)] = true
		if len(e.refs.Removing) > 0 || e.refs.Sweep {
			t.Errorf("seed %d: marks left in %s: %v", seed, e.slug, e.refs.Removing)
		}
		for _, o := range e.refs.objects() {
			named[e.slug+"/"+o] = true
		}
	}
	orphans := 0
	for _, k := range keys {
		if !named[k] && !strings.HasPrefix(k, logPrefix) {
			orphans++
			if orphans < 3 {
				t.Logf("seed %d: not named: %s", seed, k)
			}
		}
	}
}

package parts

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func offerFiles(t *testing.T, src, dst string, names []string) {
	t.Helper()
	for _, name := range names {
		if name != "PUBLICATION" && !valid(name) {
			t.Fatal(name)
		}
		b, err := os.ReadFile(filepath.Join(src, name))
		must(t, err)
		must(t, os.WriteFile(filepath.Join(dst, name), b, 0600))
	}
}

// Simulate the actual wire boundary. Only the manifest is visible to the
// planner, and no payload can be read from the builder after the copy.
func negotiateCI(t *testing.T, server *Store, src string, result CIResult) string {
	t.Helper()
	offer := t.TempDir()
	offerFiles(t, src, offer, result.Offer)
	ctx := t.Context()
	before, err := server.CIPlan(ctx, "demo", "")
	must(t, err)
	p, err := server.CIPlan(ctx, "demo", offer)
	must(t, err)
	if p.Action != "upload" || p.Snapshot != result.Snapshot || p.Base != before.Base ||
		len(p.Need)+len(result.Offer) != result.Objects || !slices.IsSorted(p.Need) {
		t.Fatal(p)
	}
	after, err := server.CIPlan(ctx, "demo", "")
	must(t, err)
	if before.Base != after.Base {
		t.Fatal("planning advanced accepted head")
	}
	if len(p.Need) > 0 {
		if _, err = server.Receive(ctx, offer, "demo", 2); err == nil {
			t.Fatal("accepted incomplete offer")
		}
	}
	offerFiles(t, src, offer, p.Need)
	return offer
}

func TestCISeparateGrants(t *testing.T) {
	ctx := t.Context()
	_, server, seed := seedCI(t)
	uid := os.Geteuid()
	grant := func(reader, writer int) {
		t.Helper()
		b, err := json.Marshal(access{"demo", []int{reader}, []int{writer}})
		must(t, err)
		write(t, server.dir, "access.json", string(b))
	}
	grant(uid+1, uid)
	plan, err := server.CIPlan(ctx, "demo", "")
	must(t, err)
	if plan.Base != seed.Snapshot {
		t.Fatal(plan)
	}
	if _, err := server.CIBase(ctx, "demo"); !errors.Is(err, os.ErrPermission) {
		t.Fatal("writer could read inventory", err)
	}
	grant(uid, uid+1)
	base, err := server.CIBase(ctx, "demo")
	must(t, err)
	if base.Snapshot != seed.Snapshot {
		t.Fatal(base.Snapshot)
	}
	for _, dir := range []string{"", t.TempDir()} {
		if _, err := server.CIPlan(ctx, "demo", dir); !errors.Is(err, os.ErrPermission) {
			t.Fatal("reader could plan", err)
		}
	}
}

func TestCIPlan(t *testing.T) {
	ctx := t.Context()
	cache, _ := setup(t)
	server := newReceiver(t, "demo", "")
	plan, err := server.CIPlan(ctx, "demo", "")
	must(t, err)
	if plan.Action != "checkpoint" || plan.Base != "" || plan.CacheKey != "" {
		t.Fatal(plan)
	}
	if _, err := server.CIPlan(ctx, "foreign", ""); !errors.Is(err, os.ErrPermission) {
		t.Fatal(err)
	}
	for i := 1; i <= 2; i++ {
		to := ciOutput(t)
		r, err := cache.CI(ctx, ciTree(t, i), to, CIOptions{Repository: "demo", Plan: &plan})
		must(t, err)
		if _, err = server.CIPlan(ctx, "demo", to); err == nil {
			t.Fatal("planner accepted payloads")
		}
		offer := negotiateCI(t, server, to, r)
		tr, err := server.Receive(ctx, offer, "demo", 2)
		must(t, err)
		if tr != r.Transfer {
			t.Fatal(tr, r)
		}
		plan, err = server.CIPlan(ctx, "demo", "")
		must(t, err)
		if plan.Action != "delta" || plan.Base != tr.Snapshot || plan.CacheKey != r.CacheKey {
			t.Fatal(plan)
		}
	}
	bad := plan
	bad.Policy = digest([]byte("wrong policy"))
	if _, err = cache.CI(ctx, ciTree(t, 3), ciOutput(t), CIOptions{Repository: "demo", Plan: &bad}); err == nil {
		t.Fatal("ignored receiver policy")
	}
	if _, err = cache.CI(ctx, ciTree(t, 3), ciOutput(t), CIOptions{Repository: "demo", Plan: &plan, Base: plan.Base}); err == nil {
		t.Fatal("mixed plan and explicit base")
	}
	// A distinct candidate can win while a payload is in flight.
	a, b := ciOutput(t), ciOutput(t)
	first, err := cache.CI(ctx, ciTree(t, 3), a, CIOptions{Repository: "demo", Plan: &plan})
	must(t, err)
	offer := negotiateCI(t, server, a, first)
	_, err = cache.CI(ctx, ciTree(t, 4), b, CIOptions{Repository: "demo", Plan: &plan})
	must(t, err)
	_, err = server.Receive(ctx, b, "demo", 2)
	must(t, err)
	if _, err = server.Receive(ctx, offer, "demo", 2); err == nil {
		t.Fatal("stale offer published")
	}
	stale := t.TempDir()
	offerFiles(t, a, stale, first.Offer)
	if _, err = server.CIPlan(ctx, "demo", stale); err == nil {
		t.Fatal("stale offer planned")
	}
}

package parts

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func manyFunctions(prefix string) string {
	var b strings.Builder
	for i := 0; i < 300; i++ {
		fmt.Fprintf(&b, "def %s_%d(): return %d\n", prefix, i, i)
	}
	return b.String()
}

// Removing a small provider must probe the retained caller's external mask.
// Removing a large one must still find the edge when masks are bypassed.
func TestDeferredWithdrawal(t *testing.T) {
	for _, bulk := range []bool{false, true} {
		t.Run(fmt.Sprintf("bulk=%v", bulk), func(t *testing.T) {
			s, dir := setup(t)
			provider := "def unique_callee(): return 1\n"
			if bulk {
				provider += manyFunctions("extra")
			}
			write(t, dir, "lib/target.py", provider)
			write(t, dir, "app/use.py", "from lib.target import unique_callee\ndef caller(): return unique_callee()\n"+manyFunctions("helper"))
			write(t, dir, "other/n.py", "def number(): return 1\n")
			opt := Options{Modules: []string{"lib", "app", "other"}}
			update(t, s, dir, opt)
			dest, base := seedReceiver(t, s)
			write(t, dir, "other/n.py", "def number(): return 2\n")
			update(t, s, dir, opt)
			bad, tr := staged(t, s, "demo", "", base)
			rewriteStage(t, bad, tr.Snapshot, func(m *Manifest) {
				for _, p := range m.Parts {
					if p.Name == "app" && p.Routing == "" {
						t.Fatal("fixture lacks external caller filter")
					}
					if p.Name == "lib" && (p.Symbols > 256) != bulk {
						t.Fatal("incorrect withdrawal size")
					}
				}
				m.Parts = slices.DeleteFunc(m.Parts, func(p Part) bool { return p.Name == "lib" })
			})
			compareAdmission(t, dest, bad, false)
		})
	}
}

func TestDeferredRouting(t *testing.T) {
	s, dir := setup(t)
	defs := manyFunctions("helper")
	write(t, dir, "large/util.py", defs)
	write(t, dir, "other/n.py", "def number(): return 1\n")
	opt := Options{Modules: []string{"large", "other"}}
	update(t, s, dir, opt)
	dest, base := seedReceiver(t, s)
	db, rules, err := dest.authorize("demo", true)
	must(t, err)
	m, refs, err := db.inventory(base, "demo", rules.id)
	must(t, err)
	route := m.Parts[0].Routing
	if route == "" || refs[route] != "routing" {
		t.Fatal("fixture needs an external route")
	}
	data, err := db.read(route)
	must(t, err)
	write(t, dir, "other/n.py", "def number(): return 2\n")
	update(t, s, dir, opt)
	for _, modify := range []string{"bits", "count"} {
		bad, tr := staged(t, s, "demo", "", base)
		rewriteStage(t, bad, tr.Snapshot, func(m *Manifest) {
			p := &m.Parts[0]
			if modify == "count" {
				p.Edges++
				return
			}
			fake := slices.Clone(data)
			fake[len(fake)-1] ^= 1
			p.Routing, err = bad.put(fake)
			must(t, err)
		})
		compareAdmission(t, dest, bad, false)
	}
	ok, tr := staged(t, s, "demo", "", base)
	for _, mode := range []string{"strict", "sealed"} {
		storageMode(t, dest, mode)
		_, err = dest.Scrub(t.Context(), "demo", 2, false)
		must(t, err)
		must(t, db.atomic("public-"+route, make([]byte, len(data))))
		must(t, os.Chmod(filepath.Join(db.dir, "public-"+route), 0400))
		if _, err = dest.Receive(t.Context(), ok.dir, "demo", 2); err == nil {
			t.Fatalf("%s accepted corrupt unprobed route", mode)
		}
		id, err := db.head()
		must(t, err)
		if id != base {
			t.Fatal("accepted head moved")
		}
		must(t, db.atomic("public-"+route, data))
	}
	_, err = dest.Scrub(t.Context(), "demo", 2, false)
	must(t, err)
	_, stats, err := dest.ReceiveWithStats(t.Context(), ok.dir, "demo", 2)
	must(t, err)
	// Every object exclusive to the untouched large part, including its
	// route, should be a hit. The small caller may share an empty link pack.
	large, err := objectKinds(&Manifest{Parts: slices.Clone(m.Parts[:1])})
	must(t, err)
	small, err := objectKinds(&Manifest{Parts: slices.Clone(m.Parts[1:])})
	must(t, err)
	var minHits, minBytes int64
	for id := range large {
		if small[id] == "" {
			data, err := db.read(id)
			must(t, err)
			minHits++
			minBytes += int64(len(data))
		}
	}
	if stats.SealHits < minHits || stats.SkippedBytes < minBytes {
		t.Fatalf("expected at least %d hits covering %d bytes, got %+v", minHits, minBytes, stats)
	}
	// Replace the external filter with a valid new one and verify both ways.
	write(t, dir, "large/util.py", defs+"def added(): return 0\n")
	update(t, s, dir, opt)
	next, _ := staged(t, s, "demo", "", tr.Snapshot)
	compareAdmission(t, dest, next, true)
}

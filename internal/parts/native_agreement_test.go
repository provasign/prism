package parts

import (
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/provasign/grove/pkg/backend"
)

// This opt-in measurement compares the exact same source and site before and
// after adding compiler edges. Its denominator excludes all uncovered calls.
func TestNativeAgreement(t *testing.T) {
	dir := os.Getenv("PRISM_PARTS_COMPARE_STORE")
	if dir == "" {
		t.Skip("set PRISM_PARTS_COMPARE_STORE to compare compiler calls with their stored baseline")
	}
	s, e := Open(dir)
	must(t, e)
	id, m, e := s.Snapshot(os.Getenv("PRISM_PARTS_COMPARE_SNAPSHOT"))
	must(t, e)
	if m.Native == nil || m.Java != nil {
		t.Fatal("requires a Go/TS overlay on a structural snapshot")
	}
	type site struct{ From, Pos string }
	type targets map[string]bool
	type summary struct {
		Snapshot                                           string
		MatchedOnly, MatchedWithExtras, Different, Missing int
		ExtraTargets                                       int
		Examples                                           map[string]any
	}
	result := summary{Snapshot: id, Examples: map[string]any{}}
	for _, p := range m.Parts {
		key := m.Native.Structural[p.Name]
		if key == "" {
			continue
		}
		var before, after []backend.Edge
		must(t, s.unpack(key, &before))
		must(t, s.unpack(p.Links, &after))
		candidates := map[site]targets{}
		for _, edge := range before {
			if edge.Type != "calls" {
				continue
			}
			for _, pos := range strings.Split(edge.Lines, ",") {
				k := site{edge.From, pos}
				if candidates[k] == nil {
					candidates[k] = targets{}
				}
				candidates[k][edge.To] = true
			}
		}
		for _, edge := range after {
			if edge.Type != "calls" || edge.Source != "native" {
				continue
			}
			for _, pos := range strings.Split(edge.Lines, ",") {
				at := site{edge.From, pos}
				c := candidates[at]
				result.ExtraTargets += len(c)
				if c[edge.To] {
					result.ExtraTargets--
				}
				kind := ""
				switch {
				case len(c) == 0:
					result.Missing++
					kind = "missing"
				case !c[edge.To]:
					result.Different++
					kind = "different"
				case len(c) > 1:
					result.MatchedWithExtras++
					kind = "extras"
				default:
					result.MatchedOnly++
				}
				if kind != "" && result.Examples[kind] == nil {
					result.Examples[kind] = []any{at, edge.To, c}
				}
			}
		}
	}
	if result.MatchedOnly+result.MatchedWithExtras+result.Different+result.Missing != m.Native.CallSites {
		t.Fatal("site count mismatch", result)
	}
	b, e := json.Marshal(result)
	must(t, e)
	t.Log(string(b))
}

package core

import (
	"testing"

	"github.com/provasign/prism/v2/internal/grove"
)

// A super of the anchor is not a member: its other overrides are not in the
// set, so it cannot stand for "one family, which includes all of them".
func TestFamilyMembersLeaveSupersOut(t *testing.T) {
	at := func(file string) []grove.SymbolRecord { return []grove.SymbolRecord{{FilePath: file}} }
	have := familyMembers(&grove.ChangeImpactResult{
		Declarations: at("droid/Base.java"),
		Family:       at("droid/Mid.java"),
		Supers:       at("lib/Base.java"),
	})
	if len(have) != 2 || have["lib/Base.java:0"] {
		t.Fatalf("members: %v", have)
	}
}

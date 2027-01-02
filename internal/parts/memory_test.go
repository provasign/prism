package parts

import (
	"errors"
	"github.com/provasign/prism/v2/internal/parts/budget"
	"testing"
)

func TestRefuseAtPublication(t *testing.T) {
	s, dir := setup(t)
	write(t, dir, "a.go", "package a\nfunc A(){}\n")
	first := update(t, s, dir, Options{})
	_, m, e := s.Snapshot(first.Snapshot)
	must(t, e)
	m.Parent = first.Snapshot
	called := false
	_, e = s.publish(m, func(id string) error {
		called = true
		if !valid(id) {
			t.Fatal(id)
		}
		return budget.ErrLimit
	})
	if !called || !errors.Is(e, budget.ErrLimit) {
		t.Fatal(e)
	}
	current, e := s.head()
	must(t, e)
	if current != first.Snapshot {
		t.Fatal("aborted snapshot became visible")
	}
	must(t, s.Verify(t.Context(), "", dir, Options{}))
}

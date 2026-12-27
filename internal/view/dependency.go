package view

import (
	"path"
	"strings"

	"github.com/provasign/prism/v2/internal/grove"
)

// IsRuntimeCall reports whether e is a call whose target the calling code
// does not name: an interface method reaching a type that satisfies the
// interface (linkserver's audit log is an io.Writer, and cli has two), or a
// function handed over and called through a parameter or a field. It answers
// "what may run", which change impact needs, and not "what does this
// component depend on": boundary called back into core that way, and cannot
// import it.
func IsRuntimeCall(e grove.Edge) bool {
	return e.Type == "calls" && (e.Reason == "dispatch" || e.Reason == "func-field")
}

// GoImports says which Go packages of a repository each of its packages
// reaches through imports. Go has no other way to name a package, so a
// dependency outside that set is a wrong guess: a type or function matched
// by name in a package the file never imports (grafana has a Context in
// many).
type GoImports struct {
	direct map[string]map[string]bool
	reach  map[string]map[string]bool
}

// NewGoImports reads the import edges. tests adds the imports of test files.
func NewGoImports(edges []grove.Edge, tests bool) *GoImports {
	g := &GoImports{direct: map[string]map[string]bool{}, reach: map[string]map[string]bool{}}
	for _, e := range edges {
		if e.Type != "imports" {
			continue
		}
		from, okF := goFile(strings.TrimPrefix(e.From, "file:"))
		to, okT := goFile(strings.TrimPrefix(e.To, "file:"))
		if !okF || !okT || (!tests && IsTestPath(from)) {
			continue
		}
		f, t := path.Dir(from), path.Dir(to)
		if g.direct[f] == nil {
			g.direct[f] = map[string]bool{}
		}
		g.direct[f][t] = true
	}
	return g
}

func goFile(p string) (string, bool) { return p, strings.HasSuffix(p, ".go") }

// RulesOut reports whether e, from a symbol of fromFile to one of toFile,
// is a guess the imports contradict. What the compiler resolved stands. So
// does everything in an index without Go imports (the Go pass did not run):
// there is nothing to hold a guess against.
func (g *GoImports) RulesOut(e grove.Edge, fromFile, toFile string) bool {
	if len(g.direct) == 0 || !strings.HasSuffix(fromFile, ".go") || !strings.HasSuffix(toFile, ".go") {
		return false
	}
	if e.Source == "native" && e.Reason != "method-set" {
		return false
	}
	from, to := path.Dir(fromFile), path.Dir(toFile)
	return from != to && !g.reaches(from)[to]
}

func (g *GoImports) reaches(dir string) map[string]bool {
	if r, ok := g.reach[dir]; ok {
		return r
	}
	r := map[string]bool{}
	queue := []string{dir}
	for len(queue) > 0 {
		at := queue[len(queue)-1]
		queue = queue[:len(queue)-1]
		for d := range g.direct[at] {
			if !r[d] {
				r[d] = true
				queue = append(queue, d)
			}
		}
	}
	g.reach[dir] = r
	return r
}

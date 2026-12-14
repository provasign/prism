package core

import "sort"

// CBOMUncalled is a function the call graph finds no caller for in the
// repository (grove's dead-code answer): Exported when it is exported,
// so a library's users, outside the repository, may call it.
type CBOMUncalled struct {
	File       string
	Start, End int
	Exported   bool
}

const (
	cbomNoCaller       = "no caller found in the repository"
	cbomExportedCaller = "exported; nothing in the repository calls it"
	// cbomCallerCaveat is what the call graph cannot see, said with every
	// count of sites it finds no caller for.
	cbomCallerCaveat = "reflection, dependency injection, framework entry points and code generation call code the graph does not see"
)

// CBOMMarkUncalled marks each code site inside a function the call graph
// finds no caller for. It marks only what the graph finds; every other
// site is left unmarked, not called reachable.
func CBOMMarkUncalled(rep *CBOMReport, fns []CBOMUncalled) {
	rep.CallersChecked = true
	rep.CallerCaveat = cbomCallerCaveat
	byFile := map[string][]CBOMUncalled{}
	for _, f := range fns {
		byFile[f.File] = append(byFile[f.File], f)
	}
	for _, fs := range byFile {
		// The innermost function holding a line is the narrowest span.
		sort.Slice(fs, func(i, j int) bool { return fs[i].End-fs[i].Start < fs[j].End-fs[j].Start })
	}
	mark := func(s *CBOMSite) {
		if s.Line <= 0 {
			return
		}
		for _, f := range byFile[s.File] {
			if s.Line >= f.Start && s.Line <= f.End {
				s.Uncalled = cbomNoCaller
				if f.Exported {
					s.Uncalled = cbomExportedCaller
				}
				return
			}
		}
	}
	for i := range rep.Sites {
		mark(&rep.Sites[i])
	}
	for i := range rep.Assets {
		for j := range rep.Assets[i].Sites {
			mark(&rep.Assets[i].Sites[j])
		}
	}
}

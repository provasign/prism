package parts

import (
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/provasign/grove/pkg/backend"
)

// Compile tasks can share binary names. The identity of a declaration includes
// its task, and for a dependency the compiler records the selected classpath slot.
type javaMethod struct{ Task, Descriptor string }
type javaLocation struct {
	File, Name string
	Line       int
}
type javaCall struct {
	Owner, Target javaMethod
	Pos           string
}
type javaPair = backend.CallPair

func javaRecords(outputs map[string]*javaOutput, sites map[javaLocation][]string, j *JavaSnapshot) (map[javaMethod]string, []javaCall, error) {
	decls := map[javaMethod]string{}
	usage := map[string]int{}
	var calls []javaCall
	for task, out := range outputs {
		for line := range strings.Lines(string(out.Facts)) {
			row := strings.Split(strings.TrimSuffix(line, "\n"), "\t")
			if len(row) != 5 {
				return nil, nil, errors.New("invalid compiler fact")
			}
			switch row[0] {
			case "D":
				start, _, _ := strings.Cut(row[2], ":")
				n, e := strconv.Atoi(start)
				if e != nil {
					return nil, nil, e
				}
				id := javaMethod{task, row[3]}
				if _, seen := decls[id]; seen {
					return nil, nil, fmt.Errorf("duplicate Java declaration %s in %s", id.Descriptor, task)
				}
				j.Methods++
				decls[id] = ""
				possible := sites[javaLocation{row[1], row[4], n}]
				if len(possible) == 1 {
					decls[id] = possible[0]
					usage[possible[0]]++
				}
			case "C":
				i, e := strconv.Atoi(row[4])
				if e != nil || i < -1 || i >= len(out.Slots) {
					return nil, nil, errors.New("invalid compiler classpath slot")
				}
				callee := task
				if i >= 0 {
					callee = out.Slots[i]
					if outputs[callee] == nil {
						return nil, nil, errors.New("unknown compiler target")
					}
				}
				calls = append(calls, javaCall{javaMethod{task, row[1]}, javaMethod{callee, row[3]}, row[2]})
			default:
				return nil, nil, errors.New("unknown compiler record")
			}
		}
	}
	for method, id := range decls {
		if usage[id] != 1 {
			decls[method] = ""
		} else {
			j.MatchedMethods++
		}
	}
	return decls, calls, nil
}

// Replace a candidate only at a site where javac chose a mapped declaration.
// Work on stable tokens, so a Java update never needs to expand unrelated
// languages' edges or suppress other sites in the same caller.
func linkJava(base state, outputs map[string]*javaOutput, j *JavaSnapshot) (state, error) {
	return linkJavaSelected(base, outputs, j, nil)
}

func linkJavaSelected(base state, outputs map[string]*javaOutput, j *JavaSnapshot, unread map[string]string) (state, error) {
	sites := map[javaLocation][]string{}
	selected := map[string]bool{}
	for _, out := range outputs {
		for line := range strings.Lines(string(out.Facts)) {
			if rest, ok := strings.CutPrefix(line, "D\t"); ok {
				file, _, _ := strings.Cut(rest, "\t")
				selected[file] = true
			}
		}
	}
	owners := map[string]string{}
	for part, u := range base {
		for _, file := range u.Files {
			if !selected[file.Source.Path] {
				continue
			}
			for _, sym := range file.Symbols {
				if sym.Kind != "method" {
					continue
				}
				at := javaLocation{sym.FilePath, sym.Name, sym.Span.Start}
				id := token(sym)
				sites[at] = append(sites[at], id)
				owners[id] = part
			}
		}
	}
	decls, calls, e := javaRecords(outputs, sites, j)
	if e != nil {
		return nil, e
	}
	covered := map[string]map[string]string{}
	byPart := map[string]map[javaPair][]string{}
	for _, call := range calls {
		from, to := decls[call.Owner], decls[call.Target]
		if from == "" || to == "" {
			j.UnmappedSites++
			continue
		}
		if covered[from] == nil {
			covered[from] = map[string]string{}
		}
		if prior := covered[from][call.Pos]; prior != "" {
			if prior != to {
				return nil, fmt.Errorf("ambiguous Java location %s %s", from, call.Pos)
			}
			continue
		}
		j.CallSites++
		part := owners[from]
		covered[from][call.Pos] = to
		if unread[part] != "" {
			continue
		}
		if byPart[part] == nil {
			byPart[part] = map[javaPair][]string{}
		}
		k := javaPair{From: from, To: to}
		byPart[part][k] = append(byPart[part][k], call.Pos)
	}
	return applyCompilerCalls(base, covered, byPart), nil
}

func applyCompilerCalls(base state, covered map[string]map[string]string, byPart map[string]map[javaPair][]string) state {
	merged := state{}
	for part, u := range base {
		added := byPart[part]
		if len(added) == 0 {
			merged[part] = u
			continue
		}
		out := &unit{Files: u.Files, Links: backend.ApplyCalls(u.Links, covered, added)}
		slices.SortStableFunc(out.Links, edgeOrder)
		merged[part] = out
	}
	return merged
}

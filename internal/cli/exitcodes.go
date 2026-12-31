package cli

import (
	"errors"
	"fmt"
	"os"
	"regexp"
	"strconv"
	"strings"
)

// Exit codes, one table for every command (CON-04). Printed by
// `prism help exit-codes`.
const (
	exitOK        = 0  // answered
	exitFinding   = 1  // a finding: verify incomplete, arch violation, rename collision
	exitUsage     = 2  // usage error
	exitDegraded  = 3  // answered, but compiler-backed analysis did not run or finish
	exitNotFound  = 4  // the symbol, file or component has no match
	exitAmbiguous = 5  // ambiguous: a choice was returned
	exitInternal  = 70 // the tool failed
)

const exitCodesHelp = `prism exit codes
  0   answered
  1   finding: verify incomplete, arch violation, rename-plan collision
  2   usage error (bad flag, missing argument, not a git repository,
      an invalid search --regex pattern)
  3   degraded: answered, but compiler-backed analysis did not run or did
      not finish (index, ci),
      or part of the change could not be compared (api-diff)
  4   not found: no symbol, file or component by that name
      (lookup, node, resolve, edges, references, read, change-impact,
      missing-implementations, rename-plan, map --component)
  5   ambiguous: several symbols match; a choice was printed
  70  internal failure
search and query exit 0 with a "no matches" line when nothing matches.
`

// notFoundPhrases mark an error as "no such name" rather than a failure.
var notFoundPhrases = []string{
	"no method or function named", "no symbol named", "no type named",
	"not found", "no component ", "no indexed implementation", "no member named",
	"is not indexed", "covering line", "no symbol named at that line",
}

// exitForError maps a tool error to its exit code.
func exitForError(err error) int {
	if err == nil {
		return exitOK
	}
	msg := err.Error()
	for _, p := range []string{"directory does not exist", "is not a directory", "requires a value", "unknown flag", "is a file, not a symbol", "no project here"} {
		if strings.Contains(msg, p) {
			return exitUsage
		}
	}
	if strings.Contains(msg, "is ambiguous") {
		return exitAmbiguous
	}
	for _, p := range notFoundPhrases {
		if strings.Contains(msg, p) {
			return exitNotFound
		}
	}
	return exitInternal
}

// exitForAnswer returns exitNotFound when a lookup-style answer says the
// name or file does not exist, else exitOK. These answers used to exit 0
// (CON-04).
func exitForAnswer(cmd string, out any) int {
	m := toMap(out)
	if m == nil {
		return exitOK
	}
	switch cmd {
	case "lookup", "node", "edges":
		if matched, ok := m["matched"].(bool); ok && !matched {
			return exitNotFound
		}
		if results, ok := m["results"].([]any); ok && len(results) > 0 {
			firstErr := ""
			for _, r := range results {
				rm, _ := r.(map[string]any)
				if e, _ := rm["error"].(string); e != "" {
					// An item that failed answered nothing (CON-10: a file
					// path given as a name is a usage error, not exit 0).
					if firstErr == "" {
						firstErr = e
					}
					continue
				}
				inner, _ := rm["result"].(map[string]any)
				if matched, ok := inner["matched"].(bool); !ok || matched {
					return exitOK
				}
			}
			if firstErr != "" {
				return exitForError(errors.New(firstErr))
			}
			return exitNotFound
		}
	case "resolve":
		if n, ok := m["count"].(float64); ok && n == 0 {
			return exitNotFound
		}
		if n, ok := m["count"].(int); ok && n == 0 {
			return exitNotFound
		}
	case "references":
		if fmt.Sprint(m["definitions"]) == "0" && fmt.Sprint(m["count"]) == "0" && m["resolved"] != true {
			return exitNotFound
		}
	case "read":
		if found, ok := m["found"].(bool); ok && !found {
			return exitNotFound
		}
	}
	return exitOK
}

// ambiguousCandidate matches one "  pkg.Type.method  (path:line)" line of an
// ambiguity answer.
var ambiguousCandidate = regexp.MustCompile(`(?m)^\s+(\S+)\s+\(([^()\s]+):(\d+)\)$`)

// reportToolError prints a tool error and returns its exit code. Text goes to
// stderr as before; under --format json stdout gets one JSON document, so a
// script reading stdout is not left with nothing. An ambiguity lists its
// candidates.
func reportToolError(cmd string, err error, format outputFormat) int {
	msg := prefixOnce(cmd, err)
	rc := exitForError(err)
	if format != formatJSON {
		fmt.Fprintln(os.Stderr, msg)
		return rc
	}
	status := map[int]string{exitUsage: "usage_error", exitNotFound: "not_found", exitAmbiguous: "ambiguous"}[rc]
	if status == "" {
		status = "error"
	}
	out := map[string]any{"status": status, "error": msg, "exitCode": rc}
	if rc == exitAmbiguous {
		var cands []map[string]any
		for _, m := range ambiguousCandidate.FindAllStringSubmatch(err.Error(), -1) {
			line, _ := strconv.Atoi(m[3])
			cands = append(cands, map[string]any{"name": m[1], "file": m[2], "line": line})
		}
		out["candidates"] = cands
	}
	printJSON(out)
	return rc
}

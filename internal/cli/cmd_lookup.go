package cli

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/provasign/prism/v2/internal/core"
)

func cmdLookup(args []string) int {
	if len(args) < 1 {
		fmt.Fprintln(os.Stderr, "usage: prism lookup <name>... [--dir <path>]")
		return 2
	}
	explicitDir := ""
	format := formatText
	repo := ""
	fileHint := ""
	var fields []string
	it := newArgIter("lookup", args)
	for it.next() {
		switch it.Flag {
		case "--dir":
			v, ok := it.rawValue()
			if !ok || v == "" || strings.HasPrefix(v, "-") {
				fmt.Fprintln(os.Stderr, "lookup: --dir requires a path")
				return 2
			}
			explicitDir = v
		case "--fields":
			items, err := it.list()
			if err != nil {
				return usageError(err)
			}
			fields = append(fields, items...)
		case "--repo":
			v, err := it.value()
			if err != nil {
				return usageError(err)
			}
			repo = v
		case "--file", "--path":
			v, err := it.value()
			if err != nil {
				return usageError(err)
			}
			fileHint = v
		case "--format":
			f, err := it.format()
			if err != nil {
				return usageError(err)
			}
			format = f
		default:
			return it.unknown()
		}
	}
	bare := it.Pos
	if len(bare) == 0 {
		fmt.Fprintln(os.Stderr, "usage: prism lookup <name>... [--dir <path>]")
		return 2
	}
	// Every positional argument is a name (v2.0.0); the directory is --dir.
	if rc := rejectPositionalDir("lookup", "name", bare, false); rc != 0 {
		return rc
	}
	dir := "."
	if explicitDir != "" {
		dir = explicitDir
	}
	if len(bare) > 10 {
		fmt.Fprintln(os.Stderr, "lookup: at most 10 names per call")
		return 2
	}
	// Text output goes through the batch form even for one name: that is the
	// shape (and the "// lookup <name>" header) an agent gets over MCP.
	lookupReq := core.LookupRequest{Names: bare, AsList: format == formatText}
	for _, n := range bare {
		warnShellExpandedName("lookup", n)
	}
	if repo == "" && fileHint != "" {
		selected, err := repoForFileHint(dir, fileHint)
		if err != nil {
			fmt.Fprintln(os.Stderr, "lookup:", err)
			return 1
		}
		repo = selected
	}
	lookupReq.Fields, lookupReq.Repo, lookupReq.File = fields, repo, fileHint
	var out any
	var text string
	var rendered bool
	var err error
	if repo != "" && repo != "all" && fileHint != "" {
		lookupReq.Repo = ""
		out, text, rendered, err = invokeRepoToolText(dir, repo, lookupReq)
	} else {
		out, text, rendered, err = invokeToolText(dir, lookupReq)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "lookup:", err)
		return exitForError(err)
	}
	// A batch answer is {results:[{name,result}]}, which the generic text
	// printer does not know; render it the way MCP does.
	printToolResult("lookup", out, text, rendered, format)
	return exitForAnswer("lookup", out)
}

// rejectPositionalDir fails a command whose positional arguments include a
// directory written as a path (".", "../app", an absolute path): before
// v2.0.0 that was read as the directory. No symbol name has that shape, so
// lookup rejects any of them, a mistyped directory included. A search term
// can ("/health", "./config"), so search rejects only an existing directory.
// A bare word stays a term or name even when a directory of that name exists.
func rejectPositionalDir(cmd, what string, args []string, onlyExisting bool) int {
	for _, a := range args {
		if !lookupArgIsPath(a) {
			continue
		}
		if fi, err := os.Stat(a); !onlyExisting || (err == nil && fi.IsDir()) {
			fmt.Fprintf(os.Stderr, "%s: %q is a directory, not a %s; pass the directory with --dir %s\n", cmd, a, what, a)
			return 2
		}
	}
	return 0
}

// lookupArgIsPath reports whether an argument is written as a path: ".",
// "..", an absolute path, or one starting with "./", "../" or "~/". No
// symbol name has that shape.
func lookupArgIsPath(a string) bool {
	if a == "." || a == ".." || a == "~" || filepath.IsAbs(a) {
		return true
	}
	for _, p := range []string{"./", "../", "~/", ".\\", "..\\"} {
		if strings.HasPrefix(a, p) {
			return true
		}
	}
	return false
}

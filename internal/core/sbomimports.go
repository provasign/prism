package core

import (
	"fmt"
	"path"
	"sort"
	"strings"

	"github.com/provasign/prism/v2/internal/grove"
)

// A bill of materials lists what build files name. Code that imports packages
// with no build file to name them left it empty and "complete": this finds
// what such code imports, and makes the list say it is not whole.

// importEcosystems are the languages whose imports name packages well enough
// to say one is not listed, and the build files each one's packages come from.
var importEcosystems = map[string]struct {
	eco   string
	files []string
	outer func(imp string) string // the package an import names, "" for none
}{
	"python":     {"pypi", []string{"pyproject.toml", "requirements", "Pipfile", "pylock", "poetry.lock", "uv.lock", "setup.py", "setup.cfg", "environment.y", "conda-lock"}, pythonImport},
	"javascript": {"npm", []string{"package.json"}, nodeImport},
	"typescript": {"npm", []string{"package.json"}, nodeImport},
	"rust":       {"cargo", []string{"Cargo.toml", "Cargo.lock"}, rustImport},
}

// unnamedImportGaps names, for each language with no build file at all, the
// packages its files import, tests aside. imports is per file, nil where nothing read them.
func unnamedImportGaps(root string, imports map[string][]string, scope *bomScope, byRef map[string]*SBOMComponent, unlocked []grove.UnlockedManifest) []string {
	listed := map[string]bool{}
	for _, c := range byRef {
		listed[c.Ecosystem] = true
	}
	for _, p := range grove.ManifestPackages(root) {
		listed[p.Ecosystem] = true
	}
	own := pythonOwnModules(imports)
	mods := rustModuleNames(imports)
	found := map[string]map[string]bool{} // language -> packages
	unread := map[string]int{}            // language -> files whose imports are not known
	for f, list := range imports {
		l, ok := depsLanguage[strings.ToLower(path.Ext(f))]
		if !ok {
			continue
		}
		e, ok := importEcosystems[l[0]]
		if !ok || scope.leftOut(f) != "" || isTestFilePath(f) || listed[e.eco] || namedUnlocked(unlocked, e.files) {
			continue
		}
		if list == nil {
			unread[l[0]]++
		}
		for _, imp := range list {
			p := e.outer(imp)
			if p == "" || e.eco == "pypi" && own[p] || e.eco == "cargo" && mods[p] {
				continue
			}
			if found[l[0]] == nil {
				found[l[0]] = map[string]bool{}
			}
			found[l[0]][p] = true
		}
	}
	var gaps []string
	for lang, set := range found {
		names := make([]string, 0, len(set))
		for n := range set {
			names = append(names, n)
		}
		sort.Strings(names)
		gaps = append(gaps, fmt.Sprintf("%s (no build file names the %d package(s) its code imports: %s)", lang, len(names), namesUpTo(names, 5)))
	}
	for lang, n := range unread {
		if found[lang] == nil {
			gaps = append(gaps, fmt.Sprintf("%s (%d file(s) and no build file: what they import was not read; prism index reads it)", lang, n))
		}
	}
	sort.Strings(gaps)
	return gaps
}

// namedUnlocked: a build file of these is already named as not pinned.
func namedUnlocked(unlocked []grove.UnlockedManifest, files []string) bool {
	for _, u := range unlocked {
		for _, f := range files {
			if strings.Contains(path.Base(u.File), f) || strings.Contains(u.File, "requirements/") && f == "requirements" {
				return true
			}
		}
	}
	return false
}

func pythonImport(imp string) string {
	imp, _, _ = strings.Cut(imp, "#")
	if strings.HasPrefix(imp, ".") {
		return ""
	}
	top, _, _ := strings.Cut(imp, ".")
	if strings.HasPrefix(top, "_") || pythonStdlib[top] {
		return ""
	}
	return top
}

func nodeImport(imp string) string {
	imp, _, _ = strings.Cut(imp, "#")
	// A path, a URL, or an alias a bundler resolves ("@/x", "~/x", "$lib").
	if imp == "" || strings.IndexByte("./~$", imp[0]) >= 0 || strings.HasPrefix(imp, "@/") || strings.Contains(imp, ":") {
		return ""
	}
	parts := strings.SplitN(imp, "/", 3)
	if imp[0] == '@' {
		if len(parts) < 2 {
			return ""
		}
		return parts[0] + "/" + parts[1]
	}
	if nodeBuiltins[parts[0]] {
		return ""
	}
	return parts[0]
}

func rustImport(imp string) string {
	crate, _, _ := strings.Cut(imp, "::")
	switch crate {
	case "", "std", "core", "alloc", "proc_macro", "test", "crate", "self", "super":
		return ""
	}
	return crate
}

func wordSet(s string) map[string]bool {
	set := map[string]bool{}
	for _, w := range strings.Fields(s) {
		set[w] = true
	}
	return set
}

// pythonStdlib is the standard library of Python 3, with the modules later
// versions removed.
var pythonStdlib = wordSet(`
	abc aifc annotationlib antigravity argparse array ast asynchat asyncio asyncore atexit audioop
	base64 bdb binascii binhex bisect builtins bz2 cProfile calendar cgi cgitb chunk cmath cmd code
	codecs codeop collections colorsys compileall compression concurrent configparser contextlib
	contextvars copy copyreg crypt csv ctypes curses dataclasses datetime dbm decimal difflib dis
	distutils doctest dummy_threading email encodings ensurepip enum errno faulthandler fcntl filecmp
	fileinput fnmatch formatter fractions ftplib functools gc genericpath getopt getpass gettext glob
	graphlib grp gzip hashlib heapq hmac html http idlelib imaplib imghdr imp importlib inspect io
	ipaddress itertools json keyword lib2to3 linecache locale logging lzma macpath mailbox mailcap
	marshal math mimetypes mmap modulefinder msilib msvcrt multiprocessing netrc nis nntplib nt ntpath
	nturl2path numbers opcode operator optparse os ossaudiodev parser pathlib pdb pickle pickletools
	pipes pkgutil platform plistlib poplib posix posixpath pprint profile profiling pstats pty pwd
	py_compile pyclbr pydoc pydoc_data pyexpat queue quopri random re readline reprlib resource
	rlcompleter runpy sched secrets select selectors shelve shlex shutil signal site smtpd smtplib
	sndhdr socket socketserver spwd sqlite3 ssl stat statistics string stringprep struct subprocess
	sunau symbol symtable sys sysconfig syslog tabnanny tarfile telnetlib tempfile termios textwrap this
	threading time timeit tkinter token tokenize tomllib trace traceback tracemalloc tty turtle
	turtledemo types typing unicodedata unittest urllib uu uuid venv warnings wave weakref webbrowser
	winreg winsound wsgiref xdrlib xml xmlrpc zipapp zipfile zipimport zlib zoneinfo`)

var nodeBuiltins = wordSet(`
	assert async_hooks buffer child_process cluster console constants crypto dgram diagnostics_channel
	dns domain events fs http http2 https inspector module net os path perf_hooks process punycode
	querystring readline repl stream string_decoder sys test timers tls trace_events tty url util v8 vm
	wasi worker_threads zlib`)

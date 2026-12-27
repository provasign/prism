package core

import (
	"context"
	"fmt"
	"os"
	"path"
	"sort"
	"strings"
)

// Changes a gate cannot judge, and has to name: source in a language that is
// not parsed, and an ignore file that takes code out of the index.

// notSeen lists what of a change the graph cannot show.
func (b *gitBase) notSeen(ctx context.Context, c *gitChanges) []string {
	return append(b.unparsed(c), b.newlyIgnored(ctx, c)...)
}

// unparsed names changed source files in languages Prism does not read.
// Build scripts (Gradle's are Groovy) are configuration and not named.
func (b *gitBase) unparsed(c *gitChanges) []string {
	byLang := map[string][]string{}
	for f := range c.status {
		ext := strings.ToLower(path.Ext(f))
		if lang, ok := unindexedCodeLanguages[ext]; ok && ext != ".gradle" && !isTestFilePath(f) {
			byLang[lang] = append(byLang[lang], f)
		}
	}
	var out []string
	for lang, files := range byLang {
		sort.Strings(files)
		out = append(out, fmt.Sprintf("%d changed file(s) in %s, which Prism does not parse: NOT checked (%s)", len(files), lang, namesUpTo(files, 3)))
	}
	sort.Strings(out)
	return out
}

// newlyIgnored names tracked source files that a changed ignore file takes
// out of the index: a call in one of them is a caller nothing lists, so a
// change could hide the code it breaks.
func (b *gitBase) newlyIgnored(ctx context.Context, c *gitChanges) []string {
	var out []string
	for f, st := range c.status {
		if name := path.Base(f); st == "D" || name != ".groveignore" && name != ".gitignore" {
			continue
		}
		base, err := b.show(ctx, f)
		if err != nil {
			out = append(out, err.Error())
			continue
		}
		dir := path.Dir(f)
		before, err := b.ignoredBy(ctx, dir, base)
		if err != nil {
			out = append(out, f+" changed, and what it takes out of the index could not be listed: "+err.Error())
			continue
		}
		now, err := os.ReadFile(path.Join(b.root, f))
		if err != nil {
			out = append(out, f+": "+err.Error())
			continue
		}
		after, err := b.ignoredBy(ctx, dir, now)
		if err != nil {
			out = append(out, f+" changed, and what it takes out of the index could not be listed: "+err.Error())
			continue
		}
		var hidden []string
		for g := range after {
			if !before[g] && languageOfFile(g) != "" {
				hidden = append(hidden, g)
			}
		}
		if len(hidden) > 0 {
			sort.Strings(hidden)
			out = append(out, fmt.Sprintf("%s now leaves out %d tracked source file(s): calls in them were NOT checked (%s)", f, len(hidden), namesUpTo(hidden, 3)))
		}
	}
	sort.Strings(out)
	return out
}

// ignoredBy lists the tracked files under dir that the patterns of an ignore
// file there match, relative to the root.
func (b *gitBase) ignoredBy(ctx context.Context, dir string, patterns []byte) (map[string]bool, error) {
	set := map[string]bool{}
	if len(patterns) == 0 {
		return set, nil
	}
	patterns = anchorPatterns(patterns, path.Clean(b.prefix+dir))
	tmp, err := os.CreateTemp("", "prism-ignore-")
	if err != nil {
		return nil, err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(patterns); err != nil {
		tmp.Close()
		return nil, err
	}
	if err := tmp.Close(); err != nil {
		return nil, err
	}
	out, err := gitOutput(ctx, b.root, "ls-files", "-c", "-i", "-z", "--exclude-from="+tmp.Name(), "--", ".")
	if err != nil {
		return nil, err
	}
	for _, f := range strings.Split(string(out), "\x00") {
		if f != "" {
			set[f] = true
		}
	}
	return set, nil
}

// anchorPatterns rewrites a directory's ignore patterns as the same rules
// written at the top of the repository.
func anchorPatterns(patterns []byte, dir string) []byte {
	if dir == "." || dir == "" {
		return patterns
	}
	var out []string
	for _, l := range strings.Split(string(patterns), "\n") {
		l = strings.TrimRight(l, "\r")
		if strings.TrimSpace(l) == "" || strings.HasPrefix(l, "#") {
			continue
		}
		not := ""
		if strings.HasPrefix(l, "!") {
			not, l = "!", l[1:]
		}
		if strings.Contains(strings.TrimSuffix(l, "/"), "/") {
			l = "/" + dir + "/" + strings.TrimPrefix(l, "/")
		} else {
			l = "/" + dir + "/**/" + l
		}
		out = append(out, not+l)
	}
	return []byte(strings.Join(out, "\n") + "\n")
}

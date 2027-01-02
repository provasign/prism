package core

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

func impactFixtureText(callers, evidenceLen int) string {
	var b strings.Builder
	b.WriteString("// A.m — change-impact: many site(s)\ncompleteness: closed\ncallers (" + fmt.Sprint(callers) + "):\n")
	for i := 0; i < callers; i++ {
		fmt.Fprintf(&b, "  Caller%d.run  src/main/java/com/example/deep/pkg/File%d.java:%d\n", i, i%40, i+10)
		if evidenceLen > 0 {
			fmt.Fprintf(&b, "    %s\n", strings.Repeat("x", evidenceLen))
		}
	}
	return b.String()
}

func TestCompactImpactTextKeepsSmallAnswers(t *testing.T) {
	in := impactFixtureText(20, 40)
	if got := compactImpactAnswer(in); got != in {
		t.Error("an answer under budget must be unchanged")
	}
}

func TestCompactImpactTextDropsEvidenceFirst(t *testing.T) {
	in := impactFixtureText(300, 120) // ~60k with evidence, ~25k without
	got := compactImpactAnswer(in)
	if len(got) > impactTextBudget || !strings.Contains(got, "evidence lines omitted") {
		t.Fatalf("step 1 expected, got %d chars:\n%.300s", len(got), got)
	}
	for i := 0; i < 300; i++ {
		if !strings.Contains(got, fmt.Sprintf("Caller%d.run  ", i)) {
			t.Fatalf("site %d lost", i)
		}
	}
}

func TestCompactImpactTextGroupsThenCounts(t *testing.T) {
	in := impactFixtureText(900, 0) // ~80k of bare site lines
	got := compactImpactAnswer(in)
	if len(got) > impactTextBudget || !strings.Contains(got, "grouped per file") {
		t.Fatalf("step 2 expected, got %d chars:\n%.300s", len(got), got)
	}
	for i := 0; i < 900; i++ {
		if !strings.Contains(got, fmt.Sprintf("Caller%d.run:%d", i, i+10)) {
			t.Fatalf("site %d lost in grouping", i)
		}
	}
	big := compactImpactAnswer(impactFixtureText(5000, 0))
	if len(big) > impactTextBudget || !strings.Contains(big, "site count and line numbers") {
		t.Fatalf("line-number form expected, got %d chars", len(big))
	}
	for _, n := range []int{10, 2500, 5009} {
		if !strings.Contains(big, fmt.Sprintf(" %d", n)) {
			t.Fatalf("line %d missing from line-number form", n)
		}
	}
	huge := compactImpactAnswer(impactFixtureText(40000, 0))
	if len(huge) > impactTextBudget || !strings.Contains(huge, "per-file site counts only") {
		t.Fatalf("counts-only expected, got %d chars", len(huge))
	}
}

// The MCP renderer may group callers per file ("  path:" then "    Name  line N",
// evidence at 6 spaces). Dropping evidence must keep those site lines: an
// earlier version dropped every 4-space line and sent file names without sites.
func TestCompactImpactTextKeepsGroupedLayoutSites(t *testing.T) {
	var b strings.Builder
	b.WriteString("// A.m — change-impact: many site(s)\ncallers (600):\n")
	for f := 0; f < 60; f++ {
		fmt.Fprintf(&b, "  src/main/java/com/example/deep/pkg/File%d.java:\n", f)
		for i := 0; i < 10; i++ {
			fmt.Fprintf(&b, "    Caller%d_%d.run  line %d  [test]\n", f, i, i+1)
			fmt.Fprintf(&b, "      %d: %s\n", i+1, strings.Repeat("y", 60))
		}
	}
	got := compactImpactAnswer(b.String())
	if len(got) > impactTextBudget {
		t.Fatalf("over budget: %d", len(got))
	}
	for f := 0; f < 60; f++ {
		for i := 0; i < 10; i++ {
			if !strings.Contains(got, fmt.Sprintf("Caller%d_%d.run", f, i)) {
				t.Fatalf("grouped site Caller%d_%d lost:\n%.600s", f, i, got)
			}
		}
	}
	if strings.Contains(got, "yyyy") {
		t.Error("evidence lines should be dropped")
	}
}

// Over budget, the line partition's lists shrink to their counts before any
// evidence line is dropped.
func TestCompactImpactShrinksPartitionFirst(t *testing.T) {
	var b strings.Builder
	b.WriteString("callSitesByOverload:\n    a/B.java: 1:2, 3:4\n")
	b.WriteString("Every line naming value in this repository (whole word, 900): 1 in editSites above, 0 code line(s) naming something else, 0 string literal(s), 899 comment/doc line(s).\n")
	b.WriteString("comments/docs naming value (899):\n")
	for i := 0; i < 899; i++ {
		b.WriteString(fmt.Sprintf("  docs/f.md:%d: %s\n", i+1, strings.Repeat("value ", 10)))
	}
	b.WriteString("related (1; NOT in the change set):\n")
	got := compactImpactAnswer(b.String())
	for _, want := range []string{"    a/B.java: 1:2, 3:4", "comments/docs naming value (899): not listed, to fit one answer", "related (1;", "Every line naming value"} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, "docs/f.md:1:") || strings.Contains(got, "evidence lines omitted") {
		t.Errorf("partition list kept or evidence dropped:\n%s", got[:400])
	}
}

// Shortening an answer must not lose a site's name while a named form fits.
// The callers' lines come from the real renderer: the "[at line:col]" note
// added to them in v0.87.32 did not match the site pattern, so every caller of
// a large family was dropped as evidence and only its file header was left
// (guava ForwardingObject.delegate: 289 callers, agents rebuilt the names with
// scripts, 2026-12-23).
func TestShortenedImpactKeepsEveryCallerName(t *testing.T) {
	files := map[string]string{
		"go.mod": "module ex\n\ngo 1.22\n",
		// A long path makes the renderer pick the layout with a header per file.
		"internal/services/accounts/w.go": "package ex\n\ntype W struct{}\n\nfunc (W) Value(n int) int { return n }\n",
	}
	var names []string
	for f := 0; f < 6; f++ {
		var b strings.Builder
		b.WriteString("package ex\n")
		for c := 0; c < 10; c++ {
			name := fmt.Sprintf("caller%dx%d", f, c)
			names = append(names, name)
			fmt.Fprintf(&b, "\nfunc %s(w W) int {\n\treturn w.Value(%d)\n}\n", name, c)
		}
		files[fmt.Sprintf("internal/services/accounts/use%d.go", f)] = b.String()
	}
	full := callCompact(t, compactFixture(t, files), "change_impact", map[string]any{"name": "W.Value"})
	if strings.Count(full, "  [at ") != len(names) {
		t.Fatalf("fixture: want %d callers with a position note:\n%s", len(names), full)
	}
	if !strings.Contains(full, "\n    caller0x0  line ") {
		t.Fatalf("fixture: want the layout with a header per file:\n%s", full)
	}
	grouped := false
	for budget := len(full) - 1; ; budget -= 50 {
		got := compactImpactTextTo(full, budget)
		if strings.Contains(got, "caller names omitted") || strings.Contains(got, "per-file site counts only") {
			break
		}
		if len(got) > budget {
			t.Fatalf("budget %d: got %d characters", budget, len(got))
		}
		for _, n := range names {
			if !regexp.MustCompile(`\b` + n + `(?:  line \d+|  \S+:\d+|:\d+)`).MatchString(got) {
				t.Fatalf("budget %d of %d lost %s:\n%s", budget, len(full), n, got)
			}
		}
		grouped = grouped || strings.Contains(got, "sites grouped per file")
	}
	if !grouped {
		t.Error("the per-file form was never reached")
	}
}

// Notes that say how far to trust a site stay with it; only positions that
// editSites repeats go.
func TestShortenedImpactKeepsTrustNotes(t *testing.T) {
	text := "editSites (3 in 1 files; every occurrence this change touches, by file as path (count): line:col ...):\n  a.py (3): 4:9 9:9 12:3\n" +
		"callers (3):\n  a.py:\n    A.one  line 3  [at 4:9]\n    A.two  line 8  [by name at 9:9]\n    A.three  line 11  [test]  [itself calls the change set at 12:3]\n      evidence(" + strings.Repeat("x", 400) + ")\n"
	got := compactImpactTextTo(text, len(text)-300)
	for _, want := range []string{"A.one  line 3", "A.two  line 8  [by name at 9:9]", "A.three  line 11  [test]  [itself calls the change set at 12:3]"} {
		if !strings.Contains(got, want) {
			t.Errorf("lost %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, "evidence(x") {
		t.Errorf("evidence should go first:\n%s", got)
	}
}

// Before names go, a folder shared by many files is written once. Every file
// row must come back unchanged when its folder is put in front again
// (jackson JsonSerializer.serialize: 110 files under one long package path).
func TestShortenedImpactGroupsFoldersBeforeDroppingNames(t *testing.T) {
	const dir = "src/main/java/com/example/very/long/package/path/"
	var b strings.Builder
	b.WriteString("editSites (81 in 41 files; every occurrence this change touches, by file as path (count): line:col ...):\n")
	for f := 0; f < 40; f++ {
		fmt.Fprintf(&b, "  %s%s/F%d.java (2): %d:9 %d:9\n", dir, []string{"a", "b"}[f/20], f, f+10, f+90)
	}
	b.WriteString("  other/One.java (1): 7:3\ncallers (81):\n")
	for f := 0; f < 40; f++ {
		fmt.Fprintf(&b, "  C%d.run  %s%s/F%d.java:%d\n  C%d.stop  %s%s/F%d.java:%d  [test]\n",
			f, dir, []string{"a", "b"}[f/20], f, f+10, f, dir, []string{"a", "b"}[f/20], f, f+90)
	}
	b.WriteString("  One.go  other/One.java:7\nfamilyCompleteness: closed\n")
	perFile := groupImpactSites(strings.Split(b.String(), "\n"), siteNames)

	got := compactImpactTextTo(b.String(), len(perFile)-500)
	if !strings.Contains(got, "grouped per folder") || len(got) > len(perFile)-500 {
		t.Fatalf("folder form expected within budget, got %d characters:\n%.400s", len(got), got)
	}
	var back []string
	folder := ""
	for _, l := range strings.Split(got, "\n")[1:] {
		switch {
		case strings.HasPrefix(l, "    "):
			back = append(back, "  "+folder+strings.TrimSpace(l))
		case strings.HasPrefix(l, "  ") && strings.HasSuffix(l, "/"):
			folder = strings.TrimSpace(l)
		default:
			back = append(back, l)
		}
	}
	if r := strings.Join(back, "\n"); r != perFile {
		t.Errorf("rows changed by folder grouping:\n%s\n--- want\n%s", r, perFile)
	}
	if !strings.Contains(got, "  other/One.java (1): 7:3") {
		t.Error("a folder with one file should keep its full path")
	}
}

func compactImpactAnswer(text string) string { return new(Handler).compactImpact(text) }

// whatever the limit, an answer that says it lists the sites lists all of
// them: read back from each form, the names and lines are those of the full one.
func TestShortenedImpactListsEverySiteAtEveryBudget(t *testing.T) {
	const a, c = "src/main/java/com/example/one/", "src/main/java/com/example/two/"
	type site struct{ file, name, line, notes string }
	var sites []site
	for f := 0; f < 30; f++ {
		dir, class := []string{a, c}[f%2], fmt.Sprintf("Forwarding%d", f)
		file := dir + class + ".java"
		for i, name := range []string{class + ".size", class + ".get", class + ".Inner.get", class + ".<anonymous@9:3>.run", class + ".Inner.<lambda@4:1.2>", class, class + ".size"} {
			s := site{file, name, strconv.Itoa(10 + i*7), ""}
			if i%3 == 1 {
				s.notes = "  (via " + class + ")  [test]  [at 4:9, 5:1]"
			}
			sites = append(sites, s)
		}
	}
	var b strings.Builder
	fmt.Fprintf(&b, "// T.m: %d edit site(s)\neditSites (%d in 30 files; every occurrence this change touches, by file as path (count): line:col ...):\n", len(sites), len(sites))
	for i := 0; i < len(sites); i += 7 {
		fmt.Fprintf(&b, "  %s (7): 1:1 2:1 3:1 4:1 5:1 6:1 7:1\n", sites[i].file)
	}
	fmt.Fprintf(&b, "callers (%d):\n", len(sites))
	for _, s := range sites {
		fmt.Fprintf(&b, "  %s  %s:%s%s\n    evidence(%s: x:1)\n", s.name, s.file, s.line, s.notes, strings.Repeat("y", 60))
	}
	b.WriteString("familyCompleteness: closed\n")
	full := b.String()
	forms := map[string]bool{}
	for budget := len(full); budget > 500; budget -= 97 {
		got := compactImpactTextTo(full, budget)
		note, _, _ := strings.Cut(got, "\n")
		if budget == len(full) {
			note = "full"
		}
		forms[note] = true
		if strings.Contains(note, "site counts only") {
			continue
		}
		if strings.Contains(note, "caller names omitted") {
			// No names, and still every line number ("t" marks a test).
			nums := regexp.MustCompile(` \d+t?\b`).FindAllString(got[strings.Index(got, "callers (")+10:], -1)
			if len(nums) != len(sites) || len(got) > budget {
				t.Fatalf("limit %d: %d line numbers of %d, %d characters", budget, len(nums), len(sites), len(got))
			}
			continue
		}
		if len(got) > budget {
			t.Fatalf("limit %d: %d characters", budget, len(got))
		}
		if c := impactListCounts(got); c["callers"] != [2]int{len(sites), len(sites)} || c["editSites"] != [2]int{len(sites), len(sites)} {
			t.Fatalf("limit %d, %s: lists hold %v", budget, note, c)
		}
		back := map[string]int{}
		folder, file := "", ""
		_, callers, _ := strings.Cut(got, "callers (")
		for _, l := range strings.Split(callers, "\n")[1:] {
			if m := impactSiteLine.FindStringSubmatch(l); m != nil {
				back[m[2]+" "+m[1]+" "+m[3]]++
				continue
			}
			if strings.HasPrefix(l, "  ") && strings.HasSuffix(l, "/") {
				folder = strings.TrimSpace(l)
				continue
			}
			m := regexp.MustCompile(`^(  (?:  )?)([^\s:]+): (.*)$`).FindStringSubmatch(l)
			if m == nil {
				continue
			}
			if file = m[2]; len(m[1]) == 4 {
				file = folder + file
			}
			class := ""
			for _, w := range strings.Fields(impactSiteNotes.ReplaceAllString(m[3], "")) {
				if i := strings.Index(w, ".{"); i > 0 {
					class, w = w[:i+1], w[i+2:]
				}
				end := strings.HasSuffix(w, "}")
				w = strings.TrimSuffix(w, "}")
				i := strings.LastIndexByte(w, ':')
				back[file+" "+class+w[:i]+" "+w[i+1:]]++
				if end {
					class = ""
				}
			}
		}
		for _, s := range sites {
			if back[s.file+" "+s.name+" "+s.line] != 1 {
				t.Fatalf("limit %d, %s: %v is there %d times\n%s", budget, note, s, back[s.file+" "+s.name+" "+s.line], got)
			}
		}
	}
	if len(forms) < 9 {
		t.Errorf("forms seen: %v", forms)
	}
}

// A form that lost sites is not given with the words that every site is there.
func TestImpactListsWhole(t *testing.T) {
	full := "callers (3):\n  A.a  x/A.java:1\n  A.b  x/A.java:2  [test]\n  B.c  x/B.java:3\n"
	for form, want := range map[string]bool{
		full: true,
		"callers (3):\n  x/\n    A.java: A.{a:1 b:2 [test]}\n    B.java: B.c:3\n": true,
		"callers (3):\n  x/\n": false,
		"callers (3):\n  x/A.java: A.a:1 A.b:2 [by name at 7:7, 8:8]\n": false,
	} {
		if got := impactListsWhole(full, form); got != want {
			t.Errorf("%v, want %v:\n%s", got, want, form)
		}
	}
}

// The reader's limit is applied to the full answer, once. Shortened to one
// limit and then to a smaller one, files under a folder were lost.
func TestImpactIsShortenedOnceToTheReadersLimit(t *testing.T) {
	text := impactFixtureText(900, 1)
	for _, limit := range []int{0, 27500, impactTextBudget, 90000} {
		want := limit
		if limit == 0 || limit > impactTextBudget {
			want = impactTextBudget
		}
		if got := (&Handler{AnswerBudget: limit}).compactImpact(text); got != compactImpactTextTo(text, want) || strings.Count(got, "to fit one answer") > 1 {
			t.Errorf("limit %d: %.300s", limit, got)
		}
	}
}

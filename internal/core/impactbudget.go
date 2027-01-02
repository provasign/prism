package core

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

// impactTextBudget bounds one change_impact answer. Claude Code refuses a tool
// result past ~25k tokens and saves it to a file the agent rarely opens: a
// 6-method jackson batch (58.8k characters) and hono Hono.request (77k) both
// went that way on 2026-10-11 and the agents grepped instead. Past the budget
// the answer is shortened in steps that keep every site: evidence lines go
// first, then sites are grouped per file and then per folder, and only then do
// sites lose their names, and last their line numbers.
const impactTextBudget = 36000

// Site lines in the two change_impact layouts (graphtext.go): flat
// "  Name  path:line" and, under a "  path:" header, grouped "    Name  line N".
// Either may end in "  (via X)" and any number of "  [...]" notes: "[test]",
// "[at 4:9]", "[by name at 4:9]", "[itself calls the change set at 4:9]".
// Evidence and signature lines are indented 4 (flat) or 6 (grouped) and never
// match these. A new note must stay bracketed at the end of the line, or the
// steps below take the site for evidence and drop it.
var (
	impactSiteLine    = regexp.MustCompile(`^  (\S+)  (\S+):(\d+)((?:  \(via [^)]*\))?(?:  \[[^\]]*\])*)$`)
	impactGroupedSite = regexp.MustCompile(`^    (\S+)  line (\d+)((?:  \(via [^)]*\))?(?:  \[[^\]]*\])*)$`)
	impactGroupHeader = regexp.MustCompile(`^  (\S+):$`)
	// impactResolvedAt is the note giving compiler-resolved call positions.
	// editSites lists the same positions; name-matched ones ("[by name at")
	// say how far to trust the site, so they stay.
	impactResolvedAt = regexp.MustCompile(`  \[at [0-9:, ]+\]`)
)

// dropImpactEvidence removes evidence/signature lines and keeps every site.
func dropImpactEvidence(text string) []string {
	var kept []string
	for _, l := range strings.Split(text, "\n") {
		if strings.HasPrefix(l, "    ") && !impactGroupedSite.MatchString(l) {
			continue
		}
		kept = append(kept, l)
	}
	return kept
}

// compactImpact shortens a change_impact answer once, from the full text, to
// what the reader's host shows. Once only: the shortened forms are not input
// for these steps. Until v2.30.4 the CLI shortened to impactTextBudget and then
// again to the limit of Claude Code's shell; the second time took the files
// under each folder for evidence and dropped them, and the answer still said
// that every site is listed (guava ForwardingObject.delegate: 517 sites, 8 left).
func (h *Handler) compactImpact(text string) string {
	if h.AnswerBudget > 0 && h.AnswerBudget < impactTextBudget {
		return compactImpactTextTo(text, h.AnswerBudget)
	}
	return compactImpactTextTo(text, impactTextBudget)
}

// compactImpactTextTo gives the longest form that fits. A form that keeps the
// names is given only when its lists hold as many sites as the headers say.
func compactImpactTextTo(text string, budget int) string {
	if len(text) <= budget {
		return text
	}
	// Step 0: the line partition below editSites is the least needed part:
	// its lists shrink to their counts, least useful first, before any
	// evidence goes (gson JsonWriter.value lost its per-overload call
	// positions to it, 2026-10-18 replay).
	for _, title := range partitionShrinkOrder {
		text = shrinkPartitionGroup(text, title)
		if len(text) <= budget {
			return text
		}
	}
	// Step 1: drop evidence/signature lines, keep every site line.
	kept := dropImpactEvidence(text)
	step1 := strings.Join(kept, "\n")
	note1 := "// evidence lines omitted to fit one answer; every site is listed\n"
	fits := func(form string) bool { return len(form) <= budget && impactListsWhole(text, form) }
	if fits(note1 + step1) {
		return note1 + step1
	}
	// Step 1b: the resolved call positions beside each caller repeat editSites.
	if strings.Contains(text, "editSites (") {
		for i, l := range kept {
			if impactSiteLine.MatchString(l) || impactGroupedSite.MatchString(l) {
				kept[i] = impactResolvedAt.ReplaceAllString(l, "")
			}
		}
		step1 = strings.Join(kept, "\n")
		note1 = "// evidence lines and the call positions beside callers omitted to fit one answer; every site is listed, every position is in editSites\n"
		if fits(note1 + step1) {
			return note1 + step1
		}
	}
	// Step 2: group sites per file (path: Name:line ...).
	grouped := groupImpactSites(kept, siteNames)
	note2 := "// evidence omitted and sites grouped per file (path: Name:line ...) to fit one answer\n"
	if fits(note2 + grouped) {
		return note2 + grouped
	}
	// Step 2b: the same rows with each folder written once. A deep package path
	// repeated over many files can cost more than the names it pushes out
	// (jackson JsonSerializer.serialize: 110 files under one 45-character prefix).
	folders := groupImpactFolders(grouped)
	note2b := "// evidence omitted and sites grouped per folder, then file (folder/ then file: Name:line ...) to fit one answer\n"
	if fits(note2b + folders) {
		return note2b + folders
	}
	// Step 2c: and each class once per file: "Forwarding.{size:107 stats:112}".
	classes := groupImpactFolders(groupImpactClasses(grouped))
	note2c := "// evidence omitted and sites grouped per folder, file and class (folder/ then file: Class.{name:line ...} ...) to fit one answer\n"
	if fits(note2c + classes) {
		return note2c + classes
	}
	// Step 2d: a position in editSites without its column. The line finds the
	// place to edit; a name that is left out costs a search.
	classes = dropEditColumns(classes)
	note2d := "// evidence and the columns in editSites omitted and sites grouped per folder, file and class (folder/ then file: Class.{name:line ...} ...) to fit one answer\n"
	if fits(note2d + classes) {
		return note2d + classes
	}
	// Step 3: per file, line numbers only (path (n): line line ...).
	lines := groupImpactFolders(groupImpactSites(kept, siteLines))
	note3 := "// evidence and caller names omitted to fit one answer: per file, the site count and line numbers\n"
	if len(lines)+len(note3) <= budget {
		return note3 + lines
	}
	// Step 4: per-file counts.
	return "// too many sites for one answer: per-file site counts only; change_impact on one name, or search with paths, lists a file's sites\n" +
		groupImpactFolders(groupImpactSites(kept, siteCounts))
}

// impactFileRow is one file's row in the grouped forms, in editSites
// ("  dir/F.java (2): 4:9 9:9"), a caller list ("  dir/F.java: A.one:3") or
// counts alone ("  dir/F.java (2)").
var impactFileRow = regexp.MustCompile(`^  ([^\s:]+/)([^\s/:]+(?:(?: \(\d+\))?: .*| \(\d+\)))$`)

// groupImpactFolders writes a folder shared by several file rows of one list
// once, with its files indented under it, the layout search answers use. A
// folder with a single row keeps its full path. Every row is kept.
func groupImpactFolders(text string) string {
	var out, order []string
	rows := map[string][]string{}
	flush := func() {
		for _, dir := range order {
			if len(rows[dir]) == 1 {
				out = append(out, "  "+dir+rows[dir][0])
				continue
			}
			out = append(out, "  "+dir)
			for _, r := range rows[dir] {
				out = append(out, "    "+r)
			}
		}
		order, rows = nil, map[string][]string{}
	}
	for _, l := range strings.Split(text, "\n") {
		if m := impactFileRow.FindStringSubmatch(l); m != nil {
			if _, seen := rows[m[1]]; !seen {
				order = append(order, m[1])
			}
			rows[m[1]] = append(rows[m[1]], m[2])
			continue
		}
		flush()
		out = append(out, l)
	}
	flush()
	return strings.Join(out, "\n")
}

// impactNamedRow is a file's row in the lists that name their sites.
var impactNamedRow = regexp.MustCompile(`^(  [^\s:]+: )(\S+:\d+.*)$`)

// impactNamedSite is one site of such a row: its name, its line, its notes.
var impactNamedSite = regexp.MustCompile(`(\S+):(\d+)((?: \(via [^)]*\))?(?: \[[^\]]*\])*)(?: |$)`)

// groupImpactClasses writes the class of sites that follow each other in a
// file once, and a note that all of them have, like [test], once behind them. A
// site without a class, or alone in its class, stays as it is.
func groupImpactClasses(text string) string {
	lines := strings.Split(text, "\n")
	for i, l := range lines {
		row := impactNamedRow.FindStringSubmatch(l)
		if row == nil {
			continue
		}
		var out []string
		var held [][2]string // "name:line" and its notes
		class := ""
		flush := func() {
			if len(held) > 0 {
				out = append(out, class+"."+impactClassSites(held))
			}
			class, held = "", nil
		}
		for _, m := range impactNamedSite.FindAllStringSubmatch(row[2], -1) {
			dot := strings.LastIndexByte(m[1], '.')
			if dot <= 0 || strings.HasSuffix(m[1], ">") { // <anonymous@a.b> and <lambda>
				flush()
				out = append(out, m[1]+":"+m[2]+m[3])
				continue
			}
			if c := m[1][:dot]; c != class {
				flush()
				class = c
			}
			held = append(held, [2]string{m[1][dot+1:] + ":" + m[2], m[3]})
		}
		flush()
		lines[i] = row[1] + strings.Join(out, " ")
	}
	return strings.Join(lines, "\n")
}

func impactClassSites(held [][2]string) string {
	if len(held) == 1 {
		return held[0][0] + held[0][1]
	}
	shared := held[0][1]
	for _, h := range held {
		if h[1] != shared {
			shared = ""
		}
	}
	parts := make([]string, len(held))
	for i, h := range held {
		if parts[i] = h[0]; shared == "" {
			parts[i] += h[1]
		}
	}
	return "{" + strings.Join(parts, " ") + "}" + shared
}

var (
	impactEditPositions = regexp.MustCompile(`^( +[^\s:]+ \(\d+\): )(\d+:\d+(?: \d+:\d+)*)$`)
	impactColumn        = regexp.MustCompile(`:\d+`)
)

// dropEditColumns leaves "45 72 77" of "45:40 72:12 77:12" in editSites.
func dropEditColumns(text string) string {
	lines := strings.Split(text, "\n")
	for i, l := range lines {
		if m := impactEditPositions.FindStringSubmatch(l); m != nil {
			lines[i] = m[1] + impactColumn.ReplaceAllString(m[2], "")
		}
	}
	return strings.Join(lines, "\n")
}

var (
	// impactListHeader is a list's first line, with how many sites it has.
	impactListHeader = regexp.MustCompile(`^(editSites|declarations|family|callers|supers|declaringTypes) \((\d+)\b`)
	impactEditRow    = regexp.MustCompile(`^(?:  \S+:|   )\d+:\d+: `) // editSites with the code beside them
	impactListRow    = regexp.MustCompile(`^ +[^\s:]+(?: \(\d+\))?: (.*)$`)
	impactRowSite    = regexp.MustCompile(`(?:^| )(?:[^\s\[(]*:)?\d+`)
	impactSiteNotes  = regexp.MustCompile(` \[[^\]]*\]| \(via [^)]*\)`)
)

// impactListsWhole reports whether form lists every site that the headers of
// its lists count. It reads the form as its reader does and knows nothing of
// how it was made. A list that is short in full already is not form's fault.
func impactListsWhole(full, form string) bool {
	was := impactListCounts(full)
	for name, c := range impactListCounts(form) {
		if c[1] < c[0] && (was[name][1] == 0 || c[1] < was[name][1]) {
			return false
		}
	}
	return true
}

// impactListCounts gives, for each list, the sites its header counts and the
// sites on the lines below it.
func impactListCounts(text string) map[string][2]int {
	out := map[string][2]int{}
	list, folder := "", false
	for _, l := range strings.Split(text, "\n") {
		// Rows are indented twice as far under a folder; elsewhere a line
		// that far in is evidence.
		if !strings.HasPrefix(l, "    ") {
			folder = strings.HasPrefix(l, "  ") && strings.HasSuffix(l, "/")
		}
		if !strings.HasPrefix(l, " ") {
			list = ""
			if m := impactListHeader.FindStringSubmatch(l); m != nil {
				list = m[1]
				n, _ := strconv.Atoi(m[2])
				out[list] = [2]int{n, 0}
			}
			continue
		}
		if list == "" {
			continue
		}
		c := out[list]
		if impactSiteLine.MatchString(l) || impactGroupedSite.MatchString(l) || impactEditRow.MatchString(l) {
			c[1]++
		} else if m := impactListRow.FindStringSubmatch(l); m != nil && (folder || !strings.HasPrefix(l, "    ")) {
			c[1] += len(impactRowSite.FindAllString(impactSiteNotes.ReplaceAllString(m[1], ""), -1))
		}
		out[list] = c
	}
	return out
}

type siteForm int

const (
	siteNames siteForm = iota
	siteLines
	siteCounts
)

func groupImpactSites(lines []string, form siteForm) string {
	var out []string
	var order []string
	sites := map[string][]string{}
	flush := func() {
		for _, p := range order {
			switch form {
			case siteCounts:
				out = append(out, fmt.Sprintf("  %s (%d)", p, len(sites[p])))
			case siteLines:
				nums := make([]string, len(sites[p]))
				for i, e := range sites[p] {
					nums[i] = siteLineNumber(e)
				}
				out = append(out, fmt.Sprintf("  %s (%d): %s", p, len(nums), strings.Join(nums, " ")))
			default:
				out = append(out, fmt.Sprintf("  %s: %s", p, strings.Join(sites[p], " ")))
			}
		}
		order, sites = nil, map[string][]string{}
	}
	add := func(path, entry string) {
		if _, seen := sites[path]; !seen {
			order = append(order, path)
		}
		sites[path] = append(sites[path], entry)
	}
	header := ""
	for _, l := range lines {
		if m := impactSiteLine.FindStringSubmatch(l); m != nil {
			header = ""
			add(m[2], m[1]+":"+m[3]+strings.ReplaceAll(m[4], "  ", " "))
			continue
		}
		if m := impactGroupHeader.FindStringSubmatch(l); m != nil {
			header = m[1]
			continue
		}
		if m := impactGroupedSite.FindStringSubmatch(l); m != nil && header != "" {
			add(header, m[1]+":"+m[2]+strings.ReplaceAll(m[3], "  ", " "))
			continue
		}
		flush()
		header = ""
		out = append(out, l)
	}
	flush()
	return strings.Join(out, "\n")
}

// siteLineNumber takes "Name:123 [test]" and returns "123" (or "123t" for a
// test site, so tests stay distinguishable in the line-number form).
func siteLineNumber(entry string) string {
	head := entry
	if i := strings.IndexByte(head, ' '); i >= 0 {
		head = head[:i]
	}
	n := head[strings.LastIndexByte(head, ':')+1:]
	if strings.Contains(entry, "[test]") {
		n += "t"
	}
	return n
}

// partitionShrinkOrder: the line-partition group titles (othermentions.go),
// least useful first.
var partitionShrinkOrder = []string{"comments/docs naming ", "code naming another ", "string literals naming ", "unconfirmed: names ", "other declarations named "}

var partitionCount = regexp.MustCompile(` \((\d+)(?:, by file)?\):`)

// shrinkPartitionGroup replaces the list under a partition group title by
// its count.
func shrinkPartitionGroup(text, title string) string {
	lines := strings.Split(text, "\n")
	out := make([]string, 0, len(lines))
	skip := false
	for _, l := range lines {
		if skip && strings.HasPrefix(l, "  ") {
			continue
		}
		skip = false
		if strings.HasPrefix(l, title) {
			if strings.HasPrefix(title, "other declarations") {
				l = l[:strings.Index(l, ":")] + ": not listed, to fit one answer"
			} else if m := partitionCount.FindStringSubmatchIndex(l); m != nil {
				l = l[:m[1]] + " not listed, to fit one answer"
			}
			skip = true
		}
		out = append(out, l)
	}
	return strings.Join(out, "\n")
}

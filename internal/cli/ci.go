package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"sort"
	"strings"

	"github.com/provasign/prism/v2/internal/config"
	"github.com/provasign/prism/v2/internal/core"
	"github.com/provasign/prism/v2/internal/trust"
)

// ciSchemaVersion versions `prism ci --format json`.
const ciSchemaVersion = 1

// ciFinding is one fact the gate reports, with its location.
type ciFinding struct {
	Kind    string `json:"kind"` // missed_site | arch
	File    string `json:"file"`
	Line    int    `json:"line"`
	Symbol  string `json:"symbol,omitempty"`
	Message string `json:"message"`
}

// ciReport is the gate's answer.
type ciReport struct {
	SchemaVersion int         `json:"schemaVersion"`
	Base          string      `json:"base"`
	Verdict       string      `json:"verdict"` // pass | review | fail | degraded
	FailOn        []string    `json:"failOn"`
	Findings      []ciFinding `json:"findings"`
	// Unverified lists what the change alters and Prism could not check.
	// Any entry makes a pass a review.
	Unverified []string `json:"unverified,omitempty"`
	// Notes are about the gate itself: settings it did not take, lists it
	// could not make.
	Notes        []string         `json:"notes,omitempty"`
	Degraded     []string         `json:"degraded,omitempty"`
	Trust        string           `json:"trust"`
	Impact       []map[string]any `json:"impact"`
	Tests        map[string]any   `json:"tests,omitempty"`
	ChangedFiles []string         `json:"changedFiles"`
}

// cmdCI is the PR/CI gate (MKT-01): one command that indexes, runs verify,
// change-impact --diff and test-plan against a base, and reports facts with
// site lists. No LLM, no style review, no risk score.
//
// Exit: 1 when a finding kind in ci_fail_on is present, 3 when the answer
// stands but compiler-backed analysis did not run, else 0. What could not be
// verified is listed and makes the verdict "review"; it fails the gate when
// ci_fail_on names "unverified".
// Settings come from the BASE revision's prism.yaml: a pull request must not
// be able to switch its own gate off, nor delete the rule it breaks.
func cmdCI(args []string) int {
	dir, dirSet := ".", false
	base := "HEAD"
	format := "text"
	it := newArgIter("ci", args)
	for it.next() {
		switch it.Flag {
		case "--base":
			v, err := it.value()
			if err != nil {
				return usageError(err)
			}
			base = v
		case "--format":
			v, err := it.choice("text", "github", "sarif", "json")
			if err != nil {
				return usageError(err)
			}
			format = v
		case "--json":
			format = "json"
		case "--untrusted":
			trust.SetOverride(trust.Untrusted)
		case "--trusted":
			trust.SetOverride(trust.Trusted)
		default:
			return it.unknown()
		}
	}
	for _, a := range it.Pos {
		if err := positionalDir("ci", &dir, &dirSet, a); err != nil {
			return usageError(err)
		}
	}
	root := mustAbs(dir)
	if err := requireDir(root); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return exitUsage
	}
	atBase, err := core.SettingsAt(context.Background(), root, base)
	if err != nil {
		fmt.Fprintln(os.Stderr, "ci:", err)
		if errors.Is(err, core.ErrGitBase) {
			return exitUsage
		}
		return exitInternal
	}
	failOn, notes := ciFailOn(atBase, base)
	cfg, client, err := newClient(root)
	if err != nil {
		fmt.Fprintln(os.Stderr, "ci:", err)
		return exitInternal
	}
	defer client.Shutdown()
	rep := ciReport{SchemaVersion: ciSchemaVersion, Base: base, FailOn: failOn, Findings: []ciFinding{},
		Trust: trust.For(root).String(), Impact: []map[string]any{}}
	idx, err := client.Index(context.Background(), root)
	if err != nil {
		fmt.Fprintln(os.Stderr, "ci: index:", err)
		return exitInternal
	}
	for _, r := range idx.Readiness {
		rep.Degraded = append(rep.Degraded, r.Language+": "+r.Problem+" (fix: "+r.Fix+")")
	}
	rep.Notes = append(notes, ciArchRules(cfg, atBase, base)...)
	h := core.NewHandler(cfg, root, client)
	vout, err := h.Do(core.VerifyRequest{Base: base})
	if err != nil {
		fmt.Fprintln(os.Stderr, prefixOnce("ci", err))
		return exitInternal
	}
	v := toMap(vout)
	for _, f := range anySliceCLI(v["changedFiles"]) {
		rep.ChangedFiles = append(rep.ChangedFiles, fmt.Sprint(f))
	}
	for _, ms := range anySliceCLI(v["missedSites"]) {
		m, _ := ms.(map[string]any)
		rep.Findings = append(rep.Findings, ciFinding{
			Kind: "missed_site", File: fmt.Sprint(m["file"]), Line: jsonInt(m["line"]), Symbol: fmt.Sprint(m["symbol"]),
			Message: fmt.Sprintf("%v: %v", m["becauseOf"], m["detail"]),
		})
	}
	for _, av := range anySliceCLI(v["archIntroduced"]) {
		m, _ := av.(map[string]any)
		edge, _ := m["edge"].(map[string]any)
		sites := anySliceCLI(edge["sites"])
		file, line := "", 0
		if len(sites) > 0 {
			s, _ := sites[0].(map[string]any)
			file, line = fmt.Sprint(s["fromFile"]), jsonInt(s["fromLine"])
		}
		rep.Findings = append(rep.Findings, ciFinding{
			Kind: "arch", File: file, Line: line,
			Message: fmt.Sprintf("architecture rule %v: %v -> %v (%d site(s), weakest evidence %v)", m["rule"], edge["from"], edge["to"], len(sites), m["minTier"]),
		})
	}
	for _, u := range anySliceCLI(v["unverifiedSeeds"]) {
		rep.Unverified = append(rep.Unverified, fmt.Sprint(u))
	}
	if lv, _ := v["linkedVerdict"].(string); lv != "" {
		rep.Unverified = append(rep.Unverified, lv+" — prism verify --base "+base+" lists them")
	}
	if dout, derr := h.Do(core.ChangeImpactDiffRequest{Base: base}); derr != nil {
		rep.Notes = append(rep.Notes, "the impact and the tests to run could not be listed: "+derr.Error())
	} else {
		d := toMap(dout)
		for _, c := range anySliceCLI(d["changes"]) {
			if cm, ok := c.(map[string]any); ok {
				rep.Impact = append(rep.Impact, cm)
			}
		}
		if t, ok := d["tests"].(map[string]any); ok {
			rep.Tests = t
		}
	}
	sort.SliceStable(rep.Findings, func(i, j int) bool {
		a, b := rep.Findings[i], rep.Findings[j]
		if a.File != b.File {
			return a.File < b.File
		}
		return a.Line < b.Line
	})
	code := rep.decide()
	switch format {
	case "json":
		printJSON(rep)
	case "sarif":
		printJSON(ciSARIF(rep))
	case "github":
		ciGitHub(rep)
	default:
		fmt.Print(ciText(rep))
	}
	return code
}

// decide sets the verdict and gives the exit code.
func (r *ciReport) decide() int {
	fails := len(r.Unverified) > 0 && ciHas(r.FailOn, "unverified")
	for _, f := range r.Findings {
		fails = fails || ciHas(r.FailOn, f.Kind)
	}
	switch {
	case fails:
		r.Verdict = "fail"
		return exitFinding
	case len(r.Degraded) > 0:
		r.Verdict = "degraded"
		return exitDegraded
	case len(r.Unverified) > 0:
		r.Verdict = "review"
	default:
		r.Verdict = "pass"
	}
	return exitOK
}

func ciHas(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

// ciFailOn is the base revision's ci_fail_on: missed_site and arch when it
// has none. A name that is no finding kind is reported, and the kinds a gate
// starts with stay on: a misspelled one used to leave a gate that never
// failed.
func ciFailOn(atBase *config.Config, base string) (kinds, notes []string) {
	def := []string{"missed_site", "arch"}
	if atBase == nil || atBase.CIFailOn == nil {
		return def, nil
	}
	kinds = []string{}
	var unknown []string
	add := func(k string) {
		if !ciHas(kinds, k) {
			kinds = append(kinds, k)
		}
	}
	for _, k := range atBase.CIFailOn {
		switch k {
		case "missed_sites", "missed_site":
			add("missed_site")
		case "arch", "unverified":
			add(k)
		case "none", "":
		default:
			unknown = append(unknown, k)
		}
	}
	if len(unknown) == 0 {
		return kinds, nil
	}
	for _, k := range def {
		add(k)
	}
	return kinds, []string{fmt.Sprintf("ci_fail_on in %s:prism.yaml names %s, which is no finding kind (missed_sites, arch, unverified, none); the gate fails on %s",
		base, strings.Join(unknown, ", "), strings.Join(kinds, ", "))}
}

// ciArchRules puts the base revision's architecture rules in force beside
// the working tree's own, and says which of them the change took out.
func ciArchRules(cfg, atBase *config.Config, base string) []string {
	if atBase == nil {
		return nil
	}
	key := func(rule string) string { return strings.Join(strings.Fields(rule), "") }
	have := map[string]bool{}
	for _, rule := range cfg.ArchDeny {
		have[key(rule)] = true
	}
	var notes []string
	for _, rule := range atBase.ArchDeny {
		if have[key(rule)] {
			continue
		}
		have[key(rule)] = true
		cfg.ArchDeny = append(cfg.ArchDeny, rule)
		notes = append(notes, fmt.Sprintf("this change removes the architecture rule %q; it was still checked, since settings come from %s", rule, base))
	}
	return notes
}

func ciText(r ciReport) string {
	var b strings.Builder
	unverified := ""
	if n := len(r.Unverified); n > 0 {
		unverified = fmt.Sprintf("%d change(s) not verified; ", n)
	}
	fmt.Fprintf(&b, "prism ci vs %s: %s (%d finding(s); %sfails on %s; trust %s)\n", r.Base, r.Verdict, len(r.Findings), unverified, ciKinds(r.FailOn), r.Trust)
	for _, n := range r.Notes {
		fmt.Fprintf(&b, "note: %s\n", n)
	}
	for _, d := range r.Degraded {
		fmt.Fprintf(&b, "degraded: %s\n", d)
	}
	for _, f := range r.Findings {
		fmt.Fprintf(&b, "%s:%d: %s: %s\n", f.File, f.Line, f.Kind, f.Message)
	}
	for _, u := range r.Unverified {
		fmt.Fprintf(&b, "not verified: %s\n", u)
	}
	if len(r.Impact) > 0 {
		fmt.Fprintf(&b, "impact: %d changed symbol(s); prism change-impact --diff --base %s lists their sites\n", len(r.Impact), r.Base)
	}
	if t := r.Tests; t != nil {
		fmt.Fprintf(&b, "tests: run first %d file(s), %v transitive, %v for safety; prism test-plan --base %s lists them\n",
			len(anySliceCLI(t["runFirst"])), t["transitive"], t["safetyFiles"], r.Base)
	}
	return b.String()
}

// ciKinds is ci_fail_on for a reader.
func ciKinds(kinds []string) string {
	if len(kinds) == 0 {
		return "nothing"
	}
	return strings.Join(kinds, ", ")
}

// ciGitHub writes workflow annotations to stdout and a Markdown summary to
// $GITHUB_STEP_SUMMARY (stdout when unset).
func ciGitHub(r ciReport) {
	for _, f := range r.Findings {
		level := "warning"
		if ciHas(r.FailOn, f.Kind) {
			level = "error"
		}
		fmt.Printf("::%s file=%s,line=%d,title=prism %s::%s\n", level, ghEscape(f.File), f.Line, f.Kind, ghEscape(f.Message))
	}
	for _, n := range r.Notes {
		fmt.Printf("::warning title=prism ci::%s\n", ghEscape(n))
	}
	if n := len(r.Unverified); n > 0 {
		level := "warning"
		if ciHas(r.FailOn, "unverified") {
			level = "error"
		}
		// One annotation: a job shows ten, and the summary has them all.
		fmt.Printf("::%s title=prism not verified::%s\n", level, ghEscape(fmt.Sprintf("%d change(s) could not be verified; the job summary lists them", n)))
	}
	var md strings.Builder
	fmt.Fprintf(&md, "## prism ci: %s\n\n", r.Verdict)
	fmt.Fprintf(&md, "Base `%s`, %d changed file(s), trust %s. Fails on: %s.\n\n", r.Base, len(r.ChangedFiles), r.Trust, ciKinds(r.FailOn))
	for _, n := range r.Notes {
		fmt.Fprintf(&md, "> %s\n\n", n)
	}
	if len(r.Degraded) > 0 {
		md.WriteString("**Compiler-backed analysis did not run** for:\n\n")
		for _, d := range r.Degraded {
			fmt.Fprintf(&md, "- %s\n", d)
		}
		md.WriteString("\n")
	}
	if len(r.Findings) == 0 {
		md.WriteString("No missed sites and no new architecture violations.\n")
	} else {
		md.WriteString("| Kind | Site | Finding |\n|---|---|---|\n")
		for _, f := range r.Findings {
			fmt.Fprintf(&md, "| %s | `%s:%d` | %s |\n", f.Kind, f.File, f.Line, strings.ReplaceAll(f.Message, "|", "\\|"))
		}
	}
	if len(r.Unverified) > 0 {
		fmt.Fprintf(&md, "\n**Not verified (%d)** — check these by hand:\n\n", len(r.Unverified))
		for _, u := range r.Unverified {
			fmt.Fprintf(&md, "- %s\n", u)
		}
	}
	if len(r.Impact) > 0 {
		fmt.Fprintf(&md, "\n<details><summary>Impact of %d changed symbol(s)</summary>\n\n", len(r.Impact))
		for _, c := range r.Impact {
			fmt.Fprintf(&md, "- `%v` (%v): %v\n", c["symbol"], c["file"], c["reason"])
		}
		md.WriteString("\n</details>\n")
	}
	if p := os.Getenv("GITHUB_STEP_SUMMARY"); p != "" {
		if f, err := os.OpenFile(p, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644); err == nil {
			_, _ = f.WriteString(md.String())
			_ = f.Close()
			return
		}
	}
	fmt.Print(md.String())
}

func ghEscape(s string) string {
	return strings.NewReplacer("%", "%25", "\r", "%0D", "\n", "%0A", ":", "%3A", ",", "%2C").Replace(s)
}

// ciSARIF renders the findings as SARIF 2.1.0 for code scanning: one rule
// per finding kind.
func ciSARIF(r ciReport) map[string]any {
	rules := []map[string]any{
		{"id": "missed_site", "shortDescription": map[string]any{"text": "A site the change requires was not edited"}},
		{"id": "arch", "shortDescription": map[string]any{"text": "The change adds a dependency an architecture rule denies"}},
	}
	results := make([]map[string]any, 0, len(r.Findings))
	for _, f := range r.Findings {
		level := "warning"
		if ciHas(r.FailOn, f.Kind) {
			level = "error"
		}
		line := f.Line
		if line < 1 {
			line = 1
		}
		results = append(results, map[string]any{
			"ruleId": f.Kind, "level": level, "message": map[string]any{"text": f.Message},
			"locations": []map[string]any{{"physicalLocation": map[string]any{
				"artifactLocation": map[string]any{"uri": f.File},
				"region":           map[string]any{"startLine": line},
			}}},
		})
	}
	run := map[string]any{
		"tool":    map[string]any{"driver": map[string]any{"name": "prism", "informationUri": "https://github.com/provasign/prism", "rules": rules}},
		"results": results,
	}
	// What was not verified has no line to show it on, so it is not a result.
	var notices []map[string]any
	for _, text := range append(append([]string{}, r.Notes...), r.Unverified...) {
		notices = append(notices, map[string]any{"level": "warning", "message": map[string]any{"text": text}})
	}
	if len(notices) > 0 {
		run["invocations"] = []map[string]any{{"executionSuccessful": true, "toolExecutionNotifications": notices}}
	}
	return map[string]any{
		"version": "2.1.0",
		"$schema": "https://json.schemastore.org/sarif-2.1.0.json",
		"runs":    []map[string]any{run},
	}
}

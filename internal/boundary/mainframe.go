package boundary

import (
	"path"
	"regexp"
	"sort"
	"strings"
)

// Mainframe programs are read as text: COBOL is not in the index. A
// program meets others through a call by name, a queue, a table or a
// transaction, and the name is most often in a data item:
//
//	05 LIT-ADDTPGM  PIC X(8) VALUE 'COTRTUPC'.
//	EXEC CICS XCTL PROGRAM (LIT-ADDTPGM) … END-EXEC
//
// So the values an item is given, by VALUE and by MOVE, are followed. An
// item with no value in the program or its copybooks is a gap.
//
// What a program does belongs to the program: every call in the file is
// reached from it (ReachedFrom, Reaches), since there is no call graph.

// ProgramKey is the boundary key of a program that others call by name.
func ProgramKey(name string) string { return "program:" + strings.ToLower(name) }

// TransactionKey is the boundary key of a CICS transaction.
func TransactionKey(id string) string { return "transaction:" + strings.ToLower(id) }

// IsProgramKey reports whether a key names a program or a transaction.
func IsProgramKey(key string) bool {
	return strings.HasPrefix(key, "program:") || strings.HasPrefix(key, "transaction:")
}

// MainframeFiles lists a checkout's COBOL, copybook, JCL and CICS
// definition files.
func MainframeFiles(root string) []string {
	return trackedFiles(root, ".cbl", ".CBL", ".cob", ".COB", ".cobol", ".cpy", ".CPY", ".dcl", ".DCL", ".jcl", ".JCL", ".prc", ".csd", ".CSD", ".mqsc", ".MQSC", ".ddl", ".DDL")
}

func mainframeKind(file string) string {
	switch strings.ToLower(path.Ext(file)) {
	case ".cbl", ".cob", ".cobol":
		return "cobol"
	case ".cpy", ".dcl":
		return "copy"
	case ".jcl", ".prc", ".csd":
		return "jcl"
	}
	return ""
}

var (
	cobProgram   = regexp.MustCompile(`(?i)\bPROGRAM-ID\s*\.\s*['"]?([A-Z0-9][A-Z0-9$#@\-]*)`)
	cobValue     = regexp.MustCompile(`(?i)(?:^|\s)\d\d\s+([A-Z0-9][A-Z0-9\-]*)\b[^.]*?\bVALUES?\s+(?:IS\s+|ARE\s+)?['"]([^'"]*)['"]`)
	cobMoveLit   = regexp.MustCompile(`(?i)\bMOVE\s+['"]([^'"]*)['"]\s+TO\s+([A-Z0-9][A-Z0-9\-]*(?:\s+(?:OF|IN)\s+[A-Z0-9\-]+)?(?:\s*,?\s+[A-Z0-9][A-Z0-9\-]*)*)`)
	cobMove      = regexp.MustCompile(`(?i)\bMOVE\s+([A-Z][A-Z0-9\-]*)(?:\s*\([^)]*\))?(?:\s+(?:OF|IN)\s+[A-Z0-9\-]+)?\s+TO\s+([A-Z0-9][A-Z0-9\-]*)`)
	cobCopy      = regexp.MustCompile(`(?i)\bCOPY\s+['"]?([A-Z0-9$#@\-]+)|\bEXEC\s+SQL\s+INCLUDE\s+([A-Z0-9$#@\-]+)`)
	cobCall      = regexp.MustCompile(`(?i)(?:^|\s)CALL\s+(['"][^'"]+['"]|[A-Z0-9][A-Z0-9\-]*)`)
	jclNote      = regexp.MustCompile(`(?m)^//\*.*$`)
	cobCICS      = regexp.MustCompile(`(?is)\bEXEC\s+CICS\s+(LINK|XCTL|LOAD|START|RUN\s+TRANSID)\b(.*?)\bEND-EXEC`)
	cobSQL       = regexp.MustCompile(`(?is)\bEXEC\s+SQL\b(.*?)\bEND-EXEC`)
	cicsProgram  = regexp.MustCompile(`(?i)\bPROGRAM\s*\(\s*([^()]+(?:\([^)]*\))?)\s*\)`)
	cicsTransid  = regexp.MustCompile(`(?i)\bTRANSID\s*\(\s*([^)]+?)\s*\)`)
	cobParagraph = regexp.MustCompile(`(?m)^ ?([A-Z0-9][A-Z0-9\-]*)(?:\s+SECTION)?\s*\.\s*$`)
	jclPgm       = regexp.MustCompile(`(?im)^//\S*\s+EXEC\s+PGM=([A-Z0-9$#@]+)`)
	jclRun       = regexp.MustCompile(`(?i)\bRUN\s+PROGRAM\s*\(\s*([A-Z0-9$#@]+)\s*\)`)
	jclIMS       = regexp.MustCompile(`(?im)^//\S*\s+EXEC\s+PGM=DFSRRC00\s*,\s*(?:\n//\s+)?PARM=\(?'?(?:BMP|DLI|DBB|MSG|IFP)\s*,\s*([A-Z0-9$#@]+)`)
	csdDefine    = regexp.MustCompile(`(?i)\bDEFINE\s+(TRANSACTION|PROGRAM)\s*\(\s*([A-Z0-9$#@]+)\s*\)`)
	mqName       = regexp.MustCompile(`^[A-Za-z0-9._/%]+$`)
	mqDefine     = regexp.MustCompile(`(?i)\bDEFINE\s+(?:QLOCAL|QREMOTE|QALIAS)\s*\(\s*'?([A-Z0-9._]+)'?\s*\)`)
	mqProcess    = regexp.MustCompile(`(?i)\bDEFINE\s+PROCESS\s*\(\s*'?([A-Z0-9._]+)'?\s*\)`)
	mqTrigProc   = regexp.MustCompile(`(?i)\bPROCESS\s*\(\s*'?([A-Z0-9._]+)'?\s*\)`)
	mqAppl       = regexp.MustCompile(`(?i)\bAPPLICID\s*\(\s*'?([A-Z0-9._]+)'?\s*\)`)
)

var csdOther = regexp.MustCompile(`(?i)\bDEFINE\s+[A-Z0-9]+\s*\(`)

// systemPrograms are programs of the operating system and its products.
var systemPrograms = regexp.MustCompile(`(?i)^(?:IEF|IEB|IEW|IDC|IKJ|IGY|DFH|DFS|DSN|CEE|CSQ|ICE|SORT|ASMA|SDSF|IEV|IGZ|ADRDSSU|BPX|FTP|IRX|AMASPZAP|HEWL|LINKEDIT|ILBO|ISR|EQA|AOP|JVM|ASA|FEK|ELAX|CSF|EDC|MQ|CBLTDLI|AIBTDLI|PLITDLI|DSNTIA|DSNTIAR|DSNALI|DSNRLI|DSNHLI|DSNELI|FILE|CKTI|CSMT|CCDSC)`)

// cobolText is a program's text in one column layout: sequence numbers and
// the identification area are blanked, comment lines emptied. The layout
// is fixed unless the file is plainly written free.
func cobolText(lines []string) string {
	free := false
	for _, l := range lines[:min(len(lines), 60)] {
		if strings.Contains(strings.ToUpper(l), ">>SOURCE") && strings.Contains(strings.ToUpper(l), "FREE") {
			free = true
		}
		if t := strings.ToUpper(l); strings.HasPrefix(t, "IDENTIFICATION DIVISION") || strings.HasPrefix(t, "ID DIVISION") {
			free = true
		}
	}
	var b strings.Builder
	for _, l := range lines {
		l = strings.TrimRight(strings.ReplaceAll(l, "\t", "        "), "\r")
		if free {
			if t := strings.TrimSpace(l); !strings.HasPrefix(t, "*>") && !strings.HasPrefix(t, "*") {
				b.WriteString(l)
			}
			b.WriteByte('\n')
			continue
		}
		if len(l) > 72 {
			l = l[:72]
		}
		if len(l) > 6 && l[6] != '*' && l[6] != '/' {
			b.WriteString(l[6:])
		}
		b.WriteByte('\n')
	}
	return b.String()
}

type cobolProgram struct {
	name, file string
	text       string
	values     map[string][]string // a data item -> the values it is given
	moves      map[string][]string // a data item -> the items moved to it
	copies     []string
	line       int
}

type mainframeScan struct {
	res      Result
	copybook map[string]*cobolProgram // by name: its values only
	programs []*cobolProgram
	known    map[string]bool
}

// Mainframe finds what COBOL programs, JCL and CICS definitions of a
// repository call, take and send, and the programs others can call.
func Mainframe(files []string, read func(string) []string) Result {
	m := &mainframeScan{copybook: map[string]*cobolProgram{}, known: map[string]bool{}}
	var jcl []string
	for _, f := range files {
		kind := mainframeKind(f)
		if kind == "" {
			continue
		}
		lines := read(f)
		if lines == nil || m.res.tooLong(f, lines, 200000) {
			continue
		}
		switch kind {
		case "jcl":
			jcl = append(jcl, f)
		case "copy":
			c := &cobolProgram{file: f, text: cobolText(lines)}
			c.items()
			m.copybook[strings.ToUpper(strings.TrimSuffix(path.Base(f), path.Ext(f)))] = c
		case "cobol":
			p := &cobolProgram{file: f, text: cobolText(lines)}
			loc := cobProgram.FindStringSubmatchIndex(p.text)
			if loc == nil {
				continue
			}
			p.name = strings.ToUpper(p.text[loc[2]:loc[3]])
			p.line = 1 + strings.Count(p.text[:loc[2]], "\n")
			p.items()
			m.programs = append(m.programs, p)
			m.known[p.name] = true
		}
	}
	for _, p := range m.programs {
		m.program(p)
	}
	for _, f := range jcl {
		m.definitions(f, strings.Join(read(f), "\n"))
	}
	for _, f := range files {
		if e := strings.ToLower(path.Ext(f)); e == ".mqsc" {
			m.definitions(f, strings.Join(read(f), "\n"))
		}
	}
	m.res.sort()
	return m.res
}

func (p *cobolProgram) items() {
	p.values, p.moves = map[string][]string{}, map[string][]string{}
	add := func(m map[string][]string, k, v string) {
		k = strings.ToUpper(k)
		for _, x := range m[k] {
			if x == v {
				return
			}
		}
		if len(m[k]) < 40 || k == "FILLER" && len(m[k]) < 400 {
			m[k] = append(m[k], v)
		}
	}
	for _, x := range cobValue.FindAllStringSubmatch(p.text, -1) {
		add(p.values, x[1], strings.TrimSpace(x[2]))
	}
	for _, x := range cobMoveLit.FindAllStringSubmatch(p.text, -1) {
		for _, to := range strings.FieldsFunc(x[2], func(r rune) bool { return r == ' ' || r == ',' || r == '\n' }) {
			if up := strings.ToUpper(to); up == "MOVE" || up == "IF" || up == "PERFORM" || up == "EXEC" || up == "OF" || up == "IN" || up == "ELSE" || up == "END-IF" {
				break
			}
			add(p.values, to, strings.TrimSpace(x[1]))
		}
	}
	for _, x := range cobMove.FindAllStringSubmatch(p.text, -1) {
		if from := strings.ToUpper(x[1]); from != "SPACES" && from != "SPACE" && from != "ZEROS" && from != "ZERO" && from != "LOW-VALUES" && from != "FUNCTION" {
			add(p.moves, x[2], from)
		}
	}
	for _, x := range cobCopy.FindAllStringSubmatch(p.text, -1) {
		p.copies = append(p.copies, strings.ToUpper(x[1]+x[2]))
	}
}

// given lists the values an expression may hold: a literal, or what the
// program and its copybooks put in the item.
func (m *mainframeScan) given(p *cobolProgram, expr string) []string {
	expr = strings.TrimSpace(expr)
	if len(expr) > 1 && (expr[0] == '\'' || expr[0] == '"') {
		return []string{strings.TrimSpace(strings.Trim(expr, `'"`))}
	}
	if i := strings.IndexAny(expr, " (\n"); i > 0 {
		expr = expr[:i]
	}
	seen := map[string]bool{}
	var out []string
	var walk func(item string)
	walk = func(item string) {
		item = strings.ToUpper(item)
		if seen[item] || len(seen) > 60 {
			return
		}
		seen[item] = true
		from := []*cobolProgram{p}
		for _, c := range p.copies {
			if b := m.copybook[c]; b != nil {
				from = append(from, b)
			}
		}
		for _, x := range from {
			for _, v := range x.values[item] {
				if v != "" {
					out = append(out, v)
				}
			}
			for _, y := range x.moves[item] {
				walk(y)
			}
		}
	}
	walk(expr)
	sort.Strings(out)
	return out
}

// listed are the programs of a table a menu picks from: an item of a group
// that redefines a list of literals. Which one is called is known only
// when it runs; that it is one of these is written.
func (m *mainframeScan) listed(p *cobolProgram, item string) []string {
	from := []*cobolProgram{p}
	for _, c := range p.copies {
		if b := m.copybook[c]; b != nil {
			from = append(from, b)
		}
	}
	declared := regexp.MustCompile(`(?i)(?:^|\s)\d\d\s+` + regexp.QuoteMeta(item) + `\b`)
	for _, x := range from {
		if !declared.MatchString(x.text) || !strings.Contains(strings.ToUpper(x.text), "REDEFINES") {
			continue
		}
		var out []string
		for _, v := range x.values["FILLER"] {
			if v = strings.ToUpper(v); m.known[v] {
				out = append(out, v)
			}
		}
		return out
	}
	return nil
}

func (m *mainframeScan) program(p *cobolProgram) {
	line := func(at int) int { return 1 + strings.Count(p.text[:at], "\n") }
	start := len(m.res.Endpoints)
	key := ProgramKey(p.name)
	m.res.Endpoints = append(m.res.Endpoints, Endpoint{Role: Serves, Path: "program " + p.name, Key: key, Framework: "cobol", File: p.file, Line: p.line, From: p.name})
	body := p.text
	if i := strings.Index(strings.ToUpper(body), "PROCEDURE DIVISION"); i >= 0 {
		body = strings.Repeat(" ", 0) + body[i:]
	}
	off := len(p.text) - len(body)
	seen := map[string]bool{}
	add := func(at int, role, k, name, via, target string) {
		e := Endpoint{Role: role, Path: name, Key: k, Framework: via, Target: target, File: p.file, Line: line(at), From: p.name}
		if para := paragraph(p.text, at); para != "" {
			e.From = p.name + "." + para
		}
		if id := role + k + "\x00" + itoa(e.Line) + via; !seen[id] {
			seen[id] = true
			m.res.Endpoints = append(m.res.Endpoints, e)
		}
	}
	gap := func(at int, why string) { m.res.Gaps = append(m.res.Gaps, Gap{File: p.file, Line: line(at), Why: why}) }
	call := func(at int, expr, via string) {
		names := m.given(p, expr)
		if i := strings.IndexByte(expr, '('); len(names) == 0 && i > 0 {
			names = m.listed(p, strings.TrimSpace(expr[:i]))
		}
		found := false
		for _, n := range names {
			n = strings.ToUpper(strings.TrimSpace(n))
			if n == p.name || systemPrograms.MatchString(n) || len(n) > 8 && !m.known[n] || strings.ContainsAny(n, " .,/*") {
				found = found || n == p.name || systemPrograms.MatchString(n)
				continue
			}
			found = true
			add(at, Calls, ProgramKey(n), "program "+n, via, "")
		}
		if !found {
			gap(at, "a program called by a name that is not written out")
		}
	}
	for _, x := range cobCall.FindAllStringSubmatchIndex(body, -1) {
		call(off+x[2], body[x[2]:x[3]], "cobol-call")
	}
	for _, x := range cobCICS.FindAllStringSubmatchIndex(p.text, -1) {
		verb, args := strings.ToUpper(p.text[x[2]:x[3]]), p.text[x[4]:x[5]]
		if a := cicsProgram.FindStringSubmatch(args); a != nil && verb != "LOAD" {
			call(x[2], a[1], "cics-"+strings.ToLower(verb))
		} else if a := cicsTransid.FindStringSubmatch(args); a != nil {
			ids := m.given(p, a[1])
			for _, id := range ids {
				if len(id) <= 4 {
					add(x[2], Calls, TransactionKey(id), "transaction "+strings.ToUpper(id), "cics-start", "")
				}
			}
			if len(ids) == 0 {
				gap(x[2], "a transaction started by a name that is not written out")
			}
		}
	}
	for _, x := range cobSQL.FindAllStringSubmatchIndex(p.text, -1) {
		sql := p.text[x[2]:x[3]]
		if strings.HasPrefix(strings.ToUpper(strings.TrimSpace(sql)), "INCLUDE") {
			continue
		}
		spaced := strings.ReplaceAll(sql, "\n", " \n") // a line ends a word
		for _, u := range tablesOfSQL(spaced) {
			u.at -= strings.Count(spaced[:u.at], "\n")
			target := ""
			if u.schema != "" {
				target = "schema " + strings.ToLower(u.schema)
			}
			if u.mode == "create" || strings.HasPrefix(u.table, ":") {
				continue
			}
			add(x[2]+min(u.at, len(sql)-1), Calls, TableKey(u.table), "table "+strings.ToUpper(u.table), "db2 "+u.mode, target)
		}
	}
	m.queues(p, add, gap)
	// All of it is the program's.
	for i := start; i < len(m.res.Endpoints); i++ {
		e := &m.res.Endpoints[i]
		if e.Role != Calls {
			continue
		}
		for j := start; j < len(m.res.Endpoints); j++ {
			s := &m.res.Endpoints[j]
			if s.Role != Serves {
				continue
			}
			if len(e.ReachedFrom) < MaxReachedFrom {
				e.ReachedFrom = append(e.ReachedFrom, s.Key)
			} else {
				e.MoreReachedFrom++
			}
			if len(s.Reaches) < MaxReaches {
				s.Reaches = append(s.Reaches, Outcall{Key: e.Key, Target: e.Target, File: e.File, Line: e.Line})
			} else if IsTableKey(e.Key) {
				s.MoreTables++
			} else {
				s.MoreReaches++
			}
		}
	}
}

// paragraph is the paragraph of the procedure division an offset is in.
func paragraph(text string, at int) string {
	i := strings.Index(strings.ToUpper(text), "PROCEDURE DIVISION")
	if i < 0 || at < i {
		return ""
	}
	name := ""
	for _, x := range cobParagraph.FindAllStringSubmatch(text[i:at], -1) {
		switch strings.ToUpper(x[1]) {
		case "EXIT", "GOBACK", "CONTINUE", "END-IF", "END-EVALUATE", "END-PERFORM", "END-EXEC", "DIVISION":
		default:
			name = x[1]
		}
	}
	return name
}

var (
	mqOpen    = regexp.MustCompile(`(?i)\bCALL\s+(?:['"](MQOPEN|MQPUT1)['"]|(W?S?-?MQOPEN|W?S?-?MQPUT1))`)
	mqObject  = regexp.MustCompile(`(?i)\bMOVE\s+(['"][^'"]*['"]|[A-Z0-9][A-Z0-9\-]*)(?:\s+(?:OF|IN)\s+[A-Z0-9\-]+)?\s+TO\s+[A-Z0-9\-]*(?:MQOD-OBJECTNAME|OBJECTNAME)\b`)
	mqOption  = regexp.MustCompile(`(?i)\bMQOO-(INPUT|OUTPUT|BROWSE)`)
	mqTrigger = regexp.MustCompile(`(?i)\bMQTM-QNAME\b`)
)

// queues reads MQOPEN and MQPUT1: the queue is what was last moved to the
// object descriptor's name, the direction the options say.
func (m *mainframeScan) queues(p *cobolProgram, add func(at int, role, k, name, via, target string), gap func(int, string)) {
	last := 0
	for _, x := range mqOpen.FindAllStringSubmatchIndex(p.text, -1) {
		window := p.text[last:x[0]]
		verb := strings.ToUpper(p.text[x[0]:x[1]])
		var obj []int
		for _, o := range mqObject.FindAllStringSubmatchIndex(window, -1) {
			obj = o
		}
		if obj == nil { // set further up, or in a paragraph of its own
			window, last = p.text[:x[0]], 0
			for _, o := range mqObject.FindAllStringSubmatchIndex(window, -1) {
				obj = o
			}
		}
		if obj == nil {
			gap(x[0], "a queue or topic whose name is not written out")
			last = x[1]
			continue
		}
		expr := window[obj[2]:obj[3]]
		role := Calls
		if opts := mqOption.FindAllStringSubmatch(window[obj[1]:], -1); opts != nil && !strings.Contains(verb, "PUT1") {
			if o := strings.ToUpper(opts[len(opts)-1][1]); o != "OUTPUT" {
				role = Serves
			}
		}
		found := false
		for _, q := range m.given(p, expr) {
			q = strings.TrimSpace(q)
			if len(q) > 2 && mqName.MatchString(q) {
				found = true
				add(x[0], role, TopicKey(q), "topic "+q, "ibm-mq", "")
			}
		}
		if !found {
			if mqTrigger.MatchString(p.text) && role == Serves {
				gap(x[0], "a queue named by its trigger: the queue manager's definitions say which")
			} else {
				gap(x[0], "a queue or topic whose name is not written out")
			}
		}
		last = x[1]
	}
}

// definitions reads JCL steps, CICS transactions and MQ triggers.
func (m *mainframeScan) definitions(file, text string) {
	line := func(at int) int { return 1 + strings.Count(text[:at], "\n") }
	for _, re := range []*regexp.Regexp{jclPgm, jclRun, jclIMS} {
		for _, x := range re.FindAllStringSubmatchIndex(text, -1) {
			if n := strings.ToUpper(text[x[2]:x[3]]); !systemPrograms.MatchString(n) {
				m.res.Endpoints = append(m.res.Endpoints, Endpoint{Role: Calls, Path: "program " + n, Key: ProgramKey(n), Framework: "jcl", File: file, Line: line(x[2]), From: strings.TrimSuffix(path.Base(file), path.Ext(file))})
			}
		}
	}
	// SQL in a job's own input creates tables.
	if strings.EqualFold(path.Ext(file), ".jcl") {
		sql := jclNote.ReplaceAllStringFunc(text, func(m string) string { return strings.Repeat(" ", len(m)) })
		for _, u := range tablesOfSQL(sql) {
			if u.mode == "create" {
				e := Endpoint{Role: Serves, Path: "table " + u.table, Key: TableKey(u.table), Framework: "jcl", File: file, Line: line(u.at)}
				if u.schema != "" {
					e.Target = "schema " + strings.ToLower(u.schema)
				}
				m.res.Endpoints = append(m.res.Endpoints, e)
			}
		}
	}
	tran := func(id, prog string, at int) {
		id, prog = strings.ToUpper(id), strings.ToUpper(prog)
		if systemPrograms.MatchString(prog) {
			return
		}
		m.res.Endpoints = append(m.res.Endpoints, Endpoint{Role: Serves, Path: "transaction " + id, Key: TransactionKey(id), Framework: "cics", File: file, Line: line(at), From: prog,
			Reaches: []Outcall{{Key: ProgramKey(prog), File: file, Line: line(at)}}},
			Endpoint{Role: Calls, Path: "program " + prog, Key: ProgramKey(prog), Framework: "cics-transaction", File: file, Line: line(at), From: "transaction " + id, ReachedFrom: []string{TransactionKey(id)}})
	}
	defs := csdDefine.FindAllStringSubmatchIndex(text, -1)
	for i, x := range defs {
		end := len(text)
		if i+1 < len(defs) {
			end = defs[i+1][0]
		}
		kind, name, rest := strings.ToUpper(text[x[2]:x[3]]), text[x[4]:x[5]], text[x[1]:end]
		if j := csdOther.FindStringIndex(rest); j != nil {
			rest = rest[:j[0]] // a definition of another kind
		}
		if p := cicsProgram.FindStringSubmatch(rest); p != nil && kind == "TRANSACTION" {
			tran(name, p[1], x[4])
		} else if t := cicsTransid.FindStringSubmatch(rest); t != nil && kind == "PROGRAM" {
			tran(t[1], name, x[4])
		}
	}
	// A triggered queue starts a transaction or a program.
	appl := map[string]string{}
	procs := mqProcess.FindAllStringSubmatchIndex(text, -1)
	statement := func(at int) string {
		end := len(text)
		if i := regexp.MustCompile(`(?i)\n\s*DEFINE\s`).FindStringIndex(text[at:]); i != nil {
			end = at + i[0]
		}
		return text[at:end]
	}
	for _, x := range procs {
		if a := mqAppl.FindStringSubmatch(statement(x[1])); a != nil {
			appl[strings.ToUpper(text[x[2]:x[3]])] = strings.ToUpper(a[1])
		}
	}
	for _, x := range mqDefine.FindAllStringSubmatchIndex(text, -1) {
		q, st := text[x[2]:x[3]], statement(x[1])
		p := mqTrigProc.FindStringSubmatch(st)
		if p == nil || appl[strings.ToUpper(p[1])] == "" {
			continue
		}
		app := appl[strings.ToUpper(p[1])]
		k, name := ProgramKey(app), "program "+app
		if len(app) <= 4 {
			k, name = TransactionKey(app), "transaction "+app
		}
		m.res.Endpoints = append(m.res.Endpoints, Endpoint{Role: Serves, Path: "topic " + q, Key: TopicKey(q), Framework: "mq-trigger", File: file, Line: line(x[2]), From: app,
			Reaches: []Outcall{{Key: k, File: file, Line: line(x[2])}}},
			Endpoint{Role: Calls, Path: name, Key: k, Framework: "mq-trigger", File: file, Line: line(x[2]), From: q, ReachedFrom: []string{TopicKey(q)}})
	}
}

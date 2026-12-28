package boundary

import (
	"path/filepath"
	"regexp"
	"strings"
)

// Two services can also meet in a database. A table is recorded as served
// where it is created and as called where it is read or written, under its
// name: "table:orders". A name is weak evidence: every shop has an
// "orders". So the database is recorded beside it wherever the code says
// which it is, two uses with different databases are never put together
// (SameDatabase), and tables are shown only to who asks about one.

// TableKey is the boundary key of a table, by its name without a schema.
func TableKey(name string) string { return "table:" + strings.ToLower(name) }

// IsTableKey reports whether a key names a table.
func IsTableKey(key string) bool { return strings.HasPrefix(key, "table:") }

// SameDatabase reports whether two uses of a table may be of one database.
// Each says "database x", from a connection, "schema y", from the SQL, or
// nothing. Only two of a kind can be compared.
func SameDatabase(a, b string) bool {
	ka, na, _ := strings.Cut(strings.ToLower(a), " ")
	kb, nb, _ := strings.Cut(strings.ToLower(b), " ")
	return na == "" || nb == "" || ka != kb || na == nb
}

// sqlUse is a table in a statement.
type sqlUse struct {
	table, schema, mode string // mode: "read", "write", "create"
	at                  int
}

const sqlName = `((?:[\[\x60"]?[A-Za-z_][\w$#]*[\]\x60"]?\.){0,2}[\[\x60"]?[A-Za-z_][\w$#]*[\]\x60"]?)`

var (
	sqlStart = regexp.MustCompile(`(?is)^\s*(?:SELECT\s.+?\sFROM\s|INSERT\s+(?:IGNORE\s+)?INTO\s|UPDATE\s+\S+(?:\s+\w+)?\s+SET\s|DELETE\s+FROM\s|MERGE\s+INTO\s|REPLACE\s+INTO\s|WITH\s+\w+.*?\sAS\s*\(|CREATE\s+(?:\w+\s+)?TABLE\s|DECLARE\s+\S+\s+(?:\w+\s+)*?CURSOR\s)`)
	sqlTable = regexp.MustCompile(`(?i)\b(FROM|JOIN|INTO|UPDATE|CREATE\s+(?:(?:GLOBAL|LOCAL|TEMPORARY|TEMP|UNLOGGED)\s+)*TABLE(?:\s+IF\s+NOT\s+EXISTS)?|ALTER\s+TABLE(?:\s+IF\s+EXISTS)?(?:\s+ONLY)?|DELETE\s+FROM|TRUNCATE\s+TABLE)\s+` + sqlName)
	sqlCTE   = regexp.MustCompile(`(?i)(?:\bWITH\s+(?:RECURSIVE\s+)?|,\s*)(\w+)\s*(?:\([^()]*\)\s*)?AS\s*\(`)
	sqlComma = regexp.MustCompile(`(?i)^(?:\s+(?:AS\s+)?[A-Za-z_]\w*)?\s*,\s*` + sqlName + `(?:\s|,|;|$)`)
	sqlNote  = regexp.MustCompile(`(?s)--[^\n]*|/\*.*?\*/`)
	sqlText  = regexp.MustCompile(`'(?:[^']|'')*'`)
	// A schema filled in when the script is run: <DB2ID>.customer, ${schema}.customer, &DB..CUSTOMER
	sqlOwner = regexp.MustCompile(`(?:<\w+>|\$\{[\w.\-]+\}|\{\{\s*[\w.\-]+\s*\}\}|&\w+\.|@\w+@)\.`)
)

// sqlNoTable are words that follow FROM or INTO and are no table.
var sqlNoTable = map[string]bool{"select": true, "dual": true, "set": true, "values": true, "table": true, "only": true, "lateral": true, "unnest": true,
	"where": true, "the": true, "a": true, "sysibm": true, "sysdummy1": true, "information_schema": true, "if": true, "exists": true, "generate_series": true, "of": true}

// tablesOfSQL lists the tables of one or more statements.
func tablesOfSQL(sql string) []sqlUse {
	// Byte for byte, so that an offset stays one into the text given.
	blank := func(m string) string {
		b := []byte(m)
		for i := range b {
			if b[i] != '\n' {
				b[i] = ' '
			}
		}
		return string(b)
	}
	sql = sqlOwner.ReplaceAllStringFunc(sql, blank)
	sql = sqlNote.ReplaceAllStringFunc(sql, blank)
	sql = sqlText.ReplaceAllStringFunc(sql, blank)
	cte := map[string]bool{}
	for _, m := range sqlCTE.FindAllStringSubmatch(sql, -1) {
		cte[strings.ToLower(m[1])] = true
	}
	var out []sqlUse
	for _, m := range sqlTable.FindAllStringSubmatchIndex(sql, -1) {
		word := strings.ToUpper(strings.Join(strings.Fields(sql[m[2]:m[3]]), " "))
		name := strings.Map(func(r rune) rune {
			if strings.ContainsRune("[]\"`", r) {
				return -1
			}
			return r
		}, sql[m[4]:m[5]])
		rest := strings.TrimLeft(sql[m[5]:], " \t\n")
		if strings.HasPrefix(sql[m[5]:], "-") || (strings.HasPrefix(rest, "(") && (word == "FROM" || word == "JOIN")) {
			continue // a cursor (FETCH FROM ACC-CURSOR), a function
		}
		if word == "UPDATE" && follows(sql[:m[2]], "FOR", "KEY", "ON") {
			continue // FOR UPDATE OF, ON DUPLICATE KEY UPDATE x
		}
		if strings.HasPrefix(strings.ToUpper(strings.TrimLeft(sql[max(0, m[2]-12):m[2]], " ")), "DISTINCT") {
			continue // IS DISTINCT FROM
		}
		schema := ""
		if i := strings.LastIndexByte(name, '.'); i >= 0 {
			schema, name = name[:i], name[i+1:]
			schema = schema[strings.LastIndexByte(schema, '.')+1:]
		}
		low := strings.ToLower(name)
		if sqlNoTable[low] || cte[low] || len(name) < 2 || strings.EqualFold(schema, "information_schema") || strings.EqualFold(schema, "sysibm") || strings.EqualFold(schema, "pg_catalog") {
			continue
		}
		mode := "write"
		switch {
		case word == "FROM" || word == "JOIN":
			mode = "read"
		case strings.HasPrefix(word, "CREATE"):
			mode = "create"
		}
		if word == "FROM" { // DELETE FROM x is matched by its FROM too
			if follows(sql[:m[2]], "DELETE") {
				mode = "write"
			}
		}
		out = append(out, sqlUse{name, schema, mode, m[4]})
		if word != "FROM" || mode != "read" {
			continue
		}
		// FROM policy p, claim c
		for at := m[5]; ; {
			x := sqlComma.FindStringSubmatchIndex(sql[at:])
			if x == nil {
				break
			}
			n := strings.Trim(sql[at+x[2]:at+x[3]], "[]\"`")
			sch := ""
			if i := strings.LastIndexByte(n, '.'); i >= 0 {
				sch, n = n[:i], n[i+1:]
			}
			if low := strings.ToLower(n); sqlNoTable[low] || cte[low] || len(n) < 2 {
				break
			}
			out = append(out, sqlUse{n, sch, "read", at + x[2]})
			at += x[3]
		}
	}
	return out
}

// follows reports whether what precedes a place ends in one of the words,
// in any case. Only its end is read: a dump of a database is one text with
// very many statements.
func follows(before string, words ...string) bool {
	before = strings.TrimRight(before, " \t\n")
	for _, w := range words {
		if len(before) >= len(w) && strings.EqualFold(before[len(before)-len(w):], w) {
			return true
		}
	}
	return false
}

// TableFiles lists a checkout's files outside its source that name tables:
// SQL scripts, MyBatis mappers, Liquibase change logs, Prisma schemas.
func TableFiles(root string) []string {
	var out []string
	for _, f := range trackedFiles(root, ".sql", ".ddl", ".xml", ".prisma") {
		if !testDir.MatchString("/"+f) && !isTestFile(f) && filepath.Base(f) != "pom.xml" {
			out = append(out, f)
		}
	}
	if len(out) > 5000 {
		out = out[:5000]
	}
	return out
}

type tableScan struct {
	*msgScan
	entities map[string]string // an entity's class -> its table
	dbs      map[string]string // a module -> "database x"
}

// Tables finds the tables a repository creates, maps, reads and writes.
func Tables(files, others []string, syms []Symbol, read func(file string) []string) Result {
	m := newMsgScan(files, syms, read)
	s := &tableScan{msgScan: m, entities: map[string]string{}, dbs: map[string]string{}}
	for _, name := range m.order {
		s.mapped(m.files[name])
	}
	for _, name := range m.order {
		s.queries(m.files[name])
	}
	for _, name := range others {
		lines := read(name)
		if lines == nil || m.res.tooLong(name, lines, 60000) {
			continue
		}
		s.document(name, strings.Join(lines, "\n"))
	}
	m.res.sort()
	return m.res
}

func (s *tableScan) use(file string, line int, table, schema, mode, via string, fn *Symbol) {
	table = strings.TrimSpace(table)
	if table == "" || strings.ContainsAny(table, "{}$ \x00") {
		return
	}
	e := Endpoint{Role: Calls, Path: "table " + table, Key: TableKey(table), Framework: via + " " + mode, File: file, Line: line}
	if mode == "create" {
		e.Role, e.Framework = Serves, via
	}
	if schema != "" && !strings.EqualFold(schema, "dbo") && !strings.EqualFold(schema, "public") {
		e.Target = "schema " + strings.ToLower(schema)
	} else {
		e.Target = s.database(file)
	}
	if fn != nil && !strings.HasPrefix(fn.Name, "<") {
		e.From, e.Symbol = fn.Qualified, fn.Key
	}
	if id := e.Role + e.Key + "\x00" + file + "\x00" + itoa(line) + e.Framework; !s.seen[id] {
		s.seen[id] = true
		s.res.Endpoints = append(s.res.Endpoints, e)
	}
}

var jdbcName = regexp.MustCompile(`^jdbc:\w+(?::\w+)*:(?://[^/]+/|@[^/]*[/:])?([\w\-]+)`)

// database is the database a module connects to, from its Spring
// configuration.
func (s *tableScan) database(file string) string {
	dir, ok := moduleOf(file)
	if !ok {
		return ""
	}
	if d, seen := s.dbs[dir]; seen {
		return d
	}
	s.dbs[dir] = ""
	for _, key := range []string{"spring.datasource.url", "spring.datasource.druid.url", "spring.datasource.hikari.jdbc-url", "spring.r2dbc.url"} {
		url := s.setting(file, key, "")
		if url == "" {
			continue
		}
		if m := jdbcName.FindStringSubmatch(strings.Replace(url, "r2dbc:", "jdbc:", 1)); m != nil && !strings.HasPrefix(url, "jdbc:h2") && !strings.HasPrefix(url, "jdbc:hsqldb") {
			s.dbs[dir] = "database " + strings.ToLower(m[1])
		}
	}
	return s.dbs[dir]
}

var (
	jpaEntity    = regexp.MustCompile(`@Entity\b`)
	jpaTable     = regexp.MustCompile(`@(?:Table|JoinTable|SecondaryTable|CollectionTable)\s*\(`)
	mybatisTable = regexp.MustCompile(`@TableName\s*\(`)
	javaClass    = regexp.MustCompile(`\b(?:class|record)\s+(\w+)`)
	efTable      = regexp.MustCompile(`\.\s*ToTable\s*\(`)
	efConfig     = regexp.MustCompile(`IEntityTypeConfiguration\s*<\s*(\w+)\s*>`)
	efEntity     = regexp.MustCompile(`\.\s*Entity\s*<\s*(\w+)\s*>`)
	efAttr       = regexp.MustCompile(`\[Table\s*\(`)
	efSet        = regexp.MustCompile(`\bDbSet\s*<\s*(\w+)\s*>\s+(\w+)`)
	efCreate     = regexp.MustCompile(`\.\s*CreateTable\s*\(`)
	pyTable      = regexp.MustCompile(`(?m)^[ \t]+__tablename__\s*=\s*`)
	pyDBTable    = regexp.MustCompile(`(?m)^[ \t]+db_table\s*=\s*`)
	pyModel      = regexp.MustCompile(`(?m)^class\s+(\w+)\s*\([^)]*\b(?:models\.Model|Model)\b[^)]*\)\s*:`)
	pyClass      = regexp.MustCompile(`(?m)^class\s+(\w+)`)
	gormTable    = regexp.MustCompile(`func\s*\(\s*(?:\w+\s+)?\*?(\w+)\s*\)\s*TableName\s*\(\s*\)\s*string\s*\{\s*return\s*("[^"]+")`)
	jsEntity     = regexp.MustCompile(`@Entity\s*\(\s*(?:\{[^}]*?\bname\s*:\s*)?(['"][^'"]+['"])`)
	jsKnex       = regexp.MustCompile(`\b(?:knex|db|trx)\s*(?:\.\s*(?:from|table|into)\s*)?\(\s*(['"]\w+['"])\s*\)\s*\.`)
	jsDefine     = regexp.MustCompile(`\bsequelize\s*\.\s*define\s*\(\s*(['"]\w+['"])`)
	camelHump    = regexp.MustCompile(`([a-z0-9])([A-Z])`)
)

// before is the class a mapping at an offset belongs to: the next one
// declared, for an annotation.
func classAfter(f *textFile, at int, re *regexp.Regexp) (string, int) {
	if m := re.FindStringSubmatchIndex(f.text[at:]); m != nil {
		return f.text[at+m[2] : at+m[3]], at + m[2]
	}
	return "", 0
}

func classBefore(f *textFile, at int, re *regexp.Regexp) (string, int) {
	name, pos := "", 0
	for _, m := range f.find(re) {
		if m[2] > at {
			break
		}
		name, pos = f.text[m[2]:m[3]], m[2]
	}
	return name, pos
}

// classSymbol is the symbol of a class a mapping names.
func (s *tableScan) classSymbol(file, name string) *Symbol {
	for _, x := range s.byFile[file] {
		if x.Name == name && x.Kind != "constructor" && x.Kind != "method" && x.Kind != "function" {
			return x
		}
	}
	return nil
}

func (s *tableScan) entity(f *textFile, class string, at int, table, schema, via string) {
	s.entities[class] = table
	s.use(f.name, f.line(at), table, schema, "mapped", via, s.classSymbol(f.name, class))
}

// mapped reads the tables classes are mapped to.
func (s *tableScan) mapped(f *textFile) {
	str := func(expr string) string {
		if v, lit := s.value(f, expr, len(f.text), 0); lit {
			return v
		}
		return ""
	}
	named := func(args []string, names ...string) string {
		for i, a := range args {
			n, v := property(a)
			for _, want := range names {
				if n == want || (want == "" && n == "" && i == 0) {
					return str(v)
				}
			}
		}
		return ""
	}
	switch f.lang {
	case "java":
		if strings.Contains(f.text, "@Table") || strings.Contains(f.text, "@Entity") || strings.Contains(f.text, "Table(") {
			done := map[string]bool{}
			for _, re := range []*regexp.Regexp{jpaTable, mybatisTable} {
				for _, loc := range f.find(re) {
					args, _ := f.args(loc[1], 8)
					table := named(args, "name", "value", "")
					class, _ := classAfter(f, loc[1], javaClass)
					if strings.Contains(f.text[loc[0]:loc[1]], "@JoinTable") || strings.Contains(f.text[loc[0]:loc[1]], "@CollectionTable") {
						class, _ = classBefore(f, loc[0], javaClass)
						if table != "" {
							s.use(f.name, f.line(loc[0]), table, named(args, "schema"), "mapped", "jpa", s.classSymbol(f.name, class))
						}
						continue
					}
					if table != "" && class != "" {
						done[class] = true
						s.entity(f, class, loc[0], table, named(args, "schema"), "jpa")
					}
				}
			}
			for _, loc := range f.find(jpaEntity) {
				if class, _ := classAfter(f, loc[1], javaClass); class != "" && !done[class] {
					// Spring's naming: OrderItem is order_item.
					s.entity(f, class, loc[0], strings.ToLower(camelHump.ReplaceAllString(class, "${1}_$2")), "", "jpa")
				}
			}
		}
	case "csharp":
		if strings.Contains(f.text, "/Migrations/") || strings.HasSuffix(f.name, ".Designer.cs") || strings.HasSuffix(f.name, "ModelSnapshot.cs") {
			return // the model again, as it was at each migration
		}
		for _, loc := range f.find(efCreate) {
			args, _ := f.args(loc[1], 4)
			if t := named(args, "name", ""); t != "" {
				s.use(f.name, f.line(loc[0]), t, named(args, "schema"), "create", "ef-migration", nil)
			}
		}
		for _, loc := range f.find(efTable) {
			args, _ := f.args(loc[1], 3)
			table := named(args, "")
			class, _ := classBefore(f, loc[0], efEntity)
			if m := efConfig.FindStringSubmatch(f.text); class == "" && m != nil {
				class = m[1]
			}
			schema := ""
			if len(args) > 1 {
				schema = str(args[1])
			}
			if table != "" {
				s.entities[class] = table
				var c *Symbol
				for _, x := range s.byClass[class] {
					c = x
				}
				s.use(f.name, f.line(loc[0]), table, schema, "mapped", "ef", c)
			}
		}
		for _, loc := range f.find(efAttr) {
			args, _ := f.args(loc[1], 3)
			if class, _ := classAfter(f, loc[1], javaClass); class != "" {
				if t := named(args, ""); t != "" {
					s.entity(f, class, loc[0], t, named(args, "Schema"), "ef")
				}
			}
		}
	case "python":
		for _, loc := range f.find(pyTable) {
			class, _ := classBefore(f, loc[0], pyClass)
			if t := str(firstStatement(f.text[loc[1]:min(len(f.text), loc[1]+200)], f.str)); t != "" {
				s.entity(f, class, loc[1], t, "", "sqlalchemy")
			}
		}
		if strings.Contains(f.text, "models.Model") || strings.HasSuffix(f.name, "models.py") {
			for _, loc := range f.find(pyModel) {
				class, end := f.text[loc[2]:loc[3]], len(f.text)
				if next := pyClass.FindStringIndex(f.text[loc[1]:]); next != nil {
					end = loc[1] + next[0]
				}
				body := f.text[loc[1]:end]
				if strings.Contains(body, "abstract = True") {
					continue
				}
				if x := pyDBTable.FindStringIndex(body); x != nil {
					if t := str(firstStatement(body[x[1]:], f.str)); t != "" {
						s.entity(f, class, loc[2], t, "", "django")
					}
				} else if strings.Contains(f.text, "models.Model") {
					// Django's naming: the application, then the model.
					parts := strings.Split(filepath.ToSlash(filepath.Dir(f.name)), "/")
					app := parts[len(parts)-1]
					if app == "models" && len(parts) > 1 {
						app = parts[len(parts)-2]
					}
					s.entity(f, class, loc[2], app+"_"+strings.ToLower(class), "", "django")
				}
			}
		}
	case "go":
		for _, loc := range f.find(gormTable) {
			s.entity(f, f.text[loc[2]:loc[3]], loc[0], strings.Trim(f.text[loc[4]:loc[5]], `"`), "", "gorm")
		}
	case "js":
		if strings.Contains(f.text, "typeorm") {
			for _, loc := range f.find(jsEntity) {
				class, _ := classAfter(f, loc[1], javaClass)
				s.entity(f, class, loc[0], strings.Trim(f.text[loc[2]:loc[3]], `'"`), "", "typeorm")
			}
		}
		for _, x := range []struct {
			re   *regexp.Regexp
			word string
		}{{jsKnex, "knex"}, {jsDefine, "sequelize"}} {
			if strings.Contains(f.text, x.word) {
				for _, loc := range f.find(x.re) {
					s.use(f.name, f.line(loc[0]), strings.Trim(f.text[loc[2]:loc[3]], `'"`), "", "used", x.word, s.enclosing(f.name, f.line(loc[0])))
				}
			}
		}
	}
}

// queries reads the SQL written in string literals, and, for Entity
// Framework, sets named after no other mapping.
func (s *tableScan) queries(f *textFile) {
	if f.lang == "csharp" && strings.Contains(f.text, "DbSet<") {
		for _, loc := range f.find(efSet) {
			class, name := f.text[loc[2]:loc[3]], f.text[loc[4]:loc[5]]
			if s.entities[class] == "" {
				var c *Symbol
				for _, x := range s.byClass[class] {
					c = x
				}
				s.use(f.name, f.line(loc[0]), name, "", "mapped", "ef", c)
			}
		}
	}
	up := strings.ToUpper(f.text)
	if !strings.Contains(up, "SELECT ") && !strings.Contains(up, "INSERT ") && !strings.Contains(up, "UPDATE ") && !strings.Contains(up, "DELETE ") && !strings.Contains(up, "CREATE TABLE") {
		return
	}
	for i := 0; i < len(f.text); i++ {
		c := f.text[i]
		if c != '"' && c != '\'' && c != '`' {
			continue
		}
		v, _, end, ok := f.text1(i)
		if !ok {
			continue
		}
		start := i
		i = end - 1
		if !sqlVerb(v) {
			continue
		}
		// "SELECT … " + "FROM …": read what is joined to it too.
		for hops := 0; hops < 40; hops++ {
			j := end
			for j < len(f.text) && (f.text[j] == ' ' || f.text[j] == '\n' || f.text[j] == '\t' || f.text[j] == '+') {
				j++
			}
			if j == end || j >= len(f.text) || !strings.ContainsAny(f.text[end:j], "+\n") || (f.text[j] != '"' && f.text[j] != '\'') {
				break
			}
			next, _, e, ok := f.text1(j)
			if !ok {
				break
			}
			v += " " + next
			end, i = e, e-1
		}
		if !sqlStart.MatchString(v) {
			continue
		}
		line := f.line(start)
		fn := s.enclosing(f.name, line)
		jpql := f.lang == "java" && strings.HasSuffix(strings.TrimRight(f.text[max(0, start-40):start], " \n\t=("), "@Query") || strings.HasSuffix(strings.TrimRight(f.text[max(0, start-40):start], " \n\t"), "value =")
		for _, u := range tablesOfSQL(strings.ReplaceAll(v, "\x00", "{}")) {
			if t := s.entities[u.table]; t != "" && f.lang == "java" {
				u.table = t // JPQL names the class
			} else if jpql && u.table != strings.ToLower(u.table) && !strings.Contains(f.text[start:min(len(f.text), end+60)], "nativeQuery") {
				continue // a class this repository does not map
			}
			s.use(f.name, line, u.table, u.schema, u.mode, "sql", fn)
		}
	}
}

func sqlVerb(v string) bool {
	v = strings.TrimLeft(v, " \n\t\r(")
	if len(v) < 6 {
		return false
	}
	switch strings.ToUpper(v[:6]) {
	case "SELECT", "INSERT", "UPDATE", "DELETE", "MERGE ", "REPLAC", "CREATE":
		return true
	}
	return strings.EqualFold(v[:5], "WITH ")
}

// text1 reads the literal at an offset, a text block or a triple-quoted
// string included.
func (f *textFile) text1(i int) (v string, holes []string, end int, ok bool) {
	if f.lang == "java" && strings.HasPrefix(f.text[i:], `"""`) {
		if e := strings.Index(f.text[i+3:], `"""`); e >= 0 {
			return f.text[i+3 : i+3+e], nil, i + e + 6, true
		}
	}
	at := i
	for f.lang == "python" && at > 0 && strings.IndexByte("fFrRbB", f.text[at-1]) >= 0 && i-at < 2 {
		at--
	}
	for f.lang == "csharp" && at > 0 && (f.text[at-1] == '$' || f.text[at-1] == '@') {
		at--
	}
	if f.lang == "csharp" && strings.HasPrefix(f.text[i:], `"""`) {
		if e := strings.Index(f.text[i+3:], `"""`); e >= 0 {
			return f.text[i+3 : i+3+e], nil, i + e + 6, true
		}
	}
	return f.str(f.text, at)
}

var (
	batisStmt    = regexp.MustCompile(`(?s)<(select|insert|update|delete|sql)\b[^>]*?>(.*?)</(?:select|insert|update|delete|sql)>`)
	batisSpace   = regexp.MustCompile(`<mapper\b[^>]*\bnamespace\s*=\s*"([^"]+)"`)
	batisID      = regexp.MustCompile(`\bid\s*=\s*"(\w+)"`)
	xmlTag       = regexp.MustCompile(`(?s)<!\[CDATA\[|\]\]>|<[^>]*>`)
	liquiCreate  = regexp.MustCompile(`<createTable\b[^>]*?\btableName\s*=\s*"([^"]+)"`)
	prismaModel  = regexp.MustCompile(`(?ms)^model\s+(\w+)\s*\{(.*?)^\}`)
	prismaMap    = regexp.MustCompile(`@@map\s*\(\s*(?:name\s*:\s*)?"([^"]+)"`)
	hibernateMap = regexp.MustCompile(`<class\b[^>]*\bname\s*=\s*"([^"]+)"[^>]*\btable\s*=\s*"([^"]+)"`)
)

func (s *tableScan) document(name, text string) {
	line := func(at int) int { return 1 + strings.Count(text[:at], "\n") }
	switch ext := strings.ToLower(filepath.Ext(name)); ext {
	case ".sql", ".ddl":
		for _, u := range tablesOfSQL(text) {
			if u.mode == "create" {
				s.use(name, line(u.at), u.table, u.schema, "create", "sql-script", nil)
			}
		}
	case ".prisma":
		for _, m := range prismaModel.FindAllStringSubmatchIndex(text, -1) {
			t := text[m[2]:m[3]]
			if x := prismaMap.FindStringSubmatch(text[m[4]:m[5]]); x != nil {
				t = x[1]
			}
			s.use(name, line(m[2]), t, "", "create", "prisma", nil)
		}
	case ".xml":
		if space := batisSpace.FindStringSubmatch(text); space != nil {
			class := space[1][strings.LastIndexByte(space[1], '.')+1:]
			for _, m := range batisStmt.FindAllStringSubmatchIndex(text, -1) {
				body := xmlTag.ReplaceAllStringFunc(text[m[4]:m[5]], func(tag string) string {
					return " " + strings.Repeat("\n", strings.Count(tag, "\n"))
				})
				var fn *Symbol
				if id := batisID.FindStringSubmatch(text[m[0]:m[4]]); id != nil {
					for _, x := range s.byName[id[1]] {
						if x.Parent == class {
							fn = x
						}
					}
				}
				for _, u := range tablesOfSQL(body) {
					s.use(name, line(m[4])+strings.Count(body[:min(u.at, len(body))], "\n"), u.table, u.schema, u.mode, "mybatis", fn)
				}
			}
		}
		if strings.Contains(text, "databaseChangeLog") {
			for _, m := range liquiCreate.FindAllStringSubmatchIndex(text, -1) {
				s.use(name, line(m[2]), text[m[2]:m[3]], "", "create", "liquibase", nil)
			}
		}
		for _, m := range hibernateMap.FindAllStringSubmatchIndex(text, -1) {
			s.use(name, line(m[0]), text[m[4]:m[5]], "", "mapped", "hibernate", nil)
		}
	}
}

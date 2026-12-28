package cli

import (
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/BurntSushi/toml"
)

// Codex reads .codex/config.toml at every start and does not run with one
// that is not valid. So Prism's entry is taken out in every form TOML has for
// it, only its own lines are changed, and a result that does not parse is
// never written.

// tomlLines is one statement of a TOML file, or a run of blank and comment
// lines.
type tomlLines struct {
	lines  []string
	key    []string // of a table, or of what is assigned; nil for blanks and comments
	table  bool
	listed bool // [[…]]
}

// writePrismCodexConfig puts one [mcp_servers.prism] entry into Codex CLI's
// config.toml, in place of any it has. The file is made when there is none.
func writePrismCodexConfig(path, prismBin string, args []string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return fmt.Errorf("mkdir codex config dir: %w", err)
	}
	raw, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("read %s: %w", path, err)
	}
	mark, before := cutByteOrderMark(string(raw))
	text := withoutPrismTOML(before)
	if _, err := decodeTOML(text); err != nil {
		return fmt.Errorf("it is not valid TOML and was left as it is: %w", err)
	}
	for _, s := range tomlStatements(text) {
		// Written as one value, or as the list older versions read, it takes
		// no table of its own. The parser here would let it pass.
		if len(s.key) == 1 && s.key[0] == "mcp_servers" && (!s.table || s.listed) {
			return errors.New("its mcp_servers cannot take a [mcp_servers.prism] table, and it was left as it is; write it as [mcp_servers.<name>] tables, or add the entry by hand (prism init --print-config codex)")
		}
	}
	if text != "" {
		text += "\n"
	}
	text += "[mcp_servers.prism]\ncommand = " + tomlString(prismBin) + "\n" + prismTOMLStringArray("args", args) + "\n"
	kept, err := keptOfPrism(before)
	if err != nil {
		return err
	}
	text += kept
	if slices.Contains(args, "--compact") {
		// The compact gateway is read-only. Without explicit approval,
		// Codex rejects even its lookup/search calls under policy=never.
		text += "\n[mcp_servers.prism.tools.prism]\napproval_mode = \"approve\"\n"
	}
	if _, err := decodeTOML(text); err != nil {
		return fmt.Errorf("with Prism's entry it is not valid TOML, and it was left as it is: %w", err)
	}
	return os.WriteFile(path, []byte(mark+text), 0o644)
}

func cutByteOrderMark(text string) (mark, rest string) {
	if rest, ok := strings.CutPrefix(text, "\ufeff"); ok {
		return "\ufeff", rest
	}
	return "", text
}

// keptOfPrism is what the user has set for Prism themselves (enabled = false,
// a time limit, its environment), as lines to follow the command.
func keptOfPrism(text string) (string, error) {
	m, err := decodeTOML(text)
	if err != nil {
		return "", nil // it named Prism twice: neither is known to count
	}
	servers, _ := m["mcp_servers"].(map[string]any)
	prism, _ := servers["prism"].(map[string]any)
	for _, ours := range []string{"command", "args", "tools", "url", "type", "bearer_token_env_var", "http_headers", "env_http_headers"} {
		delete(prism, ours)
	}
	if len(prism) == 0 {
		return "", nil
	}
	var b strings.Builder
	enc := toml.NewEncoder(&b)
	enc.Indent = ""
	values, tables := map[string]any{}, map[string]any{}
	for k, v := range prism {
		if t, ok := v.(map[string]any); ok {
			tables[k] = t
		} else {
			values[k] = v
		}
	}
	if err := enc.Encode(values); err != nil {
		return "", fmt.Errorf("its settings for prism cannot be kept, and it was left as it is: %w", err)
	}
	for _, k := range slices.Sorted(maps.Keys(tables)) {
		var inner strings.Builder
		enc := toml.NewEncoder(&inner)
		enc.Indent = ""
		if err := enc.Encode(map[string]any{"mcp_servers": map[string]any{"prism": map[string]any{k: tables[k]}}}); err != nil {
			return "", fmt.Errorf("its settings for prism cannot be kept, and it was left as it is: %w", err)
		}
		// Without the headers of the tables around it, which are there.
		for _, s := range tomlStatements(inner.String()) {
			if !s.table || len(s.key) > 2 {
				if s.table {
					b.WriteByte('\n')
				}
				b.WriteString(strings.Join(s.lines, "\n") + "\n")
			}
		}
	}
	return b.String(), nil
}

// removePrismCodexConfig takes Prism's entry out and reports whether there
// was one.
func removePrismCodexConfig(path string) (bool, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return false, nil
		}
		return false, fmt.Errorf("read %s: %w", path, err)
	}
	mark, before := cutByteOrderMark(string(raw))
	after := withoutPrismTOML(before)
	left, err := decodeTOML(after)
	servers, _ := left["mcp_servers"].(map[string]any)
	if _, still := servers["prism"]; still {
		return false, fmt.Errorf("%s names prism in a way that is not edited (mcp_servers = { … }); remove it by hand", path)
	}
	if strings.TrimRight(before, "\r\n") == strings.TrimRight(after, "\r\n") {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("%s is not valid TOML and was left as it is: %w", path, err)
	}
	if after != "" {
		after = mark + after
	}
	if err := os.WriteFile(path, []byte(after), 0o644); err != nil {
		return false, fmt.Errorf("remove legacy Prism registration from %s: %w", path, err)
	}
	return true, nil
}

func decodeTOML(text string) (m map[string]any, err error) {
	_, err = toml.Decode(text, &m)
	return m, err
}

// codexPrismCommand is the command a Codex config runs Prism with.
func codexPrismCommand(path string) string {
	raw, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	m, err := decodeTOML(string(raw))
	if err != nil {
		return ""
	}
	servers, _ := m["mcp_servers"].(map[string]any)
	prism, _ := servers["prism"].(map[string]any)
	command, _ := prism["command"].(string)
	return command
}

// withoutPrismTOML is text without what says anything of the MCP server
// prism: its table and those below it, its keys in another table, and its
// entry in a [[mcp_servers]] list. It ends in one line end, or is empty.
func withoutPrismTOML(text string) string {
	stmts := tomlStatements(text)
	ours := func(key []string) bool {
		return len(key) > 1 && key[0] == "mcp_servers" && key[1] == "prism"
	}
	var out []string
	var table []string
	gone := false // in a table that is taken out
	for i, s := range stmts {
		switch {
		case s.table:
			table = s.key
			gone = ours(table) || s.listed && len(table) == 1 && table[0] == "mcp_servers" && namesPrism(stmts[i+1:])
		case s.key == nil:
			if gone && !commented(s.lines) { // a comment is the user's, wherever it is
				continue
			}
			out = append(out, s.lines...)
			continue
		}
		if gone || !s.table && ours(append(slices.Clone(table), s.key...)) {
			continue
		}
		out = append(out, s.lines...)
	}
	for len(out) > 0 && strings.TrimSpace(out[len(out)-1]) == "" {
		out = out[:len(out)-1]
	}
	if len(out) == 0 {
		return ""
	}
	return strings.Join(out, "\n") + "\n"
}

func commented(lines []string) bool {
	return slices.ContainsFunc(lines, func(l string) bool { return strings.HasPrefix(strings.TrimSpace(l), "#") })
}

// namesPrism reports whether the table whose statements these are has the
// name prism.
func namesPrism(stmts []tomlLines) bool {
	for _, s := range stmts {
		if s.table {
			return false
		}
		if len(s.key) == 1 && s.key[0] == "name" {
			m, err := decodeTOML(strings.Join(s.lines, "\n"))
			return err == nil && m["name"] == "prism"
		}
	}
	return false
}

// tomlStatements splits a file into its statements. A value may take several
// lines: a list, or a text in three quotes, whose lines may look like a table.
func tomlStatements(text string) (out []tomlLines) {
	if text == "" {
		return nil
	}
	lines := strings.Split(strings.TrimRight(text, "\n"), "\n")
	for i := 0; i < len(lines); {
		t := strings.TrimSpace(lines[i])
		if t == "" || t[0] == '#' {
			from := i
			for i < len(lines) && (strings.TrimSpace(lines[i]) == "" || strings.TrimSpace(lines[i])[0] == '#') {
				i++
			}
			out = append(out, tomlLines{lines: lines[from:i]})
			continue
		}
		s := tomlLines{table: t[0] == '['}
		if s.table {
			t = t[1:]
			if s.listed = strings.HasPrefix(t, "["); s.listed {
				t = t[1:]
			}
		}
		s.key, t = tomlKey(t)
		if s.key == nil {
			s.key = []string{""} // not TOML: kept, and found out by the parser
		}
		n := 1
		if !s.table {
			for n = 1; i+n <= len(lines) && tomlOpen(t); n++ {
				if i+n == len(lines) {
					break
				}
				t += "\n" + lines[i+n]
			}
		}
		s.lines = lines[i:min(i+n, len(lines))]
		out = append(out, s)
		i += len(s.lines)
	}
	return out
}

// tomlKey reads a key, with its dots and quotes, and returns what is after it.
func tomlKey(t string) (key []string, rest string) {
	for {
		t = strings.TrimLeft(t, " \t")
		if t == "" {
			return nil, ""
		}
		if q := t[0]; q == '"' || q == '\'' {
			end := 1
			for end < len(t) && t[end] != q {
				if t[end] == '\\' && q == '"' {
					end++
				}
				end++
			}
			if end >= len(t) {
				return nil, ""
			}
			part := t[1:end]
			if q == '"' && strings.Contains(part, "\\") {
				m, err := decodeTOML("k = " + t[:end+1])
				if err != nil {
					return nil, ""
				}
				part, _ = m["k"].(string)
			}
			key, t = append(key, part), t[end+1:]
		} else {
			end := strings.IndexFunc(t, func(r rune) bool {
				return !(r == '_' || r == '-' || r >= '0' && r <= '9' || r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z')
			})
			if end == 0 {
				return nil, ""
			}
			if end < 0 {
				end = len(t)
			}
			key, t = append(key, t[:end]), t[end:]
		}
		t = strings.TrimLeft(t, " \t")
		if !strings.HasPrefix(t, ".") {
			return key, t
		}
		t = t[1:]
	}
}

// tomlOpen reports whether a value goes on in the next line.
func tomlOpen(t string) bool {
	depth := 0
	for i := 0; i < len(t); i++ {
		switch c := t[i]; c {
		case '#':
			if n := strings.IndexByte(t[i:], '\n'); n >= 0 {
				i += n
			} else {
				i = len(t)
			}
		case '[', '{':
			depth++
		case ']', '}':
			depth--
		case '"', '\'':
			end := string(c)
			if strings.HasPrefix(t[i:], strings.Repeat(end, 3)) {
				end = strings.Repeat(end, 3)
			}
			j := i + len(end)
			for ; j < len(t) && !strings.HasPrefix(t[j:], end); j++ {
				if t[j] == '\\' && c == '"' {
					j++
				} else if t[j] == '\n' && len(end) == 1 {
					return false // not TOML
				}
			}
			if j >= len(t) {
				return len(end) == 3
			}
			for i = j + len(end) - 1; len(end) == 3 && i+1 < len(t) && t[i+1] == c; i++ { // """a""""
			}
		}
	}
	return depth > 0
}

// tomlString writes a TOML text. Go's own form has escapes TOML has not.
func tomlString(s string) string {
	var b strings.Builder
	b.WriteByte('"')
	for _, r := range s {
		switch {
		case r == '"' || r == '\\':
			b.WriteByte('\\')
			b.WriteRune(r)
		case r < 0x20 || r == 0x7f:
			fmt.Fprintf(&b, "\\u%04X", r)
		default:
			b.WriteRune(r)
		}
	}
	b.WriteByte('"')
	return b.String()
}

// prismTOMLStringArray formats a TOML key = ["v1", "v2"] line.
func prismTOMLStringArray(key string, vals []string) string {
	quoted := make([]string, len(vals))
	for i, v := range vals {
		quoted[i] = tomlString(v)
	}
	return key + " = [" + strings.Join(quoted, ", ") + "]"
}

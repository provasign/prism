package config

import (
	"slices"
	"strings"
	"testing"
)

// What is in quotes is one name. Without quotes nothing is read as fewer
// names than it may mean, and what may mean something else is unclear.
func TestSensitivePathsAsWritten(t *testing.T) {
	const unclear = "UNCLEAR"
	for text, want := range map[string]string{
		// one name each, as it stands
		"sensitive_paths: \"planning notes.md\"":                            "planning notes.md",
		"sensitive_paths: 'planning,notes.md'":                              "planning,notes.md",
		"sensitive_paths: \"draft[12].md\"":                                 "draft[12].md",
		"sensitive_paths: draft[12].md, b":                                  "draft[12].md|b",
		"sensitive_paths: [\"planning,notes.md\", 'a b' , c]":               "planning,notes.md|a b|c",
		"sensitive_paths: [draft[12].md, b]":                                "draft[12].md|b",
		"sensitive_paths:\n  - \"planning notes.md\"\n  - 'it''s, here.md'": "planning notes.md|it's, here.md",
		"sensitive_paths:\n  - 'draft[12].md' # why\n  - \"a # b\"":         "draft[12].md|a # b",
		"sensitive_paths: \"a\\\\b\", \"say \\\"x\\\"\", \"a\\/b\"":         "a\\b|say \"x\"|a/b",
		"sensitive_paths: \"a\" \"b c\" d":                                  "a|b c|d",
		"sensitive_paths: *.pem, it's.md, a#b":                              "*.pem|it's.md|a#b",
		"sensitive_paths: \"\", ''":                                         "",
		"sensitive_paths: ~":                                                "",
		"sensitive_paths: []":                                               "",
		"sensitive_paths: [a,\n  'b, c',\n  d] # end\nport: 9000":           "a|b, c|d",
		"sensitive_paths: a,\n  b,\n  'c d'\nport: 9000":                    "a|b|c d",
		"sensitive_paths:\n  a.txt\nport: 9000":                             "a.txt",
		"sensitive_paths:\n- a\n- b\nport: 9000":                            "a|b",
		"  sensitive_paths:\n  - a\n  port: 9000":                           "a",
		"sensitive_paths:\n  - [a, 'b c']\n":                                "a|b c",
		// both readings
		"sensitive_paths: planning notes.md, c":               "planning notes.md|planning|notes.md|c",
		"sensitive_paths:\n  - planning notes.md":             "planning notes.md|planning|notes.md",
		"sensitive_paths:\n  - a, b":                          "a, b|a|b",
		"sensitive_paths: [a b]":                              "a b|a|b",
		"sensitive_paths: \"src/[id]/a.go\", \"*.{pem,key}\"": "src/[id]/a.go|*.{pem,key}",
		// not read for sure
		"sensitive_paths: *.{pem,key}":           unclear,
		"sensitive_paths: \"draft[1.md\"":        unclear,
		"sensitive_paths: a, draft[z-a].md":      unclear,
		"sensitive_paths:\n  - ../other/a.md":    unclear,
		"sensitive_paths: \"a":                   unclear,
		"sensitive_paths: 'a\n  b'":              unclear,
		"sensitive_paths: \"a\"b":                unclear,
		"sensitive_paths: \"a\\tb\"":             unclear,
		"sensitive_paths: \"private\\notes.md\"": unclear,
		"sensitive_paths: [a, b":                 unclear,
		"sensitive_paths: [a] b":                 unclear,
		"sensitive_paths: [a], [b]":              unclear,
		"sensitive_paths: &x [a]":                unclear,
		"sensitive_paths: !keep.md":              unclear,
		"sensitive_paths: |\n  a\n":              unclear,
		"sensitive_paths: >-\n  a\n":             unclear,
		"sensitive_paths: {a: b}":                unclear,
		"sensitive_paths:\n  files: a":           unclear,
		"sensitive_paths:\n  - name: a":          unclear,
		"sensitive_paths:\n  - - a":              unclear,
		"sensitive_paths:\n  - [a,\n  b]":        unclear,
		"sensitive_paths: - a":                   unclear,
		"sensitive_paths: a\n  - b\n  more: c":   unclear,
	} {
		c := Parse([]byte(text))
		got := strings.Join(c.SensitivePaths, "|")
		switch {
		case want == unclear:
			if !c.SensitiveUnclear || len(c.Problems) == 0 {
				t.Errorf("%q is taken as clear: %q", text, got)
			}
		case got != want || c.SensitiveUnclear:
			t.Errorf("%q: %q, unclear %v %v", text, got, c.SensitiveUnclear, c.Problems)
		case strings.Contains(text, "port") && c.Port != 9000:
			t.Errorf("%q: the next key is not read", text)
		case (len(c.Problems) > 0) != strings.Contains(want, "|planning|") && !strings.Contains(want, "|a|b"):
			t.Errorf("%q: %v", text, c.Problems)
		}
	}
}

// A search here goes by the names alone, so a value that is not clear gives
// it every name that may be meant.
func TestUnclearNamesStillCount(t *testing.T) {
	for _, text := range []string{"sensitive_paths: a.txt, \"b, c.txt", "sensitive_paths: [a.txt\n  c.txt", "sensitive_paths:\n  - a.txt\n  - \"b\"x\n  - c.txt\n", "sensitive_paths: a.txt, ../b, c.txt"} {
		c := Parse([]byte(text))
		if !c.SensitiveUnclear || !slices.Contains(c.SensitivePaths, "a.txt") || !slices.Contains(c.SensitivePaths, "c.txt") {
			t.Errorf("%q: %q %v", text, c.SensitivePaths, c.SensitiveUnclear)
		}
	}
}

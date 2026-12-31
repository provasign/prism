package boundary

import (
	"slices"
	"strings"
	"testing"
)

func TestHideSecrets(t *testing.T) {
	token := "ghp_" + strings.Repeat("a1B2", 9)
	body := strings.Repeat("MIIEvQIBADANBgkqhkiG9w0B", 2)
	key := []string{"a", "-----BEGIN RSA PRIVATE KEY-----", body, body, "-----END RSA PRIVATE KEY-----", "b", "c"}
	cut := []string{"a", "-----BEGIN PRIVATE KEY-----", body, body, "plain text", "b"}
	aws := []string{"a", "b", "id: AKIAQWERTYUIOPASDFGH", "other: x", "third: y", "c"}
	for _, c := range []struct {
		name     string
		file     []string
		from, to int
		held     []int // lines
		redacted int
	}{
		{"nothing", []string{"a", "b", "c"}, 1, 3, nil, 0},
		{"a token", []string{"a", `t := "` + token + `"`, "c"}, 1, 3, nil, 1},
		{"a password", []string{"a", `password = "hunter2x9"`, "c"}, 2, 3, []int{2}, 0},
		{"a key", key, 1, 7, []int{2, 3, 4, 5}, 0},
		{"a key that begins above", key, 4, 7, []int{4, 5}, 0},
		{"a key that ends below", key, 1, 3, []int{2, 3}, 0},
		{"after a key", key, 6, 7, nil, 0},
		{"a key without its end", cut, 1, 6, []int{2, 3, 4}, 0},
		{"a key named in code", []string{`if strings.Contains(s, "-----BEGIN PRIVATE KEY") {`, "return x", "}"}, 1, 3, []int{1}, 0},
		{"beside an access key", aws, 1, 6, []int{1, 2, 3, 4, 5}, 0},
		{"above an access key", aws, 1, 2, []int{1, 2}, 0},
		{"below an access key", aws, 5, 6, []int{5}, 0},
		{"a token that goes on below", []string{"a", token[:20], token[20:], "c"}, 1, 2, []int{2}, 0},
		{"a token that began above", []string{"a", token[:20], token[20:], "c"}, 3, 4, []int{3}, 0},
	} {
		out, redacted, withheld := HideSecrets("a.go", c.file, c.from, c.to)
		var held []int
		for i, l := range out {
			if strings.HasPrefix(l, "[line withheld") {
				held = append(held, c.from+i)
			} else if redacted == 0 && l != c.file[c.from-1+i] {
				t.Errorf("%s: line %d became %q", c.name, c.from+i, l)
			}
		}
		if len(out) != c.to-c.from+1 || !slices.Equal(held, c.held) || withheld != len(c.held) || redacted != c.redacted || strings.Contains(strings.Join(out, "\n"), token) {
			t.Errorf("%s: held %v (%d), redacted %d: %q", c.name, held, withheld, redacted, out)
		}
	}
}

// A label, and below it what it is for. Every range that touches the value
// goes without it, also one that begins below the label.
func TestHideSecretsBelowALabel(t *testing.T) {
	many := func(n int, l string) string { return strings.Repeat(l, n) }
	for _, c := range []struct {
		name, file, text string
		held             []int
	}{
		{"a passphrase", "", "Password:\n  five golden digits\nmore: x", []int{2}},
		{"a word", "a.txt", "The admin password is:\norchard\n", nil}, // no label
		{"one word", "a.txt", "Password:\norchard\n", []int{2}},
		{"after a blank line", "a.md", "**Password:**\n\n\nfive golden digits\n\nThe rest.", []int{4}},
		{"two lines", "a.md", "Password:\nfive golden\ndigits of rain\n\nThe rest.", []int{2, 3}},
		{"in a fence", "a.md", "Password:\n\n```text\nfive golden digits\n```\n", []int{4}},
		{"a list", "a.md", "Tokens:\n- five golden digits\n- nine more birds\n", []int{2, 3}},
		{"a quote", "a.md", "> Password:\n> five golden digits\n", []int{2}},
		{"a heading", "a.md", "## Password\n\nfive golden digits\n\nText.", []int{3}},
		{"an underlined heading", "a.rst", "Password\n--------\n\nfive golden digits\n", []int{4}},
		{"a definition", "a.md", "Password\n\n: five golden digits\n", []int{3}},
		{"a section about it", "a.md", "## Password\n\nIt is sent by mail to the people who asked for a new one.\nThen they change it.\n", nil},
		{"commands under a heading", "a.md", "## Token\n\n```\ncurl -XPOST \\\n  -H \"X: y\" \\\n  \"$url/token\"\n```\n", nil},
		{"a block of yaml", "a.yaml", "db:\n  password: |\n    five golden\n    digits\n  user: x\n", []int{3, 4}},
		{"a schema", "a.yaml", "password:\n  type: string\n  description: The word that lets somebody in\n", nil},
		{"a path of an API", "a.yaml", "  /users/password:\n    post:\n      description: >\n        Called when somebody forgot\n", nil},
		{"a value by name", "a.yaml", "password:\n  type: string\n  example: five golden digits\n  minLength: 3\n", []int{3}},
		{"a value by name goes on", "a.yaml", "password:\n  value: >-\n    five golden digits\n  minLength: 3\n", nil},
		{"a tag", "a.xml", "<password>\n  five golden digits\n</password>", []int{2}},
		{"code", "a.go", "password :=\n\t\"five golden digits\"\nx()", []int{2}},
		{"code, one word", "a.java", "String password =\n    \"hunter22x\";", []int{2}},
		{"a call", "a.java", "withPassword(\n    \"five golden digits\")", []int{2}},
		{"an expression", "a.java", "String token =\n    client.fetch(tenant, user, realm);\nreturn token;", nil},
		{"a message", "a.java", "String TOKEN_REFUSED =\n    \"The server was unable to read this\";", nil},
		{"a text in code", "a.go", "const x = `\nPassword:\n  five golden digits\n`", []int{3}},
		{"a remark", "a.go", "// Password:\n// five golden digits\nfunc f() {}", []int{2}},
		{"on its line, in a document", "a.md", "Password: orchard\n", []int{1}},
		{"on its line, in code", "a.go", "password := \"five golden digits\"\ntoken := c.Fetch(tenant, user, realm)\n", []int{1}},
		{"on its line, in a remark", "a.go", "x() // password: five golden digits\n// token: nine more birds\n", []int{1, 2}},
		{"far below", "a.md", "Password:\n" + many(labelGap, "\n") + "five golden digits\n", []int{labelGap + 2}},
		{"too far below", "a.md", "Password:\n" + many(labelGap+1, "\n") + "five golden digits\n", nil},
	} {
		if document := !IsCode(c.file) && !strings.HasSuffix(c.file, "l"); document && (SecretInDocument(c.text) != "") != (len(c.held) > 0) {
			t.Errorf("%s: as a text for people: %q", c.name, SecretInDocument(c.text))
		}
		lines := strings.Split(c.text, "\n")
		for from := 1; from <= len(lines); from++ {
			out, _, _ := HideSecrets(c.file, lines, from, len(lines))
			for i, l := range out {
				n := from + i
				if held := strings.HasPrefix(l, "[line withheld"); held != slices.Contains(c.held, n) || !held && l != lines[n-1] {
					t.Errorf("%s, from %d: line %d is %q", c.name, from, n, l)
				}
			}
		}
	}
}

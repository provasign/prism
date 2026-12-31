package boundary

import (
	"fmt"
	"math/rand"
	"strings"
	"testing"
)

// The samples are put together here, so that this file holds no token a
// scanner would report.
func TestSecretIsFound(t *testing.T) {
	mixed := "aB3dE9fG2hJ5kL8mN1pQ4rS7tU0vW6xY"
	for name, text := range map[string]string{
		"key":         "-----BEGIN RSA " + "PRIVATE KEY-----",
		"aws":         "use AKIA" + "IOSFODNN7ABCDEFG here",
		"github":      "ghp" + "_" + mixed + mixed[:8],
		"slack":       "xoxb" + "-1234567890-abcdefghij",
		"jwt":         "eyJ" + "hbGciOiJIUzI1NiJ9." + "eyJzdWIiOiIxMjM0In0." + "abcDEF123",
		"url":         "postgres://app:s3cr" + "etpw@db.example.com/orders",
		"webhook":     "https://hooks.example.com/services/T01AB2CD3/B02CD3EF4/" + mixed[:24],
		"assigned":    `password = "winter` + `2024"`,
		"word":        `db.setPassword("tangerine` + `s")`,
		"json":        `  "apiKey": "` + mixed[:20] + `",`,
		"yaml":        "client_secret: " + mixed[:20],
		"prose":       "the password is hunter" + "2hunter2",
		"flag":        "run it with --token " + mixed[:16],
		"bearer":      "Authorization: Bearer " + mixed,
		"random":      "seed " + mixed,
		"hex":         "x = 9f86d081884c7d659a2feaa0c55ad015",
		"azure":       "AccountName=a;AccountKey=" + mixed,
		"pair":        `header("X-Token", "` + mixed[:18] + `")`,
		"uuid":        "client_secret = d17b9ea9-bcb1-43d2-b132-" + "d339e55872a8",
		"uuid token":  `{"access_token":"f5af9f51-07e6-4332-` + `8f1a-c0c11c1e3728"}`,
		"short tail":  "Bearer glxx_" + "iNValIdinValiDinvalid_5b58",
		"second line": "fine\nalso fine\npassword: \"winter" + "2024\"",
	} {
		if Secret(text) == "" {
			t.Errorf("%s: not found in %q", name, text)
		}
	}
}

func TestSecretLeavesText(t *testing.T) {
	for _, text := range []string{
		"The password is required. A token is sent in the X-Okapi-Token header.",
		`String TOKEN_HEADER = "x-okapi-token"`, `password: "password"`, "password: ${DB_PASSWORD}", "token: <your token>",
		"apiKey: string", "func setToken(token string)", "password: { type: string, format: password }",
		"getPatronAccountItemAllowedServicePointsByIdAndItemId", "org/folio/rest/impl/PatronServicesResourceImpl2",
		"commit 9f86d081884c7d659a2feaa0c55ad0159f86d081", "sha256:9f86d081884c7d659a2feaa0c55ad0159f86d081884c7d659a2feaa0c55ad015",
		"id f973c3b6-85fc-4d35-bda8-f31b568957bf", "https://api.example.com/v1/orders?limit=10", "postgres://user:password@localhost/db",
		"token = request.getHeader(name)", `throw new Error("token.expired")`, "https://github.com/acme/webhooks-guide",
		"class PBKDF2SHA1PasswordHasher(PBKDF2PasswordHasher):", `compare("token", "tokens")`, "Authorization: Bearer YOUR_SERVICE_ACCOUNT_TOKEN",
		strings.Repeat("=", 60), "credentials: include",
	} {
		if why := Secret(text); why != "" {
			t.Errorf("%q held back: %s", text, why)
		}
	}
}

func TestRedact(t *testing.T) {
	mixed := "aB3dE9fG2hJ5kL8mN1pQ4rS7tU0vW6xY"
	jwt := "eyJ" + "hbGciOiJIUzI1NiJ9." + "eyJzdWIiOiIxMjM0In0." + "abcDEF123xyz"
	gh := "ghp" + "_" + mixed + mixed[:8]
	for _, c := range []struct{ in, out string }{
		{"No secret here.", "No secret here."},
		{"curl -H \"Authorization: Bearer " + mixed + "\" https://x/api", "curl -H \"Authorization: Bearer [REDACTED]\" https://x/api"},
		{"GET /api HTTP/1.1\nAuthorization: Bearer " + jwt + "\n\nLists the folders.", "GET /api HTTP/1.1\nAuthorization: Bearer [REDACTED]\n\nLists the folders."},
		{"Use `" + gh + "` or " + gh + ".", "Use `[REDACTED]` or [REDACTED]."},
		{`{"token": "` + jwt + `", "ttl": 5}`, `{"token": "[REDACTED]", "ttl": 5}`},
	} {
		if got, n, why := redact(c.in, Secret); got != c.out || why != "" || n != strings.Count(c.out, "[REDACTED]") {
			t.Errorf("%q: got %q, %d, %q", c.in, got, n, why)
		}
	}
	for name, in := range map[string]string{
		"private key":     "-----BEGIN " + "PRIVATE KEY-----\nabc",
		"key pair":        "AKIA" + "IOSFODNN7ABCDEFG",
		"password":        `password = "winter` + `2024"`,
		"token, password": "Bearer " + jwt + "\npassword: \"winter" + "2024\"",
		"wrapped":         "Bearer " + mixed + "\n" + mixed[:20] + "\nmore",
		"wrapped, shell":  "Bearer " + mixed + "\\\n  " + "abcdefghijklmnop" + "\nmore",
		"runs on":         "Bearer " + mixed + "%2Babc",
		"glued in front":  "x-" + gh,
	} {
		if got, n, why := redact(in, Secret); why == "" || got != "" || n != 0 {
			t.Errorf("%s: kept as %q", name, got)
		}
	}
}

// Whatever stands around a token, no part of it is kept.
func TestRedactLeavesNoPart(t *testing.T) {
	r := rand.New(rand.NewSource(7))
	run := func(set string, n int) string {
		b := make([]byte, n)
		for i := range b {
			b[i] = set[r.Intn(len(set))]
		}
		return string(b)
	}
	const word = "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789"
	forms := []func() string{
		func() string { return "ghp" + "_" + run(word, 36) },
		func() string { return "github" + "_pat_" + run(word+"_", 60) },
		func() string { return "glpat" + "-" + run(word+"-_", 20) },
		func() string { return "xoxb" + "-" + run("0123456789", 11) + "-" + run(word, 24) },
		func() string { return "AIza" + run(word+"-_", 35) },
		func() string { return "glsa" + "_" + run(word, 32) + "_" + run("0123456789abcdef", 8) },
		func() string {
			return "eyJ" + run(word, 30) + "." + "eyJ" + run(word+"-_", 60) + "." + run(word+"-_", 43)
		},
		func() string { return "sk-ant" + "-" + run(word+"-_", 60) },
	}
	around := []string{"%s", "Use %s here.", "\"%s\"", "`%s`", "(%s)", "token=%s&x=1", "Bearer %s", "Bearer %s\nX-Id: 1", "a/%s/b", "%s%%20x", "key: %s\nname: x", "| %s | y |", "<b>%s</b>", "%s\\\n --next", "[%s](x)", "%s\n%[1]s"}
	kept := 0
	for i := 0; i < 4000; i++ {
		tok := forms[i%len(forms)]()
		in := fmt.Sprintf(around[r.Intn(len(around))], tok)
		if i%3 == 0 { // broken over two lines
			at := 12 + r.Intn(len(tok)-16)
			in = strings.ReplaceAll(in, tok, tok[:at]+"\n"+tok[at:])
		}
		got, _, why := redact(in, Secret)
		if why != "" {
			continue
		}
		kept++
		for at := 0; at+10 <= len(tok); at++ {
			if strings.Contains(got, tok[at:at+10]) {
				t.Fatalf("part of a token is kept:\n in %q\nout %q", in, got)
			}
		}
	}
	if kept < 1000 {
		t.Errorf("only %d of 4000 kept", kept)
	}
}

// Values that no form gives away, where only a credential can stand.
func TestSecretGivenPlainly(t *testing.T) {
	for name, text := range map[string]string{
		"dollar":        `password = "Mango$` + `Bridge42"`,
		"percent":       `password: "ab%c` + `d99x"`,
		"short basic":   "Authorization: Basic " + "dGVzdDo0Mg==",
		"basic, prose":  "send Basic " + "YTpi with it",
		"short bearer":  "Authorization: Bearer " + "orchard77",
		"word bearer":   "Authorization: Bearer " + "orchardriver",
		"no scheme":     "authorization: " + "9fk2orch4rd",
		"json header":   `{"Authorization": "Token ` + `ab12cd"}`,
		"cookie":        "Cookie: session=" + "a1b2c3d4e5",
		"curl":          "curl -u jo:" + "orchard https://x",
		"curl, glued":   "curl --user=jo:" + "orchard77 https://x",
		"sql":           "CREATE USER jo IDENTIFIED BY '" + "orchard'",
		"xml":           "<password>" + "orchard</password>",
		"xml attribute": `<db.password encrypted="false">` + `orchard1</db.password>`,
		"short quoted":  `pwd = "a1` + `b2"`,
		"key in words":  `API key: "k3y` + `v4lue9"`,
		"url":           "amqp://jo:pa$$" + "w0rd@mq/x",
	} {
		if Secret(text) == "" {
			t.Errorf("%s: not found in %q", name, text)
		}
	}
	for name, text := range map[string]string{
		"word":        "password: Orchard" + "River",
		"lower word":  "- password: " + "orchard",
		"bold":        "**Password:** `" + "OrchardRiver`",
		"is":          "The admin password is " + "orchard.",
		"near":        "log in with the password `" + "orchard`",
		"cell":        "| Password | " + "OrchardRiver |",
		"next line":   "password:\n  " + "OrchardRiver\n",
		"block":       "client_secret: |\n  " + "orch4rd9river\nnext: 1",
		"environment": "export DB_PASSWORD=" + "orchard",
		"comment":     "password=" + "orchard # for now",
	} {
		if SecretInDocument(text) == "" {
			t.Errorf("%s: not found in %q", name, text)
		}
		if out, _, why := RedactDocument(text); why == "" || out != "" {
			t.Errorf("%s: kept as %q", name, out)
		}
	}
	for _, text := range []string{
		"password: string", "Password: required", "Token: <your token>", "secret: ${SECRET}", "export TOKEN=$TOKEN", "password=%s", "token: {token}",
		"The password is required.", "The token is a JWT", "A token is sent with each request.", "| password | string | yes |", "| token | The access token |",
		"Authorization: Bearer <token>", "Authorization: Bearer ${TOKEN}", "Authorization: Basic authentication", "Basic auth is supported", "The basic case is covered",
		"curl -u admin:admin http://x", "curl -u $USER:$PASS http://x", "<password>${db.password}</password>", "password: https://vault.example.com/x",
		"Set the api key: see below", "cookie: session=...", "Use an API key.", "secret: my-secret-name-key",
	} {
		if why := SecretInDocument(text); why != "" {
			t.Errorf("%q held back: %s", text, why)
		}
	}
	if got, n, why := redact("Authorization: Basic "+"dGVzdDo0Mg==\nAccept: */*", Secret); got != "Authorization: Basic [REDACTED]\nAccept: */*" || n != 1 || why != "" {
		t.Errorf("%q %d %s", got, n, why)
	}
}

// A fallback, a stand-in and a cookie are looked at as a whole.
func TestSecretBehindAForm(t *testing.T) {
	word := "Summer" + "Sky62"
	plain := "Orchard" + "Garden"
	for name, text := range map[string]string{
		"shell fallback":    "password: ${PASS:-" + word + "}",
		"shell fallback -":  "password: ${PASS-" + word + "}",
		"spring fallback":   "password: ${db.pass:" + word + "}",
		"nested fallback":   "password: ${A:${B:" + word + "}}",
		"go fallback":       `password := getenv("DB_PASS", "` + word + `")`,
		"js fallback":       "const p = process.env.DB_PASS || '" + word + "'",
		"template fallback": `password: {{ .Values.db | default "` + word + `" }}`,
		"my":                `password: "my` + `Shadow47"`,
		"your":              `password = "your` + `Orchard9"`,
		"some":              `token: "some` + `River2x"`,
		"dollar":            "password: $" + "Mango7Tree",
		"hash":              `password: "$2a$10$` + `N9qo8uLOickgx2ZMRZoMye"`,
		"second cookie":     "Cookie: mode=us; sid=" + word,
		"plain cookie":      "Cookie: sid=" + plain,
		"set cookie":        "Set-Cookie: auth=" + plain + "; Path=/; HttpOnly",
		"curl cookie":       `curl -b "session=` + plain + `" http://x`,
		"DB_PASS":           "DB_PASS=" + word,
	} {
		if Secret(text) == "" && SecretInDeclaration(text) == "" {
			t.Errorf("%s: not found in %q", name, text)
		}
		if out, _, why := RedactDocument(text); why == "" {
			t.Errorf("%s: kept as %q", name, out)
		}
	}
	for name, text := range map[string]string{
		"in a sentence":    "Use password: " + plain + " for access.",
		"lower":            "Use password: " + "orchard for access.",
		"in front of more": "user: jo password: " + "orchard",
		"in a description": `"description": "password: ` + plain + `"`,
		"is, in a line":    "For now the password is " + plain + " until it changes",
		"quoted":           "set the token to be used: token `" + "orchard` first",
	} {
		if SecretInDocument(text) == "" {
			t.Errorf("%s: not found in %q", name, text)
		}
	}
	for _, text := range []string{
		"password: ${DB_PASS}", "password: ${DB_PASS:-}", "password: ${DB_PASS:-changeme}", "password: ${db.password:password}", "password: ${DB_PASS:?not set}",
		"token: my-access-token", "token: your_api_key_here", `password = "mypassword"`, "password: changeme", "password: some-password", "password: <password>",
		"password: $password", "password: $DB_PASSWORD", "password: %DB_PASS%", "Cookie: theme=dark", "Cookie: session=<id>", "Set-Cookie: sid=${sid}; Path=/; Max-Age=3600",
		"Cookie: a=b; lang=en-US", "The password: must be given for each user", "token: the token of the user", "Password: used for the login", "The secret is stored in Vault.",
		"The token is sent with each request", "passes: 12", "users.password:write", "| `alert.secrets:read` | none |", "Pass `indexSettings` in the request", "pass `deleted=true` to see them", "Only pass `rootUrls` when set",
		"compass: north", "image@9f86d081884c7d659a2feaa0c55ad015",
		"password: { type: string }", "token: ${{ secrets.GITHUB_TOKEN }}", "password: $(cat file)",
	} {
		if why := SecretInDocument(text); why != "" {
			t.Errorf("%q held back: %s", text, why)
		}
	}
}

func TestNamedTokenInAHeader(t *testing.T) {
	for text, want := range map[string]string{
		`-H "Authorization: Bearer Shelving` + `AdminToken"`: `-H "Authorization: Bearer [REDACTED]"`,
		`-H "Authorization: Bearer YourAccessToken"`:         `-H "Authorization: Bearer YourAccessToken"`,
		`-H "Authorization: Bearer YOUR_SERVICE_TOKEN"`:      `-H "Authorization: Bearer YOUR_SERVICE_TOKEN"`,
		"Authorization: Bearer accessToken":                  "Authorization: Bearer accessToken",
	} {
		if got, _, why := RedactDocument(text); got != want || why != "" {
			t.Errorf("%q: %q %s", text, got, why)
		}
	}
}

// "Password:" and several words: which of them is the value is not known.
func TestSecretOfSeveralWords(t *testing.T) {
	fruit := "orchard " + "pear plum"
	for _, text := range []string{
		"Password: " + fruit, "password = " + fruit, "- **Admin password:** " + fruit, "> 2. DB password: " + fruit, "Password: orchard" + " until May.",
		"Passphrase:   " + fruit, "Login\nPassword: " + fruit + "\nThen go on.", "client_secret: " + fruit, "`password`: " + fruit,
		"Password: the quick " + "brown fox", "Passphrase: one small " + "step for man", "Password: Always sunny " + "today", "Password: my " + "secret garden gate", "Password: enter " + "sandman tonight",
		"Password: Use the password " + "Blue7Sky", "Token: some " + "words here", "Password: use `green " + "apple pie`", "Password: see the " + "following sheep",
	} {
		if out, _, why := RedactDocument(text); why == "" {
			t.Errorf("kept as %q", out)
		}
	}
	for _, text := range []string{
		"The password is required until May.", "Password: the one of your account", "Password: Enter the password of the user", "- `SHELF_PASSWORD`: Shelf password (default: admin)",
		"Token: a JSON Web Token", "token: string, the session", "**Check token:** Generate a new token from the page", "Shelf API key: Shelf API key", "Password: Enter the password for your account", "password = await readPassword()", "Password: changeme in development",
		"- **Credentials**: See `DB_USERNAME` and `DB_PASSWORD` in `.env`", "**Authentication credentials:** Depending on your configuration, you need one of the following:", "clientKey: key in PEM format", "currentToken: LinkedToken | null,",
		"Secret: must be set before the start", "Password: at least eight characters", "Credentials: used for the login", "Password: ${PASS} of the user", "Password: <your password> here",
	} {
		if out, _, why := RedactDocument(text); why != "" || out != text {
			t.Errorf("%q held back: %s", text, why)
		}
	}
}

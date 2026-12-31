package boundary

import (
	"math/rand/v2"
	"strings"
	"testing"
)

// labelForms are the ways a text gives several words for a credential.
var labelForms = []string{
	"Password: %", "password = %", "- **Admin password:** %", "> 2. DB password: %", "Passphrase:   %", "Login\nPassword: %\nThen go on.", "client_secret: %", "`password`: %",
	"Password: `%`", "password: \"%\"", "export SHELF_PASSWORD=\"%\"", "const password = '%';", "The login is admin, password: %", "Password:\n\n  %\n\nThen go on.", "| Password | % |", "| User | admin |\n| **Password** | `%` | yes |",
	"Use the password `%` to log in.", "Sign in with the password \"%\".", "Password: %.", "Password: % # for the tests", "token: %",
}

// A value stays out whatever words it is made of, as long as one of them is
// not a word that texts about credentials need.
func TestWordsGivenForACredential(t *testing.T) {
	values := []string{
		"the default meadow", "five golden digits", "my users love it", "keep my secret safe", "5 golden rings", "admin banana split", "string of golden beads", "required golden fleece",
		"new (golden) digits", "return to sender", "await the golden token", "the user is a teapot", "see the golden guide", "Golden Token Meadow", "your password is orchard", "must be golden",
		"eight golden characters", "golden, secret, user", "orchard-pear plum", "the api key orchard", "golden/digits for users", "Grün secret tree", "use orchard as password", "none of the orchards", "changeme orchard now", "orchard.pear -- golden plum",
		// a dot, an operator or a bracket makes no code of it
		"five or golden.digits", "red.blue + green", "orchard.pear || golden.plum", "golden.digits + 7", "token.meadow + green", "user.password + golden", "orchard(7) + golden", "golden[2] ?? plum", "await golden.fleece", "not golden.digits", "red.blue && green.key",
		"process.env.golden || token", "token => golden.digits", "Grün.key + token", "a.b + golden.token", "'' || golden.key",
	}
	odd := strings.Fields("orchard meadow golden lantern winter lake yellow thunder pencil basket copper violin harbor pepper cloud marble tiger window river candle button falcon garden rocket silver")
	var known []string
	for _, m := range []map[string]bool{ofCredentials, aroundCredentials} {
		for w := range m {
			known = append(known, w)
		}
	}
	r := rand.New(rand.NewPCG(1, 2))
	for range 300 {
		w := []string{odd[r.IntN(len(odd))]}
		for range 1 + r.IntN(5) {
			if r.IntN(3) == 0 {
				w = append(w, odd[r.IntN(len(odd))])
			} else {
				w = append(w, known[r.IntN(len(known))])
			}
		}
		r.Shuffle(len(w), func(i, j int) { w[i], w[j] = w[j], w[i] })
		values = append(values, strings.Join(w, []string{" ", " ", " ", ", "}[r.IntN(4)]))
	}
	kept := 0
	for _, form := range labelForms {
		for _, v := range values {
			text := strings.Replace(form, "%", v, 1)
			if _, _, why := RedactDocument(text); why == "" {
				if kept++; kept < 20 {
					t.Errorf("kept: %q", text)
				}
			}
		}
	}
	if kept > 0 {
		t.Errorf("%d kept", kept)
	}
	for _, text := range []string{"/** Password: five golden digits */", "// the admin password: the default meadow\nfunc open()"} {
		if SecretInDeclaration(text) == "" {
			t.Errorf("kept: %q", text)
		}
	}
}

// What speaks about a credential, or takes it from elsewhere in code, is no
// value.
func TestWordsAboutACredential(t *testing.T) {
	for _, text := range []string{
		"Password: Enter the password for your account", "Password: See the guide below", "Password: must be at least 12 characters long", "Token: see [the docs](https://example.org/tokens)", "| Password | The password of the user |",
		"| Setting | Description |\n| --- | --- |\n| Password | Database password of the golden shelf |",
		"`FIRST_SUPERUSER_PASSWORD`: The password of the first superuser.", "- `SHELF_TOKEN`: A Shelf service account token with sufficient permissions", "Secret: stored in the environment variable `SHELF_SECRET`",
		"password = process.env.DB_PASSWORD || \"\";", "const token = localStorage.getItem(\"token\") ?? null;", "token = await login(user.name, user.password)", "password: str = Field(min_length=8, max_length=128)", "const token = req.headers[\"authorization\"] || null;",
		"password: string | null;", "password = os.environ.get(\"DB_PASSWORD\") or None", "token = config.getString(\"auth.token\") || \"\"", "Password: process.env.DB_PASSWORD || \"\"", "secret := os.Getenv(\"APP_SECRET\") + \"\"", "token: getToken({ url, user })", "SHELF_TOKEN=$(cat ../readers.token) shelf list all books", "GRAFANA_PASSWORD=<password> k6 run tests/dashboard.js", "password: <Your Example.com API Key>", "token: ${{ secrets.SHELF_TOKEN }}",
		"password: ${DB_PASSWORD} # from the vault", "token =\ntoken_exchange_url = the url", "Add `deployment-2024.yaml` for the token service", "apikey:\n  description: \"API Key\"\n  type: string",
	} {
		if out, _, why := RedactDocument(text); why != "" || out != text {
			t.Errorf("held back: %q %s", text, why)
		}
	}
	for _, text := range []string{
		"| Setting | Value |\n| --- | --- |\n| Password | five golden digits |", "| Setting | Description |\n| --- | --- |\n| a | b |\n\n| Password | five golden digits |",
		"The `0a1b2c3d-" + "4e5f-6a7b-8c9d` in the output above is the API Key", "Use `Mango2024x1` as the password.",
		"password = getPassword(\"golden orchard digits\")", "password = process.env.DB_PASSWORD || 'five golden digits';",
	} {
		if SecretInDocument(text) == "" {
			t.Errorf("kept: %q", text)
		}
	}
}

func TestSecretUnderAHeading(t *testing.T) {
	for _, c := range []struct {
		heading, text string
		secret        bool
	}{
		{"Password", "five golden digits", true}, {"Admin password", "the default meadow\n\nChange it after the first login.", true}, {"Password", "Orchard42", true}, {"Token", "five golden digits.", true},
		{"API Key", "The `0a1b2c3d-" + "4e5f-6a7b-8c9d` in the output above\nis what you need for the shelf.", true}, {"Token", "Take 0a1b2c3d-" + "4e5f-6a7b-8c9d and put it in the settings of your shelf, then save.", true},
		{"Create a token", "Remove a specified token with the shelf.\n\nThen go on.", false}, {"Change your password", "Before you change it, open the page of your shelf:\n\n1. Go on.", false},
		{"Password", "The password of the user", false}, {"`redis_password`", "The password that should be used to authenticate with the shelf.", false}, {"Optional tokens", "| Option | Description |\n| a | b |", false},
	} {
		if why := SecretUnder(c.heading, c.text); (why != "") != c.secret {
			t.Errorf("%s / %s: %q", c.heading, c.text, why)
		}
	}
}

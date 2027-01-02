package parts

import "testing"

func TestBoundCredentials(t *testing.T) {
	for _, tc := range []struct{ name, body string }{
		{"a.go", `const dbPass = "hunter2horse9"`},
		{"a.go", `const dbPass = "correcthorse"`},
		{"a.go", `var pw = "hunter2horse9"`},
		{"a.go", `if pw == "hunter2horse9" {`},
		{"a.go", `db := sql.Open("postgres", "host=db user=app password=hunter2horse9 dbname=x")`},
		{"a.go", `db := sql.Open("postgres", "host=db user=app password=correcthorse dbname=x")`},
		{"a.go", "const env = `\nDB_PASSWORD=hunter2horse9\n`"},
		{"a.java", `new UsernamePasswordCredentials("app", "hunter2horse9")`},
		{"a.java", `new PasswordAuthentication("app", "hunter2horse9".toCharArray())`},
		{"a.java", `DriverManager.getConnection(url, "app", "hunter2horse9")`},
		{"a.java", "DriverManager.getConnection(\n\turl,\n\t\"app\",\n\t\"hunter2horse9\")"},
		{"a.go", `smtp.PlainAuth("", "app", "hunter2horse9", host)`},
		{"a.go", `req.SetBasicAuth("app", "hunter2horse9")`},
		{"a.py", `password = """hunter2horse9"""`},
		{"a.py", `requests.get(url, auth=("app", "hunter2horse9"))`},
		{"a.py", `def connect(password: str = "hunter2horse9"): pass`},
		{"a.cs", `var cs = "Server=db;User Id=app;Password=hunter2horse9;";`},
		{"a.cs", `string Password { get; } = "hunter2horse9";`},
		{"a.swift", `let password: String? = "hunter2horse9"`},
		{"a.rs", `const PASSWORD: &str = "hunter2horse9";`},
		{"a.rs", `const PASSWORD: &'static str = "hunter2horse9";`},
		{"a.c", `#define DB_PASSWORD "hunter2horse9"`},
		{"a.c", `char password[] = "hunter2horse9";`},
		{"a.c", `static char password[32] = "hunter2horse9";`},
		{"a.php", `define('DB_PASSWORD', 'hunter2horse9');`},
		{"a.cbl", `01 WS-PASSWORD PIC X(8) VALUE 'HUNTER2H'.`},
		{"a.gradle", `password "hunter2horse9"`},
		{"a.yaml", `db_pass: hunter2horse9`},
		{"w.yml", "GH_TOKEN: abcd1234efgh\nOTHER: ${{ github.token }}\n"},
		{"w.yml", "id-token: writeable9\n"},
		{"w.yml", "password: write\n"},
		{"a.go", `s := "{\"password\": \"hunter2horse9\"}"`},
		{"a.go", `log.Print("x"); cfg.Password = "correct horse"`},
		{"a.py", `partial(Signer, secret_key="9f8a7b6c5d")`},
		{"a.py", `connect(password="password")`},
		{"a.go", `NewToken("9f8a7b6c5d4e")`},
		// Assembled here so the fixtures are not tokens themselves.
		{"a.go", `"https://hooks.slack.com/` + `services/T00000000/B00000000/XXXXXXXXXXXXXXXXXXXXXXXX"`},
		{"a.go", `"SG.` + `ngeVfQFYQlKU0ufo8x5d1A.TwL2iGABf9DHoTf-09kqeF8tAmbihYzrnopKc-1s5cr"`},
		{"a.go", `"AccountName=x;AccountKey=` + `Eby8vdM02xNOcqFlqUwJPLlmEtlCDXJ1OUzFT50uSRZ6IFsuFq2UVErCz4I6tq=="`},
		{"a.go", `"redis://:hunter2horse9@host:6379"`},
	} {
		if !unsafeContent(tc.name, []byte(tc.body)) {
			t.Errorf("missed %s %q", tc.name, tc.body)
		}
	}
	for _, tc := range []struct{ name, body string }{
		{"a.go", `bypass := "stage1mode"`},
		{"a.go", `status.Passed = "stage1mode"`},
		{"a.go", `pass := "analysis"`},
		{"a.go", `dbPass := os.Getenv("DB_PASS1")`},
		{"a.go", `fmt.Sprintf("host=%s user=%s password=%s", h, u, p)`},
		{"a.go", `"host=db user=app password=${DB_PASSWORD}"`},
		{"a.go", `"redis://:%s@host:6379"`},
		{"a.go", `const tokenKind = "ident2"`},
		{"a.rs", `const TOKEN: &str = "ident";`},
		{"a.c", `#define TOKEN "ident"`},
		{"a.c", `#define TOKEN_PASTE(a, b) a##b`},
		{"a.java", `DriverManager.getConnection("jdbc:h2:mem:db1", "sa", "")`},
		{"a.java", `new UsernamePasswordCredentials(user, secret)`},
		{"a.py", `auth=(user, key)`},
		{"a.py", `login(user1, get("name2"))`},
		{"a.cs", `string Password { get; set; }`},
		{"a.swift", `let password: String? = nil`},
		{"a.php", `define('DB_PASSWORD', getenv('DB_PASSWORD_1'));`},
		{"a.cbl", `01 WS-PASSWORD PIC X(8).`},
		{"a.cbl", `01 WS-PASSWORD PIC X(8) VALUE SPACES.`},
		{"a.gradle", `password System.getenv("DEPLOY_2")`},
		{"w.yml", "env:\n  GH_TOKEN: ${{ github.token }}\n"},
		{"w.yml", `repo-token: "${{ github.token }}"`},
		{"w.yml", "permissions:\n  id-token: write # for signing\n"},
		{"w.yml", "password: $DB_PASSWORD\n"},
		{"a.md", "token = auth_s.dumps({\"id\": 5})"},
		{"a.rst", `SECRET_KEY = os.environ.get("SECRET_KEY")`},
		{"a.py", `assert "Confirm Password: " in result.output`},
		{"a.go", `log.Fatalln("failed to retrieve token:", err)`},
		{"a.go", `EnvVaultToken = "VAULT_TOKEN"`},
		{"a.go", `parser.Token{Token: '+', Literal: "+"}`},
		{"a.java", `assertNextToken("character" + BACKSPACE, lexer);`},
		{"a.java", `String OPT_PASSWORD = "p";`},
		{"a.py", `partial(Signer, secret_key="secret-key")`},
	} {
		if unsafeContent(tc.name, []byte(tc.body)) {
			t.Errorf("false positive %s %q", tc.name, tc.body)
		}
	}
}

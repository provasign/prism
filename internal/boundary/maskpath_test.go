package boundary

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

// The path of a webhook's URL is a credential, and is not recorded.
func TestSecretsInAPath(t *testing.T) {
	const secret = "aBcD1234efGH5678ijKL9012"
	for _, c := range [][3]string{
		{"hooks.slack.com", "/services/T01ABCDEF/B02ABCDEF/" + secret, "/services/{}/{}/{}"},
		{"x.webhook.office.com", "/webhookb2/11111111-aaaa-3333-4444-555555555555@99999999-aaaa-3333-4444-555555555555/IncomingWebhook/0123456789abcdef0123456789abcdef", "/webhookb2/{}/IncomingWebhook/{}"},
		{"discord.com", "/api/webhooks/123456789012345678/" + secret, "/api/webhooks/{}/{}"},
		{"api.example.com", "/v1/" + secret + "/send", "/v1/{}/send"},
		{"orders.example.com", "/orders/v1/customer-statements", "/orders/v1/customer-statements"},
		{"orders", "/api/2024-01/items", "/api/2024-01/items"},
		{"orders", "/users/{id}", "/users/{id}"},
	} {
		if got := MaskPath(c[0], c[1]); got != c[2] {
			t.Errorf("MaskPath(%s%s) = %s, want %s", c[0], c[1], got, c[2])
		}
	}
	line := `await post("https://hooks.slack.com/services/T01ABCDEF/B02ABCDEF/` + secret + `", { to: "https://orders.example.com/orders/v1" })`
	if got := MaskURLs(line); strings.Contains(got, secret) || !strings.Contains(got, "https://orders.example.com/orders/v1") {
		t.Errorf("a line: %s", got)
	}
	for _, c := range [][3]string{
		{"SLACK_WEBHOOK_URL", "https://hooks.slack.com/services/T01ABCDEF/B02ABCDEF/" + secret, "hooks.slack.com/services/{}/{}/{}"},
		{"ALERT_HOOK_URL", "https://alerts.example.com/in/ab12cd", "alerts.example.com/in/{}"},
		{"TOKEN_URL", "https://idp.example.com/oauth/token", "idp.example.com/oauth/token"},
		{"TOKEN_VERIFICATION_API_URL", "https://tokens.example.com", "tokens.example.com"},
		{"TOKEN_URL", "https://idp.example.com/?key=1", ""},
		{"API_TOKEN", "https://idp.example.com/x", ""},
		{"SECRET_URL", "https://idp.example.com/x", ""},
	} {
		a, ok := address(c[0], c[1])
		if got := a.Host + a.Path; ok != (c[2] != "") || ok && got != c[2] {
			t.Errorf("%s=%s is read as %q (%v), want %q", c[0], c[1], got, ok, c[2])
		}
	}
	var f jsFixture
	f.file("a.js", `fetch('https://hooks.slack.com/services/T01ABCDEF/B02ABCDEF/`+secret+`', { method: 'POST' });`)
	e := f.run().Endpoints[0]
	if got := MaskKey(e.Target, e.Key); got != "http:POST /services/{}/{}/{}" {
		t.Errorf("a call: %s", got)
	}
}

// Nothing in an uploaded line says who may log in.
func TestSecretsInALine(t *testing.T) {
	for _, c := range [][2]string{
		{`- uri: http://svc:hunter2@orders:8080/api`, `- uri: http://orders:8080/api`},
		{`url = "jdbc:postgresql://app:hunter2@db:5432/orders?user=app&password=hunter2"`, `url = "jdbc:postgresql://db:5432/orders?user={}&password={}"`},
		{`fetch("https://a:b@h.example.com/x?token=zzz&page=${n}")`, `fetch("https://h.example.com/x?token={}&page=${n}")`},
		{`git clone ssh://git@git.example.com/o/r.git`, `git clone ssh://git@git.example.com/o/r.git`},
		{`fetch("https://orders.example.com/orders/v1")`, `fetch("https://orders.example.com/orders/v1")`},
	} {
		if got := MaskURLs(c[0]); got != c[1] {
			t.Errorf("MaskURLs(%s)\n got %s\nwant %s", c[0], got, c[1])
		}
	}
	for _, c := range [][2]string{
		{`client = Client(api_key="abc123", region="eu")`, `client = Client(api_key="…", region="eu")`},
		{`cfg.Password = "p\"w"; log("x")`, `cfg.Password = "…"w"; log("x")`},
		{`{"clientSecret": 'q', "name": 'orders'}`, `{"clientSecret": '…', "name": 'orders'}`},
		{`req.header("Authorization-Token", "abc")`, `req.header("Authorization-Token", "…")`},
		{`password = "${DB_PASSWORD}"`, `password = "${DB_PASSWORD}"`},
		{`orders.list("open")`, `orders.list("open")`},
	} {
		if got := MaskSecrets(c[0]); got != c[1] {
			t.Errorf("MaskSecrets(%s)\n got %s\nwant %s", c[0], got, c[1])
		}
	}
	if got := MaskCryptoCall("npm:jsonwebtoken#sign", `jwt.sign({ u }, 'k1', { algorithm: "HS256" })`); strings.Contains(got, "k1") {
		t.Errorf("a key: %s", got)
	}
	if got := MaskCryptoCall("npm:express#Router.get", `r.get('/orders')`); got != `r.get('/orders')` {
		t.Errorf("not a crypto call: %s", got)
	}
}

// Every way a setting's path was recorded with the secret still in it.
func TestSecretsInASettingsPath(t *testing.T) {
	for _, c := range [][3]string{
		{"PARTNER_URL_FULL", "${PARTNER_URL:https://partner.example.com}/v1?api_key=topsecretvalue99", "/v1"},
		{"ALERT_URL", "${HOOKS_BASE:https://hooks.example.com}/services/T0A1B2C3/B0D4E5F6/aBcD1234eFgH5678iJkL", "/services/{}/{}/{}"},
		{"SOME_URL", "${BASE_URL}/v1?api_key=topsecretvalue99", "/v1"},
		{"CHAT_API_URL", "https://chat.example.org/bot110201543:AAHdqTcvCH1vGWJxfSeofSAs0K5PALDsaw", "/{}"},
	} {
		a, ok := address(c[0], c[1])
		if !ok || a.Path != c[2] {
			t.Errorf("%s=%s: path %q (%v), want %q", c[0], c[1], a.Path, ok, c[2])
		}
	}
	env := []string{"API_KEY=correcthorsebatterystaple", "MID=$API_KEY", "ORDERS_URL=https://orders.example.com/$MID/v1", "BASE=https://billing.example.com", "BILLING_URL=$BASE/v2"}
	paths := map[string]string{}
	for _, x := range Settings([]string{".env"}, func(string) []string { return env }) {
		paths[x.Name] = x.Host + x.Path
	}
	if paths["ORDERS_URL"] != "orders.example.com/{}/v1" || paths["BILLING_URL"] != "billing.example.com/v2" {
		t.Errorf("settings of an env file: %v", paths)
	}
}

// A 329-byte env file whose lines double each other asked for a gigabyte.
func TestAnEnvFileThatDoubles(t *testing.T) {
	lines := []string{"A0=0123456789"}
	for i := 1; i < 60; i++ {
		lines = append(lines, fmt.Sprintf("A%d=$A%d$A%d", i, i-1, i-1))
	}
	start := time.Now()
	Settings([]string{".env"}, func(string) []string { return lines })
	if d := time.Since(start); d > time.Second {
		t.Errorf("took %v", d)
	}
}

// Annotations that name nothing, and a method being typed: both ended the
// process (a stack overflow cannot be recovered from).
func TestScannersSurviveWhatIsNotThere(t *testing.T) {
	read := func(file string) []string {
		return strings.Split(`package x;
public class L {
  @RabbitListener(bindings = @QueueBinding(value = @Queue, exchange = @Exchange(value = "auto.exch"), key = "k"))
  public void take(String s) {}
  @RabbitListener(queues = @Queue)
  public void other(String s) {}
  static String send(String address, ) { return client.get(address); }
  void go() { send("http://orders/x", ); send("http://orders/x"); }
}`, "\n")
	}
	names := map[string]bool{}
	for _, e := range Messages([]string{"L.java"}, nil, read).Endpoints {
		names[e.Key] = true
	}
	found := false
	for k := range names {
		found = found || strings.Contains(k, "auto.exch")
	}
	if !found {
		t.Errorf("the exchange beside an unnamed queue: %v", names)
	}
}

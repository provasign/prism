package boundary

import (
	"strings"
	"testing"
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

package boundary

import (
	"strings"
	"testing"
)

// The address is a field of the application's own class for its settings,
// filled by that class's own lookup.
func TestJavaSettingsClass(t *testing.T) {
	const sender = `package com.acme;
import java.net.HttpURLConnection;
public class Sender {
    void send(String body) throws Exception {
        URL url = new URL(AppConfig.get_OrderPostUrl());
        HttpURLConnection c = (HttpURLConnection) url.openConnection();
        c.setRequestMethod("POST");
    }
}`
	const setting = "POST / -> ${OrderFile.PostUrl}"
	for name, c := range map[string]struct{ want, body string }{
		"filled by init()": {setting, `    public static void init() {
        label = resolve("Order.Label");
        orderPostUrl = resolve("OrderFile.PostUrl");
    }
    private static String resolve(String key) {
        return props.getProperty(key);
    }`},
		"cleared when it fails": {setting, `    public static void init() {
        try {
            AppConfig.orderPostUrl = resolve("OrderFile.PostUrl");
        } catch (Exception e) { orderPostUrl = null; }
    }
    private static String resolve(String key) {
        String v = System.getenv(key);
        if (v == null) { v = props.getProperty(key); }
        return v;
    }`},
		"a lookup that does more": {setting, `    static { orderPostUrl = resolve("OrderFile.PostUrl").trim(); }
    private static String resolve(String key) {
        String v = props.getProperty(prefix + key);
        if (v == null) return "";
        return Vault.decode(v);
    }`},
		"filled twice": {"POST / -> ${_OrderPostUrl}", `    static void init(boolean old) {
        if (old) orderPostUrl = resolve("OrderFile.OldUrl");
        orderPostUrl = resolve("OrderFile.PostUrl");
        orderPostUrl = resolve("OrderFile.NewUrl");
    }
    private static String resolve(String key) {
        return props.getProperty(key);
    }`},
	} {
		f := fixture{refs: []Ref{}}
		f.add("src/com/acme/AppConfig.java", "package com.acme;\npublic class AppConfig {\n    private static String orderPostUrl;\n"+c.body+"\n    public static String get_OrderPostUrl() {\n        return orderPostUrl;\n    }\n}")
		f.add("src/com/acme/Sender.java", sender)
		if got := targets(f.run()); got != c.want {
			t.Errorf("%s: got %q, want %q", name, got, c.want)
		}
	}
}

// The method is an argument of the application's own way of sending.
func TestJavaMethodFromTheCaller(t *testing.T) {
	const both = "POST /api/v4/projects/{}/requests -> \nGET /api/v4/items/{} -> "
	for name, c := range map[string]struct{ want, imports, send, own string }{
		"java.net.http": {both, "java.net.http.*", `HttpRequest r = HttpRequest.newBuilder(URI.create("https://" + host + "/api/v4" + path))
            .header("T", token).method(method, body == null ? BodyPublishers.noBody() : BodyPublishers.ofString(body)).build();`, ""},
		"a builder kept": {both, "java.net.http.*", `HttpRequest.Builder b = HttpRequest.newBuilder(URI.create("https://" + host + "/api/v4" + path)).header("T", token);
        b.method(method, BodyPublishers.ofString(body));
        HttpRequest r = b.build();`, ""},
		"HttpURLConnection": {both, "java.net.HttpURLConnection", `HttpURLConnection c = (HttpURLConnection) new URL("https://" + host + "/api/v4" + path).openConnection();
        c.setRequestMethod(method);`, ""},
		"OkHttp":            {both, "okhttp3.*", `Request r = new Request.Builder().url("https://" + host + "/api/v4" + path).method(method, body).build();`, ""},
		"a path of its own": {"GET /all -> hub.example.com\nPOST /all -> hub.example.com", "okhttp3.*", `Request r = new Request.Builder().url("https://hub.example.com/all").method(method, body).build();`, ""},
		"a query":           {"POST /send?key={} -> hub.example.com", "java.net.http.*", `HttpRequest r = HttpRequest.newBuilder(URI.create("https://hub.example.com/send?key=" + token)).POST(body).build();`, ""},
		"nobody says":       {"* /all -> hub.example.com", "okhttp3.*", `Request r = new Request.Builder().url("https://hub.example.com/all").method(this.verb, body).build();`, ""},
	} {
		f := fixture{refs: []Ref{}}
		f.add("src/com/acme/Api.java", strings.NewReplacer("IMPORT", c.imports, "SEND", c.send).Replace(`package com.acme;
import IMPORT;
public class Api {
    String hub(String host, String token, String method, String path, String body) throws Exception {
        SEND
        return read(r);
    }
    void create(String id) throws Exception {
        String r = hub(h, t, "POST", "/projects/" + id + "/requests", json);
    }
    void one(String id) throws Exception {
        String r = hub(h, t, HttpMethod.GET.name(), "/items/" + id, null);
    }
}`))
		if got := targets(f.run()); got != c.want {
			t.Errorf("%s: got\n%s\nwant\n%s", name, got, c.want)
		}
	}
}

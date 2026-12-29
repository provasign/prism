package cli

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/provasign/prism/v2/internal/core"
	"github.com/provasign/prism/v2/internal/linkserver"
	"github.com/provasign/prism/v2/internal/testtool"
)

// Three services with no code in common: a web application calls orders,
// and orders calls accounts. Each uploads. A trace follows the request from
// one to the next in both directions, from what the server holds.
//
// In web the handler is written in place. In orders it is too, and the call
// to accounts is in a function of another file that the handler calls. The
// health route of orders leads nowhere, and a job of orders that calls
// accounts belongs to no route.
func TestWorkspaceTraceThreeServices(t *testing.T) {
	testtool.Require(t, "git")
	base, server := linkServerFixture(t)
	repo := func(name string, files map[string]string) string {
		dir := filepath.Join(base, name)
		writeCLIFile(t, dir, ".gitignore", ".grove/\n.prism/\nnode_modules/\n")
		writeCLIFile(t, dir, "prism.yaml", "version: 2\nworkspace_server: "+server+"\n")
		for rel, src := range files {
			writeCLIFile(t, dir, rel, src)
		}
		commitAll(t, dir)
		if rc := cmdIndex([]string{dir}); rc != 0 {
			t.Fatalf("index %s rc=%d", name, rc)
		}
		return dir
	}
	web := repo("web", map[string]string{
		"package.json": `{ "name": "web", "version": "1.0.0", "main": "src/server.js" }` + "\n",
		"src/server.js": `const express = require('express');
const axios = require('axios');

const app = express();
app.get('/checkout/:id', async (req, res) => {
  const r = await axios.get('http://orders/api/orders/' + req.params.id);
  res.json(r.data);
});

module.exports = app;
`})
	orders := repo("orders", map[string]string{
		"package.json": `{ "name": "orders", "version": "1.0.0", "main": "src/app.js" }` + "\n",
		"src/app.js": `const express = require('express');
const accounts = require('./accounts');

const app = express();
app.get('/api/orders/:id', async function (req, res) {
  const order = { id: req.params.id };
  order.account = await accounts.load(order.id);
  res.json(order);
});
app.get('/health', (req, res) => {
  res.send('ok');
});

module.exports = app;
`,
		"src/accounts.js": `const axios = require('axios');

async function load(id) {
  return axios.get('http://accounts/api/accounts/' + id);
}

module.exports = { load };
`,
		"src/job.js": `const axios = require('axios');

async function sweep() {
  return axios.delete('http://accounts/api/accounts/stale');
}

module.exports = { sweep };
`})
	accounts := repo("accounts", map[string]string{
		"pom.xml": "<project><modelVersion>4.0.0</modelVersion><groupId>com.acme</groupId><artifactId>accounts</artifactId><version>1.0</version></project>\n",
		"src/main/resources/application.properties": "spring.application.name=accounts\n",
		"src/main/java/com/acme/accounts/AccountController.java": `package com.acme.accounts;

@RestController
@RequestMapping("/api/accounts")
public class AccountController {
    @GetMapping("/{accountId}")
    public Account get(@PathVariable String accountId) { return null; }

    @DeleteMapping("/stale")
    public void sweep() { }
}

class Account {}
`})
	var ordersBundle linkserver.Bundle
	for name, dir := range map[string]string{"web": web, "orders": orders, "accounts": accounts} {
		b := pushConsumer(t, dir, server, "example.org/shop/"+name)
		if name == "orders" {
			ordersBundle = b
		}
	}
	// What orders uploaded: the route leads to the call, the call says so,
	// and neither the health route nor the job is tied to anything.
	for _, d := range ordersBundle.Defs {
		switch d.Key {
		case "http:GET /api/orders/{}":
			if len(d.Reaches) != 1 || d.Reaches[0].Key != "http:GET /api/accounts/{}" || d.Reaches[0].File != "src/accounts.js" || d.Reaches[0].Line != 4 || d.Service != "orders" {
				t.Fatalf("GET /api/orders/{}: %+v", d)
			}
		case "http:GET /health":
			if len(d.Reaches) != 0 {
				t.Fatalf("GET /health reaches %+v", d.Reaches)
			}
		}
	}
	for _, r := range ordersBundle.Refs {
		switch r.Key {
		case "http:GET /api/accounts/{}":
			if len(r.Reached) != 1 || r.Reached[0] != "http:GET /api/orders/{}" {
				t.Fatalf("the call to accounts is reached from %v", r.Reached)
			}
		case "http:DELETE /api/accounts/stale":
			if len(r.Reached) != 0 {
				t.Fatalf("the job's call is reached from %v", r.Reached)
			}
		}
	}

	t.Chdir(web)
	trace := func(args ...string) string {
		t.Helper()
		out := captureStdout(func() {
			if rc := workspaceTrace(args); rc != 0 {
				t.Errorf("workspace trace %v rc=%d", args, rc)
			}
		})
		t.Logf("trace %v:\n%s", args, out)
		return out
	}
	// Down from the web application: three services.
	out := trace("GET /checkout/{id}")
	requireLines(t, out,
		"GET /checkout/:id  served by example.org/shop/web@",
		"    -> GET /api/orders/:id  called at example.org/shop/web:src/server.js:6  [service orders]",
		"       served by example.org/shop/orders@",
		"       -> GET /api/accounts/{accountId}  called at example.org/shop/orders:src/accounts.js:4  [service accounts]",
		"          served by example.org/shop/accounts@",
		"AccountController.get  src/main/java/com/acme/accounts/AccountController.java:6",
		"  called by: none recorded",
	)
	// Up from accounts, with the method and the path as two arguments.
	out = trace("GET", "/api/accounts/{id}", "--up")
	requireLines(t, out,
		"    <- example.org/shop/orders:src/accounts.js:4  `return axios.get('http://accounts/api/accounts/' + id);`  [service accounts]",
		"       inside GET /api/orders/:id  served by example.org/shop/orders@",
		"       <- example.org/shop/web:src/server.js:6  `const r = await axios.get('http://orders/api/orders/' + req.params.id);`  [service orders]",
		"          inside GET /checkout/:id  served by example.org/shop/web@",
	)
	if strings.Contains(out, "calls:") {
		t.Fatalf("--up printed what the route calls:\n%s", out)
	}
	// The job's call is listed and belongs to no route.
	out = trace("DELETE /api/accounts/stale", "--up")
	requireLines(t, out,
		"    <- example.org/shop/orders:src/job.js:4  `return axios.delete('http://accounts/api/accounts/stale');`  [service accounts]",
		"       no route recorded for example.org/shop/orders leads to it",
	)
	// One service away only.
	if out = trace("GET /checkout/{id}", "--depth", "1", "--down"); strings.Contains(out, "example.org/shop/accounts") || !strings.Contains(out, "example.org/shop/orders@") {
		t.Fatalf("--depth 1 went further or not far enough:\n%s", out)
	}
	// The same as data.
	var res core.TraceResult
	if err := json.Unmarshal([]byte(trace("GET /checkout/{id}", "--format", "json")), &res); err != nil {
		t.Fatal(err)
	}
	if len(res.Roots) != 1 || len(res.Roots[0].Calls) != 1 || len(res.Roots[0].Calls[0].Calls) != 1 ||
		res.Roots[0].Calls[0].Calls[0].Repo != "example.org/shop/accounts" || res.Roots[0].Calls[0].Calls[0].Call.Line != 4 {
		t.Fatalf("trace as JSON: %+v", res.Roots)
	}
	// A route nobody serves, and something that is no route.
	requireLines(t, trace("GET /nothing/here"), "GET /nothing/here: no uploaded repository serves it", "  called by: none recorded")
	if rc := workspaceTrace([]string{"orders"}); rc != 1 {
		t.Fatalf("a name that is no route: rc=%d, want 1", rc)
	}
	// A server that refuses is not a server with no answer. All refused:
	// there is no trace.
	refuse := map[string]bool{"/link/define": true, "/link/consumers": true}
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if refuse[r.URL.Path] {
			w.WriteHeader(http.StatusServiceUnavailable)
			io.WriteString(w, `{"error":"the access check did not answer"}`)
			return
		}
		req, _ := http.NewRequest(r.Method, server+r.URL.Path, r.Body)
		req.Header = r.Header
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		defer resp.Body.Close()
		w.WriteHeader(resp.StatusCode)
		_, _ = io.Copy(w, resp.Body)
	}))
	defer proxy.Close()
	ask := func(args ...string) (rc int, out, errOut string) {
		errOut = captureStderr(func() {
			out = captureStdout(func() { rc = workspaceTrace(append(args, "--server", proxy.URL)) })
		})
		return
	}
	for _, format := range []string{"text", "json"} {
		rc, out, errOut := ask("GET /checkout/{id}", "--format", format)
		if rc != 1 || out != "" || !strings.Contains(errOut, "NOT REACHED") || !strings.Contains(errOut, "the access check did not answer") {
			t.Fatalf("%s, everything refused: rc=%d\n%s\n%s", format, rc, out, errOut)
		}
	}
	// Only the question who calls it refused: what was found is printed,
	// and "none recorded" is not claimed.
	delete(refuse, "/link/define")
	rc, out, errOut := ask("GET /api/orders/{id}")
	if rc != 1 || !strings.Contains(out, "served by example.org/shop/accounts@") || !strings.Contains(out, "  called by: not known: the link server did not answer") ||
		strings.Contains(out, "called by: none recorded") || !strings.Contains(errOut, "not whole") {
		t.Fatalf("callers refused: rc=%d\n%s\n%s", rc, out, errOut)
	}
	_, out, _ = ask("GET /api/orders/{id}", "--json")
	res = core.TraceResult{}
	if err := json.Unmarshal([]byte(out), &res); err != nil || res.Incomplete == "" || !strings.Contains(res.Roots[0].Note, "not known") {
		t.Fatalf("callers refused, as JSON: %v\n%s", err, out)
	}
}

// A detached upload can still negotiate format 4. Named branches must
// refuse an old server before sending anything it can store.
func TestPushToAFormat4ServerSaysReachWasLeftOut(t *testing.T) {
	testtool.Require(t, "git")
	base, _ := filepath.EvalSymlinks(t.TempDir())
	t.Setenv("PRISM_STATE_DIR", filepath.Join(base, "state"))
	t.Setenv("PRISM_LINK_TOKEN", "s3cret")
	var got []linkserver.Bundle
	old := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		data, _ := io.ReadAll(r.Body)
		var b linkserver.Bundle
		if err := json.Unmarshal(data, &b); err != nil { // compressed: it never reads that
			w.WriteHeader(http.StatusBadRequest)
			_ = json.NewEncoder(w).Encode(map[string]string{"error": err.Error()})
			return
		}
		got = append(got, b)
		if b.Format > 4 {
			w.WriteHeader(http.StatusBadRequest)
			io.WriteString(w, `{"error":"bundle format 5 is newer than this server accepts (up to 4); upgrade the link server"}`)
			return
		}
		io.WriteString(w, `{"stored":"x@y"}`)
	}))
	defer old.Close()
	dir := filepath.Join(base, "orders")
	writeCLIFile(t, dir, ".gitignore", ".grove/\n.prism/\n")
	writeCLIFile(t, dir, "package.json", `{ "name": "orders", "version": "1.0.0" }`+"\n")
	writeCLIFile(t, dir, "src/app.js", `const express = require('express');
const axios = require('axios');

const app = express();
app.get('/api/orders/:id', async function (req, res) {
  res.json(await axios.get('http://accounts/api/accounts/' + req.params.id));
});
`)
	commitAll(t, dir)
	if rc := cmdIndex([]string{dir}); rc != 0 {
		t.Fatalf("index rc=%d", rc)
	}
	t.Chdir(dir)
	var rc int
	if rc := workspaceExport(true, []string{"--server", old.URL, "--repo", "example.org/shop/orders"}); rc != 1 || len(got) != 1 || got[0].SHA != "" {
		t.Fatalf("old server received a publishable branch upload or reported success: rc=%d", rc)
	}
	got = nil
	gitIn(t, dir, "checkout", "-q", "--detach")
	errOut := captureStderr(func() {
		captureStdout(func() { rc = workspaceExport(true, []string{"--server", old.URL, "--repo", "example.org/shop/orders"}) })
	})
	if rc != 0 || len(got) != 2 {
		t.Fatalf("push rc=%d, %d uploads\n%s", rc, len(got), errOut)
	}
	if !got[0].HasReach() || got[1].Format != 4 || got[1].HasReach() || got[1].Boundaries == nil || got[1].Boundaries.Serves != 1 || got[1].Boundaries.Calls != 1 {
		t.Fatalf("first upload reach %v; second format %d, reach %v, boundaries %+v", got[0].HasReach(), got[1].Format, got[1].HasReach(), got[1].Boundaries)
	}
	if !strings.Contains(errOut, "the server accepts bundle format 4, so which routes lead to which calls was not uploaded") || strings.Contains(errOut, "were not uploaded; upgrade") {
		t.Fatalf("push said:\n%s", errOut)
	}
}

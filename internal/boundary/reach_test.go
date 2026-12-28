package boundary

import (
	"fmt"
	"strconv"
	"strings"
	"testing"
)

// reachGraph is a call graph written as "caller>callee@line" items.
func reachGraph(edges ...string) func(ids []string) []CallEdge {
	return func(ids []string) []CallEdge {
		want := map[string]bool{}
		for _, id := range ids {
			want[id] = true
		}
		var out []CallEdge
		for _, e := range edges {
			pair, at, _ := strings.Cut(e, "@")
			from, to, _ := strings.Cut(pair, ">")
			if !want[to] {
				continue
			}
			ce := CallEdge{From: from, To: to}
			var line int
			if _, err := fmt.Sscan(at, &line); err == nil {
				ce.Lines = []int{line}
			}
			out = append(out, ce)
		}
		return out
	}
}

func fn(file, qualified string, line, end int) Symbol {
	return Symbol{Kind: "method", Name: qualified, Qualified: qualified, File: file, Line: line, End: end, ID: file + "::" + qualified}
}

func reachOf(res Result) string {
	var out []string
	for _, e := range res.Endpoints {
		switch {
		case e.Role == Calls:
			out = append(out, e.Key+" <- "+strings.Join(e.ReachedFrom, ", "))
		case len(e.Reaches) > 0:
			var to []string
			for _, o := range e.Reaches {
				to = append(to, fmt.Sprintf("%s (%s:%d)", o.Key, o.File, o.Line))
			}
			out = append(out, e.Key+" -> "+strings.Join(to, ", "))
		}
	}
	return strings.Join(out, "\n")
}

// A controller method calls a service through an interface; the
// implementation calls a Feign client. The route reaches the client's call.
// A second route in the same controller reaches nothing, and a helper both
// routes share is reached from both.
func TestReachThroughTheCallGraph(t *testing.T) {
	syms := []Symbol{
		fn("C.java", "C.create", 10, 14), fn("C.java", "C.get", 16, 20),
		fn("S.java", "SImpl.create", 5, 9), fn("S.java", "SImpl.audit", 11, 13),
		fn("Auth.java", "Auth.createUser", 3, 4), fn("Log.java", "Log.send", 3, 4),
	}
	res := Result{Endpoints: []Endpoint{
		{Role: Serves, Key: "http:POST /", File: "C.java", Line: 10, From: "C.create"},
		{Role: Serves, Key: "http:GET /{}", File: "C.java", Line: 16, From: "C.get"},
		{Role: Calls, Key: "http:POST /uaa/users", Target: "auth-service", File: "Auth.java", Line: 3, From: "Auth.createUser"},
		{Role: Calls, Key: "http:POST /log", File: "Log.java", Line: 3, From: "Log.send"},
	}}
	Reach(&res, syms, func(string) []string { return nil }, reachGraph(
		"S.java::SImpl.create>Auth.java::Auth.createUser@7",
		"C.java::C.create>S.java::SImpl.create@12", // through the interface
		"S.java::SImpl.create>S.java::SImpl.audit@8",
		"C.java::C.get>S.java::SImpl.audit@18",
		"S.java::SImpl.audit>Log.java::Log.send@12",
		"S.java::SImpl.audit>S.java::SImpl.audit@12", // recursion ends
	))
	want := "http:POST / -> http:POST /uaa/users (Auth.java:3), http:POST /log (Log.java:3)\n" +
		"http:GET /{} -> http:POST /log (Log.java:3)\n" +
		"http:POST /uaa/users <- http:POST /\n" +
		"http:POST /log <- http:GET /{}, http:POST /"
	if got := reachOf(res); got != want {
		t.Fatalf("reach:\n%s\nwant:\n%s", got, want)
	}
}

// Handlers written in place, in one function that registers them all: a
// call belongs to the handler it is written in, not to every route the
// function registers. A helper called from inside one handler is reached
// from that one only.
func TestReachOfHandlersWrittenInPlace(t *testing.T) {
	src := strings.Split(`module.exports = function (app) {
  app.get("/cart", function (req, res) {
    request(cartsUrl + "/" + id, function (e, r, body) { // ) in a comment
      res.send(")" + body);
    });
  });
  app.delete("/cart", function (req, res) {
    helper(req);
  });
  app.get("/health", ok);
};
function helper(req) {
  request.delete(cartsUrl);
}
app.post("/pay", (req, res) => request.post(payUrl).pipe(res));`, "\n")
	syms := []Symbol{
		{Kind: "function", Qualified: "exports", File: "cart.js", Line: 1, End: 11, ID: "cart.js::exports"},
		{Kind: "function", Qualified: "helper", File: "cart.js", Line: 12, End: 14, ID: "cart.js::helper"},
	}
	res := Result{Endpoints: []Endpoint{
		{Role: Serves, Key: "http:GET /cart", File: "cart.js", Line: 2, From: "exports", Inline: true},
		{Role: Serves, Key: "http:DELETE /cart", File: "cart.js", Line: 7, From: "exports", Inline: true},
		{Role: Serves, Key: "http:GET /health", File: "cart.js", Line: 10, From: "exports", Inline: true},
		{Role: Calls, Key: "http:GET /carts/{}", File: "cart.js", Line: 3},
		{Role: Calls, Key: "http:DELETE /carts", File: "cart.js", Line: 13},
		{Role: Serves, Key: "http:POST /pay", File: "cart.js", Line: 15, Inline: true},
		{Role: Calls, Key: "http:POST /charge", File: "cart.js", Line: 15},
	}}
	Reach(&res, syms, func(string) []string { return src }, reachGraph("cart.js::exports>cart.js::helper@8"))
	want := "http:GET /cart -> http:GET /carts/{} (cart.js:3)\n" +
		"http:DELETE /cart -> http:DELETE /carts (cart.js:13)\n" +
		"http:GET /carts/{} <- http:GET /cart\n" +
		"http:DELETE /carts <- http:DELETE /cart\n" +
		"http:POST /pay -> http:POST /charge (cart.js:15)\n" +
		"http:POST /charge <- http:POST /pay"
	if got := reachOf(res); got != want {
		t.Fatalf("reach:\n%s\nwant:\n%s", got, want)
	}
}

func TestStatementEnd(t *testing.T) {
	src := strings.Split("app.get('/a', h);\napp.post('/b', (req, res) => {\n  f(`x ${y}\n )`); // )\n  /* ) */ g(')');\n});\nconst x = 1;\nrouter.route('/c')\n  .get(h);", "\n")
	for line, want := range map[int]int{1: 1, 2: 6, 7: 7, 8: 8, 99: 99} {
		if got := statementEnd(src, line); got != want {
			t.Errorf("statementEnd(line %d) = %d, want %d", line, got, want)
		}
	}
}

// A call that many routes lead to, and one that is too deep in the code to
// look for all of them.
func TestReachSaysWhatItLeavesOut(t *testing.T) {
	run := func(routes, helpers int) Result {
		var res Result
		syms := []Symbol{{ID: "c", Kind: "function", Name: "c", Qualified: "c", File: "c.go", Line: 1, End: 9}}
		into := map[string][]CallEdge{}
		for i := range routes {
			id := "r" + strconv.Itoa(i)
			syms = append(syms, Symbol{ID: id, Kind: "function", Name: id, Qualified: id, File: "r.go", Line: i*10 + 1, End: i*10 + 5})
			res.Endpoints = append(res.Endpoints, Endpoint{Role: Serves, Key: "http:GET /" + id, File: "r.go", Line: i*10 + 1, From: id})
			into["c"] = append(into["c"], CallEdge{From: id, To: "c", Lines: []int{i*10 + 2}})
		}
		for i := range helpers {
			into["c"] = append(into["c"], CallEdge{From: "h" + strconv.Itoa(i), To: "c"})
			into["h"+strconv.Itoa(i)] = []CallEdge{{From: "far" + strconv.Itoa(i), To: "h" + strconv.Itoa(i)}}
		}
		res.Endpoints = append(res.Endpoints, Endpoint{Role: Calls, Key: "http:GET /out", File: "c.go", Line: 2})
		Reach(&res, syms, func(string) []string { return nil }, func(ids []string) (out []CallEdge) {
			for _, id := range ids {
				out = append(out, into[id]...)
			}
			return out
		})
		return res
	}
	last := func(r Result) Endpoint { return r.Endpoints[len(r.Endpoints)-1] }
	if r := run(MaxReachedFrom+2, 0); len(last(r).ReachedFrom) != MaxReachedFrom || last(r).MoreReachedFrom != 2 || len(r.Gaps) != 0 {
		t.Errorf("%d routes, %d more, gaps %v", len(last(r).ReachedFrom), last(r).MoreReachedFrom, r.Gaps)
	}
	if r := run(3, reachSymbols+1); last(r).MoreReachedFrom != Uncounted || len(r.Gaps) != 1 || len(last(r).ReachedFrom) != 3 {
		t.Errorf("%d routes, %d more, gaps %v", len(last(r).ReachedFrom), last(r).MoreReachedFrom, r.Gaps)
	}
	if r := run(3, 5); last(r).MoreReachedFrom != 0 || len(r.Gaps) != 0 {
		t.Errorf("a small one: %d more, gaps %v", last(r).MoreReachedFrom, r.Gaps)
	}
}

// A file of more lines than are read is a gap.
func TestLongFilesAreGaps(t *testing.T) {
	src := strings.Split(strings.Repeat("\n", 30001)+"fetch('/x')", "\n")
	read := func(string) []string { return src }
	none := func() []string { return nil }
	for name, res := range map[string]Result{"js": Node([]string{"a.js"}, none, nil, read), "go": Scripts([]string{"a.go"}, none, nil, read), "queue": Messages([]string{"A.java"}, nil, read)} {
		if len(res.Gaps) != 1 || !strings.Contains(res.Gaps[0].Why, "lines, not read") {
			t.Errorf("%s: %+v", name, res)
		}
	}
}

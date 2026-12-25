package boundary

import (
	"strings"
	"testing"
)

func TestSpringConfigurationNamesTheService(t *testing.T) {
	files := map[string]string{
		"accounts/src/main/resources/bootstrap.yml": `spring:
  application:
    name: Account-Service   # registered in the discovery server
  cloud:
    config:
      uri: http://config:8888
`,
		"accounts/src/main/resources/application.yml": `server:
  port: 6000
  servlet:
    context-path: /accounts/
---
spring:
  config.activate.on-profile: test
server:
  servlet:
    context-path: /ignored
`,
		"ledger/src/main/resources/application.properties": `# comment
spring.application.name = ledger
server.servlet.context-path=${CONTEXT_PATH:/ledger}
`,
		"gateway/src/main/resources/application.yaml": `spring.application.name: "${APP_NAME}"
server.servlet.context-path: ${BASE}
`,
	}
	read := func(file string) []string {
		src, ok := files[file]
		if !ok {
			return nil
		}
		return strings.Split(src, "\n")
	}
	for dir, want := range map[string]Service{
		"accounts": {Name: "account-service", BasePath: "/accounts", Dir: "accounts", File: "accounts/src/main/resources/bootstrap.yml", Line: 3},
		"ledger":   {Name: "ledger", BasePath: "/ledger", Dir: "ledger", File: "ledger/src/main/resources/application.properties", Line: 2},
		"gateway":  {Dir: "gateway"}, // set from the environment: not known here
		"absent":   {Dir: "absent"},
	} {
		if got := springService(dir, read); got != want {
			t.Errorf("%s: got %+v, want %+v", dir, got, want)
		}
	}

	// Served routes go under the base path and carry the service's name;
	// a call is left as the calling code writes it.
	var f fixture
	f.add("accounts/src/main/java/com/acme/AccountController.java", `package com.acme;
@RestController
public class AccountController {
    @GetMapping("/{name}")
    public Account get(String name) { return null; }
}`)
	f.add("orders/src/main/java/com/acme/StatsClient.java", `package com.acme;
@FeignClient(name = "statistics-service")
interface StatsClient {
    @PutMapping("/statistics/{name}")
    void save(String name);
}`)
	for file, src := range files {
		f.files[file] = strings.Split(src, "\n")
	}
	res := f.run()
	check(t, res, `
	serves http:GET /accounts/{} | /accounts/{name} | target= | spring-mvc | accounts/src/main/java/com/acme/AccountController.java:4 AccountController.get
	calls http:PUT /statistics/{} | /statistics/{name} | target=statistics-service | feign | orders/src/main/java/com/acme/StatsClient.java:4 StatsClient.save`)
	if res.Endpoints[0].Service != "account-service" || len(res.Services) != 1 || res.Services[0].Name != "account-service" {
		t.Fatalf("services: %+v, endpoint %+v", res.Services, res.Endpoints[0])
	}
}

func TestServiceNameOfATarget(t *testing.T) {
	for target, want := range map[string]string{
		"accounts": "accounts", "Account-Service": "account-service", "customers-service": "customers-service",
		"accounts.pay.svc.cluster.local": "accounts", "accounts.pay.svc": "accounts",
		"${accounts.url}": "", "localhost": "", "10.0.0.7": "", "api.example.com": "", "tax.internal": "", "": "",
	} {
		if got := ServiceName(target); got != want {
			t.Errorf("ServiceName(%q) = %q, want %q", target, got, want)
		}
	}
}

func TestCalledRouteUnderAServedOne(t *testing.T) {
	for _, c := range []struct {
		called, served, prefix string
		ok                     bool
	}{
		{"http:PUT /statistics/{}", "http:PUT /{}", "/statistics", true},
		{"http:GET /accounts/current", "http:GET /current", "/accounts", true},
		{"http:GET /api/v1/accounts/current", "http:GET /current", "/api/v1/accounts", true},
		{"http:GET /owners/{}", "http:GET /owners/{}", "", true},
		{"http:POST /accounts", "http:POST /", "/accounts", true},
		{"http:GET /x/y", "http:* /y", "/x", true},
		// Another method, another path, or only part of a segment.
		{"http:GET /statistics/{}", "http:PUT /{}", "", false},
		{"http:GET /accounts/current", "http:GET /recent", "", false},
		{"http:GET /accounts/notcurrent", "http:GET /current", "", false},
		// A route with no fixed segment is taken one segment down only.
		{"http:GET /accounts/recipients/{}", "http:GET /{}", "", false},
		{"http:POST /accounts/users", "http:POST /", "", false},
		// What precedes must be fixed text, not a variable.
		{"http:GET /{}/current", "http:GET /current", "", false},
		{"sym:x", "http:GET /x", "", false},
	} {
		if prefix, ok := Under(c.called, c.served); prefix != c.prefix && ok || ok != c.ok {
			t.Errorf("Under(%q, %q) = %q, %v; want %q, %v", c.called, c.served, prefix, ok, c.prefix, c.ok)
		}
	}
}

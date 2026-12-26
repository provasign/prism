package boundary

import (
	"fmt"
	"strings"
	"testing"
)

func TestServiceMap(t *testing.T) {
	entries, settings, gaps := ServiceMap(strings.Split(`services:
  orders:
    repository: git.example.org/shop/orders.git
    hosts:
      - orders.example.com
      - https://Orders-Old.example.com:8443/
    settings: [LEGACY_ORDER_HOST]
    owner: someone
  billing:
    host: bills.example.com
  "not a name":
    hosts: [x.example.com]
external: [api.partner.com, "*.saas.example"]
queues:
  PAYMENT.REQUEST: ["${payment.queue}", PAY_REQ]
tables:
  customer: cust_master
teams: [a]`, "\n"))
	var got []string
	for _, e := range entries {
		got = append(got, fmt.Sprintf("%s %s -> %s :%d", e.Key, e.Name, e.To, e.Line))
	}
	for _, s := range settings {
		got = append(got, fmt.Sprintf("setting %s = %s :%d", s.Name, s.Host, s.Line))
	}
	for _, g := range gaps {
		got = append(got, fmt.Sprintf("gap %d %s", g.Line, g.Why))
	}
	want := `maprepo:git.example.org/shop/orders git.example.org/shop/orders.git -> orders :3
maphost:orders.example.com orders.example.com -> orders :5
mapsvc:orders orders.example.com -> orders :5
maphost:orders-old.example.com Orders-Old.example.com -> orders :6
mapsvc:orders Orders-Old.example.com -> orders :6
maphost:bills.example.com bills.example.com -> billing :10
mapsvc:billing bills.example.com -> billing :10
map:external api.partner.com ->  :13
map:external *.saas.example ->  :13
mapname:topic:payment.request ${payment.queue} -> topic:${payment.queue} :15
mapname:topic:payment.request PAY_REQ -> topic:pay_req :15
mapname:topic:${payment.queue} PAYMENT.REQUEST -> topic:payment.request :15
mapname:topic:${payment.queue} PAY_REQ -> topic:pay_req :15
mapname:topic:pay_req PAYMENT.REQUEST -> topic:payment.request :15
mapname:topic:pay_req ${payment.queue} -> topic:${payment.queue} :15
mapname:table:customer cust_master -> table:cust_master :17
mapname:table:cust_master customer -> table:customer :17
setting LEGACY_ORDER_HOST = orders :7
gap 8 service map: "owner" of service orders is not read (repository, hosts, settings)
gap 11 service map: "not a name" is no service name (letters, digits, - and _)
gap 18 service map: "teams" is not read (services, external, queues, topics, tables)`
	if g := strings.Join(got, "\n"); g != want {
		t.Fatalf("got\n%s\nwant\n%s", g, want)
	}
}

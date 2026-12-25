package boundary

import (
	"fmt"
	"sort"
	"strings"
	"testing"
)

func TestCSharpRefs(t *testing.T) {
	files := map[string]string{
		"App/App.csproj": `<Project><ItemGroup><Using Include="Acme.Shared.Audit" /></ItemGroup></Project>`,
		"App/Globals.cs": "\xef\xbb\xbfglobal using Acme.Shared;\nglobal using System.Text;",
		"App/Service.cs": `using Clock = Acme.Time.SystemClock;
namespace Shop.App;
// Money in a comment, and "Money in a string"
[Audited]
public class Service(IBus bus) : BaseService(bus)
{
    #region Ctor
    private readonly IBus _bus;
    public Order Own { get; set; }
    public Money Total(Money[] all, string s = "Money")
    {
        var m = new Money { Amount = 1, Tag = { Inner = 2 } };
        m.Add(all[0]);
        _bus.Publish(m);
        bus.Publish(m);
        var o = new Order();
        o.Save();
        Validate(m);
        services.AddAcme(m);
        Clock.Now();
        return Money.Zero;
    }
}`,
		"App/Order.cs":    "namespace Shop.App;\npublic class Order { public void Save() {} }\npublic enum Color { Red }",
		"App/Plain.cs":    "namespace Other;\nclass Plain { string x; }",
		"App/Gen.g.cs":    "using Acme.Shared;\nclass Gen { Money m; }",
		"Tests/STests.cs": "namespace Shop.Tests;\nclass STests { void A() { Money a; Money b; a.Should(); } }",
	}
	var src []string
	for f := range files {
		if strings.HasSuffix(f, ".cs") {
			src = append(src, f)
		}
	}
	sort.Strings(src)
	syms := []Symbol{{Kind: "class", Name: "Service", Qualified: "Service", File: "App/Service.cs", Line: 5, End: 24},
		{Kind: "class", Name: "Order", Qualified: "Order", File: "App/Order.cs", Line: 2, End: 2}, {Kind: "method", Name: "Save", Qualified: "Order.Save", Parent: "Order", File: "App/Order.cs", Line: 2, End: 2},
		{Kind: "property", Name: "Own", Qualified: "Service.Own", Parent: "Service", File: "App/Service.cs", Line: 9, End: 9}}
	refs := CSharpRefs(src, func() []string { return []string{"App/App.csproj"} }, syms, func(f string) []string {
		if s, ok := files[f]; ok {
			return strings.Split(s, "\n")
		}
		return nil
	})
	uses, sees := []string{}, map[string][]string{}
	for _, r := range refs {
		if ns, ok := strings.CutPrefix(r.Key, "csns:"); ok {
			sees[r.File] = append(sees[r.File], ns)
			continue
		}
		uses = append(uses, fmt.Sprintf("%s %s:%d", strings.TrimPrefix(r.Key, "csuse:"), r.File, r.Line))
	}
	same(t, strings.Join(uses, "\n"), `
Audited App/Service.cs:4
IBus App/Service.cs:5
BaseService App/Service.cs:5
IBus App/Service.cs:8
Money App/Service.cs:10
Money.Money App/Service.cs:12
Money.Amount App/Service.cs:12
Money.Tag App/Service.cs:12
Money.Add App/Service.cs:13
IBus.Publish App/Service.cs:14
IBus.Publish App/Service.cs:15
~Publish App/Service.cs:14
~Publish App/Service.cs:15
~Now App/Service.cs:20
Money Tests/STests.cs:2
Money.Should Tests/STests.cs:2
~AddAcme App/Service.cs:19
SystemClock App/Service.cs:20
SystemClock.Now App/Service.cs:20
Money App/Service.cs:21
Money.Zero App/Service.cs:21`)
	got := sees["App/Service.cs"]
	sort.Strings(got)
	if g := strings.Join(got, " "); g != "Acme.Shared Acme.Shared.Audit Acme.Time Shop" {
		t.Errorf("Service.cs sees %q", g)
	}
	if len(sees["App/Plain.cs"]) != 0 {
		t.Errorf("a file with no use says what it sees: %v", sees["App/Plain.cs"])
	}
}

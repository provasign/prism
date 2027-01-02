package core

import (
	"regexp"
	"strings"
	"testing"
)

func TestCallsNotDeclares(t *testing.T) {
	call := regexp.MustCompile(`(^|[^\pL\pN_$])asMap\s*\(|::\s*asMap($|[^\pL\pN_$])`)
	for text, want := range map[string]bool{
		"unfiltered.asMap().entrySet().iterator();": true,
		"    return asMap().get(key) != null;":      true,
		"asMap();":                                  true,
		"x -> asMap(x)":                             true,
		"if (a > asMap()) {":                        true,
		"list.forEach(Multimap::asMap);":            true,
		"int asMap() { return asMap(1); }":          true,
		"  public Map<K, Collection<V>> asMap() {":  false,
		"  Map<K, V> asMap();":                      false,
		"  byte[] asMap(int n) {":                   false,
		"  @Nullable V asMap(K key);":               false,
		"  public abstract Object asMap ( int a );": false,
	} {
		if got := callsNotDeclares(call, text); got != want {
			t.Errorf("%q calls: %v, want %v", text, got, want)
		}
	}
}

// A call the compiler could not resolve is not "another" method's, and the
// answer does not say that every caller is listed.
func TestChangeImpactNamesUndecidedCalls(t *testing.T) {
	files := map[string]string{
		"a/Base.java": "package a;\n\npublic class Base {\n    public Object made() { return null; }\n    Object own() {\n        return made();\n    }\n}\n",
		"a/Lib.java":  "package a;\n\npublic class Lib {\n    @Deprecated\n    public Object made(String s) { return s; }\n    Object v() {\n        return this.made(\"x\");\n    }\n}\n",
	}
	got := callCompact(t, compactFixture(t, files), "change_impact", map[string]any{"name": "Base.made"})
	if strings.Contains(got, "undecided") || !strings.Contains(got, "every caller is listed") {
		t.Fatalf("every call is resolved here:\n%s", got)
	}
	files["a/Odd.java"] = "package a;\n\nimport gone.Thing;\n\npublic class Odd {\n    Object w(Thing t) {\n        return t.base().made();\n    }\n}\n"
	got = callCompact(t, compactFixture(t, files), "change_impact", map[string]any{"name": "Base.made"})
	for _, want := range []string{"undecided: code calls made", "a/Odd.java:7", "Every call the compiler resolved is listed"} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q", want)
		}
	}
	if strings.Contains(got, "every caller is listed") || t.Failed() {
		t.Errorf("the answer:\n%s", got)
	}
}

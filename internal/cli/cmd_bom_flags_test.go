package cli

import "testing"

// --resolve and --vulnerabilities are prism sbom's, off unless given.
func TestSBOMOptInFlags(t *testing.T) {
	b, rc := parseBOMArgs("sbom", []string{"--dir", t.TempDir()})
	if rc != 0 || b.resolve || b.vulnerabilities || b.fetchLicenses {
		t.Errorf("defaults: rc %d %+v", rc, b)
	}
	b, rc = parseBOMArgs("sbom", []string{"--resolve", "--vulnerabilities", "--dir", t.TempDir()})
	if rc != 0 || !b.resolve || !b.vulnerabilities {
		t.Errorf("given: rc %d %+v", rc, b)
	}
	for _, f := range []string{"--resolve", "--vulnerabilities"} {
		if _, rc := parseBOMArgs("cbom", []string{f}); rc == 0 {
			t.Errorf("prism cbom accepted %s", f)
		}
	}
}

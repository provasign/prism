package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Every CycloneDX document prism's tests pin (internal/core/testdata) is
// valid, and the validator rejects documents that break the schema.
func TestGoldenDocumentsValid(t *testing.T) {
	sch, err := compile()
	if err != nil {
		t.Fatal(err)
	}
	files, _ := filepath.Glob(filepath.Join("..", "..", "internal", "core", "testdata", "cbom", "*.cdx.json"))
	if len(files) < 4 {
		t.Fatalf("found %d golden documents", len(files))
	}
	for _, f := range files {
		if err := validate(sch, f); err != nil {
			t.Errorf("%s: %v", f, err)
		}
	}
	// Extra documents to check: BOMSCHEMA_FILES, a list of paths.
	for _, f := range strings.Fields(os.Getenv("BOMSCHEMA_FILES")) {
		if err := validate(sch, f); err != nil {
			t.Errorf("%s: %v", f, err)
		}
	}
}

func TestInvalidRejected(t *testing.T) {
	sch, err := compile()
	if err != nil {
		t.Fatal(err)
	}
	for name, doc := range map[string]string{
		"primitive":  `{"bomFormat":"CycloneDX","specVersion":"1.6","components":[{"type":"cryptographic-asset","name":"x","cryptoProperties":{"assetType":"algorithm","algorithmProperties":{"primitive":"rot13"}}}]}`,
		"asset type": `{"bomFormat":"CycloneDX","specVersion":"1.6","components":[{"type":"cryptographic-asset","name":"x","cryptoProperties":{"assetType":"cipher"}}]}`,
		"license id": `{"bomFormat":"CycloneDX","specVersion":"1.6","components":[{"type":"library","name":"x","licenses":[{"license":{"id":"NotALicense"}}]}]}`,
		"unknown":    `{"bomFormat":"CycloneDX","specVersion":"1.6","extra":true}`,
		"aggregate":  `{"bomFormat":"CycloneDX","specVersion":"1.6","compositions":[{"aggregate":"mostly"}]}`,
	} {
		p := filepath.Join(t.TempDir(), "bad.json")
		if err := os.WriteFile(p, []byte(doc), 0o644); err != nil {
			t.Fatal(err)
		}
		if validate(sch, p) == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

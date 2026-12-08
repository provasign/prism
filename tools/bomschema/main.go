// Command bomschema validates CycloneDX 1.6 JSON documents (prism sbom,
// prism cbom) against CycloneDX's published JSON Schema, with formats
// asserted. The schemas under schemas/ are CycloneDX's, unmodified
// (Apache License 2.0): bom-1.6, spdx and jsf-0.82.
//
// It is its own module so that prism's go.mod carries no schema library.
//
//	go run . file.cdx.json ...
package main

import (
	"embed"
	"fmt"
	"os"

	"github.com/santhosh-tekuri/jsonschema/v6"
)

//go:embed schemas/*.json
var schemas embed.FS

const bomSchema = "http://cyclonedx.org/schema/bom-1.6.schema.json"

// compile loads the three schemas under the URLs they are published at,
// so their relative $refs resolve offline.
func compile() (*jsonschema.Schema, error) {
	c := jsonschema.NewCompiler()
	c.AssertFormat()
	for _, name := range []string{"bom-1.6.schema.json", "spdx.schema.json", "jsf-0.82.schema.json"} {
		f, err := schemas.Open("schemas/" + name)
		if err != nil {
			return nil, err
		}
		doc, err := jsonschema.UnmarshalJSON(f)
		f.Close()
		if err != nil {
			return nil, fmt.Errorf("%s: %w", name, err)
		}
		if err := c.AddResource("http://cyclonedx.org/schema/"+name, doc); err != nil {
			return nil, err
		}
	}
	return c.Compile(bomSchema)
}

// validate reports the first schema violation in a document, or nil.
func validate(sch *jsonschema.Schema, path string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	doc, err := jsonschema.UnmarshalJSON(f)
	if err != nil {
		return err
	}
	return sch.Validate(doc)
}

func main() {
	sch, err := compile()
	if err != nil {
		fmt.Fprintln(os.Stderr, "bomschema:", err)
		os.Exit(2)
	}
	if len(os.Args) < 2 {
		fmt.Fprintln(os.Stderr, "usage: bomschema file.cdx.json ...")
		os.Exit(2)
	}
	bad := 0
	for _, p := range os.Args[1:] {
		if err := validate(sch, p); err != nil {
			fmt.Printf("%s: invalid\n%v\n", p, err)
			bad++
			continue
		}
		fmt.Printf("%s: valid CycloneDX 1.6\n", p)
	}
	if bad > 0 {
		os.Exit(1)
	}
}

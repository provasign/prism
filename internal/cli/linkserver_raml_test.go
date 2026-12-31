package cli

import (
	"path/filepath"
	"testing"

	"github.com/provasign/prism/v2/internal/testtool"
)

// A service whose API is a RAML document: the handler implements an
// interface generated from it. A change of the handler lists the calls
// other services make to its route.
func TestLinkServerRAMLRouteCallers(t *testing.T) {
	testtool.Require(t, "git")
	base, server := linkServerFixture(t)
	service := func(name string, files map[string]string) string {
		dir := filepath.Join(base, name)
		writeCLIFile(t, dir, "pom.xml", "<project><modelVersion>4.0.0</modelVersion><groupId>com.acme</groupId><artifactId>"+name+"</artifactId><version>1.0</version></project>\n")
		writeCLIFile(t, dir, ".gitignore", ".grove/\n.prism/\n")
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
	shelves := service("shelves", map[string]string{
		"ramls/shelves.raml": "#%RAML 1.0\ntitle: Shelves\n/shelves:\n  /{shelfId}:\n    get:\n",
		"src/main/java/com/acme/shelves/ShelvesAPI.java": `package com.acme.shelves;

public class ShelvesAPI implements Shelves {
    @Override
    public void getShelvesByShelfId(String shelfId) { find(shelfId); }

    Object find(String id) { return null; }
}
`})
	reader := service("reader", map[string]string{
		"src/main/java/com/acme/reader/ShelfClient.java": `package com.acme.reader;

@FeignClient("shelves")
public interface ShelfClient {
    @GetMapping("/shelves/{id}")
    Object shelf(@PathVariable String id);
}
`})
	pushConsumer(t, reader, server, "example.org/lib/reader")
	b := pushConsumer(t, shelves, server, "example.org/lib/shelves")
	found := false
	for _, d := range b.Defs {
		if d.Key == "http:GET /shelves/{}" {
			found = d.Via == "raml" && d.File == "ramls/shelves.raml" && d.Line == 5 && d.Symbol == "jvm:com.acme.shelves#ShelvesAPI.getShelvesByShelfId"
		}
	}
	if !found {
		t.Fatalf("defs: %+v", b.Defs)
	}
	requireLines(t, libraryImpact(t, shelves, "ShelvesAPI.getShelvesByShelfId"),
		"HTTP callers of GET /shelves/{shelfId}",
		"example.org/lib/reader:src/main/java/com/acme/reader/ShelfClient.java:5:",
	)
}

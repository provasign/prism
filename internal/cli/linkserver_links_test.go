package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/provasign/prism/v2/internal/testtool"
)

// What an upload holds comes from the repository alone, also when the
// repository has links to files beside it.
func TestLinkBundleReadsNothingOutside(t *testing.T) {
	testtool.Require(t, "git")
	base := t.TempDir()
	dir := filepath.Join(base, "books")
	writeCLIFile(t, base, "spec.yaml", "openapi: 3.0.0\npaths:\n  /outsidepath:\n    get:\n      operationId: getOutside\n")
	writeCLIFile(t, base, "app.yml", "orders:\n  url: http://outsidehost.internal/x\n")
	writeCLIFile(t, base, "book.json", `{"properties":{"outsidefield":{"type":"string"}}}`)
	writeCLIFile(t, dir, ".gitignore", ".grove/\n.prism/\n")
	writeCLIFile(t, dir, "books.raml", "#%RAML 1.0\ntitle: Books\ntypes:\n  Book: !include book.json\n/books:\n  get:\n    responses:\n      200:\n        body:\n          application/json:\n            type: Book\n")
	writeCLIFile(t, dir, "src/main/java/BooksAPI.java", `package example;
import org.springframework.beans.factory.annotation.Value;
public class BooksAPI implements Books, OutsideApi {
    @Value("${orders.url}") String url;
    public void getBooks() { new org.springframework.web.client.RestTemplate().getForObject(url + "/y", String.class); }
    public void getOutside() {}
}
`)
	writeCLIFile(t, dir, "src/main/resources/keep.txt", "")
	for to, from := range map[string]string{"../book.json": "book.json", "../spec.yaml": "openapi.yaml", "../../../../app.yml": "src/main/resources/application.yml"} {
		if err := os.Symlink(to, filepath.Join(dir, filepath.FromSlash(from))); err != nil {
			t.Skip("no links here:", err)
		}
	}
	commitAll(t, dir)
	if rc := cmdIndex([]string{dir}); rc != 0 {
		t.Fatalf("index rc=%d", rc)
	}
	t.Chdir(dir)
	out := filepath.Join(base, "bundle.json")
	if rc := cmdWorkspace([]string{"export", "-o", out}); rc != 0 {
		t.Fatalf("export rc=%d", rc)
	}
	data, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	for _, word := range []string{"outsidefield", "outsidepath", "outsidehost"} {
		if strings.Contains(string(data), word) {
			t.Errorf("%s is in the bundle", word)
		}
	}
	for _, word := range []string{"GET /books", "book.json", "openapi.yaml", "application.yml"} {
		if !strings.Contains(string(data), word) {
			t.Errorf("%s is not in the bundle", word)
		}
	}
}

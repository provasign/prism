// Command prism-link-server is the shared link server on its own: it stores
// what repositories upload (`prism workspace push`) and answers which of
// them use a symbol, a route or a queue. It holds no parser, no index and no
// source; prism, on laptops and in CI, reads the code.
package main

import (
	"os"

	"github.com/provasign/prism/v2/internal/linkservercmd"
)

func main() {
	args := os.Args[1:]
	// `prism link-server ...` was how the server started before it had a
	// program: a chart or a compose file that still says so works with the
	// new image.
	if len(args) > 0 && args[0] == "link-server" {
		args = args[1:]
	}
	if len(args) == 1 {
		switch args[0] {
		case "--version":
			args = []string{"version"}
		case "--help", "-h":
			args = []string{"help"}
		}
	}
	os.Exit(linkservercmd.Run("prism-link-server", args))
}

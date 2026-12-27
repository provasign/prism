package cli

import (
	"fmt"
	"os"
	"strings"

	"github.com/provasign/prism/v2/internal/linkservercmd"
)

// cmdLinkServer runs the link server from prism, as before it was a program
// of its own (cmd/prism-link-server).
func cmdLinkServer(args []string) int {
	if len(args) > 0 && strings.HasPrefix(args[0], "--") {
		fmt.Fprintln(os.Stderr, "link-server: the server is now a program of its own, prism-link-server, with the same options and the same store. "+
			"`prism link-server` still works and will be removed in a later release.")
	}
	return linkservercmd.Run("prism link-server", args)
}

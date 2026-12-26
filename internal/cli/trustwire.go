package cli

import (
	"os"

	groveeng "github.com/provasign/grove/pkg/grove"

	"github.com/provasign/prism/v2/internal/config"
	"github.com/provasign/prism/v2/internal/grove"
	"github.com/provasign/prism/v2/internal/trust"
)

// The engine wrapper takes the user's trust decision through a hook so it
// stays an architecture leaf; every prism command, the MCP server
// included, runs through this package.
func init() {
	grove.Trust = grove.TrustPolicy{
		IsUntrusted: func(root string) bool { return trust.For(root).Untrusted },
		NoticeFor:   func(root string) string { return trust.NoticeOnce(root) },
	}
	grove.Builds = func(root string) grove.BuildSettings {
		b := grove.BuildSettings{UserMavenArgs: groveeng.SplitArgs(os.Getenv("PRISM_MAVEN_ARGS")), PassEnv: groveeng.SplitNames(os.Getenv("PRISM_BUILD_ENV"))}
		if cfg, err := config.LoadFromDir(root); err == nil {
			b.MavenArgs = groveeng.SplitArgs(cfg.MavenArgs)
		}
		return b
	}
}

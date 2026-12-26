package grove

import "strings"

// BuildSettings is what the Maven and Gradle runs of an index are given
// beyond the engine's own command line.
type BuildSettings struct {
	// MavenArgs come from the repository (maven_args in prism.yaml).
	MavenArgs []string
	// UserMavenArgs and PassEnv come from the person or CI job running
	// prism (PRISM_MAVEN_ARGS, PRISM_BUILD_ENV), never from the repository:
	// PassEnv names the environment variables a build may read.
	UserMavenArgs, PassEnv []string
}

// Builds gives a root's build settings; internal/cli installs it, as it
// does Trust. Nil means none.
var Builds func(root string) BuildSettings

func buildSettings(root string) BuildSettings {
	if Builds == nil {
		return BuildSettings{}
	}
	return Builds(root)
}

// prismNames puts prism's name for a setting where the engine names its own.
func prismNames(s string) string {
	return strings.ReplaceAll(strings.ReplaceAll(s, "GROVE_BUILD_ENV", "PRISM_BUILD_ENV"), "grove passes", "prism passes")
}

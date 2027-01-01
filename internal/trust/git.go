package trust

import (
	"os"
	"os/exec"
	"strconv"
	"strings"
)

// GitEnv is the environment for a git command on root; nil, which inherits
// this process's, when root is trusted.
//
// A repository's .git/config can name programs for git to run, and an
// unpacked archive or a shared checkout brings that file along. git runs a
// content filter on a mere status or diff, a hook when status refreshes the
// index, and gpg for a log that shows signatures. For a root that is not
// trusted each of them is set to nothing.
func GitEnv(root string) []string {
	if !For(root).Untrusted && !groveUntrusted() {
		return nil
	}
	env := append(os.Environ(), "GIT_NO_LAZY_FETCH=1", "GIT_ALLOW_PROTOCOL=none", "GIT_OPTIONAL_LOCKS=0", "GIT_TERMINAL_PROMPT=0")
	n, err := strconv.Atoi(os.Getenv("GIT_CONFIG_COUNT"))
	if err != nil || n < 0 {
		n = 0
	}
	// As variables, not -c: a filter's name may hold "=", where -c would
	// split the setting.
	set := func(key, value string) {
		at := strconv.Itoa(n)
		env = append(env, "GIT_CONFIG_KEY_"+at+"="+key, "GIT_CONFIG_VALUE_"+at+"="+value)
		n++
	}
	set("core.hooksPath", os.DevNull)
	set("core.fsmonitor", "false")
	set("log.showSignature", "false")
	// Reading the configuration runs nothing.
	out, _ := exec.Command("git", "-C", root, "config", "--null", "--name-only", "--get-regexp", `^filter\.`).Output()
	seen := map[string]bool{}
	for _, key := range strings.Split(string(out), "\x00") {
		name, ok := strings.CutPrefix(key, "filter.")
		dot := strings.LastIndexByte(name, '.')
		if !ok || dot < 0 || seen[name[:dot]] {
			continue
		}
		name = name[:dot]
		seen[name] = true
		for _, v := range []string{"clean", "smudge", "process"} {
			set("filter."+name+"."+v, "")
		}
		set("filter."+name+".required", "false")
	}
	return append(env, "GIT_CONFIG_COUNT="+strconv.Itoa(n))
}

// groveUntrusted is the engine's own switch, which stands for the same.
func groveUntrusted() bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv("GROVE_UNTRUSTED"))) {
	case "1", "true", "yes", "on":
		return true
	}
	return false
}

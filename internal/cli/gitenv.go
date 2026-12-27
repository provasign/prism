package cli

import (
	"os"
	"strconv"
	"sync"
)

// withoutFSMonitor makes every git this process starts ignore
// core.fsmonitor. It names a program that git runs on a mere `git status`
// or `git ls-files`, and it is read from .git/config, which an unpacked
// archive or a shared checkout brings along: indexing such a repository
// marked untrusted ran it.
var withoutFSMonitor = sync.OnceFunc(func() {
	n, err := strconv.Atoi(os.Getenv("GIT_CONFIG_COUNT"))
	if err != nil || n < 0 {
		n = 0
	}
	at := strconv.Itoa(n)
	_ = os.Setenv("GIT_CONFIG_KEY_"+at, "core.fsmonitor")
	_ = os.Setenv("GIT_CONFIG_VALUE_"+at, "false")
	_ = os.Setenv("GIT_CONFIG_COUNT", strconv.Itoa(n+1))
})

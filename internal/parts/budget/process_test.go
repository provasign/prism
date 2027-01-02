//go:build linux || (darwin && cgo)

package budget

import (
	"os"
	"os/exec"
	"testing"
)

func TestProcess(t *testing.T) {
	cmd := exec.Command("sleep", "20")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = cmd.Process.Kill(); _ = cmd.Wait() }()
	for _, pid := range []int{os.Getpid(), cmd.Process.Pid} {
		u, e := process(pid)
		t.Log(pid, u, e)
		if e != nil || u.rss == 0 || u.charge < u.rss {
			t.Fatal(pid, u, e)
		}
	}
}

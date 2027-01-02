package budget

import (
	"fmt"
	"os"
	"strconv"
	"strings"
)

func process(pid int) (usage, error) {
	b, e := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/status")
	if e != nil {
		return usage{}, e
	}
	return linuxUsage(string(b))
}

func linuxUsage(status string) (usage, error) {
	var rss, swap uint64
	for line := range strings.Lines(status) {
		if strings.HasPrefix(line, "State:") && strings.Contains(line, "(zombie)") {
			return usage{}, os.ErrNotExist
		}
		if !strings.HasPrefix(line, "VmRSS:") && !strings.HasPrefix(line, "VmSwap:") {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) != 3 || fields[2] != "kB" {
			return usage{}, fmt.Errorf("invalid /proc status memory line")
		}
		n, e := strconv.ParseUint(fields[1], 10, 54)
		if e != nil {
			return usage{}, e
		}
		if fields[0] == "VmRSS:" {
			rss = n * 1024
		} else {
			swap = n * 1024
		}
	}
	if !strings.Contains(status, "VmRSS:") {
		return usage{}, fmt.Errorf("no resident memory in /proc status")
	}
	return usage{rss, rss + swap}, nil
}

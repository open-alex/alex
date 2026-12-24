package node

import (
	"os"
	"os/exec"
	"regexp"
	"strconv"
	"sync"
	"time"
)

var programStarted = time.Now()

var bootSecond = regexp.MustCompile(`(?m)(?:^btime |\bsec = )(\d+)`)

// bootedAt is when this computer was started, or zero if it does not say. Linux
// keeps that in a file, macOS among its kernel settings.
var bootedAt = sync.OnceValue(func() time.Time {
	raw, err := os.ReadFile("/proc/stat")
	if err != nil {
		raw, _ = exec.Command("/usr/sbin/sysctl", "-n", "kern.boottime").Output()
	}
	if found := bootSecond.FindSubmatch(raw); found != nil {
		if s, err := strconv.ParseInt(string(found[1]), 10, 64); err == nil {
			return time.Unix(s, 0)
		}
	}
	return time.Time{}
})

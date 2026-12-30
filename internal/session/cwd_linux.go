package session

import (
	"fmt"
	"os"
)

func cwdOf(pid int) string {
	d, _ := os.Readlink(fmt.Sprintf("/proc/%d/cwd", pid))
	return d
}

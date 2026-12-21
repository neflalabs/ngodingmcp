//go:build linux

package procman

import (
	"os"
	"strconv"
	"strings"
)

// pidStartTicks reads field 22 (starttime, clock ticks since boot) from
// /proc/<pid>/stat. Matching this value on loadState prevents adopting an
// unrelated process if the OS recycled the old PID after a restart.
func pidStartTicks(pid int) (uint64, bool) {
	if pid <= 0 {
		return 0, false
	}
	data, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
	if err != nil {
		return 0, false
	}
	s := string(data)
	closeParen := strings.LastIndexByte(s, ')')
	if closeParen < 0 || closeParen+2 >= len(s) {
		return 0, false
	}
	fields := strings.Fields(s[closeParen+2:])
	// After ") ", fields[0] is field 3 (state); field 22 (starttime) is index 19.
	if len(fields) <= 19 {
		return 0, false
	}
	ticks, err := strconv.ParseUint(fields[19], 10, 64)
	if err != nil {
		return 0, false
	}
	return ticks, true
}

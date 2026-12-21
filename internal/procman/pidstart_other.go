//go:build !linux

package procman

func pidStartTicks(_ int) (uint64, bool) {
	return 0, false
}

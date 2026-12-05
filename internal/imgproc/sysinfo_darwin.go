//go:build darwin

package imgproc

import "golang.org/x/sys/unix"

func probeTotalRAMBytes() (uint64, bool) {
	if v, err := unix.SysctlUint64("hw.memsize"); err == nil && v > 0 {
		return v, true
	}
	return 0, false
}

//go:build !windows && !darwin

package imgproc

import (
	"bufio"
	"os"
	"strconv"
	"strings"
)

func probeTotalRAMBytes() (uint64, bool) {
	f, err := os.Open("/proc/meminfo")
	if err != nil {
		return 0, false
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := sc.Text()
		if strings.HasPrefix(line, "MemTotal:") {
			fields := strings.Fields(line)
			if len(fields) >= 2 {
				if kb, perr := strconv.ParseUint(fields[1], 10, 64); perr == nil && kb > 0 {
					return kb * 1024, true
				}
			}
		}
	}
	return 0, false
}

//go:build windows

package imgproc

import (
	"os/exec"
	"strconv"
)

func prepareCommand(cmd *exec.Cmd) {
	cmd.Cancel = func() error {
		if cmd.Process == nil {
			return nil
		}
		killCmd := exec.Command("taskkill", "/F", "/T", "/PID", strconv.Itoa(cmd.Process.Pid))
		return killCmd.Run()
	}
}

//go:build !windows

package tunnel

import (
	"os"
	"os/exec"
	"strconv"
	"strings"
	"syscall"
)

func afterStart(*exec.Cmd) error { return nil }

// exePathOf returns the executable of a running process.
func exePathOf(pid int) (string, error) {
	if err := syscall.Kill(pid, 0); err != nil {
		return "", err // not running (or not ours)
	}
	if p, err := os.Readlink("/proc/" + strconv.Itoa(pid) + "/exe"); err == nil {
		return p, nil // Linux
	}
	out, err := exec.Command("ps", "-o", "comm=", "-p", strconv.Itoa(pid)).Output() // macOS: full path
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(out)), nil
}

func killPID(pid int) error { return syscall.Kill(pid, syscall.SIGKILL) }

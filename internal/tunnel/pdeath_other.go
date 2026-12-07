//go:build !linux && !windows

package tunnel

import "os/exec"

// macOS has no parent-death signal; CleanupStale ends leftovers on the next start.
func setParentDeath(*exec.Cmd) {}

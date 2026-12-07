package tunnel

import (
	"encoding/json"
	"log"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

// cloudflared must never outlive BetterStartGG, also when BetterStartGG is
// killed without cleaning up (Task Manager "End process", the debugger's
// stop button, a crash):
//
//   - Windows: cloudflared runs in a job object that Windows ends when
//     BetterStartGG's last handle to it closes, i.e. when BetterStartGG dies.
//   - Linux: the kernel sends cloudflared SIGKILL when its parent dies.
//   - Everywhere (and the only guard on macOS): the running cloudflared's
//     PID is written to data/tools/cloudflared.pid; the next start ends a
//     leftover one, if that PID still belongs to the same cloudflared file.

const pidFile = "cloudflared.pid"

type pidRecord struct {
	PID int    `json:"pid"`
	Exe string `json:"exe"`
}

func (m *Manager) pidPath() string { return filepath.Join(m.opts.ToolsDir, pidFile) }

func (m *Manager) writePID(pid int, exe string) {
	if m.opts.ToolsDir == "" {
		return
	}
	if abs, err := filepath.Abs(exe); err == nil {
		exe = abs
	}
	b, _ := json.Marshal(pidRecord{PID: pid, Exe: exe})
	_ = os.MkdirAll(m.opts.ToolsDir, 0o700)
	if err := os.WriteFile(m.pidPath(), b, 0o600); err != nil {
		log.Printf("tunnel: remember cloudflared: %v", err)
	}
}

func (m *Manager) removePID() {
	if m.opts.ToolsDir != "" {
		_ = os.Remove(m.pidPath())
	}
}

// CleanupStale ends a cloudflared left running by an earlier BetterStartGG
// that did not get to stop it. Call it once at startup.
func (m *Manager) CleanupStale() {
	if m.opts.ToolsDir == "" {
		return
	}
	b, err := os.ReadFile(m.pidPath())
	if err != nil {
		return
	}
	defer m.removePID()
	var rec pidRecord
	if json.Unmarshal(b, &rec) != nil || rec.PID <= 0 || rec.Exe == "" || rec.PID == os.Getpid() {
		return
	}
	exe, err := exePathOf(rec.PID)
	if err != nil || !samePath(exe, rec.Exe) {
		return // gone, or the PID now belongs to something else
	}
	if err := killPID(rec.PID); err != nil {
		log.Printf("tunnel: could not end leftover cloudflared (PID %d): %v", rec.PID, err)
		return
	}
	log.Printf("tunnel: ended a cloudflared left over from the last run (PID %d)", rec.PID)
}

func samePath(a, b string) bool {
	a, b = filepath.Clean(a), filepath.Clean(b)
	if runtime.GOOS == "windows" {
		return strings.EqualFold(a, b) // Windows paths are case-insensitive
	}
	return a == b
}

package tunnel

import (
	"bufio"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"
)

// helper runs this test binary as a stand-in process (see TestHelperModes).
func helper(mode string) *exec.Cmd {
	cmd := exec.Command(os.Args[0], "-test.run=TestHelperModes")
	cmd.Env = append(os.Environ(), "BSG_HELPER="+mode)
	return cmd
}

// TestHelperModes is not a test: "sleep" plays cloudflared; "parent" plays
// BetterStartGG, starting a "sleep" child the way Manager.run does, then
// dying without any cleanup (like Task Manager's End process).
func TestHelperModes(t *testing.T) {
	switch os.Getenv("BSG_HELPER") {
	case "sleep":
		time.Sleep(time.Minute)
		os.Exit(0)
	case "parent":
		child := helper("sleep")
		setParentDeath(child)
		if err := child.Start(); err != nil {
			fmt.Println("ERR", err)
			os.Exit(1)
		}
		if err := afterStart(child); err != nil {
			fmt.Println("ERR", err)
			os.Exit(1)
		}
		fmt.Println(child.Process.Pid)
		os.Exit(0) // no Kill, no Wait
	}
}

func alive(pid int) bool {
	_, err := exePathOf(pid)
	return err == nil
}

func waitDead(t *testing.T, pid int) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for alive(pid) {
		if time.Now().After(deadline) {
			_ = killPID(pid)
			t.Fatalf("process %d outlived its parent", pid)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

func TestChildDiesWithKilledParent(t *testing.T) {
	if runtime.GOOS != "windows" && runtime.GOOS != "linux" {
		t.Skip("macOS relies on CleanupStale")
	}
	parent := helper("parent")
	out, err := parent.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := parent.Start(); err != nil {
		t.Fatal(err)
	}
	line, _ := bufio.NewReader(out).ReadString('\n')
	_ = parent.Wait()
	pid, err := strconv.Atoi(strings.TrimSpace(line))
	if err != nil {
		t.Fatalf("parent said %q", line)
	}
	waitDead(t, pid)
}

func TestCleanupStale(t *testing.T) {
	dir := t.TempDir()
	m := New(Options{ToolsDir: dir})

	child := helper("sleep")
	if err := child.Start(); err != nil {
		t.Fatal(err)
	}
	go child.Wait() // reap it once killed
	t.Cleanup(func() { _ = child.Process.Kill() })

	// The PID now belongs to a different program: leave it alone.
	m.writePID(child.Process.Pid, filepath.Join(dir, "cloudflared.exe"))
	m.CleanupStale()
	if !alive(child.Process.Pid) {
		t.Fatal("killed a process that is not our cloudflared")
	}
	if _, err := os.Stat(filepath.Join(dir, pidFile)); !os.IsNotExist(err) {
		t.Fatal("pid file kept")
	}

	// Same program as recorded: it is a leftover, end it.
	m.writePID(child.Process.Pid, os.Args[0])
	m.CleanupStale()
	waitDead(t, child.Process.Pid)
}

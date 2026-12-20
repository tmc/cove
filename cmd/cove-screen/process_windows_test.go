package main

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"golang.org/x/sys/windows"
)

func testExecutable(t *testing.T) string {
	t.Helper()
	path, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	return path
}

func runStopTestChild() {
	if len(os.Args) != 4 || os.Args[1] != "--stop-event" {
		return
	}
	event, err := openAgentStopEvent(os.Args[2])
	if err != nil {
		os.Exit(2)
	}
	defer event.close()
	_, probeErr := os.Stat(filepath.Join(os.Args[3], "service-child-probe"))
	serviceProbe := probeErr == nil
	if serviceProbe {
		if err := writeServiceTestReceipt(os.Args[3], "service-child.json"); err != nil {
			os.Exit(5)
		}
	}
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		stop, err := event.requested()
		if err != nil {
			os.Exit(3)
		}
		if stop {
			if serviceProbe {
				if err := os.WriteFile(filepath.Join(os.Args[3], "service-child-stopped"), []byte("stopped"), 0o600); err != nil {
					os.Exit(6)
				}
			}
			os.Exit(0)
		}
		time.Sleep(10 * time.Millisecond)
	}
	os.Exit(4)
}

func testSessionAgentProcess(t *testing.T) (*sessionAgentProcess, windows.Handle) {
	t.Helper()
	if os.Getenv("COVE_TEST_PROCESS_LAUNCH") != "1" {
		t.Skip("set COVE_TEST_PROCESS_LAUNCH=1 to launch the isolated helper")
	}
	var token windows.Token
	if err := windows.OpenProcessToken(windows.CurrentProcess(), windows.TOKEN_QUERY|windows.TOKEN_DUPLICATE|windows.TOKEN_ASSIGN_PRIMARY, &token); err != nil {
		t.Fatal(err)
	}
	defer token.Close()
	p, err := launchSessionAgent(token, testExecutable(t), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { p.close() })
	if running, err := p.running(); !running || err != nil {
		t.Fatalf("new process running = %v, %v", running, err)
	}
	var observer windows.Handle
	if err := windows.DuplicateHandle(windows.CurrentProcess(), p.process, windows.CurrentProcess(), &observer, windows.SYNCHRONIZE|windows.PROCESS_QUERY_LIMITED_INFORMATION, false, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { windows.CloseHandle(observer) })
	return p, observer
}

func TestSessionAgentProcessRuntime(t *testing.T) {
	p, observer := testSessionAgentProcess(t)
	if err := p.stop(); err != nil {
		t.Fatal(err)
	}
	state, err := windows.WaitForSingleObject(observer, 0)
	if err != nil || state != windows.WAIT_OBJECT_0 {
		t.Fatalf("stopped process state = %d, %v", state, err)
	}
	var code uint32
	if err := windows.GetExitCodeProcess(observer, &code); err != nil || code != 0 {
		t.Fatalf("exit code = %d, %v", code, err)
	}
}

func TestSessionAgentOwnerLoss(t *testing.T) {
	p, observer := testSessionAgentProcess(t)
	if err := p.close(); err != nil {
		t.Fatal(err)
	}
	state, err := windows.WaitForSingleObject(observer, 2000)
	if err != nil || state != windows.WAIT_OBJECT_0 {
		t.Fatalf("capture survived loss of supervisor handles: %d, %v", state, err)
	}
}

func TestSessionAgentStopEscalatesToJobTermination(t *testing.T) {
	p, observer := testSessionAgentProcess(t)
	owner := p.stopEvent
	defer windows.CloseHandle(owner)
	var readOnly windows.Handle
	if err := windows.DuplicateHandle(windows.CurrentProcess(), owner, windows.CurrentProcess(), &readOnly, windows.SYNCHRONIZE, false, 0); err != nil {
		t.Fatal(err)
	}
	p.stopEvent = readOnly
	if err := p.stop(); err != nil {
		t.Fatalf("escalated stop failed: %v", err)
	}
	if p.process != 0 || p.job != 0 || p.stopEvent != 0 {
		t.Fatalf("handles not closed after escalated stop: process=%v job=%v stopEvent=%v", p.process, p.job, p.stopEvent)
	}
	state, err := windows.WaitForSingleObject(observer, 0)
	if err != nil || state != windows.WAIT_OBJECT_0 {
		t.Fatalf("terminated process state = %d, %v", state, err)
	}
}

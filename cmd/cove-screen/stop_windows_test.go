package main

import (
	"context"
	"crypto/rand"
	"os"
	"os/exec"
	"testing"
	"time"

	"golang.org/x/sys/windows"
)

func TestAgentStopEvent(t *testing.T) {
	name := `Local\CoveStopTest-` + rand.Text()
	encoded, err := windows.UTF16PtrFromString(name)
	if err != nil {
		t.Fatal(err)
	}
	owner, err := windows.CreateEvent(nil, 1, 0, encoded)
	if err != nil {
		t.Fatal(err)
	}
	defer windows.CloseHandle(owner)
	event, err := openAgentStopEvent(name)
	if err != nil {
		t.Fatal(err)
	}
	defer event.close()
	if stop, err := event.requested(); stop || err != nil {
		t.Fatalf("initial stop = %v, %v", stop, err)
	}
	if err := windows.SetEvent(event.handle); err == nil {
		t.Fatal("capture handle can signal supervisor event")
	}
	if err := windows.SetEvent(owner); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		if stop, err := event.requested(); !stop || err != nil {
			t.Fatalf("signaled stop = %v, %v", stop, err)
		}
	}
	if err := event.close(); err != nil {
		t.Fatal(err)
	}
	if err := windows.ResetEvent(owner); err != nil {
		t.Fatal("closing capture handle closed owner event:", err)
	}
	if _, err := openAgentStopEvent(name + "-missing"); err == nil {
		t.Fatal("missing supervisor event accepted")
	}
	if _, err := openAgentStopEvent("bad\x00name"); err == nil {
		t.Fatal("invalid event name accepted")
	}
	standalone, err := openAgentStopEvent("")
	if err != nil {
		t.Fatal(err)
	}
	defer standalone.close()
	if stop, err := standalone.requested(); stop || err != nil {
		t.Fatalf("standalone stop = %v, %v", stop, err)
	}
}

func TestAgentStopChild(t *testing.T) {
	name := os.Getenv("COVE_TEST_STOP_CHILD_EVENT")
	if name == "" {
		t.Skip("subprocess helper")
	}
	event, err := openAgentStopEvent(name)
	if err != nil {
		t.Fatal(err)
	}
	defer event.close()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		stop, err := event.requested()
		if err != nil {
			t.Fatal(err)
		}
		if stop {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("supervisor stop not observed")
}

func TestAgentStopAcrossProcesses(t *testing.T) {
	name := `Local\CoveStopTest-` + rand.Text()
	encoded, err := windows.UTF16PtrFromString(name)
	if err != nil {
		t.Fatal(err)
	}
	owner, err := windows.CreateEvent(nil, 1, 0, encoded)
	if err != nil {
		t.Fatal(err)
	}
	defer windows.CloseHandle(owner)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, testExecutable(t), "-test.run=^TestAgentStopChild$", "-test.v")
	cmd.Env = append(os.Environ(), "COVE_TEST_STOP_CHILD_EVENT="+name)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	if err := windows.SetEvent(owner); err != nil {
		cmd.Process.Kill()
		cmd.Wait()
		t.Fatal(err)
	}
	if err := cmd.Wait(); err != nil {
		t.Fatalf("child did not exit normally after stop: %v", err)
	}
}

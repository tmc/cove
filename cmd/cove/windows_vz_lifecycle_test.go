package main

import (
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"
)

func TestHostPowerCoordinatorSleepWakeRecovery(t *testing.T) {
	now := time.Unix(1700000000, 0).UTC()
	var wakeCalls atomic.Int32
	c := &hostPowerCoordinator{
		now: func() time.Time { return now },
		onWake: func() {
			wakeCalls.Add(1)
		},
	}

	c.OnHostSleep()
	snap := c.Snapshot()
	if !snap.Sleeping || snap.SleepCount != 1 {
		t.Fatalf("after sleep: %+v", snap)
	}

	now = now.Add(45 * time.Second)
	c.OnHostWake()
	snap = c.Snapshot()
	if snap.Sleeping || snap.WakeCount != 1 || snap.LastSleepDuration != 45*time.Second || wakeCalls.Load() != 1 {
		t.Fatalf("after wake: %+v wakeCalls=%d", snap, wakeCalls.Load())
	}
}

func TestWindowsVZLifecycleRestartAndWakeIPChange(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "windows-disk.img"), []byte("disk"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "mac.address"), []byte("0a:0b:0c:0d:0e:0f\n"), 0600); err != nil {
		t.Fatal(err)
	}
	leases := filepath.Join(dir, "dhcpd_leases")
	writeLease := func(ip string) {
		t.Helper()
		body := "{\n\tip_address=" + ip + "\n\thw_address=1,a:b:c:d:e:f\n\tlease=0x7fffffff\n}\n"
		if err := os.WriteFile(leases, []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	writeLease("192.168.64.10")

	s := NewControlServerWithVMDir(filepath.Join(dir, "control.sock"), dir)
	s.windowsResolver.leasePath = leases

	ip1, err := s.windowsResolver.Resolve(dir)
	if err != nil || ip1 != "192.168.64.10" {
		t.Fatalf("initial Resolve = (%q, %v), want 192.168.64.10", ip1, err)
	}

	// Simulate Windows Update reboot or restart obtaining a new DHCP IP.
	writeLease("192.168.64.25")
	s.OnAgentDisconnect()
	ip2, err := s.windowsResolver.Resolve(dir)
	if err != nil || ip2 != "192.168.64.25" {
		t.Fatalf("post-restart Resolve = (%q, %v), want 192.168.64.25", ip2, err)
	}

	// Simulate host sleep/wake invalidating cached guest IP.
	writeLease("192.168.64.33")
	s.hostPower.onWake = func() { s.windowsResolver.Invalidate() }
	s.hostPower.OnHostSleep()
	s.hostPower.OnHostWake()
	ip3, err := s.windowsResolver.Resolve(dir)
	if err != nil || ip3 != "192.168.64.33" {
		t.Fatalf("post-wake Resolve = (%q, %v), want 192.168.64.33", ip3, err)
	}
}

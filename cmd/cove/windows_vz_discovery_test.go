package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestNormalizeMACAddress(t *testing.T) {
	tests := []struct {
		name  string
		input string
		want  string
	}{
		{name: "standard", input: "D6:12:34:56:78:9A", want: "d6:12:34:56:78:9a"},
		{name: "bootpd prefix and short octets", input: "1,a:b:0:12:34:5", want: "0a:0b:00:12:34:05"},
		{name: "whitespace", input: "  02:00:00:00:00:01 \n", want: "02:00:00:00:00:01"},
		{name: "invalid length", input: "02:00:00", want: ""},
		{name: "invalid hex", input: "02:00:00:00:00:zz", want: ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := normalizeMACAddress(tt.input); got != tt.want {
				t.Fatalf("normalizeMACAddress(%q) = %q, want %q", tt.input, got, tt.want)
			}
		})
	}
}

func TestParseDHCPDLeasesAndSelectBest(t *testing.T) {
	now := time.Unix(0x68000000, 0).UTC()
	sample := `
{
	name=old-win
	ip_address=192.168.64.2
	hw_address=1,a:b:0:12:34:5
	lease=0x67000000
}
{
	name=other-vm
	ip_address=192.168.64.3
	hw_address=1,de:ad:be:ef:00:01
	lease=0x69000000
}
{
	name=new-win
	ip_address=192.168.64.9
	hw_address=1,a:b:0:12:34:5
	lease=0x68000500
}
`
	leases, err := parseDHCPDLeases(strings.NewReader(sample))
	if err != nil {
		t.Fatalf("parseDHCPDLeases: %v", err)
	}
	if len(leases) != 3 {
		t.Fatalf("len(leases) = %d, want 3", len(leases))
	}
	ip, ok := selectBestLeaseForMAC(leases, "0a:0b:00:12:34:05", now)
	if !ok || ip != "192.168.64.9" {
		t.Fatalf("selectBestLeaseForMAC = (%q, %v), want (192.168.64.9, true)", ip, ok)
	}
	if _, ok := selectBestLeaseForMAC(leases, "ff:ff:ff:ff:ff:ff", now); ok {
		t.Fatal("selectBestLeaseForMAC matched unknown MAC")
	}
}

func TestWindowsVZGuestResolverCacheInvalidateAndFallback(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "mac.address"), []byte("0a:0b:00:12:34:05\n"), 0600); err != nil {
		t.Fatal(err)
	}
	leaseFile := filepath.Join(dir, "dhcpd_leases")
	writeLease := func(ip string) {
		t.Helper()
		content := "{\n\tip_address=" + ip + "\n\thw_address=1,a:b:0:12:34:5\n\tlease=0x7fffffff\n}\n"
		if err := os.WriteFile(leaseFile, []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
	}
	writeLease("192.168.64.11")

	now := time.Unix(1700000000, 0).UTC()
	r := &windowsVZGuestResolver{
		leasePath: leaseFile,
		now:       func() time.Time { return now },
		cacheTTL:  30 * time.Second,
	}

	got, err := r.Resolve(dir)
	if err != nil || got != "192.168.64.11" {
		t.Fatalf("Resolve #1 = (%q, %v), want 192.168.64.11", got, err)
	}

	// Lease changes (e.g. after guest reboot), cached until invalidated or TTL expires.
	writeLease("192.168.64.22")
	got, err = r.Resolve(dir)
	if err != nil || got != "192.168.64.11" {
		t.Fatalf("Resolve cached = (%q, %v), want cached 192.168.64.11", got, err)
	}

	r.Invalidate()
	got, err = r.Resolve(dir)
	if err != nil || got != "192.168.64.22" {
		t.Fatalf("Resolve after Invalidate = (%q, %v), want 192.168.64.22", got, err)
	}

	// RecordSuccess persists fallback IP when lease file becomes unavailable.
	r.RecordSuccess(dir, "192.168.64.22")
	if err := os.Remove(leaseFile); err != nil {
		t.Fatal(err)
	}
	r.Invalidate()
	got, err = r.Resolve(dir)
	if err != nil || got != "192.168.64.22" {
		t.Fatalf("Resolve persisted fallback = (%q, %v), want 192.168.64.22", got, err)
	}
}

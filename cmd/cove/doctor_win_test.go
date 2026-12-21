package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	winsetup "github.com/tmc/cove/internal/windows"
)

func TestHandleDoctorWindowsJSONAndMedia(t *testing.T) {
	dir := t.TempDir()
	esdPath := filepath.Join(dir, "win11.esd")
	esdData := append([]byte("MSWIM\x00\x00\x00"), make([]byte, 128)...)
	if err := os.WriteFile(esdPath, esdData, 0o600); err != nil {
		t.Fatal(err)
	}

	var buf bytes.Buffer
	err := handleDoctorWindows([]string{"-backend", "auto", "-iso", esdPath, "-json"}, &buf)
	if err != nil && err != errDoctorWindowsFailed {
		t.Fatalf("handleDoctorWindows unexpected err: %v", err)
	}

	var report windowsDoctorReport
	if err := json.Unmarshal(buf.Bytes(), &report); err != nil {
		t.Fatalf("unmarshal report: %v\noutput:\n%s", err, buf.String())
	}
	if report.RecommendedBackend != "qemu" {
		t.Fatalf("RecommendedBackend = %q, want qemu", report.RecommendedBackend)
	}

	foundMedia := false
	foundRedist := false
	for _, c := range report.Checks {
		if c.Name == "windows-media" {
			foundMedia = true
			if c.Status != "pass" {
				t.Fatalf("windows-media status = %q (%s), want pass", c.Status, c.Message)
			}
		}
		if c.Name == "redistribution" {
			foundRedist = true
			if !strings.Contains(c.Message, "VB-CABLE") {
				t.Fatalf("redistribution check missing VB-CABLE notice: %q", c.Message)
			}
		}
	}
	if !foundMedia || !foundRedist {
		t.Fatalf("missing expected checks: media=%v redist=%v", foundMedia, foundRedist)
	}
}

func TestHandleDoctorWindowsRejectsInvalidBackend(t *testing.T) {
	var buf bytes.Buffer
	if err := handleDoctorWindows([]string{"-backend", "invalid"}, &buf); err == nil {
		t.Fatal("expected error for invalid backend")
	}
}

func TestHandleDoctorWindowsReportsCorruptMedia(t *testing.T) {
	dir := t.TempDir()
	badPath := filepath.Join(dir, "bad.esd")
	if err := os.WriteFile(badPath, []byte("not-an-esd"), 0o600); err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	err := handleDoctorWindows([]string{"-iso", badPath, "-json"}, &buf)
	if err != errDoctorWindowsFailed {
		t.Fatalf("err = %v, want errDoctorWindowsFailed", err)
	}
	var report windowsDoctorReport
	if err := json.Unmarshal(buf.Bytes(), &report); err != nil {
		t.Fatal(err)
	}
	if report.OK {
		t.Fatal("expected report.OK=false for corrupt media")
	}
}

func TestWindowsDoctorGuestToolsCheckDetectsTamperedManifest(t *testing.T) {
	dir := t.TempDir()
	t.Setenv(winsetup.ToolsDirEnvVar, dir)
	if err := os.WriteFile(filepath.Join(dir, winsetup.ToolsManifestFileName), []byte(`{"schema_version":99}`), 0o644); err != nil {
		t.Fatal(err)
	}
	check := windowsDoctorGuestToolsCheck("qemu")
	if check.Status != "fail" {
		t.Fatalf("status = %q (%s), want fail", check.Status, check.Message)
	}
}

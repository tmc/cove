package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tmc/cove/internal/winqa"
)

func TestResolveScenarios(t *testing.T) {
	tests := []struct {
		name    string
		input   string
		wantLen int
		wantErr bool
	}{
		{"default gates-only", "gates-only", 3, false},
		{"empty defaults to gates-only", "", 3, false},
		{"all scenarios", "all", len(allScenarios), false},
		{"explicit deduped", "cold-boot,reconnect,cold-boot", 2, false},
		{"unknown fails", "cold-boot,not-a-scenario", 0, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := resolveScenarios(tt.input)
			if (err != nil) != tt.wantErr {
				t.Fatalf("err = %v, wantErr = %v", err, tt.wantErr)
			}
			if !tt.wantErr && len(got) != tt.wantLen {
				t.Fatalf("len = %d (%v), want %d", len(got), got, tt.wantLen)
			}
		})
	}
}

func TestDryRunEmitsArtifactsAndNeverPassesUntestedGates(t *testing.T) {
	artDir := t.TempDir()
	err := run([]string{"-artifacts-dir", artDir, "-dry-run"})
	if err != nil {
		t.Fatalf("dry-run failed: %v", err)
	}
	entries, err := os.ReadDir(artDir)
	if err != nil || len(entries) != 1 {
		t.Fatalf("expected 1 session dir in %s, got %d (err=%v)", artDir, len(entries), err)
	}
	sessDir := filepath.Join(artDir, entries[0].Name())
	md, err := os.ReadFile(filepath.Join(sessDir, "report.md"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(md), "0 PASS") {
		t.Fatalf("dry-run must report 0 PASS:\n%s", md)
	}
}

func TestCheckLogsForSecrets(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "clean.log"), []byte("viewer listening on 127.0.0.1:49191\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := checkLogsForSecrets(dir, []string{"deadbeef0123456789abcdef01234567"}); err != nil {
		t.Fatalf("unexpected secret hit: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "leaked.log"), []byte("token=deadbeef0123456789abcdef01234567\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := checkLogsForSecrets(dir, []string{"deadbeef0123456789abcdef01234567"}); err == nil {
		t.Fatal("expected secret leak to be detected")
	}
}

func TestEvaluateHostSIPGate(t *testing.T) {
	tests := []struct {
		name   string
		sip    string
		status winqa.GateStatus
	}{
		{"custom sip blocked", "System Integrity Protection status: unknown (Custom Configuration).", winqa.GateBlocked},
		{"stock sip still blocked for multi-gen", "System Integrity Protection status: enabled.", winqa.GateBlocked},
		{"empty blocked", "", winqa.GateBlocked},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := winqa.NewBaselineReport("s", winqa.HostInfo{SIPStatus: tt.sip})
			evaluateHostSIPGate(&r, winqa.HostInfo{SIPStatus: tt.sip})
			for _, g := range r.Gates {
				if g.ID == winqa.GateStockSIPMultiGen {
					if g.Status != tt.status {
						t.Fatalf("status = %s, want %s", g.Status, tt.status)
					}
					return
				}
			}
			t.Fatal("missing stock_sip_multi_gen gate")
		})
	}
}

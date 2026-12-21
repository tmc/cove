package main

import "testing"

func TestCaptureOptions(t *testing.T) {
	for _, tt := range []struct {
		name       string
		args       []string
		dir, event string
		wantErr    bool
	}{
		{"normal", []string{`C:\Cove`}, `C:\Cove`, "", false},
		{"supervised", []string{"--stop-event", `Global\Cove-stop`, `C:\Cove`}, `C:\Cove`, `Global\Cove-stop`, false},
		{"missing", nil, "", "", true},
		{"empty", []string{""}, "", "", true},
		{"unknown option", []string{"--unknown"}, "", "", true},
		{"empty event", []string{"--stop-event", "", `C:\Cove`}, "", "", true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			dir, event, err := captureOptions(tt.args)
			if (err != nil) != tt.wantErr || dir != tt.dir || event != tt.event {
				t.Fatalf("options = %q, %q, %v", dir, event, err)
			}
		})
	}
}

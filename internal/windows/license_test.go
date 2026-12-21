package windows

import (
	"bytes"
	"strings"
	"testing"
)

func TestEnsureLicenseAccepted(t *testing.T) {
	tests := []struct {
		name       string
		env        string
		opts       LicenseOptions
		wantErr    bool
		wantMethod string
	}{
		{
			name:       "flag accepts",
			opts:       LicenseOptions{AcceptFlag: true, MediaSource: "win11.esd"},
			wantMethod: "flag",
		},
		{
			name:       "env accepts",
			env:        "1",
			opts:       LicenseOptions{MediaSource: "win11.iso"},
			wantMethod: "env",
		},
		{
			name: "interactive yes accepts",
			opts: LicenseOptions{
				IsTTY: true,
				In:    strings.NewReader("yes\n"),
				Out:   &bytes.Buffer{},
			},
			wantMethod: "interactive",
		},
		{
			name: "interactive no rejects",
			opts: LicenseOptions{
				IsTTY: true,
				In:    strings.NewReader("n\n"),
				Out:   &bytes.Buffer{},
			},
			wantErr: true,
		},
		{
			name:    "non-tty without flag or env rejects",
			opts:    LicenseOptions{IsTTY: false},
			wantErr: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv(LicenseAcceptEnvVar, tt.env)
			dir := t.TempDir()
			receipt, err := EnsureLicenseAccepted(dir, tt.opts)
			if tt.wantErr {
				if err == nil {
					t.Fatal("expected error, got nil")
				}
				return
			}
			if err != nil {
				t.Fatalf("EnsureLicenseAccepted: %v", err)
			}
			if !receipt.Accepted || receipt.Method != tt.wantMethod {
				t.Fatalf("receipt = %+v, want accepted with method %q", receipt, tt.wantMethod)
			}

			// Subsequent call in non-interactive mode should reuse persisted receipt.
			t.Setenv(LicenseAcceptEnvVar, "")
			again, err := EnsureLicenseAccepted(dir, LicenseOptions{IsTTY: false})
			if err != nil {
				t.Fatalf("cached EnsureLicenseAccepted: %v", err)
			}
			if again.Method != tt.wantMethod {
				t.Fatalf("cached method = %q, want %q", again.Method, tt.wantMethod)
			}
		})
	}
}

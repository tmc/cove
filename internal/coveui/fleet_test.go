package coveui

import (
	"os"
	"path/filepath"
	"testing"
)

func TestScanVMs(t *testing.T) {
	tests := []struct {
		name  string
		setup func(t *testing.T, dir string)
		want  []VMInfo
	}{
		{
			name:  "missing directory returns empty",
			setup: nil,
			want:  nil,
		},
		{
			name: "deduplicates symlink and parses config and shares",
			setup: func(t *testing.T, dir string) {
				t.Helper()
				bundle := filepath.Join(dir, "muse-lab.covevm")
				if err := os.MkdirAll(bundle, 0o755); err != nil {
					t.Fatal(err)
				}
				cfg := `{
					"cpu": 8,
					"memoryGB": 12,
					"volumes": [
						{"HostPath": "/src/a", "Tag": "src", "ReadOnly": true},
						{"HostPath": "/src/b", "Tag": "work", "ReadOnly": false},
						{"HostPath": "/src/c", "Tag": "docs", "ReadOnly": true}
					],
					"agent": {
						"platform": "macos",
						"verified": true,
						"version": "5bf9f03e"
					},
					"parentVM": "base-vm"
				}`
				if err := os.WriteFile(filepath.Join(bundle, "config.json"), []byte(cfg), 0o644); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(bundle, "control.sock"), nil, 0o600); err != nil {
					t.Fatal(err)
				}
				if err := os.Symlink(bundle, filepath.Join(dir, "muse-lab")); err != nil {
					t.Fatal(err)
				}
				// Hidden and non-bundle dirs must be ignored.
				if err := os.MkdirAll(filepath.Join(dir, ".quarantine"), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.MkdirAll(filepath.Join(dir, "default"), 0o755); err != nil {
					t.Fatal(err)
				}
			},
			want: []VMInfo{
				{
					Name:            "muse-lab",
					GuestOS:         "macOS",
					CPU:             8,
					MemoryGB:        12,
					ParentVM:        "base-vm",
					Running:         true,
					ReadOnlyShares:  2,
					ReadWriteShares: 1,
					Agent: AgentInfo{
						Platform: "macos",
						Verified: true,
						Version:  "5bf9f03e",
					},
				},
			},
		},
		{
			name: "sorts running before stopped then alphabetically",
			setup: func(t *testing.T, dir string) {
				t.Helper()
				for _, tc := range []struct {
					name    string
					running bool
					plat    string
				}{
					{"zeta.covevm", false, "macos"},
					{"beta.covevm", true, "linux"},
					{"alpha.covevm", false, "macos"},
				} {
					p := filepath.Join(dir, tc.name)
					if err := os.MkdirAll(p, 0o755); err != nil {
						t.Fatal(err)
					}
					cfg := `{"cpu":4,"memoryGB":8,"agent":{"platform":"` + tc.plat + `"}}`
					if err := os.WriteFile(filepath.Join(p, "config.json"), []byte(cfg), 0o644); err != nil {
						t.Fatal(err)
					}
					if tc.running {
						if err := os.WriteFile(filepath.Join(p, "control.sock"), nil, 0o600); err != nil {
							t.Fatal(err)
						}
					}
				}
			},
			want: []VMInfo{
				{Name: "beta", GuestOS: "Linux", CPU: 4, MemoryGB: 8, Running: true},
				{Name: "alpha", GuestOS: "macOS", CPU: 4, MemoryGB: 8, Running: false},
				{Name: "zeta", GuestOS: "macOS", CPU: 4, MemoryGB: 8, Running: false},
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var dir string
			if tt.setup == nil {
				dir = filepath.Join(t.TempDir(), "does-not-exist")
			} else {
				dir = t.TempDir()
				tt.setup(t, dir)
			}

			got, err := ScanVMs(dir)
			if err != nil {
				t.Fatalf("ScanVMs(%q) error: %v", dir, err)
			}
			if len(got) != len(tt.want) {
				t.Fatalf("ScanVMs(%q) len = %d, want %d: %+v", dir, len(got), len(tt.want), got)
			}
			for i := range tt.want {
				g, w := got[i], tt.want[i]
				if g.Name != w.Name || g.GuestOS != w.GuestOS || g.CPU != w.CPU || g.MemoryGB != w.MemoryGB ||
					g.ParentVM != w.ParentVM || g.Running != w.Running ||
					g.ReadOnlyShares != w.ReadOnlyShares || g.ReadWriteShares != w.ReadWriteShares {
					t.Errorf("vm[%d] = %+v, want %+v", i, g, w)
				}
				if w.Agent.Verified && (!g.Agent.Verified || g.Agent.Version != w.Agent.Version) {
					t.Errorf("vm[%d].Agent = %+v, want %+v", i, g.Agent, w.Agent)
				}
				if g.BundlePath == "" {
					t.Errorf("vm[%d].BundlePath is empty", i)
				}
			}
		})
	}
}

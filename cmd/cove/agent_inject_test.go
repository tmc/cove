package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tmc/cove/internal/wintransport"
)

func TestVMSelectionHelpers(t *testing.T) {
	tests := []struct {
		name         string
		selection    vmSelection
		wantLabel    string
		wantHintFlag string
		wantSocket   string
		wantDisk     string
		wantLinux    string
		wantStaging  string
		wantMarker   string
	}{
		{
			name:         "default vm",
			selection:    vmSelection{Directory: "/tmp/vms/default"},
			wantLabel:    "default",
			wantHintFlag: "",
			wantSocket:   "/tmp/vms/default/control.sock",
			wantDisk:     "/tmp/vms/default/disk.img",
			wantLinux:    "/tmp/vms/default/linux-disk.img",
			wantStaging:  "/tmp/vms/default/.provision",
			wantMarker:   "/tmp/vms/default/.inject-succeeded",
		},
		{
			name:         "named vm",
			selection:    vmSelection{Directory: "/tmp/vms/work", Name: "work"},
			wantLabel:    "work",
			wantHintFlag: " -vm work",
			wantSocket:   "/tmp/vms/work/control.sock",
			wantDisk:     "/tmp/vms/work/disk.img",
			wantLinux:    "/tmp/vms/work/linux-disk.img",
			wantStaging:  "/tmp/vms/work/.provision",
			wantMarker:   "/tmp/vms/work/.inject-succeeded",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := tt.selection.elevationLabel(); got != tt.wantLabel {
				t.Fatalf("elevationLabel() = %q, want %q", got, tt.wantLabel)
			}
			if got := tt.selection.hintFlag(); got != tt.wantHintFlag {
				t.Fatalf("hintFlag() = %q, want %q", got, tt.wantHintFlag)
			}
			if got := tt.selection.controlSocketPath(); got != tt.wantSocket {
				t.Fatalf("controlSocketPath() = %q, want %q", got, tt.wantSocket)
			}
			if got := tt.selection.diskPath(); got != tt.wantDisk {
				t.Fatalf("diskPath() = %q, want %q", got, tt.wantDisk)
			}
			if got := tt.selection.linuxDiskPath(); got != tt.wantLinux {
				t.Fatalf("linuxDiskPath() = %q, want %q", got, tt.wantLinux)
			}
			if got := tt.selection.provisionStagingDir(); got != tt.wantStaging {
				t.Fatalf("provisionStagingDir() = %q, want %q", got, tt.wantStaging)
			}
			if got := tt.selection.injectSucceededMarker(); got != tt.wantMarker {
				t.Fatalf("injectSucceededMarker() = %q, want %q", got, tt.wantMarker)
			}
		})
	}
}

func TestGuestAgentUpgradeInstallScriptUsesRename(t *testing.T) {
	script := guestAgentUpgradeInstallScript("/tmp/vz-agent-upgrade", "/usr/local/bin/vz-agent")
	for _, want := range []string{
		"tmp='/tmp/vz-agent-upgrade'",
		"dest='/usr/local/bin/vz-agent'",
		"mv -f \"$tmp\" \"$dest\"",
	} {
		if !strings.Contains(script, want) {
			t.Fatalf("script missing %q:\n%s", want, script)
		}
	}
	if strings.Contains(script, "cp ") {
		t.Fatalf("script should not copy over the running executable:\n%s", script)
	}
}

func TestAgentBuildLDFlagsForOSUsesWindowsGUI(t *testing.T) {
	if got := agentBuildLDFlagsForOS("windows"); !strings.Contains(got, "-H=windowsgui") {
		t.Fatalf("agentBuildLDFlagsForOS(windows) = %q, missing -H=windowsgui", got)
	}
	if got := agentBuildLDFlagsForOS("darwin"); strings.Contains(got, "-H=windowsgui") {
		t.Fatalf("agentBuildLDFlagsForOS(darwin) = %q, should not contain -H=windowsgui", got)
	}
}

func TestLinuxAgentRestartCommandSupportsOpenRC(t *testing.T) {
	args := linuxAgentRestartCommand()
	if len(args) != 3 || args[0] != "sh" || args[1] != "-lc" {
		t.Fatalf("linuxAgentRestartCommand() = %#v, want sh -lc script", args)
	}
	for _, want := range []string{
		"systemctl restart vz-agent",
		"rc-service vz-agent stop",
		"rc-service vz-agent start",
		"pkill -KILL -x vz-agent",
		"/usr/local/bin/vz-agent -mode daemon",
	} {
		if !strings.Contains(args[2], want) {
			t.Fatalf("restart script missing %q:\n%s", want, args[2])
		}
	}
}

func TestIsLinuxGuestOSIncludesAlpine(t *testing.T) {
	for _, osVersion := range []string{"Alpine Linux v3.23", "alpine", "Ubuntu 24.04"} {
		if !isLinuxGuestOS(osVersion) {
			t.Fatalf("isLinuxGuestOS(%q) = false, want true", osVersion)
		}
	}
}

func TestAgentUpgradeReconnectBudget(t *testing.T) {
	if agentUpgradeReconnectInitialDelay != 5*time.Second {
		t.Fatalf("agentUpgradeReconnectInitialDelay = %s, want 5s", agentUpgradeReconnectInitialDelay)
	}
	if agentUpgradeReconnectAttempts != 30 {
		t.Fatalf("agentUpgradeReconnectAttempts = %d, want 30", agentUpgradeReconnectAttempts)
	}
	if agentUpgradeReconnectDelay != 3*time.Second {
		t.Fatalf("agentUpgradeReconnectDelay = %s, want 3s", agentUpgradeReconnectDelay)
	}
	if agentUpgradeReconnectTimeout != 10*time.Second {
		t.Fatalf("agentUpgradeReconnectTimeout = %s, want 10s", agentUpgradeReconnectTimeout)
	}
	msg := agentUpgradeReconnectTimeoutMessage()
	for _, want := range []string{
		"agent installed and restart requested",
		"within 95s",
		"at most 30 reconnects",
		"reconcile installed version and agent process state",
		"cove ctl agent-ping",
		"do not repeat agent-upgrade until the previous outcome is established",
	} {
		if !strings.Contains(msg, want) {
			t.Fatalf("agentUpgradeReconnectTimeoutMessage() = %q, missing %q", msg, want)
		}
	}
}

func TestLinuxAgentUpgradeRestartScriptSchedulesOutsideAgent(t *testing.T) {
	script := linuxAgentUpgradeRestartScript()
	for _, want := range []string{
		"systemd-run",
		"--on-active=1s",
		"/bin/systemctl restart vz-agent",
		"/tmp/vz-agent-upgrade-restart.log",
	} {
		if !strings.Contains(script, want) {
			t.Fatalf("script missing %q:\n%s", want, script)
		}
	}
	if strings.Contains(script, "\nsystemctl restart vz-agent") {
		t.Fatalf("script should not directly restart from the agent service:\n%s", script)
	}
}

func TestIsLinuxGuestOS(t *testing.T) {
	tests := []struct {
		name string
		os   string
		want bool
	}{
		{name: "ubuntu", os: "Ubuntu 24.04.3 LTS", want: true},
		{name: "linux", os: "Linux 6.17.0", want: true},
		{name: "debian", os: "Debian GNU/Linux 13", want: true},
		{name: "fedora", os: "Fedora Linux 42", want: true},
		{name: "macos", os: "macOS 15.4"},
		{name: "empty"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := isLinuxGuestOS(tt.os); got != tt.want {
				t.Fatalf("isLinuxGuestOS(%q) = %v, want %v", tt.os, got, tt.want)
			}
		})
	}
}

func TestIsWindowsGuestOS(t *testing.T) {
	for _, osVersion := range []string{"windows", "Microsoft Windows 11", "win32"} {
		if !isWindowsGuestOS(osVersion) {
			t.Fatalf("isWindowsGuestOS(%q) = false, want true", osVersion)
		}
	}
	if isWindowsGuestOS("Ubuntu 24.04") {
		t.Fatal("isWindowsGuestOS(\"Ubuntu 24.04\") = true, want false")
	}
}

func TestFindCoveModuleDirCoveSrc(t *testing.T) {
	t.Run("valid", func(t *testing.T) {
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module x\n"), 0644); err != nil {
			t.Fatal(err)
		}
		t.Setenv("COVE_SRC", dir)
		got, err := findCoveModuleDir()
		if err != nil {
			t.Fatalf("findCoveModuleDir() error = %v", err)
		}
		if got != dir {
			t.Fatalf("findCoveModuleDir() = %q, want %q", got, dir)
		}
	})

	t.Run("missing go.mod", func(t *testing.T) {
		dir := t.TempDir()
		t.Setenv("COVE_SRC", dir)
		_, err := findCoveModuleDir()
		if err == nil || !strings.Contains(err.Error(), "does not contain go.mod") {
			t.Fatalf("findCoveModuleDir() error = %v, want 'does not contain go.mod'", err)
		}
	})
}

func TestGoListModuleDirRejectsNonModuleDir(t *testing.T) {
	dir := t.TempDir()
	// dir has no go.mod and is unrelated to this module, so go list -m should fail
	// or return a path not matching expectations.
	_, err := goListModuleDir(dir)
	if err == nil {
		t.Fatalf("goListModuleDir(%q) = nil error, want failure outside module tree", dir)
	}
}

func TestGoListModuleDirReturnsModuleRoot(t *testing.T) {
	dir, err := goListModuleDir("")
	if err != nil {
		t.Fatalf("goListModuleDir(\"\"): %v", err)
	}
	if dir == "" {
		t.Fatal("goListModuleDir returned empty path")
	}
	if _, err := os.Stat(filepath.Join(dir, "go.mod")); err != nil {
		t.Fatalf("module dir %q lacks go.mod: %v", dir, err)
	}
}

func TestAgentBuildEnvWorkspace(t *testing.T) {
	workspace := filepath.Join(t.TempDir(), "go.work")
	t.Setenv("GOWORK", workspace)
	tests := []struct {
		name      string
		versioned bool
		want      string
	}{
		{name: "checkout", want: workspace},
		{name: "versioned", versioned: true, want: "off"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cmd := exec.Command("go", "env", "GOWORK")
			cmd.Env = agentBuildEnv("linux", "arm64", tt.versioned)
			out, err := cmd.CombinedOutput()
			if err != nil {
				t.Fatalf("go env GOWORK: %v\n%s", err, out)
			}
			if got := strings.TrimSpace(string(out)); got != tt.want {
				t.Fatalf("GOWORK = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestAgentBuildTargetOS(t *testing.T) {
	tests := []struct {
		name string
		os   string
		want string
	}{
		{name: "ubuntu", os: "Ubuntu 24.04.3 LTS", want: "linux"},
		{name: "linux", os: "Linux", want: "linux"},
		{name: "windows", os: "windows", want: "windows"},
		{name: "windows display", os: "Microsoft Windows 11", want: "windows"},
		{name: "macos", os: "macOS 15.4", want: "darwin"},
		{name: "unknown", want: "darwin"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := agentBuildTargetOS(tt.os); got != tt.want {
				t.Fatalf("agentBuildTargetOS(%q) = %q, want %q", tt.os, got, tt.want)
			}
		})
	}
}

func TestWindowsAgentDigestMatches(t *testing.T) {
	digest := strings.Repeat("abcdef01", 8)
	for _, tt := range []struct {
		reported string
		want     bool
	}{
		{digest[:12], true},
		{digest[:11], false},
		{"000000000000", false},
		{"unknown", false},
		{"", false},
	} {
		if got := windowsAgentDigestMatches(tt.reported, digest); got != tt.want {
			t.Errorf("windowsAgentDigestMatches(%q) = %v, want %v", tt.reported, got, tt.want)
		}
	}
}

func TestWindowsAgentUpgradeScript(t *testing.T) {
	script := windowsAgentUpgradeScript(
		`C:\ProgramData\cove\vz-agent-upgrade.exe`,
		`C:\ProgramData\cove\agent-daemon.token.new`,
		`C:\ProgramData\cove\agent-user.token.new`,
		1024,
		1025,
		"check-pairs", "digest",
	)
	for _, check := range []string{
		"check-pairs",
		`& icacls.exe $New /inheritance:r /grant:r '*S-1-5-18:(F)' '*S-1-5-32-544:(F)' "${TaskUser}:(RX)"`,
		"if ($LASTEXITCODE -ne 0) { throw 'cannot grant user agent execute access' }",
	} {
		if i := strings.Index(script, check); i < 0 || i > strings.Index(script, "Stop-ScheduledTask") {
			t.Errorf("missing preflight step %q before shutdown", check)
		}
	}
	for _, want := range []string{
		"Get-FileHash -LiteralPath $New",
		`-tls-cert-file "' + $DaemonCert + '" -tls-key-file "' + $DaemonKey`,
		`-tls-cert-file "' + $UserCert + '" -tls-key-file "' + $UserKey`,
		"Stop-ScheduledTask -TaskName 'cove-vz-agent-user'",
		"Stop-ScheduledTask -TaskName 'cove-vz-agent'",
		"Move-Item -Force $New $Agent",
		"Move-Item -Force $DaemonTokenNew $DaemonToken",
		"Move-Item -Force $UserTokenNew $UserToken",
		"& icacls.exe $DaemonTokenNew /inheritance:r /grant:r '*S-1-5-18:(F)' '*S-1-5-32-544:(F)'",
		"& icacls.exe $UserTokenNew /inheritance:r /grant:r '*S-1-5-18:(F)' '*S-1-5-32-544:(F)' \"${TaskUser}:(R)\"",
		"Set-ScheduledTask -TaskName 'cove-vz-agent' -Action $Action",
		"Set-ScheduledTask -TaskName 'cove-vz-agent-user' -Action $UserAction",
		"-mode daemon -tcp-listen 0.0.0.0:1024 -auth-token-file",
		"-mode agent -tcp-listen 0.0.0.0:1025 -auth-token-file",
		"-LogonType Interactive -RunLevel Limited",
		"-Action $UserAction -Principal $UserPrincipal",
		"SecurityIdentifier]$TaskUser",
		"cove-upgrade.done') -Value $New",
		"Start-ScheduledTask -TaskName 'cove-vz-agent' -ErrorAction Stop",
		"Start-ScheduledTask -TaskName 'cove-vz-agent-user' -ErrorAction Stop",
	} {
		if !strings.Contains(script, want) {
			t.Fatalf("script missing %q:\n%s", want, script)
		}
	}
	for _, bad := range []string{"Start-Process", "Stop-Process", "New-NetFirewallRule", "Set-NetFirewallProfile", "-auth-token "} {
		if strings.Contains(script, bad) {
			t.Errorf("unsafe upgrade command %q", bad)
		}
	}
	for _, name := range []string{"DaemonToken", "UserToken"} {
		check := strings.Index(script, "icacls.exe $"+name+"New")
		move := strings.Index(script, "Move-Item -Force $"+name+"New")
		if check < 0 || move < check || !strings.Contains(script[check:move], "if ($LASTEXITCODE -ne 0)") {
			t.Errorf("missing ACL check before publishing %s", name)
		}
	}
}

func TestAgentBuildLDFlagsUseResolvedHostVersion(t *testing.T) {
	oldVersion, oldCommit, oldDate := version, commit, date
	version, commit, date = "dev", "abc12345", "2026-05-16T09:30:00Z"
	t.Cleanup(func() {
		version, commit, date = oldVersion, oldCommit, oldDate
	})

	got := agentBuildLDFlags()
	for _, want := range []string{
		"-X main.version=abc12345",
		"-X main.commit=abc12345",
		"-X main.date=2026-05-16T09:30:00Z",
	} {
		if !strings.Contains(got, want) {
			t.Fatalf("agentBuildLDFlags() = %q, missing %q", got, want)
		}
	}
}

func TestWindowsAgentTLSChecks(t *testing.T) {
	dir := t.TempDir()
	if _, err := windowsAgentTLSChecks(dir); err == nil {
		t.Fatal("missing credentials accepted")
	}
	creds, err := wintransport.EnsureAgentCredentials(dir)
	if err != nil {
		t.Fatal(err)
	}
	script, err := windowsAgentTLSChecks(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"agent-daemon.crt", "agent-daemon.key", "agent-user.crt", "agent-user.key"} {
		if !strings.Contains(script, name) {
			t.Errorf("missing check for %s", name)
		}
	}
	cert, key := wintransport.AgentTLSPaths(dir, wintransport.AgentRoleUser)
	if err := os.WriteFile(key, creds.Daemon.KeyPEM, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := windowsAgentTLSChecks(dir); err == nil {
		t.Fatal("mismatched key accepted")
	}
	if err := os.WriteFile(cert, creds.Daemon.CertPEM, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := windowsAgentTLSChecks(dir); err == nil {
		t.Fatal("shared key accepted")
	}
}

func TestWindowsUpgradeRejectsUnrotatedClone(t *testing.T) {
	for _, disk := range []string{"windows-disk.img", "windows.qcow2"} {
		t.Run(disk, func(t *testing.T) {
			dir := t.TempDir()
			if err := os.WriteFile(filepath.Join(dir, disk), nil, 0600); err != nil {
				t.Fatal(err)
			}
			creds, err := wintransport.EnsureAgentCredentials(dir)
			if err != nil {
				t.Fatal(err)
			}
			if err := wintransport.WriteRotationRequired(dir, wintransport.RotationRequired{ParentDaemonPin: creds.Daemon.CertSHA256}); err != nil {
				t.Fatal(err)
			}
			if err := upgradeAgentForVM(vmSelection{Directory: dir}); err == nil || !strings.Contains(err.Error(), "parent") {
				t.Fatalf("upgrade: %v", err)
			}
		})
	}
}

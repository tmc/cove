package windows

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

func TestGenerateAutounattendXMLDefaults(t *testing.T) {
	xml := GenerateAutounattendXML(ProvisionConfig{Password: "PerVM-Secret-123!"})

	tests := []struct {
		name string
		want string
	}{
		{name: "windows pe", want: `<settings pass="windowsPE">`},
		{name: "arm64", want: `processorArchitecture="arm64"`},
		{name: "oobe bypass", want: `<HideOnlineAccountScreens>true</HideOnlineAccountScreens>`},
		{name: "labconfig run synchronous", want: `<RunSynchronous>`},
		{name: "tpm bypass", want: `BypassTPMCheck`},
		{name: "secure boot bypass", want: `BypassSecureBootCheck`},
		{name: "netkvm driver", want: `NetKVM\w11\ARM64`},
		{name: "vioserial driver", want: `vioserial\w11\ARM64`},
		{name: "generic install key", want: `<Key>YTMG3-N6DKC-DKB77-7M9GH-8HVX7</Key>`},
		{name: "hide product key ui", want: `<WillShowUI>Never</WillShowUI>`},
		{name: "local admin", want: `<Group>Administrators</Group>`},
		{name: "autologon", want: `<AutoLogon>`},
		{name: "bounded logon count", want: `<LogonCount>1</LogonCount>`},
		{name: "clear plaintext autologon", want: `Remove-ItemProperty -Path $p -Name DefaultPassword`},
		{name: "openssh", want: `Add-WindowsCapability -Online -Name OpenSSH.Server~~~~0.0.1.0`},
		{name: "winrm", want: `Enable-PSRemoting -Force`},
		{name: "marker", want: `C:\ProgramData\cove\provisioned`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if !strings.Contains(xml, tt.want) {
				t.Fatalf("autounattend.xml does not contain %q", tt.want)
			}
		})
	}
	if strings.Contains(xml, "Cove123!") {
		t.Fatal("autounattend.xml must never contain shared default password")
	}
	if strings.Contains(xml, "New-ItemProperty -Path $p -Name DefaultPassword") {
		t.Fatal("autounattend.xml must not persist DefaultPassword in Winlogon registry")
	}
}

func TestValidateProvisionConfigRejectsEmptyAndSharedPassword(t *testing.T) {
	if err := ValidateProvisionConfig(DefaultProvisionConfig()); err == nil {
		t.Fatal("expected empty default password to fail validation")
	}
	cfg := DefaultProvisionConfig()
	cfg.Password = "Cove123!"
	if err := ValidateProvisionConfig(cfg); err == nil {
		t.Fatal("expected shared default password to fail validation")
	}
	cfg.Password = "UniquePerVM-99!"
	cfg.AutoLogonCount = 4
	if err := ValidateProvisionConfig(cfg); err == nil {
		t.Fatal("expected excessive AutoLogonCount to fail validation")
	}
	cfg.AutoLogonCount = 2
	if err := ValidateProvisionConfig(cfg); err != nil {
		t.Fatalf("valid config rejected: %v", err)
	}
}

func TestEnsureProvisionPasswordPerVM(t *testing.T) {
	dir1 := t.TempDir()
	dir2 := t.TempDir()
	pw1, err := EnsureProvisionPassword(dir1)
	if err != nil {
		t.Fatalf("EnsureProvisionPassword(dir1): %v", err)
	}
	pw2, err := EnsureProvisionPassword(dir2)
	if err != nil {
		t.Fatalf("EnsureProvisionPassword(dir2): %v", err)
	}
	if pw1 == pw2 || pw1 == "Cove123!" || len(pw1) < 20 {
		t.Fatalf("expected distinct strong per-VM passwords, got %q and %q", pw1, pw2)
	}
	pw1Again, err := ReadProvisionPassword(dir1)
	if err != nil || pw1Again != pw1 {
		t.Fatalf("ReadProvisionPassword = %q, %v; want %q", pw1Again, err, pw1)
	}
	info, err := os.Stat(ProvisionPasswordPath(dir1))
	if err != nil {
		t.Fatalf("stat password file: %v", err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("password file mode = %o, want 0600", info.Mode().Perm())
	}
}

func TestGenerateAutounattendXMLEscapesValues(t *testing.T) {
	xml := GenerateAutounattendXML(ProvisionConfig{
		Username:   `a&b<user>`,
		Password:   `"p&ss<word>"`,
		Hostname:   `HOST&<1>`,
		Locale:     `en&<US>`,
		TimeZone:   `UTC&<zone>`,
		ProductKey: `KEY&<1>`,
		OOBEBypass: true,
		AutoLogon:  true,
		LocalAdmin: true,
	})

	for _, bad := range []string{`a&b<user>`, `"p&ss<word>"`, `HOST&<1>`, `en&<US>`, `UTC&<zone>`, `KEY&<1>`} {
		if strings.Contains(xml, bad) {
			t.Fatalf("autounattend.xml contains unescaped value %q", bad)
		}
	}
	for _, want := range []string{`a&amp;b&lt;user&gt;`, `&#34;p&amp;ss&lt;word&gt;&#34;`, `HOST&amp;&lt;1&gt;`, `en&amp;&lt;US&gt;`, `UTC&amp;&lt;zone&gt;`, `KEY&amp;&lt;1&gt;`} {
		if !strings.Contains(xml, want) {
			t.Fatalf("autounattend.xml does not contain escaped value %q", want)
		}
	}
}

func TestGenerateAutounattendXMLInstallsAgentWhenProvided(t *testing.T) {
	xml := GenerateAutounattendXML(ProvisionConfig{
		AgentExecutable: "vz-agent.exe",
		AgentTCPPort:    2024,
	})

	for _, want := range []string{
		`Install cove vz-agent`,
		`stage-cove.ps1`,
		`install-vz-agent.ps1`,
		`Disable display sleep`,
		`powercfg /change monitor-timeout-ac 0`,
	} {
		if !strings.Contains(xml, want) {
			t.Fatalf("autounattend.xml does not contain %q", want)
		}
	}
}

func TestGenerateAutounattendXMLInstallsSpiceGuestToolsWhenProvided(t *testing.T) {
	xml := GenerateAutounattendXML(ProvisionConfig{
		SpiceGuestToolsExecutable: "spice-guest-tools.exe",
	})

	for _, want := range []string{
		`Install SPICE guest tools`,
		`install-spice-guest-tools.ps1`,
	} {
		if !strings.Contains(xml, want) {
			t.Fatalf("autounattend.xml does not contain %q", want)
		}
	}
}

func TestEnsureVirtIODriversISOReturnsCachedPath(t *testing.T) {
	cacheDir := t.TempDir()
	isoPath := filepath.Join(cacheDir, virtIODriversISOName)
	if err := os.WriteFile(isoPath, make([]byte, minVirtIODriversSize), 0644); err != nil {
		t.Fatalf("write cached iso: %v", err)
	}

	got, err := EnsureVirtIODriversISO(cacheDir)
	if err != nil {
		t.Fatalf("EnsureVirtIODriversISO: %v", err)
	}
	if got != isoPath {
		t.Fatalf("cached iso path = %q, want %q", got, isoPath)
	}
}

func TestCreateAutounattendISORejectsInvalidVMDir(t *testing.T) {
	dir := t.TempDir()
	blocker := filepath.Join(dir, "file")
	if err := os.WriteFile(blocker, nil, 0644); err != nil {
		t.Fatal(err)
	}

	for _, tt := range []struct {
		name    string
		vmDir   string
		want    string
		wantErr error
	}{
		{name: "empty", want: "vm dir is empty"},
		{name: "parent is file", vmDir: filepath.Join(blocker, "vm"), want: "create vm dir", wantErr: syscall.ENOTDIR},
	} {
		t.Run(tt.name, func(t *testing.T) {
			_, err := CreateAutounattendISO(tt.vmDir, ProvisionConfig{Password: "PerVM-Secret-123!"})
			if err == nil {
				t.Fatal("CreateAutounattendISO succeeded, want error")
			}
			if !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("error = %q, want substring %q", err.Error(), tt.want)
			}
			if tt.wantErr != nil && !errors.Is(err, tt.wantErr) {
				t.Fatalf("error = %v, want errors.Is(..., %v)", err, tt.wantErr)
			}
		})
	}
}

func TestGuestToolsRequireAdmin(t *testing.T) {
	cfg := DefaultProvisionConfig()
	cfg.Password = "PerVM-Secret-123!"
	cfg.LocalAdmin = false
	cfg.AgentExecutable = "vz-agent.exe"
	if _, err := CreateAutounattendISO(t.TempDir(), cfg); err == nil || !strings.Contains(err.Error(), "administrator") {
		t.Fatalf("got %v, want administrator error", err)
	}
}

func TestCreateAutounattendISORejectsExistingDirectory(t *testing.T) {
	dir := t.TempDir()
	isoPath := filepath.Join(dir, "autounattend.iso")
	if err := os.Mkdir(isoPath, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(isoPath, "child"), nil, 0644); err != nil {
		t.Fatal(err)
	}

	_, err := CreateAutounattendISO(dir, ProvisionConfig{Password: "PerVM-Secret-123!"})
	if err == nil {
		t.Fatal("CreateAutounattendISO succeeded, want error")
	}
	if !strings.Contains(err.Error(), "publish autounattend iso") {
		t.Fatalf("error = %q, want publish autounattend iso", err.Error())
	}
}

func TestCreateAutounattendISOInvokesHdiutil(t *testing.T) {
	for _, tt := range []struct {
		name    string
		script  string
		wantErr string
	}{
		{
			name: "success",
			script: `#!/bin/sh
set -eu
out=
while [ "$#" -gt 0 ]; do
	if [ "$1" = "-o" ]; then
		shift
		out=$1
	fi
	last=$1
	shift
done
test -n "$out"
test -f "$last/autounattend.xml"
printf iso >"$out"
`,
		},
		{
			name: "failure",
			script: `#!/bin/sh
echo hdiutil failed
exit 2
`,
			wantErr: "create autounattend iso",
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			bin := filepath.Join(t.TempDir(), "hdiutil")
			if err := os.WriteFile(bin, []byte(tt.script), 0755); err != nil {
				t.Fatal(err)
			}
			t.Setenv("PATH", filepath.Dir(bin))

			got, err := CreateAutounattendISO(dir, ProvisionConfig{Password: "PerVM-Secret-123!"})
			if tt.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("CreateAutounattendISO() error = %v, want %q", err, tt.wantErr)
				}
				if !strings.Contains(err.Error(), "hdiutil failed") {
					t.Fatalf("CreateAutounattendISO() error = %v, want command output", err)
				}
				return
			}
			if err != nil {
				t.Fatalf("CreateAutounattendISO(): %v", err)
			}
			if got != filepath.Join(dir, "autounattend.iso") {
				t.Fatalf("iso path = %q, want autounattend.iso in vm dir", got)
			}
			if _, err := os.Stat(got); err != nil {
				t.Fatalf("stat iso: %v", err)
			}
		})
	}
}

func TestCreateAutounattendISOIncludesAgentArtifacts(t *testing.T) {
	dir := t.TempDir()
	agent := filepath.Join(dir, "vz-agent.exe")
	if err := os.WriteFile(agent, []byte("agent"), 0755); err != nil {
		t.Fatal(err)
	}
	spiceGuestTools := filepath.Join(dir, "spice-guest-tools.exe")
	if err := os.WriteFile(spiceGuestTools, []byte("spice"), 0755); err != nil {
		t.Fatal(err)
	}
	bin := filepath.Join(t.TempDir(), "hdiutil")
	if err := os.WriteFile(bin, []byte(`#!/bin/sh
set -eu
out=
while [ "$#" -gt 0 ]; do
	if [ "$1" = "-o" ]; then
		shift
		out=$1
	fi
	last=$1
	shift
done
test -n "$out"
test -f "$last/autounattend.xml"
test -f "$last/vz-agent.exe"
test -f "$last/agent-daemon.token"
test -f "$last/agent-user.token"
test -f "$last/agent-daemon.crt"
test -f "$last/agent-daemon.key"
test -f "$last/agent-user.crt"
test -f "$last/agent-user.key"
test -f "$last/install-vz-agent.ps1"
test -f "$last/spice-guest-tools.exe"
test -f "$last/install-spice-guest-tools.ps1"
	grep -q -- '-tcp-listen 0.0.0.0:2024 -auth-token-file' "$last/install-vz-agent.ps1"
		grep -q -- '-tcp-listen 0.0.0.0:2025 -auth-token-file' "$last/install-vz-agent.ps1"
		grep -q -- '-tls-cert-file' "$last/install-vz-agent.ps1"
		grep -q -- '-tls-key-file' "$last/install-vz-agent.ps1"
		grep -q -- "icacls.exe \$Secret /inheritance:r /grant:r '\*S-1-5-18:(F)' '\*S-1-5-32-544:(F)'" "$last/install-vz-agent.ps1"
		grep -q -- 'icacls.exe $Secret /inheritance:r /grant:r' "$last/install-vz-agent.ps1"
grep -q -- '-Program $Agent -Protocol TCP -LocalPort 2024,2025' "$last/install-vz-agent.ps1"
grep -q -- '-LogonType Interactive -RunLevel Limited' "$last/install-vz-agent.ps1"
grep -q -- 'InvokeVerb' "$last/stage-cove.ps1"
grep -q -- 'icacls.exe $Setup' "$last/stage-cove.ps1"
if grep -Eq 'Set-NetFirewallProfile|Start-Process|Get-PSDrive' "$last/install-vz-agent.ps1"; then exit 1; fi
grep -q -- 'Register-ScheduledTask' "$last/install-vz-agent.ps1"
grep -q -- 'spice-guest-tools.exe' "$last/install-spice-guest-tools.ps1"
grep -q -- 'cove-spice-guest-tools' "$last/install-spice-guest-tools.ps1"
grep -q -- 'NetKVM\\w11\\ARM64' "$last/autounattend.xml"
grep -q -- 'vioserial\\w11\\ARM64' "$last/autounattend.xml"
printf iso >"$out"
`), 0755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", filepath.Dir(bin)+":/usr/bin:/bin")

	if _, err := CreateAutounattendISO(dir, ProvisionConfig{
		Password:        "PerVM-Secret-123!",
		AgentExecutable: agent,
	}); err == nil {
		t.Fatal("CreateAutounattendISO succeeded without agent tokens")
	}
	if _, err := CreateAutounattendISO(dir, ProvisionConfig{
		Password:         "PerVM-Secret-123!",
		AgentExecutable:  agent,
		AgentDaemonToken: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
		AgentUserToken:   "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
	}); err == nil {
		t.Fatal("CreateAutounattendISO succeeded with identical daemon and user tokens")
	}
	if _, err := CreateAutounattendISO(dir, ProvisionConfig{
		Password:         "PerVM-Secret-123!",
		AgentExecutable:  agent,
		AgentDaemonToken: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
		AgentUserToken:   "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb",
	}); err == nil {
		t.Fatal("CreateAutounattendISO succeeded without TLS certs/keys")
	}

	got, err := CreateAutounattendISO(dir, ProvisionConfig{
		Password:                  "PerVM-Secret-123!",
		AgentExecutable:           agent,
		AgentTCPPort:              2024,
		AgentUserTCPPort:          2025,
		AgentDaemonToken:          "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
		AgentUserToken:            "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb",
		AgentDaemonCertPEM:        []byte("DAEMON-CERT"),
		AgentDaemonKeyPEM:         []byte("DAEMON-KEY"),
		AgentUserCertPEM:          []byte("USER-CERT"),
		AgentUserKeyPEM:           []byte("USER-KEY"),
		SpiceGuestToolsExecutable: spiceGuestTools,
	})
	if err != nil {
		t.Fatalf("CreateAutounattendISO: %v", err)
	}
	info, err := os.Stat(got)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0600 {
		t.Fatalf("iso mode = %v", info.Mode())
	}
	if got != filepath.Join(dir, "autounattend.iso") {
		t.Fatalf("iso path = %q, want autounattend.iso in vm dir", got)
	}
}

func TestGenerateAutounattendXMLAppliedImage(t *testing.T) {
	cfg := DefaultProvisionConfig()
	cfg.AppliedImage = true
	cfg.Password = "test&pass"
	got := GenerateAutounattendXML(cfg)
	for _, want := range []string{`<settings pass="oobeSystem">`, "<AutoLogon>", "<Value>test&amp;pass</Value>", "<Group>Administrators</Group>"} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q", want)
		}
	}
	for _, unexpected := range []string{"windowsPE", "WillWipeDisk", "FirstLogonCommands", "specialize", "%!"} {
		if strings.Contains(got, unexpected) {
			t.Errorf("unexpected %q", unexpected)
		}
	}
}

func TestWindowsAgentInstallWaitsForBothRoles(t *testing.T) {
	script := windowsAgentInstallScript(2024, 2025)
	for _, want := range []string{
		"$_.ExecutablePath -eq $Agent",
		"-mode daemon *-tcp-listen 0.0.0.0:2024 ",
		"-mode agent *-tcp-listen 0.0.0.0:2025 ",
		"if ($Daemon -and $UserAgent) { break }",
		"while ([DateTime]::UtcNow -lt $Deadline)",
	} {
		if !strings.Contains(script, want) {
			t.Errorf("missing %q", want)
		}
	}
}

func TestPowerSettingsCommandConfiguresACPIPowerButton(t *testing.T) {
	cmd := powerSettingsCommand()
	xml := GenerateAutounattendXML(ProvisionConfig{Password: "PerVM-Secret-123!"})

	tests := []struct {
		name string
		want string
	}{
		{name: "disable display timeout", want: "powercfg /change monitor-timeout-ac 0"},
		{name: "disable standby timeout", want: "powercfg /change standby-timeout-ac 0"},
		{name: "disable hibernate timeout", want: "powercfg /change hibernate-timeout-ac 0"},
		{name: "ac power button shutdown", want: "powercfg /setacvalueindex SCHEME_CURRENT SUB_BUTTONS PBUTTONACTION 3"},
		{name: "dc power button shutdown", want: "powercfg /setdcvalueindex SCHEME_CURRENT SUB_BUTTONS PBUTTONACTION 3"},
		{name: "activate scheme", want: "powercfg /setactive SCHEME_CURRENT"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if !strings.Contains(cmd, tt.want) {
				t.Fatalf("powerSettingsCommand() missing %q", tt.want)
			}
			if !strings.Contains(xml, tt.want) {
				t.Fatalf("autounattend.xml missing %q", tt.want)
			}
		})
	}

	acIdx := strings.Index(cmd, "powercfg /setacvalueindex SCHEME_CURRENT SUB_BUTTONS PBUTTONACTION 3")
	dcIdx := strings.Index(cmd, "powercfg /setdcvalueindex SCHEME_CURRENT SUB_BUTTONS PBUTTONACTION 3")
	activeIdx := strings.Index(cmd, "powercfg /setactive SCHEME_CURRENT")
	if acIdx >= activeIdx || dcIdx >= activeIdx {
		t.Fatalf("powercfg /setactive must run after setting PBUTTONACTION (ac=%d dc=%d active=%d)", acIdx, dcIdx, activeIdx)
	}
}

package windows

import (
	"bytes"
	"crypto/rand"
	"encoding/xml"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

const (
	// ProvisionPasswordFile is the per-VM password file stored in <vmDir> with mode 0600.
	ProvisionPasswordFile = "windows-password"

	// DefaultAutoLogonCount bounds automatic sign-ins during initial setup.
	DefaultAutoLogonCount = 1

	// MaxAutoLogonCount is the upper bound for unattended setup auto-logons.
	MaxAutoLogonCount = 3

	forbiddenSharedPassword = "Cove123!"
)

// ProvisionConfig configures Windows unattended setup.
type ProvisionConfig struct {
	Username   string
	Password   string
	Hostname   string
	Locale     string
	TimeZone   string
	ProductKey string
	// AgentExecutable, when set, is copied to the autounattend ISO and
	// started by a Windows scheduled task on first logon.
	AgentExecutable    string
	AgentTCPPort       int
	AgentUserTCPPort   int
	AgentDaemonToken   string
	AgentUserToken     string
	AgentDaemonCertPEM []byte
	AgentDaemonKeyPEM  []byte
	AgentUserCertPEM   []byte
	AgentUserKeyPEM    []byte
	// SpiceGuestToolsExecutable, when set, is copied to the autounattend ISO
	// and installed on first logon for SPICE vdagent clipboard support.
	SpiceGuestToolsExecutable string
	OOBEBypass                bool
	AutoLogon                 bool
	AutoLogonCount            int
	LocalAdmin                bool
	MarkerPath                string
	// AppliedImage generates only OOBE settings for an image deployed with DISM.
	AppliedImage bool
}

// Config is an alias for ProvisionConfig.
type Config = ProvisionConfig

// DefaultProvisionConfig returns conservative Windows 11 ARM64 setup defaults
// with no shared password and bounded single-use auto-login.
func DefaultProvisionConfig() ProvisionConfig {
	return ProvisionConfig{
		Username:       "cove",
		Hostname:       "COVE-WIN11",
		Locale:         "en-US",
		TimeZone:       "UTC",
		ProductKey:     "YTMG3-N6DKC-DKB77-7M9GH-8HVX7",
		OOBEBypass:     true,
		AutoLogon:      true,
		AutoLogonCount: DefaultAutoLogonCount,
		LocalAdmin:     true,
		MarkerPath:     `C:\ProgramData\cove\provisioned`,
	}
}

// GenerateProvisionPassword returns a cryptographically random per-VM Windows
// password satisfying Windows complexity requirements.
func GenerateProvisionPassword() (string, error) {
	return rand.Text() + "Aa1!", nil
}

// ProvisionPasswordPath returns <vmDir>/windows-password.
func ProvisionPasswordPath(vmDir string) string {
	return filepath.Join(vmDir, ProvisionPasswordFile)
}

// ReadProvisionPassword reads and validates the per-VM password from
// <vmDir>/windows-password.
func ReadProvisionPassword(vmDir string) (string, error) {
	if strings.TrimSpace(vmDir) == "" {
		return "", errors.New("vm dir is empty")
	}
	data, err := os.ReadFile(ProvisionPasswordPath(vmDir))
	if err != nil {
		return "", fmt.Errorf("read windows password: %w", err)
	}
	pw := strings.TrimSpace(string(data))
	if pw == "" || pw == forbiddenSharedPassword {
		return "", errors.New("invalid or shared default windows password")
	}
	return pw, nil
}

// EnsureProvisionPassword returns the existing per-VM password in
// <vmDir>/windows-password or generates and saves a new 0600 password file.
func EnsureProvisionPassword(vmDir string) (string, error) {
	if strings.TrimSpace(vmDir) == "" {
		return "", errors.New("vm dir is empty")
	}
	if pw, err := ReadProvisionPassword(vmDir); err == nil {
		return pw, nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return "", err
	}
	pw, err := GenerateProvisionPassword()
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(vmDir, 0o700); err != nil {
		return "", fmt.Errorf("create vm dir: %w", err)
	}
	tmp, err := os.CreateTemp(vmDir, ".windows-password-*")
	if err != nil {
		return "", fmt.Errorf("create temp password file: %w", err)
	}
	tmpPath := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return "", fmt.Errorf("chmod password file: %w", err)
	}
	if _, err := tmp.WriteString(pw + "\n"); err != nil {
		_ = tmp.Close()
		return "", fmt.Errorf("write password file: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return "", fmt.Errorf("close password file: %w", err)
	}
	if err := os.Rename(tmpPath, ProvisionPasswordPath(vmDir)); err != nil {
		return "", fmt.Errorf("install password file: %w", err)
	}
	cleanup = false
	return pw, nil
}

// ValidateProvisionConfig checks that config does not use an empty or shared
// default password and bounds AutoLogonCount.
func ValidateProvisionConfig(config ProvisionConfig) error {
	if strings.TrimSpace(config.Password) == "" {
		return errors.New("windows provisioning requires a per-VM password")
	}
	if config.Password == forbiddenSharedPassword {
		return errors.New("shared default windows password is forbidden; generate a per-VM password")
	}
	if config.AutoLogonCount < 0 || config.AutoLogonCount > MaxAutoLogonCount {
		return fmt.Errorf("auto-logon count %d must be between 0 and %d", config.AutoLogonCount, MaxAutoLogonCount)
	}
	return nil
}

// GenerateAutounattendXML returns an autounattend.xml document.
func GenerateAutounattendXML(config ProvisionConfig) string {
	config = config.withDefaults()

	accountGroup := "Users"
	if config.LocalAdmin {
		accountGroup = "Administrators"
	}

	const header = `<?xml version="1.0" encoding="utf-8"?>
<unattend xmlns="urn:schemas-microsoft-com:unattend" xmlns:wcm="http://schemas.microsoft.com/WMIConfig/2002/State">
`
	const setup = `  <settings pass="offlineServicing">
    <component name="Microsoft-Windows-PnpCustomizationsNonWinPE" processorArchitecture="arm64" publicKeyToken="31bf3856ad364e35" language="neutral" versionScope="nonSxS">
      <DriverPaths>
%[12]s
      </DriverPaths>
    </component>
  </settings>
  <settings pass="windowsPE">
    <component name="Microsoft-Windows-International-Core-WinPE" processorArchitecture="arm64" publicKeyToken="31bf3856ad364e35" language="neutral" versionScope="nonSxS">
      <SetupUILanguage>
        <UILanguage>%[1]s</UILanguage>
      </SetupUILanguage>
      <InputLocale>%[1]s</InputLocale>
      <SystemLocale>%[1]s</SystemLocale>
      <UILanguage>%[1]s</UILanguage>
      <UserLocale>%[1]s</UserLocale>
    </component>
    <component name="Microsoft-Windows-Setup" processorArchitecture="arm64" publicKeyToken="31bf3856ad364e35" language="neutral" versionScope="nonSxS">
%[11]s
      <DriverPaths>
        <PathAndCredentials wcm:action="add" wcm:keyValue="1">
          <Path>D:\</Path>
        </PathAndCredentials>
        <PathAndCredentials wcm:action="add" wcm:keyValue="2">
          <Path>E:\</Path>
        </PathAndCredentials>
        <PathAndCredentials wcm:action="add" wcm:keyValue="3">
          <Path>F:\</Path>
        </PathAndCredentials>
        <PathAndCredentials wcm:action="add" wcm:keyValue="4">
          <Path>D:\NetKVM\w11\ARM64</Path>
        </PathAndCredentials>
        <PathAndCredentials wcm:action="add" wcm:keyValue="5">
          <Path>E:\NetKVM\w11\ARM64</Path>
        </PathAndCredentials>
        <PathAndCredentials wcm:action="add" wcm:keyValue="6">
          <Path>F:\NetKVM\w11\ARM64</Path>
        </PathAndCredentials>
        <PathAndCredentials wcm:action="add" wcm:keyValue="7">
          <Path>G:\NetKVM\w11\ARM64</Path>
        </PathAndCredentials>
      </DriverPaths>
      <DiskConfiguration>
        <Disk wcm:action="add">
          <DiskID>0</DiskID>
          <WillWipeDisk>true</WillWipeDisk>
          <CreatePartitions>
            <CreatePartition wcm:action="add">
              <Order>1</Order>
              <Size>260</Size>
              <Type>EFI</Type>
            </CreatePartition>
            <CreatePartition wcm:action="add">
              <Order>2</Order>
              <Size>16</Size>
              <Type>MSR</Type>
            </CreatePartition>
            <CreatePartition wcm:action="add">
              <Order>3</Order>
              <Extend>true</Extend>
              <Type>Primary</Type>
            </CreatePartition>
          </CreatePartitions>
          <ModifyPartitions>
            <ModifyPartition wcm:action="add">
              <Order>1</Order>
              <PartitionID>1</PartitionID>
              <Format>FAT32</Format>
              <Label>EFI</Label>
            </ModifyPartition>
            <ModifyPartition wcm:action="add">
              <Order>2</Order>
              <PartitionID>3</PartitionID>
              <Format>NTFS</Format>
              <Label>Windows</Label>
            </ModifyPartition>
          </ModifyPartitions>
        </Disk>
      </DiskConfiguration>
      <ImageInstall>
        <OSImage>
          <InstallTo>
            <DiskID>0</DiskID>
            <PartitionID>3</PartitionID>
          </InstallTo>
        </OSImage>
      </ImageInstall>
      <UserData>
        <AcceptEula>true</AcceptEula>
        <FullName>%[2]s</FullName>
        <Organization>cove</Organization>
        <ProductKey>
          <Key>%[10]s</Key>
          <WillShowUI>Never</WillShowUI>
        </ProductKey>
      </UserData>
    </component>
  </settings>
  <settings pass="specialize">
    <component name="Microsoft-Windows-Shell-Setup" processorArchitecture="arm64" publicKeyToken="31bf3856ad364e35" language="neutral" versionScope="nonSxS">
      <ComputerName>%[4]s</ComputerName>
      <TimeZone>%[5]s</TimeZone>
    </component>
    <component name="Microsoft-Windows-Deployment" processorArchitecture="arm64" publicKeyToken="31bf3856ad364e35" language="neutral" versionScope="nonSxS">
%[13]s
    </component>
  </settings>
`
	const oobe = `  <settings pass="oobeSystem">
    <component name="Microsoft-Windows-International-Core" processorArchitecture="arm64" publicKeyToken="31bf3856ad364e35" language="neutral" versionScope="nonSxS">
      <InputLocale>%[1]s</InputLocale>
      <SystemLocale>%[1]s</SystemLocale>
      <UILanguage>%[1]s</UILanguage>
      <UserLocale>%[1]s</UserLocale>
    </component>
    <component name="Microsoft-Windows-Shell-Setup" processorArchitecture="arm64" publicKeyToken="31bf3856ad364e35" language="neutral" versionScope="nonSxS">
%[6]s
      <UserAccounts>
        <LocalAccounts>
          <LocalAccount wcm:action="add">
            <Name>%[2]s</Name>
            <DisplayName>%[2]s</DisplayName>
            <Password>
              <Value>%[3]s</Value>
              <PlainText>true</PlainText>
            </Password>
            <Group>%[7]s</Group>
          </LocalAccount>
        </LocalAccounts>
      </UserAccounts>
%[8]s
%[9]s
    </component>
  </settings>
</unattend>
`
	if config.AppliedImage {
		return fmt.Sprintf(header+oobe, xmlText(config.Locale), xmlText(config.Username), xmlText(config.Password), "", "", oobeXML(config), xmlText(accountGroup), autoLogonXML(config), "")
	}
	return fmt.Sprintf(header+setup+oobe, xmlText(config.Locale), xmlText(config.Username), xmlText(config.Password), xmlText(config.Hostname), xmlText(config.TimeZone), oobeXML(config), xmlText(accountGroup), autoLogonXML(config), firstLogonCommandsXML(config), xmlText(config.ProductKey), labConfigRunSynchronousXML(), offlineServicingDriverPathsXML(), specializeRunSynchronousXML(config))
}

// CreateAutounattendISO writes autounattend.xml and packages it as OEMDRV.
func CreateAutounattendISO(vmDir string, config ProvisionConfig) (string, error) {
	if vmDir == "" {
		return "", fmt.Errorf("vm dir is empty")
	}
	config = config.withDefaults()
	if err := ValidateProvisionConfig(config); err != nil {
		return "", err
	}
	if !config.LocalAdmin && (config.AgentExecutable != "" || config.SpiceGuestToolsExecutable != "") {
		return "", fmt.Errorf("windows guest tools require an administrator at first logon")
	}
	if err := os.MkdirAll(vmDir, 0755); err != nil {
		return "", fmt.Errorf("create vm dir: %w", err)
	}

	tmp, err := os.MkdirTemp(vmDir, "autounattend-")
	if err != nil {
		return "", fmt.Errorf("create autounattend dir: %w", err)
	}
	defer os.RemoveAll(tmp)

	xmlPath := filepath.Join(tmp, "autounattend.xml")
	if err := os.WriteFile(xmlPath, []byte(GenerateAutounattendXML(config)), 0600); err != nil {
		return "", fmt.Errorf("write autounattend.xml: %w", err)
	}
	if config.AgentExecutable != "" {
		daemonToken := strings.TrimSpace(config.AgentDaemonToken)
		userToken := strings.TrimSpace(config.AgentUserToken)
		if daemonToken == "" || userToken == "" {
			return "", fmt.Errorf("windows vz-agent provisioning requires both AgentDaemonToken and AgentUserToken")
		}
		if daemonToken == userToken {
			return "", fmt.Errorf("windows vz-agent daemon and user tokens must be distinct")
		}
		if len(config.AgentDaemonCertPEM) == 0 || len(config.AgentDaemonKeyPEM) == 0 ||
			len(config.AgentUserCertPEM) == 0 || len(config.AgentUserKeyPEM) == 0 {
			return "", fmt.Errorf("windows vz-agent provisioning requires distinct daemon and user TLS certificates and keys")
		}
		if bytes.Equal(config.AgentDaemonCertPEM, config.AgentUserCertPEM) {
			return "", fmt.Errorf("windows vz-agent daemon and user TLS certificates must be distinct")
		}
		agentData, err := os.ReadFile(config.AgentExecutable)
		if err != nil {
			return "", fmt.Errorf("read vz-agent executable: %w", err)
		}
		if err := os.WriteFile(filepath.Join(tmp, "vz-agent.exe"), agentData, 0644); err != nil {
			return "", fmt.Errorf("write vz-agent.exe: %w", err)
		}
		if err := os.WriteFile(filepath.Join(tmp, "agent-daemon.token"), []byte(daemonToken+"\n"), 0600); err != nil {
			return "", fmt.Errorf("write agent-daemon.token: %w", err)
		}
		if err := os.WriteFile(filepath.Join(tmp, "agent-user.token"), []byte(userToken+"\n"), 0600); err != nil {
			return "", fmt.Errorf("write agent-user.token: %w", err)
		}
		if err := os.WriteFile(filepath.Join(tmp, "agent-daemon.crt"), config.AgentDaemonCertPEM, 0600); err != nil {
			return "", fmt.Errorf("write agent-daemon.crt: %w", err)
		}
		if err := os.WriteFile(filepath.Join(tmp, "agent-daemon.key"), config.AgentDaemonKeyPEM, 0600); err != nil {
			return "", fmt.Errorf("write agent-daemon.key: %w", err)
		}
		if err := os.WriteFile(filepath.Join(tmp, "agent-user.crt"), config.AgentUserCertPEM, 0600); err != nil {
			return "", fmt.Errorf("write agent-user.crt: %w", err)
		}
		if err := os.WriteFile(filepath.Join(tmp, "agent-user.key"), config.AgentUserKeyPEM, 0600); err != nil {
			return "", fmt.Errorf("write agent-user.key: %w", err)
		}
		if err := os.WriteFile(filepath.Join(tmp, "install-vz-agent.ps1"), []byte(windowsAgentInstallScript(config.AgentTCPPort, config.AgentUserTCPPort)), 0644); err != nil {
			return "", fmt.Errorf("write install-vz-agent.ps1: %w", err)
		}
	}
	if config.SpiceGuestToolsExecutable != "" {
		guestToolsData, err := os.ReadFile(config.SpiceGuestToolsExecutable)
		if err != nil {
			return "", fmt.Errorf("read SPICE guest tools executable: %w", err)
		}
		if err := os.WriteFile(filepath.Join(tmp, "spice-guest-tools.exe"), guestToolsData, 0644); err != nil {
			return "", fmt.Errorf("write spice-guest-tools.exe: %w", err)
		}
		if err := os.WriteFile(filepath.Join(tmp, "install-spice-guest-tools.ps1"), []byte(windowsSpiceGuestToolsInstallScript()), 0644); err != nil {
			return "", fmt.Errorf("write install-spice-guest-tools.ps1: %w", err)
		}
	}

	if config.AgentExecutable != "" || config.SpiceGuestToolsExecutable != "" {
		if err := os.WriteFile(filepath.Join(tmp, "stage-cove.ps1"), []byte(stageCove), 0600); err != nil {
			return "", fmt.Errorf("write setup script: %w", err)
		}
	}
	outputDir, err := os.MkdirTemp(vmDir, "oemdrv-")
	if err != nil {
		return "", fmt.Errorf("create iso directory: %w", err)
	}
	defer os.RemoveAll(outputDir)
	isoPath := filepath.Join(outputDir, "autounattend.iso")
	cmd := exec.Command("hdiutil", "makehybrid",
		"-o", isoPath,
		"-hfs",
		"-joliet",
		"-iso",
		"-default-volume-name", "OEMDRV",
		"-iso-volume-name", "OEMDRV",
		"-joliet-volume-name", "OEMDRV",
		tmp,
	)
	output, err := cmd.CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("create autounattend iso: %w: %s", err, bytes.TrimSpace(output))
	}
	if err := os.Chmod(isoPath, 0600); err != nil {
		return "", fmt.Errorf("protect autounattend iso: %w", err)
	}
	dst := filepath.Join(vmDir, "autounattend.iso")
	if err := os.Rename(isoPath, dst); err != nil {
		return "", fmt.Errorf("publish autounattend iso: %w", err)
	}
	return dst, nil
}

func (c ProvisionConfig) withDefaults() ProvisionConfig {
	d := DefaultProvisionConfig()
	if c.Username == "" {
		c.Username = d.Username
	}
	if c.Hostname == "" {
		c.Hostname = d.Hostname
	}
	if c.Locale == "" {
		c.Locale = d.Locale
	}
	if c.TimeZone == "" {
		c.TimeZone = d.TimeZone
	}
	if c.ProductKey == "" {
		c.ProductKey = d.ProductKey
	}
	if c.AgentTCPPort == 0 {
		c.AgentTCPPort = 1024
	}
	if c.AgentUserTCPPort == 0 {
		c.AgentUserTCPPort = 1025
	}
	if c.MarkerPath == "" {
		c.MarkerPath = d.MarkerPath
	}
	if !c.OOBEBypass && !c.AutoLogon && !c.LocalAdmin {
		c.OOBEBypass = true
		c.AutoLogon = true
		c.LocalAdmin = true
	}
	if c.AutoLogon && c.AutoLogonCount == 0 {
		c.AutoLogonCount = DefaultAutoLogonCount
	}
	return c
}

func oobeXML(config ProvisionConfig) string {
	if !config.OOBEBypass {
		return ""
	}
	return `      <OOBE>
        <HideEULAPage>true</HideEULAPage>
        <HideOnlineAccountScreens>true</HideOnlineAccountScreens>
        <HideWirelessSetupInOOBE>true</HideWirelessSetupInOOBE>
        <ProtectYourPC>3</ProtectYourPC>
      </OOBE>`
}

func labConfigRunSynchronousXML() string {
	commands := []string{
		`reg add HKLM\SYSTEM\Setup\LabConfig /v BypassTPMCheck /t REG_DWORD /d 1 /f`,
		`reg add HKLM\SYSTEM\Setup\LabConfig /v BypassSecureBootCheck /t REG_DWORD /d 1 /f`,
		`reg add HKLM\SYSTEM\Setup\LabConfig /v BypassRAMCheck /t REG_DWORD /d 1 /f`,
		`reg add HKLM\SYSTEM\Setup\LabConfig /v BypassCPUCheck /t REG_DWORD /d 1 /f`,
	}
	var b strings.Builder
	b.WriteString(`      <RunSynchronous>`)
	for i, command := range commands {
		fmt.Fprintf(&b, `
        <RunSynchronousCommand wcm:action="add">
          <Order>%d</Order>
          <Path>%s</Path>
        </RunSynchronousCommand>`, i+1, xmlText(command))
	}
	b.WriteString(`
      </RunSynchronous>`)
	return b.String()
}

func offlineServicingDriverPathsXML() string {
	paths := []string{
		`D:\NetKVM\w11\ARM64`,
		`E:\NetKVM\w11\ARM64`,
		`F:\NetKVM\w11\ARM64`,
		`G:\NetKVM\w11\ARM64`,
		`D:\vioserial\w11\ARM64`,
		`E:\vioserial\w11\ARM64`,
		`F:\vioserial\w11\ARM64`,
		`G:\vioserial\w11\ARM64`,
	}
	var b strings.Builder
	for i, path := range paths {
		fmt.Fprintf(&b, `        <PathAndCredentials wcm:action="add" wcm:keyValue="%d">
          <Path>%s</Path>
        </PathAndCredentials>
`, i+1, xmlText(path))
	}
	return b.String()
}

func specializeRunSynchronousXML(config ProvisionConfig) string {
	if config.AgentExecutable == "" && config.SpiceGuestToolsExecutable == "" {
		return ""
	}
	const command = `powershell.exe -NoProfile -ExecutionPolicy Bypass -Command "$ErrorActionPreference='Stop'; $cd = @(Get-CimInstance Win32_CDROMDrive | Where-Object VolumeName -eq 'OEMDRV'); if ($cd.Count -ne 1) { throw 'expected one OEMDRV disc' }; & ($cd[0].Drive + '\stage-cove.ps1')"`
	return fmt.Sprintf(`      <RunSynchronous>
        <RunSynchronousCommand wcm:action="add">
          <Order>1</Order>
          <Path>%s</Path>
        </RunSynchronousCommand>
      </RunSynchronous>`, xmlText(command))
}

// Stage setup files as SYSTEM and remove the readable copy of the tokens
// before Windows allows an interactive logon.
const stageCove = `$ErrorActionPreference = 'Stop'
$Setup = 'C:\ProgramData\cove\setup'
New-Item -ItemType Directory -Force (Split-Path $Setup) | Out-Null
New-Item -ItemType Directory -Path $Setup | Out-Null
& icacls.exe $Setup /inheritance:r /grant:r '*S-1-5-18:(OI)(CI)(F)' '*S-1-5-32-544:(OI)(CI)(F)' | Out-Null
if ($LASTEXITCODE -ne 0) { throw 'cannot protect setup files' }
foreach ($Name in 'vz-agent.exe','agent-daemon.token','agent-user.token','agent-daemon.crt','agent-daemon.key','agent-user.crt','agent-user.key','install-vz-agent.ps1','spice-guest-tools.exe','install-spice-guest-tools.ps1') {
  $Source = Join-Path $PSScriptRoot $Name
  if (Test-Path $Source) { Copy-Item $Source $Setup }
}
$Drive = $PSScriptRoot.Substring(0, 2)
(New-Object -ComObject Shell.Application).Namespace(17).ParseName($Drive).InvokeVerb('Eject')
for ($i = 0; $i -lt 30; $i++) {
  if (-not (Test-Path ($PSScriptRoot + '\stage-cove.ps1')) -and -not (Get-CimInstance Win32_CDROMDrive | Where-Object VolumeName -eq 'OEMDRV')) {
    New-Item -ItemType File (Join-Path $Setup 'ready') | Out-Null
    exit 0
  }
  Start-Sleep -Seconds 1
}
throw 'cannot eject OEMDRV'
`

func autoLogonXML(config ProvisionConfig) string {
	if !config.AutoLogon {
		return ""
	}
	count := config.AutoLogonCount
	if count < 1 {
		count = DefaultAutoLogonCount
	}
	if count > MaxAutoLogonCount {
		count = MaxAutoLogonCount
	}
	return fmt.Sprintf(`      <AutoLogon>
        <Username>%s</Username>
        <Password>
          <Value>%s</Value>
          <PlainText>true</PlainText>
        </Password>
        <Enabled>true</Enabled>
        <LogonCount>%d</LogonCount>
      </AutoLogon>`, xmlText(config.Username), xmlText(config.Password), count)
}

func firstLogonCommandsXML(config ProvisionConfig) string {
	commands := []struct {
		description string
		line        string
	}{
		{
			description: "Enable OpenSSH Server",
			line:        `powershell.exe -NoProfile -ExecutionPolicy Bypass -Command "$ErrorActionPreference='SilentlyContinue'; Add-WindowsCapability -Online -Name OpenSSH.Server~~~~0.0.1.0; Set-Service sshd -StartupType Automatic; Start-Service sshd"`,
		},
		{
			description: "Enable WinRM",
			line:        `powershell.exe -NoProfile -ExecutionPolicy Bypass -Command "$ErrorActionPreference='SilentlyContinue'; Enable-PSRemoting -Force; Set-Service WinRM -StartupType Automatic; Start-Service WinRM"`,
		},
	}
	if config.AutoLogon {
		commands = append(commands, struct {
			description string
			line        string
		}{
			description: "Clear plaintext auto-logon registry secrets",
			line:        clearAutoLogonCommand(),
		})
	}
	commands = append(commands, struct {
		description string
		line        string
	}{
		description: "Disable display sleep",
		line:        powerSettingsCommand(),
	})
	if config.AgentExecutable != "" {
		commands = append(commands, struct {
			description string
			line        string
		}{
			description: "Install cove vz-agent",
			line:        `powershell.exe -NoProfile -ExecutionPolicy Bypass -File C:\ProgramData\cove\setup\install-vz-agent.ps1`,
		})
	}
	if config.SpiceGuestToolsExecutable != "" {
		commands = append(commands, struct {
			description string
			line        string
		}{
			description: "Install SPICE guest tools",
			line:        `powershell.exe -NoProfile -ExecutionPolicy Bypass -File C:\ProgramData\cove\setup\install-spice-guest-tools.ps1`,
		})
	}
	commands = append(commands, struct {
		description string
		line        string
	}{
		description: "Write cove provision marker",
		line:        fmt.Sprintf(`powershell.exe -NoProfile -ExecutionPolicy Bypass -Command "New-Item -ItemType Directory -Force '%s'; New-Item -ItemType File -Force '%s'"`, psParent(config.MarkerPath), psSingleQuote(config.MarkerPath)),
	})

	var b strings.Builder
	b.WriteString("      <FirstLogonCommands>\n")
	for i, cmd := range commands {
		fmt.Fprintf(&b, `        <SynchronousCommand wcm:action="add">
          <Order>%d</Order>
          <Description>%s</Description>
          <CommandLine>%s</CommandLine>
        </SynchronousCommand>
`, i+1, xmlText(cmd.description), xmlText(cmd.line))
	}
	b.WriteString("      </FirstLogonCommands>")
	return b.String()
}

func clearAutoLogonCommand() string {
	return `powershell.exe -NoProfile -ExecutionPolicy Bypass -Command "$p = 'HKLM:\SOFTWARE\Microsoft\Windows NT\CurrentVersion\Winlogon'; Set-ItemProperty -Path $p -Name AutoAdminLogon -Value '0' -ErrorAction SilentlyContinue; Remove-ItemProperty -Path $p -Name DefaultPassword -ErrorAction SilentlyContinue"`
}

func powerSettingsCommand() string {
	return `powershell.exe -NoProfile -ExecutionPolicy Bypass -Command "powercfg /change monitor-timeout-ac 0; powercfg /change standby-timeout-ac 0; powercfg /change hibernate-timeout-ac 0; powercfg /setacvalueindex SCHEME_CURRENT SUB_BUTTONS PBUTTONACTION 3; powercfg /setdcvalueindex SCHEME_CURRENT SUB_BUTTONS PBUTTONACTION 3; powercfg /setactive SCHEME_CURRENT"`
}

func windowsAgentInstallScript(port, userPort int) string {
	if port == 0 {
		port = 1024
	}
	if userPort == 0 {
		userPort = 1025
	}
	return fmt.Sprintf(`$ErrorActionPreference = 'Stop'
$Root = 'C:\ProgramData\cove'
New-Item -ItemType Directory -Force $Root | Out-Null
try { Start-Transcript -Path (Join-Path $Root 'install-vz-agent.log') -Force | Out-Null } catch {}
if (-not (Test-Path (Join-Path $PSScriptRoot 'ready'))) { throw 'setup media still attached' }
$Agent = Join-Path $Root 'vz-agent.exe'
Copy-Item -Force (Join-Path $PSScriptRoot 'vz-agent.exe') $Agent
$DaemonToken = Join-Path $Root 'agent-daemon.token'
$UserToken = Join-Path $Root 'agent-user.token'
$DaemonCert = Join-Path $Root 'agent-daemon.crt'
$DaemonKey = Join-Path $Root 'agent-daemon.key'
$UserCert = Join-Path $Root 'agent-user.crt'
$UserKey = Join-Path $Root 'agent-user.key'
$CurrentUser = [System.Security.Principal.WindowsIdentity]::GetCurrent().Name
Move-Item -Force (Join-Path $PSScriptRoot 'agent-daemon.token') $DaemonToken
Move-Item -Force (Join-Path $PSScriptRoot 'agent-user.token') $UserToken
Move-Item -Force (Join-Path $PSScriptRoot 'agent-daemon.crt') $DaemonCert
Move-Item -Force (Join-Path $PSScriptRoot 'agent-daemon.key') $DaemonKey
Move-Item -Force (Join-Path $PSScriptRoot 'agent-user.crt') $UserCert
Move-Item -Force (Join-Path $PSScriptRoot 'agent-user.key') $UserKey
foreach ($Secret in $DaemonToken, $DaemonCert, $DaemonKey) {
  & icacls.exe $Secret /inheritance:r /grant:r '*S-1-5-18:(F)' '*S-1-5-32-544:(F)' | Out-Null
  if ($LASTEXITCODE -ne 0) { throw "failed to set ACL on $Secret" }
}
foreach ($Secret in $UserToken, $UserCert, $UserKey) {
  & icacls.exe $Secret /inheritance:r /grant:r '*S-1-5-18:(F)' '*S-1-5-32-544:(F)' "${CurrentUser}:(R)" | Out-Null
  if ($LASTEXITCODE -ne 0) { throw "failed to set ACL on $Secret" }
}
New-NetFirewallRule -DisplayName 'Cove vz-agent' -Direction Inbound -Action Allow -Program $Agent -Protocol TCP -LocalPort %d,%d -Profile Any | Out-Null
try { Unregister-ScheduledTask -TaskName 'cove-vz-agent' -Confirm:$false -ErrorAction SilentlyContinue | Out-Null } catch {}
try { Unregister-ScheduledTask -TaskName 'cove-vz-agent-user' -Confirm:$false -ErrorAction SilentlyContinue | Out-Null } catch {}
& sc.exe stop cove-vz-agent | Out-Null
& sc.exe delete cove-vz-agent | Out-Null
$Action = New-ScheduledTaskAction -Execute $Agent -Argument ('-mode daemon -tcp-listen 0.0.0.0:%d -auth-token-file "' + $DaemonToken + '" -tls-cert-file "' + $DaemonCert + '" -tls-key-file "' + $DaemonKey + '"')
$Trigger = New-ScheduledTaskTrigger -AtStartup
$Principal = New-ScheduledTaskPrincipal -UserId 'SYSTEM' -RunLevel Highest
Register-ScheduledTask -TaskName 'cove-vz-agent' -Action $Action -Trigger $Trigger -Principal $Principal -Force | Out-Null
Start-ScheduledTask -TaskName 'cove-vz-agent'
$UserArg = '-mode agent -tcp-listen 0.0.0.0:%d -auth-token-file "' + $UserToken + '" -tls-cert-file "' + $UserCert + '" -tls-key-file "' + $UserKey + '"'
$UserAction = New-ScheduledTaskAction -Execute $Agent -Argument $UserArg
$UserTrigger = New-ScheduledTaskTrigger -AtLogOn -User $CurrentUser
$UserPrincipal = New-ScheduledTaskPrincipal -UserId $CurrentUser -LogonType Interactive -RunLevel Limited
Register-ScheduledTask -TaskName 'cove-vz-agent-user' -Action $UserAction -Trigger $UserTrigger -Principal $UserPrincipal -Force | Out-Null
Start-ScheduledTask -TaskName 'cove-vz-agent-user'
$Deadline = [DateTime]::UtcNow.AddMinutes(5)
do {
  $Agents = Get-CimInstance Win32_Process -Filter "Name = 'vz-agent.exe'" | Where-Object { $_.ExecutablePath -eq $Agent }
  $Daemon = $Agents | Where-Object { $_.CommandLine -like '*-mode daemon *-tcp-listen 0.0.0.0:%d *' }
  $UserAgent = $Agents | Where-Object { $_.CommandLine -like '*-mode agent *-tcp-listen 0.0.0.0:%d *' }
  if ($Daemon -and $UserAgent) { break }
  Start-Sleep -Seconds 2
} while ([DateTime]::UtcNow -lt $Deadline)
if (-not $Daemon) { throw 'vz-agent daemon did not start within five minutes' }
if (-not $UserAgent) { throw 'vz-agent user task did not start within five minutes' }
try { Stop-Transcript | Out-Null } catch {}
`, port, userPort, port, userPort, port, userPort)
}

func windowsSpiceGuestToolsInstallScript() string {
	return `$ErrorActionPreference = 'Stop'
$Root = 'C:\ProgramData\cove'
New-Item -ItemType Directory -Force $Root | Out-Null
try { Start-Transcript -Path (Join-Path $Root 'install-spice-guest-tools.log') -Force | Out-Null } catch {}
$Source = Join-Path $PSScriptRoot 'spice-guest-tools.exe'
$Installer = Join-Path $Root 'spice-guest-tools.exe'
Copy-Item -Force $Source $Installer
$Runner = Join-Path $Root 'install-spice-guest-tools-run.ps1'
@'
$ErrorActionPreference = 'Stop'
$Root = 'C:\ProgramData\cove'
try { Start-Transcript -Path (Join-Path $Root 'install-spice-guest-tools-task.log') -Force | Out-Null } catch {}
$Installer = Join-Path $Root 'spice-guest-tools.exe'
$Process = Start-Process -FilePath $Installer -ArgumentList '/S' -Wait -PassThru
if ($Process.ExitCode -ne 0) { throw "spice guest tools installer exited $($Process.ExitCode)" }
foreach ($Name in 'spice-agent','vdservice') {
  try {
    Set-Service -Name $Name -StartupType Automatic -ErrorAction Stop
    Start-Service -Name $Name -ErrorAction SilentlyContinue
  } catch {}
}
New-Item -ItemType File -Force (Join-Path $Root 'spice-guest-tools.installed') | Out-Null
try { Stop-Transcript | Out-Null } catch {}
'@ | Set-Content -Encoding UTF8 -Path $Runner
try { Unregister-ScheduledTask -TaskName 'cove-spice-guest-tools' -Confirm:$false -ErrorAction SilentlyContinue | Out-Null } catch {}
$Action = New-ScheduledTaskAction -Execute 'powershell.exe' -Argument ('-NoProfile -ExecutionPolicy Bypass -File "{0}"' -f $Runner)
$Trigger = New-ScheduledTaskTrigger -Once -At (Get-Date).AddSeconds(5)
$Principal = New-ScheduledTaskPrincipal -UserId 'SYSTEM' -RunLevel Highest
Register-ScheduledTask -TaskName 'cove-spice-guest-tools' -Action $Action -Trigger $Trigger -Principal $Principal -Force | Out-Null
Start-ScheduledTask -TaskName 'cove-spice-guest-tools'
$Marker = Join-Path $Root 'spice-guest-tools.installed'
$Deadline = (Get-Date).AddMinutes(10)
while ((Get-Date) -lt $Deadline) {
  if (Test-Path $Marker) { break }
  Start-Sleep -Seconds 5
}
if (-not (Test-Path $Marker)) { throw 'SPICE guest tools install did not complete' }
try { Stop-Transcript | Out-Null } catch {}
`
}

func psParent(path string) string {
	i := strings.LastIndex(path, `\`)
	if i < 0 {
		return "."
	}
	return psSingleQuote(path[:i])
}

func psSingleQuote(s string) string {
	return strings.ReplaceAll(s, `'`, `''`)
}

func xmlText(s string) string {
	var b bytes.Buffer
	_ = xml.EscapeText(&b, []byte(s))
	return b.String()
}

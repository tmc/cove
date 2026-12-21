package windows

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const (
	LicenseNoticeVersion = 1
	licenseFileName      = "windows-license.json"
	LicenseAcceptEnvVar  = "COVE_ACCEPT_WINDOWS_LICENSE"
)

const WindowsLicenseNotice = `Windows 11 ARM64 License Notice:
  - Cove does not bundle or redistribute Microsoft Windows 11 media or
    proprietary third-party drivers such as VB-CABLE.
  - Installing Windows 11 requires valid Microsoft license rights and
    acceptance of the Microsoft Software License Terms:
    https://www.microsoft.com/en-us/UseTerms/Retail/Windows/11/UseTerms_Retail_Windows_11_English.htm
  - Unattended installation sets AcceptEula=true on your behalf.`

type LicenseReceipt struct {
	Version     int       `json:"version"`
	Accepted    bool      `json:"accepted"`
	Method      string    `json:"method"`
	AcceptedAt  time.Time `json:"accepted_at"`
	MediaSource string    `json:"media_source,omitempty"`
	MediaSHA256 string    `json:"media_sha256,omitempty"`
}

type LicenseOptions struct {
	AcceptFlag  bool
	MediaSource string
	MediaSHA256 string
	In          io.Reader
	Out         io.Writer
	IsTTY       bool
}

func LicenseReceiptPath(vmDir string) string {
	return filepath.Join(vmDir, licenseFileName)
}

func LoadLicenseReceipt(vmDir string) (*LicenseReceipt, error) {
	data, err := os.ReadFile(LicenseReceiptPath(vmDir))
	if err != nil {
		return nil, err
	}
	var receipt LicenseReceipt
	if err := json.Unmarshal(data, &receipt); err != nil {
		return nil, fmt.Errorf("parse windows license receipt: %w", err)
	}
	return &receipt, nil
}

func EnsureLicenseAccepted(vmDir string, opts LicenseOptions) (*LicenseReceipt, error) {
	if vmDir == "" {
		return nil, fmt.Errorf("vm dir is empty")
	}
	if existing, err := LoadLicenseReceipt(vmDir); err == nil && existing.Accepted && existing.Version == LicenseNoticeVersion {
		return existing, nil
	}

	method := ""
	switch {
	case opts.AcceptFlag:
		method = "flag"
	case isTruthyEnv(os.Getenv(LicenseAcceptEnvVar)):
		method = "env"
	case opts.IsTTY:
		in := opts.In
		if in == nil {
			in = os.Stdin
		}
		out := opts.Out
		if out == nil {
			out = os.Stderr
		}
		fmt.Fprintln(out, WindowsLicenseNotice)
		fmt.Fprint(out, "\nDo you accept the Microsoft Windows 11 license terms? [y/N]: ")
		line, err := bufio.NewReader(in).ReadString('\n')
		if err != nil && err != io.EOF {
			return nil, fmt.Errorf("read license acceptance: %w", err)
		}
		answer := strings.ToLower(strings.TrimSpace(line))
		if answer != "y" && answer != "yes" {
			return nil, fmt.Errorf("windows license terms not accepted; installation canceled")
		}
		method = "interactive"
	default:
		return nil, fmt.Errorf("windows license acceptance required in non-interactive mode; pass -accept-windows-license or set %s=1 after reviewing Microsoft Windows 11 license terms", LicenseAcceptEnvVar)
	}

	receipt := &LicenseReceipt{
		Version:     LicenseNoticeVersion,
		Accepted:    true,
		Method:      method,
		AcceptedAt:  time.Now().UTC(),
		MediaSource: opts.MediaSource,
		MediaSHA256: opts.MediaSHA256,
	}
	if err := os.MkdirAll(vmDir, 0o700); err != nil {
		return nil, fmt.Errorf("create vm dir: %w", err)
	}
	data, err := json.MarshalIndent(receipt, "", "  ")
	if err != nil {
		return nil, fmt.Errorf("marshal license receipt: %w", err)
	}
	data = append(data, '\n')
	if err := writeFileAtomic(LicenseReceiptPath(vmDir), data, 0o600); err != nil {
		return nil, err
	}
	return receipt, nil
}

func isTruthyEnv(v string) bool {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "1", "true", "yes":
		return true
	default:
		return false
	}
}

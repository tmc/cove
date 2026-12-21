package main

import (
	"errors"
	"fmt"
	"path/filepath"
	"strings"
)

const defaultWindowsServiceName = "CoveVZAgent"

type ServiceInstallConfig struct {
	ServiceName string
	Mode        string
	BinaryPath  string
	TokenFile   string
	TLSCertFile string
	TLSKeyFile  string
	TCPListen   string
	Port        int
}

func validateModeServiceSeparation(mode string, asService bool) error {
	if !asService {
		return nil
	}
	if mode == "agent" {
		return errors.New("interactive user agent (--mode agent) must not run as a SYSTEM Windows service; run it as an interactive logon task")
	}
	return nil
}

func validateProtectedFilePath(path string) error {
	p := strings.TrimSpace(path)
	if p == "" {
		return errors.New("path is empty")
	}
	if strings.ContainsAny(p, "\x00\r\n") {
		return errors.New("path contains control characters")
	}
	for _, seg := range strings.FieldsFunc(p, func(r rune) bool { return r == '/' || r == '\\' }) {
		if seg == ".." {
			return fmt.Errorf("path %q must not contain parent traversal", path)
		}
	}
	// Reject Windows alternate data streams (colon after optional drive prefix).
	check := p
	if len(check) >= 2 && isASCIIAlphaByte(check[0]) && check[1] == ':' {
		check = check[2:]
	}
	if strings.ContainsRune(check, ':') {
		return fmt.Errorf("path %q must not reference an alternate data stream", path)
	}
	return nil
}

func isASCIIAlphaByte(b byte) bool {
	return ('a' <= b && b <= 'z') || ('A' <= b && b <= 'Z')
}

func validateServiceInstallConfig(cfg ServiceInstallConfig) error {
	if err := validateModeServiceSeparation(cfg.Mode, true); err != nil {
		return err
	}
	if strings.TrimSpace(cfg.ServiceName) == "" {
		return errors.New("service name is required")
	}
	if strings.ContainsAny(cfg.ServiceName, `/\ :;'"`) {
		return fmt.Errorf("invalid service name %q", cfg.ServiceName)
	}
	if err := validateProtectedFilePath(cfg.BinaryPath); err != nil {
		return fmt.Errorf("binary path: %w", err)
	}
	if err := validateProtectedFilePath(cfg.TokenFile); err != nil {
		return fmt.Errorf("auth token file: %w", err)
	}
	if err := validateProtectedFilePath(cfg.TLSCertFile); err != nil {
		return fmt.Errorf("tls cert file: %w", err)
	}
	if err := validateProtectedFilePath(cfg.TLSKeyFile); err != nil {
		return fmt.Errorf("tls key file: %w", err)
	}
	return nil
}

func buildServiceArgs(cfg ServiceInstallConfig) []string {
	args := []string{"-mode", "daemon", "-service"}
	if cfg.Port > 0 && cfg.Port != daemonPort {
		args = append(args, "-port", fmt.Sprintf("%d", cfg.Port))
	}
	if strings.TrimSpace(cfg.TCPListen) != "" {
		args = append(args, "-tcp-listen", strings.TrimSpace(cfg.TCPListen))
	}
	if strings.TrimSpace(cfg.TokenFile) != "" {
		args = append(args, "-auth-token-file", strings.TrimSpace(cfg.TokenFile))
	}
	if strings.TrimSpace(cfg.TLSCertFile) != "" {
		args = append(args, "-tls-cert-file", strings.TrimSpace(cfg.TLSCertFile))
	}
	if strings.TrimSpace(cfg.TLSKeyFile) != "" {
		args = append(args, "-tls-key-file", strings.TrimSpace(cfg.TLSKeyFile))
	}
	return args
}

func serviceCleanupPaths(dataDir string, purgeProtected bool) []string {
	if strings.TrimSpace(dataDir) == "" {
		return nil
	}
	paths := []string{
		filepath.Join(dataDir, "vz-agent.pid"),
		filepath.Join(dataDir, "vz-agent.state"),
		filepath.Join(dataDir, "vz-agent.lock"),
	}
	if purgeProtected {
		paths = append(paths,
			filepath.Join(dataDir, "agent-daemon.token"),
			filepath.Join(dataDir, "agent-user.token"),
			filepath.Join(dataDir, "agent-daemon.crt"),
			filepath.Join(dataDir, "agent-daemon.key"),
			filepath.Join(dataDir, "agent-user.crt"),
			filepath.Join(dataDir, "agent-user.key"),
		)
	}
	return paths
}

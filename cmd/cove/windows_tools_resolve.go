package main

import (
	"crypto/rand"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/tmc/cove/internal/vmconfig"
	winsetup "github.com/tmc/cove/internal/windows"
	"golang.org/x/sys/unix"
)

func resolvePrebuiltWindowsTools() (winsetup.ResolvedTools, error) {
	exe, _ := os.Executable()
	return winsetup.ResolveTools(winsetup.ToolResolveOptions{
		ExecutablePath: exe,
		CacheDir:       vmconfig.CacheDir(),
		StateDir:       vmconfig.StateDir(),
		ShimPath:       windowsGOPShimPath,
	})
}

func resolveWindowsScreenExecutable() (string, error) {
	resolved, err := resolvePrebuiltWindowsTools()
	if err != nil {
		return "", err
	}
	return resolved.Screen, nil
}

func resolveWindowsGOPShimPath() string {
	if p := strings.TrimSpace(os.Getenv(winsetup.GOPShimToolEnvVar)); p != "" {
		return p
	}
	if resolved, err := resolvePrebuiltWindowsTools(); err == nil && resolved.Shim != "" {
		return resolved.Shim
	}
	return ""
}

// resolveWindowsQEMUAgentExecutable prefers a prebuilt verified Windows ARM64
// vz-agent.exe so release binaries never require a runtime Go checkout or
// toolchain. In development builds (or with COVE_ALLOW_SOURCE_BUILD=1), it can
// still fall back to cross-compiling from source when go is installed.
func resolveWindowsQEMUAgentExecutable(vmDir string) (string, error) {
	if err := requireVMDirectory(vmDir); err != nil {
		return "", err
	}
	dest := filepath.Join(vmDir, "qemu", "vz-agent-windows-arm64.exe")
	if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
		return "", fmt.Errorf("create windows agent directory: %w", err)
	}

	resolved, err := resolvePrebuiltWindowsTools()
	if err != nil {
		return "", fmt.Errorf("resolve prebuilt windows tools: %w", err)
	}
	if resolved.Agent != "" {
		data, err := os.ReadFile(resolved.Agent)
		if err != nil {
			return "", fmt.Errorf("read prebuilt vz-agent.exe: %w", err)
		}
		if err := winsetup.ValidateWindowsARM64PE(data, false); err != nil {
			return "", fmt.Errorf("prebuilt vz-agent.exe %s: %w", resolved.Agent, err)
		}
		if err := atomicWriteFileCleanup(dest, data, 0o755); err != nil {
			return "", fmt.Errorf("stage prebuilt vz-agent.exe: %w", err)
		}
		return dest, nil
	}

	allowSource := os.Getenv("COVE_ALLOW_SOURCE_BUILD") == "1" || coveModuleVersion() == ""
	if !allowSource {
		return "", fmt.Errorf("prebuilt Windows ARM64 vz-agent.exe not found; install the Cove Windows guest tools bundle or set %s / %s", winsetup.ToolsDirEnvVar, winsetup.AgentToolEnvVar)
	}
	if _, err := exec.LookPath("go"); err != nil {
		return "", fmt.Errorf("prebuilt Windows ARM64 vz-agent.exe not found and go toolchain is unavailable; install the Cove Windows guest tools bundle or set %s", winsetup.ToolsDirEnvVar)
	}

	cmd := exec.Command("go", "build", "-trimpath", "-ldflags", agentBuildLDFlagsForOS("windows"), "-o", dest, "./cmd/vz-agent")
	cmd.Env = agentBuildEnv("windows", "arm64", os.Getenv("COVE_SRC") == "" && coveModuleVersion() != "")
	output, err := cmd.CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("go build ./cmd/vz-agent: %w: %s", err, strings.TrimSpace(string(output)))
	}
	return dest, nil
}

// ensureWindowsPerVMPassword loads an existing per-VM password from
// <vmDir>/windows-password (mode 0600) or generates and persists a new one.
func ensureWindowsPerVMPassword(vmDir string) (string, string, error) {
	if vmDir == "" {
		return "", "", fmt.Errorf("vm dir is empty")
	}
	path := filepath.Join(vmDir, "windows-password")
	if data, err := os.ReadFile(path); err == nil {
		pw := strings.TrimSpace(string(data))
		if pw != "" {
			return pw, path, nil
		}
	} else if !os.IsNotExist(err) {
		return "", "", fmt.Errorf("read windows password: %w", err)
	}
	pw := rand.Text() + "Aa1!"
	if err := atomicWriteFileCleanup(path, []byte(pw+"\n"), 0o600); err != nil {
		return "", "", fmt.Errorf("write windows password: %w", err)
	}
	return pw, path, nil
}

func stdinIsTTY() bool {
	_, err := unix.IoctlGetTermios(int(os.Stdin.Fd()), unix.TIOCGETA)
	return err == nil
}

func copyFileIfPresent(src, dst string, perm os.FileMode) (bool, error) {
	in, err := os.Open(src)
	if err != nil {
		if os.IsNotExist(err) {
			return false, nil
		}
		return false, err
	}
	defer in.Close()
	data, err := io.ReadAll(in)
	if err != nil {
		return false, err
	}
	if err := atomicWriteFileCleanup(dst, data, perm); err != nil {
		return false, err
	}
	return true, nil
}

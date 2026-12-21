package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/svc/mgr"
)

const agentInstallDirectorySDDL = "O:BAG:BAD:P(A;OICI;FA;;;SY)(A;OICI;FA;;;BA)(A;OICI;FRFX;;;BU)"
const agentInstallFileSDDL = "O:BAG:BAD:P(A;;FA;;;SY)(A;;FA;;;BA)(A;;FRFX;;;BU)"

func protectedAgentCopy(parent, source, digest string) (_ string, err error) {
	want, err := hex.DecodeString(digest)
	if err != nil || len(want) != sha256.Size {
		return "", fmt.Errorf("agent sha256 must contain 64 hexadecimal digits")
	}
	f, err := os.Open(source)
	if err != nil {
		return "", fmt.Errorf("open source agent: %w", err)
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return "", fmt.Errorf("stat source agent: %w", err)
	}
	if !info.Mode().IsRegular() || info.Size() > maxAgentArtifact {
		return "", fmt.Errorf("source agent must be a regular file within the artifact size limit")
	}
	data, err := io.ReadAll(io.LimitReader(f, maxAgentArtifact+1))
	if err != nil {
		return "", fmt.Errorf("read source agent: %w", err)
	}
	sum := sha256.Sum256(data)
	if len(data) == 0 || len(data) > maxAgentArtifact || !bytes.Equal(sum[:], want) {
		return "", fmt.Errorf("source agent size or sha256 mismatch")
	}
	dir := filepath.Join(parent, "CoveScreen-"+hex.EncodeToString(sum[:]))
	path, err := windows.UTF16PtrFromString(dir)
	if err != nil {
		return "", fmt.Errorf("encode install directory: %w", err)
	}
	sd, err := windows.SecurityDescriptorFromString(agentInstallDirectorySDDL)
	if err != nil {
		return "", fmt.Errorf("create directory permissions: %w", err)
	}
	sa := windows.SecurityAttributes{Length: uint32(unsafe.Sizeof(windows.SecurityAttributes{})), SecurityDescriptor: sd}
	err = windows.CreateDirectory(path, &sa)
	runtime.KeepAlive(sd)
	if err != nil {
		return "", fmt.Errorf("create protected install directory (existing directories are not reused): %w", err)
	}
	defer func() {
		if err != nil {
			if cleanupErr := os.RemoveAll(dir); cleanupErr != nil {
				err = errors.Join(err, fmt.Errorf("remove incomplete protected install: %w", cleanupErr))
			}
		}
	}()
	sd, err = windows.SecurityDescriptorFromString(agentInstallFileSDDL)
	if err != nil {
		return "", fmt.Errorf("create executable permissions: %w", err)
	}
	sa.SecurityDescriptor = sd
	dest := filepath.Join(dir, "cove-screen.exe")
	encoded, err := windows.UTF16PtrFromString(dest)
	if err != nil {
		return "", fmt.Errorf("encode install executable: %w", err)
	}
	h, err := windows.CreateFile(encoded, windows.GENERIC_WRITE, 0, &sa, windows.CREATE_NEW, windows.FILE_ATTRIBUTE_NORMAL, 0)
	runtime.KeepAlive(sd)
	if err != nil {
		return "", fmt.Errorf("create protected executable: %w", err)
	}
	out := os.NewFile(uintptr(h), dest)
	defer out.Close()
	if _, err := out.Write(data); err != nil {
		return "", fmt.Errorf("write protected executable: %w", err)
	}
	if err := out.Sync(); err != nil {
		return "", fmt.Errorf("sync protected executable: %w", err)
	}
	if err := out.Close(); err != nil {
		return "", fmt.Errorf("close protected executable: %w", err)
	}
	return dest, nil
}

func installCaptureService(dir, digest string) error {
	dir, err := filepath.Abs(dir)
	if err != nil {
		return fmt.Errorf("resolve agent data directory: %w", err)
	}
	info, err := os.Stat(dir)
	if err != nil {
		return fmt.Errorf("stat agent data directory: %w", err)
	}
	if !info.IsDir() {
		return fmt.Errorf("agent data path is not a directory")
	}
	m, err := mgr.Connect()
	if err != nil {
		return fmt.Errorf("connect service manager (administrator access required): %w", err)
	}
	defer m.Disconnect()
	existing, err := m.OpenService("CoveScreen")
	if err == nil {
		existing.Close()
		return fmt.Errorf("CoveScreen service already exists; refusing replacement")
	}
	if !errors.Is(err, windows.ERROR_SERVICE_DOES_NOT_EXIST) {
		return fmt.Errorf("check existing service: %w", err)
	}
	parent, err := windows.KnownFolderPath(windows.FOLDERID_ProgramFiles, 0)
	if err != nil {
		return fmt.Errorf("locate program files: %w", err)
	}
	source, err := os.Executable()
	if err != nil {
		return fmt.Errorf("locate source agent: %w", err)
	}
	executable, err := protectedAgentCopy(parent, source, digest)
	if err != nil {
		return err
	}
	s, err := m.CreateService("CoveScreen", executable, mgr.Config{
		DisplayName: "Cove Windows Capture", StartType: mgr.StartManual,
		ServiceStartName: "LocalSystem", ErrorControl: mgr.ErrorNormal,
	}, "--service", dir)
	if err != nil {
		return fmt.Errorf("register capture service (protected artifact retained at %s): %w", executable, err)
	}
	defer s.Close()
	if err := hardenServiceDACL(s.Handle); err != nil {
		return errors.Join(fmt.Errorf("harden capture service permissions: %w", err), s.Delete())
	}
	if err := hardenPushURL(dir); err != nil {
		return errors.Join(fmt.Errorf("harden ENDPOINT.JSON permissions: %w", err), s.Delete())
	}
	return nil
}

func runInstallCaptureService(args []string) int {
	if len(args) != 2 {
		fmt.Fprintln(os.Stderr, "usage: cove-screen --install-service data-directory sha256")
		return 2
	}
	if err := installCaptureService(args[0], args[1]); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	fmt.Println("CoveScreen registered for manual start; existing capture tasks were not changed")
	return 0
}

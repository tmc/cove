package main

import (
	"bytes"
	"debug/pe"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	winsetup "github.com/tmc/cove/internal/windows"
)

// Windows Setup reboots into the vendor EFI entry before specialize runs.
// Instead apply the image offline and install the shim at both entry points.
func prepareWindowsDesktopInstaller(work, source, screen string) (string, error) {
	ext := strings.ToLower(filepath.Ext(source))
	if ext != ".esd" && ext != ".iso" {
		return "", fmt.Errorf("COVE_WINDOWS_SCREEN requires a Windows ARM64 ESD or ISO")
	}
	if _, err := exec.LookPath("wimlib-imagex"); err != nil {
		return "", err
	}
	if err := checkWindowsARM64Executable(screen, false); err != nil {
		return "", fmt.Errorf("COVE_WINDOWS_SCREEN: %w", err)
	}
	screen, err := filepath.Abs(screen)
	if err != nil {
		return "", err
	}
	shim := windowsGOPShimPath
	if shim == "" {
		shim = defaultWindowsGOPShimPath()
	}
	if err := checkWindowsARM64Executable(shim, true); err != nil {
		return "", fmt.Errorf("set COVE_WINDOWS_GOP_SHIM to INSTALLED.EFI: %w", err)
	}
	driver, err := winsetup.EnsureVirtIODriversISO("")
	if err != nil {
		return "", err
	}
	cfg := winsetup.DefaultProvisionConfig()
	cfg.AppliedImage = true
	cfg.LocalAdmin = provisionAdmin
	if provisionUser != "" {
		cfg.Username = provisionUser
	}
	cfg.Password = provisionPassword
	if cfg.Password == "" {
		pw, err := winsetup.EnsureProvisionPassword(filepath.Dir(work))
		if err != nil {
			return "", err
		}
		cfg.Password = pw
		fmt.Println("Windows account password saved in", winsetup.ProvisionPasswordPath(filepath.Dir(work)))
	}
	if _, err := winsetup.CheckDiskSpace(work, 10*1024*1024*1024); err != nil {
		return "", fmt.Errorf("winpe staging space: %w", err)
	}
	image := filepath.Join(work, "installer.dmg")
	if err := runWindowsMediaTool(work, "hdiutil", "create", "-size", "8g", "-fs", "MS-DOS FAT32", "-volname", "COVEINSTALL", "-layout", "GPTSPUD", "-o", image); err != nil {
		return "", err
	}
	err = withWindowsMount(image, false, func(mount string) error {
		if err := prepareWindowsPE(work, source, mount); err != nil {
			return err
		}
		if err := installWindowsGOPShim(mount, shim); err != nil {
			return err
		}
		// Exclude the readme, a hard link to the Windows 10 directory.
		if err := runWindowsMediaTool(work, "tar", "-xf", driver, "-C", mount, "NetKVM/w11/ARM64/netkvm*"); err != nil {
			return err
		}
		if err := runWindowsMediaTool(work, "cp", screen, filepath.Join(mount, "screen.exe")); err != nil {
			return err
		}
		if tools, toolErr := resolvePrebuiltWindowsTools(); toolErr == nil {
			if tools.Agent != "" {
				if err := runWindowsMediaTool(work, "cp", tools.Agent, filepath.Join(mount, "vz-agent.exe")); err != nil {
					return err
				}
			}
			if tools.Audio != "" {
				if err := runWindowsMediaTool(work, "cp", tools.Audio, filepath.Join(mount, "cove-audio.exe")); err != nil {
					return err
				}
			}
		}
		return writeWindowsDesktopSetup(work, mount, cfg)
	})
	if err != nil {
		_ = os.Remove(image)
		return "", err
	}
	return image, nil
}

func checkWindowsARM64Executable(path string, shim bool) error {
	f, err := pe.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	h, ok := f.OptionalHeader.(*pe.OptionalHeader64)
	if !ok || f.Machine != pe.IMAGE_FILE_MACHINE_ARM64 {
		return fmt.Errorf("%s is not an ARM64 executable", path)
	}
	if !shim {
		if h.Subsystem != pe.IMAGE_SUBSYSTEM_WINDOWS_GUI && h.Subsystem != pe.IMAGE_SUBSYSTEM_WINDOWS_CUI {
			return fmt.Errorf("%s is not a Windows application", path)
		}
		return nil
	}
	// A shim targeting bootmgfw.efi would load itself at the vendor entry.
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	var target []byte
	for _, c := range []byte(`\EFI\Microsoft\Boot\bootmgfw-real.efi`) {
		target = append(target, c, 0)
	}
	if h.Subsystem != pe.IMAGE_SUBSYSTEM_EFI_APPLICATION || !bytes.Contains(data, target) {
		return fmt.Errorf("%s must chainload bootmgfw-real.efi", path)
	}
	return nil
}

func withWindowsMount(path string, readOnly bool, fn func(string) error) (err error) {
	args := []string{"attach", path, "-nobrowse"}
	if readOnly {
		args = append(args, "-readonly")
	}
	out, err := exec.Command("hdiutil", args...).CombinedOutput()
	if err != nil {
		return fmt.Errorf("attach %s: %w: %s", path, err, out)
	}
	device, mount, err := parseHdiutilAttachOutput(string(out))
	if err != nil {
		return err
	}
	defer func() {
		if out, e := exec.Command("hdiutil", "detach", device).CombinedOutput(); e != nil {
			err = errors.Join(err, fmt.Errorf("detach %s: %w: %s", device, e, out))
		}
	}()
	return fn(mount)
}

func runWindowsMediaTool(dir, name string, args ...string) error {
	cmd := exec.Command(name, args...)
	cmd.Dir = dir
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("%s %s: %w", name, args[0], err)
	}
	return nil
}

func prepareWindowsPE(work, source, mount string) error {
	if strings.EqualFold(filepath.Ext(source), ".iso") {
		return withWindowsMount(source, true, func(iso string) error {
			if err := copyWindowsBootFiles(iso, mount); err != nil {
				return err
			}
			for _, file := range []string{"install.wim", "install.esd"} {
				path := filepath.Join(iso, "sources", file)
				if _, err := os.Stat(path); err == nil {
					return splitWindowsPro(work, path, mount)
				}
			}
			return fmt.Errorf("missing sources/install.wim or install.esd")
		})
	}
	if err := runWindowsMediaTool(work, "wimlib-imagex", "apply", source, "1", mount, "--no-acls"); err != nil {
		return err
	}
	boot := filepath.Join(mount, "sources", "boot.wim")
	if err := runWindowsMediaTool(work, "wimlib-imagex", "export", source, "2", boot, "--compress=LZX"); err != nil {
		return err
	}
	if err := runWindowsMediaTool(work, "wimlib-imagex", "export", source, "3", boot, "--compress=LZX", "--boot"); err != nil {
		return err
	}
	return splitWindowsPro(work, source, mount)
}

func splitWindowsPro(work, source, mount string) error {
	wim := filepath.Join(work, "install.wim")
	defer os.Remove(wim)
	if err := runWindowsMediaTool(work, "wimlib-imagex", "export", source, "Windows 11 Pro", wim, "--compress=LZX"); err != nil {
		return err
	}
	return runWindowsMediaTool(work, "wimlib-imagex", "split", wim, filepath.Join(mount, "sources", "install.swm"), "3000")
}

func writeWindowsDesktopSetup(work, mount string, cfg winsetup.ProvisionConfig) error {
	for name, data := range map[string]string{
		"winpeshl.ini":     "[LaunchApps]\n%SYSTEMROOT%\\System32\\cmd.exe, /c %SYSTEMROOT%\\System32\\cove-install.cmd\n",
		"cove-install.cmd": windowsDesktopInstall,
	} {
		if err := os.WriteFile(filepath.Join(work, name), []byte(strings.ReplaceAll(data, "\n", "\r\n")), 0600); err != nil {
			return err
		}
	}
	for name, data := range map[string]string{
		"partition.txt": windowsDesktopPartitions,
		"unattend.xml":  winsetup.GenerateAutounattendXML(cfg),
		"cove.cmd":      "@start \"\" /min C:\\Cove\\screen.exe C:\\Cove\n",
	} {
		if err := os.WriteFile(filepath.Join(mount, name), []byte(strings.ReplaceAll(data, "\n", "\r\n")), 0600); err != nil {
			return err
		}
	}
	return runWindowsMediaTool(work, "wimlib-imagex", "update", filepath.Join(mount, "sources", "boot.wim"), "2", "--command=add winpeshl.ini /Windows/System32/winpeshl.ini\nadd cove-install.cmd /Windows/System32/cove-install.cmd")
}

func checkWindowsDesktopInstall(image, dir string) error {
	return withWindowsMount(image, true, func(mount string) error {
		log := filepath.Join(dir, "windows-install.log")
		data, err := os.ReadFile(filepath.Join(mount, "INSTALL.LOG"))
		if err != nil {
			return fmt.Errorf("WinPE installer did not write a log: %w", err)
		}
		if err := atomicWriteFileCleanup(log, data, 0600); err != nil {
			return err
		}
		if _, err := os.Stat(filepath.Join(mount, "APPLIED.TAG")); err != nil {
			return fmt.Errorf("Windows image installation incomplete, see %s", log)
		}
		return nil
	})
}

const windowsDesktopPartitions = `select disk 0
convert gpt
create partition efi size=260
format quick fs=fat32 label="COVESYSTEM"
assign letter=S
create partition msr size=16
create partition primary
format quick fs=ntfs label="COVEWINDOWS"
assign letter=W
exit
`

const windowsDesktopInstall = `@echo off
wpeinit
set media=
for %%D in (C D E F G H I J K L M N O P Q R S T U V W Y Z) do if exist %%D:\INSTALL.TAG set media=%%D:
if not defined media exit /b 1
call :install >%media%\INSTALL.LOG 2>&1
if not errorlevel 1 echo installed>%media%\APPLIED.TAG
wpeutil shutdown
exit /b
:install
diskpart /s %media%\partition.txt || exit /b 1
if not exist W:\ exit /b 1
if not exist S:\ exit /b 1
dism /Apply-Image /ImageFile:%media%\sources\install.swm /SWMFile:%media%\sources\install*.swm /Index:1 /ApplyDir:W:\ /CheckIntegrity /Compact || exit /b 1
dism /Image:W:\ /Add-Driver /Driver:%media%\NetKVM\w11\ARM64\netkvm.inf || exit /b 1
W:\Windows\System32\bcdboot W:\Windows /s S: /f UEFI || exit /b 1
ren S:\EFI\Microsoft\Boot\bootmgfw.efi bootmgfw-real.efi || exit /b 1
copy /y %media%\EFI\BOOT\BOOTAA64.EFI S:\EFI\Microsoft\Boot\bootmgfw.efi || exit /b 1
copy /y %media%\EFI\BOOT\BOOTAA64.EFI S:\EFI\BOOT\BOOTAA64.EFI || exit /b 1
mkdir W:\Cove || exit /b 1
copy /y %media%\screen.exe W:\Cove\screen.exe || exit /b 1
copy /y %media%\ENDPOINT.JSON W:\Cove\ENDPOINT.JSON || exit /b 1
if exist %media%\cove-audio.exe copy /y %media%\cove-audio.exe W:\Cove\cove-audio.exe
if exist %media%\vz-agent.exe (
    if not exist W:\ProgramData\cove mkdir W:\ProgramData\cove
    copy /y %media%\vz-agent.exe W:\ProgramData\cove\vz-agent.exe
)
if not exist W:\Windows\Panther mkdir W:\Windows\Panther
copy /y %media%\unattend.xml W:\Windows\Panther\unattend.xml || exit /b 1
copy /y %media%\cove.cmd "W:\ProgramData\Microsoft\Windows\Start Menu\Programs\Startup\cove.cmd" || exit /b 1
exit /b 0
`

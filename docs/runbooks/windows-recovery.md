---
title: Windows Operational Recovery Runbook
description: Incident diagnosis, EFI and display recovery, credential rotation, and safe cleanup procedures for Windows 11 ARM64 VMs on cove.
icon: wrench
---
# Windows Operational Recovery Runbook

Use this runbook to diagnose and recover Windows 11 ARM64 VMs on Apple Silicon
without corrupting source disk images or weakening host security.

## macOS firewall

After a rebuild or signature change, macOS may prompt again for incoming
connections. A loopback status check can succeed while the guest cannot
reach the receiver. Check the exact executable from the logged-in desktop.

```sh
/usr/libexec/ApplicationFirewall/socketfilterfw --getappblocked "$(command -v cove)"
```

A “permitted” result alone does not establish that incoming connections
reach the app. If the local status endpoint works but no frames arrive,
check the listener backlog and macOS firewall log for the receiver PID.

```sh
netstat -Lan | grep 49191
/usr/bin/log show --last 2m --style compact --predicate 'process == "socketfilterfw" AND eventMessage CONTAINS[c] "cove"'
```

Substitute the configured display port. A growing backlog on the
guest-facing listener and repeated “Enqueuing new inbound flow” entries
occurred with a newly signed build.

Verify the binary and its path before accepting a prompt. If local policy
permits, allow that executable in System Settings → Network → Firewall →
Options. Leave the firewall enabled. Retry the viewer and check that the
frame count increases.

## Safety invariants

1. **Never boot or mutate a golden/source disk directly.** Always verify the
   source image is offline (`lsof -t -- <disk>` exits 1 with empty output),
   check free disk space (`df -h /`), and work on a fresh APFS clone (`cp -c`)
   or `-windows-disposable` overlay.
2. **Never weaken host security.** Do not disable SIP, AMFI, or Gatekeeper to
   work around an entitlement or signing failure.
3. **Never distribute third-party or licensed media.** Keep Windows 11 ESD/ISO
   files, VB-CABLE installers, and per-VM tokens/credentials private.
4. **Scope cleanup strictly to your own resources.** Only terminate PIDs,
   detach disk images, and remove disposable directories created by your
   session.

## 1. Host capability, signing, and backend fallback

Run host diagnostics first:

```bash
cove doctor windows-vz -json
cove doctor qemu -json
```

Verify the host `cove` binary carries the public virtualization entitlement:

```bash
codesign -dv --entitlements - ./cove 2>&1 | grep com.apple.security.virtualization
```

If missing on a local build, re-sign without modifying SIP:

```bash
codesign -s - -f --entitlements cmd/cove/vz.entitlements ./cove
```

If `pmu-emulation-selector` fails or Apple VZ cannot start on the current macOS
release or SIP policy, fall back to the Beta QEMU/HVF backend:

```bash
cove up -windows -windows-backend qemu -vm <name>
```

## 2. Boot failure, stale EFI NVRAM, and interrupted installs

An in-guest restart can stop the VZ runner with `VZErrorDomain` code 1.
Check the guest update history and logs before retrying. This generic
error cannot distinguish a planned restart from an unexpected failure.

- On standard Apple `VZEFIBootLoader` launches (without `-windows-efi-rom`),
  `cove` automatically resets `efi.nvram` before each launch so Windows-written
  `Boot000x`/`BootOrder` entries pointing directly to
  `\EFI\Microsoft\Boot\bootmgfw.efi` cannot bypass `\EFI\BOOT\BOOTAA64.EFI` on
  relaunch. Machine identity (`windows-machine.id`), NIC identity
  (`mac.address`), and Windows BCD/OS state on `windows-disk.img` are
  preserved.
- Windows Update may replace `\EFI\Microsoft\Boot\bootmgfw.efi`. If
  the runner exited during an expected update restart, confirm the disk
  is offline, then relaunch the same VM with its original run options.
  Check that Windows finishes servicing, the expected build is installed,
  both agents reconnect with their existing pins and the viewer receives
  fresh frames. [KB5127648 needed two manual relaunches](../release/windows-qualification.md#windows-update-and-restart-recovery-2026-12-31).
  Investigate repeated stops instead of blindly restarting.

For a custom EFI store or interrupted setup, use these recovery steps.

1. If the VM is running, let Windows complete any active servicing before
   requesting shutdown. For example, for a VM named `win11`, run
   ```bash
   cove ctl -vm win11 request-stop --wait 120s
   ```
   Check the result and confirm the disk is offline. A force stop risks
   data loss and should be reserved for an unresponsive guest.
2. If running a custom `-windows-efi-rom` configuration (which preserves
   `efi.nvram` across same-disk boots) or an older `cove` build, archive the
   stale EFI variable store so `cove` creates a fresh one on next boot:
   ```bash
   mv "$HOME/.vz/vms/<name>/efi.nvram" "$HOME/.vz/vms/<name>/previous-efi-$(date -u +%Y%m%dT%H%M%SZ).nvram"
   ```
3. Confirm the guest EFI system partition contains the installed GOP shim
   (`INSTALLED.EFI`) at both `\EFI\BOOT\BOOTAA64.EFI` and
   `\EFI\Microsoft\Boot\bootmgfw.efi` (with the genuine Microsoft boot manager
   preserved at `\EFI\Microsoft\Boot\bootmgfw-real.efi`) on a fresh install.
   After an update, record which files changed before considering repairs.
   The shim layout alone does not guarantee an in-guest restart.
4. For interrupted unattended installations, inspect `windows-install.log` in
   the VM directory, verify free disk space (`df -h`), and resume or re-run
   against a fresh disposable disk directory.

## 3. Display recovery (black screen or striped native VirtIO output)

Symptoms: native VirtIO GPU (`viogpudo`) renders striped output at 1920x1080 or
black screen after resize/boot.

Recovery steps:

1. Keep the software capture viewer (`cove vz-display` + `cove-screen`)
   available as the fallback path:
   ```bash
   cove vz-display -vm <name>
   ```
2. If both Microsoft Basic Display and VirtIO GPU are active in Windows and
   output is corrupted on the VirtIO scanout, switch back to the basic display
   from the guest session:
   ```powershell
   DisplaySwitch.exe /external
   ```
   Verify monitor assignments in Windows Display Settings before switching.
3. For a clean rollback of an experimental display driver test, discard the
   disposable APFS clone or `-windows-disposable` overlay rather than editing
   the source disk.

## 4. Guest tools and read-only USB recovery media

When guest drivers, `cove-screen`, `cove-audio`, or SPICE tools need repair on
a running Windows VZ VM:

1. Build a read-only GPT/FAT32 recovery image from pinned local driver ISOs
   (`virtio-win-0.1.285.iso`, `utm-guest-tools-0.1.276.iso`):
   ```bash
   go run ./cmd/cove-windows-tools \
     -virtio-iso "$HOME/.vz/windows-drivers/virtio-win-0.1.285.iso" \
     -utm-iso "$HOME/Downloads/utm-guest-tools-0.1.276.iso" \
     -screen "$vm/cove-screen.exe" -audio "$vm/cove-audio.exe" -o recovery.cdr
   ```
2. Attach read-only via the control socket and check the assigned index:
   ```bash
   cove ctl -socket "$vm/control.sock" usb attach-storage "$PWD/recovery.cdr:ro"
   cove ctl -socket "$vm/control.sock" usb list
   ```
3. In elevated Windows PowerShell on the mounted `COVELAB` drive, run
   `.\install.ps1` (add `-Clipboard` only when opt-in SPICE clipboard is
   desired).
4. Close guest handles and detach the recovery image:
   ```bash
   cove ctl -socket "$vm/control.sock" usb detach 0
   ```

## 5. Credential rotation, clone isolation, and support bundles

After cloning or forking a Windows VM (`cove clone` / `cove fork`), **do not**
boot parent and child simultaneously with shared credentials or listening ports:

1. Generate a fresh >= 32-hex-character private token and update the child VM's
   endpoint configuration before simultaneous boot.
2. Assign a distinct viewer/agent port per running VM.
3. Verify stale credentials are rejected and no secret appears in command-line
   arguments, URLs, or logs.
4. Collect a redacted support bundle before filing a bug report (omits guest
   screenshots by default):
   ```bash
   cove support bundle -vm <name>
   ```
   Pass `-include-screenshot` only when explicitly needed and safe to share.

## 6. Session-scoped cleanup

When an automated QA session (`tools/windows-qa`) or manual test is interrupted:

1. Inspect the session manifest (`<artifacts-dir>/<session-id>/session.json`)
   to list only the PIDs, mounts, and disposable paths owned by that session.
2. Stop only those PIDs, detach only those `hdiutil` mounts, and remove only
   those disposable clone directories.
3. Re-verify source disk integrity (`stat` inode, size, and mtime) and free
   disk space (`df -h /`).

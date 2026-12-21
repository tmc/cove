---
title: Troubleshooting
description: Diagnose and fix VMs that will not install, boot, provision, or reach the network.
icon: compass
---
# Troubleshooting

## Installation Issues

### DFU State Error (Code 4014 / 3004)

```text
Domain: com.apple.MobileDevice.MobileRestore
Code: 4014 or 3004
Description: Unexpected device state 'DFU' expected 'RestoreOS'
```

**Primary cause:** missing audio device stream configuration. This is handled automatically in current versions but may occur with modified VM configurations.

**Solutions:**
1. Clean VM directory before installation: `rm -rf ~/.vz/vms/default`
2. If it persists, reboot the host machine to reset MobileDevice XPC services

### Sandbox Preferences Error

```text
accessing these preferences requires user-preference-read or file-read-data sandbox access
```

**Solution:** sign the binary with virtualization entitlements:

```bash
codesign -s - -f --entitlements cmd/cove/vz.entitlements ./cove
```

This should happen automatically on first launch. If it doesn't, run the codesign command manually.

## Provisioning Issues

### User Not Created on Boot

**Cause:** LaunchDaemon plist not owned by root:wheel.

**Solution:** Run provisioning again and approve the native macOS admin dialog:

```bash
cove provision -user testuser -skip-setup-assistant
```

Verify with:

```bash
cove doctor
```

### Setup Assistant Still Appears

**Cause:** `.AppleSetupDone` not created or wrong ownership.

**Solution:** Use `-skip-setup-assistant` flag and approve the native macOS admin dialog:

```bash
cove provision -user testuser -skip-setup-assistant
```

### "Resource temporarily unavailable"

**Cause:** VM disk is currently attached (VM running or hdiutil left it attached).

**Solution:**

```bash
cove disk-detach            # force-detach the disk image
```

### Check Provisioning Log Inside VM

If provisioning appears to run but the user isn't created:

```bash
cove ctl agent-exec cat /var/log/vz-provision.log
```

## Runtime Issues

### DHCP Lease Pool Exhaustion

**Symptom:** high-throughput fork/run cycles stop getting NAT addresses, or
`cove serve` warns that macOS Internet Sharing DHCP leases are still one day.

**Cause:** macOS `bootpd` defaults to 86,400-second DHCP leases. Ephemeral VMs
can consume the small NAT pool faster than leases expire.

**Fix:** reduce the host-wide lease time to 10 minutes:

```bash
sudo defaults write /Library/Preferences/SystemConfiguration/com.apple.InternetSharing.default.plist bootpd -dict DHCPLeaseTimeSecs -int 600
```

If stale one-day leases already filled the pool:

```bash
sudo rm /var/db/dhcpd_leases
```

### VM Won't Resume

**Cause:** suspend state doesn't match current configuration (e.g., changed CPU count).

**Solution:** cold boot:

```bash
cove run -no-resume
```

Or delete the suspend state:

```bash
rm ~/.vz/vms/default/suspend.vmstate
```

### VirtioFS Shared Folder Mount Fails After Resume

**Symptom:** `mount_virtiofs: Operation not permitted` inside the guest when a shared folder was added while the VM was suspended.

**Cause:** VirtioFS devices must exist at VM boot time; they can't be hot-added after suspend/resume.

**Fix:** Either add the folder before boot via `cove shared-folder add <path>`, or cold-boot with `cove run -no-resume`:

```bash
cove ctl request-stop
cove run -no-resume
```

`request-stop` sends an ACPI power button event; it does not guarantee that
the guest will power off. If the VM stays running, use `cove ctl stop` before
the cold boot.

### VM Refuses to Boot After Pull

**Symptom:** `cove run <name>` errors with "incomplete disk" or similar; the VM directory contains `disk.img.partial`.

**Cause:** `cove pull` was killed or crashed mid-download. A partial disk cannot be booted.

**Fix:** delete the partial file and rerun `cove pull`:

```bash
rm ~/.vz/vms/<name>/disk.img.partial
cove pull <ref> --as <name>
```

### Guest Agent Not Responding

Check agent status:

```bash
cove ctl agent-status
```

If the agent is missing, inject it:

```bash
cove provision-agent
```

Or upgrade an existing agent:

```bash
cove agent-upgrade
```

### Guest Agent Can't Access Shared-Folder Contents

**Symptom:** vz-agent cannot enumerate a VirtioFS mount, reports `Operation not permitted`, or times out after dispatch. Both the root daemon and the user agent can be affected, including after saved-state resume.

**Possible causes:** guest privacy permissions or a locked user session can block access. A listing timeout leaves the command outcome unknown; it does not establish a permission failure or a broken VirtioFS device. A denied Full Disk Access preflight also does not establish which permission caused a network-volume access failure.

**Next step:** unlock the guest and run `cove doctor` while the VM is running. It probes the first non-system `/Volumes` mount through the user agent. For the shared-folder root, use `cove doctor --tcc-path "/Volumes/My Shared Files"`. Inspect guest System Settings → Privacy & Security permissions for the agent, including Files and Folders / Network Volumes and Full Disk Access. Running through the user agent does not bypass these permissions.

Stock SIP-enabled macOS does not provide a silent local preauthorization path for Full Disk Access without MDM PPPC enrollment. `tccutil` can reset grants, not create them.

Grant access explicitly in guest System Settings, or through a managed PPPC policy. `cove doctor tcc-fda -check` verifies Full Disk Access by having `vz-agent` open the system TCC database in its own process; a readable path is not FDA evidence. `cove doctor tcc-fda -tcc-path /Volumes/<tag>` drives the Full Disk Access pane from observed screen state: it clicks only controls it identifies, waits for each input's effect before sending more, and hands authentication prompts and unidentified or unobservable states to the user. It never types passwords and is not a silent privacy grant. `cove doctor tcc-fda -export-profile vz-agent.mobileconfig` writes a PPPC profile for the installed agent; it grants nothing unless installed by user-approved MDM, and an ad-hoc signed agent's hash-bound requirement changes with every build. Preserve a timed-out mount until the failed access has been diagnosed; do not infer that a remount will repair it.

## Network Issues

### No Network in Guest

**Cause:** DHCP timeout or network mode misconfiguration.

**Solutions:**
- Check network mode: `cove ctl network-info`
- Try explicit NAT: `cove run -network nat`
- For bridged: ensure the host interface is correct: `cove run -network bridged:en0`

### Proxy Not Applied

**Preflight checks that block `-proxy`:**
- `-sandbox-level strict` rejects proxy
- `-network none` rejects proxy
- macOS `-runtime-profile minimal` rejects proxy

## Display Issues

### Black Screen

**Cause:** VM hasn't finished booting, or Virtio GPU drivers not loaded (Linux).

**Solution:** wait for boot to complete. For Linux VMs, use serial console to check boot progress:

```bash
cove run -linux -serial stdout
```

### Cold-Boot Window ANR

**Symptom:** VM window beachballs or becomes unresponsive during cold boot; macOS shows "cove is not responding".

**Cause:** known issue with the NSApplication event loop pump during early boot, before `VZVirtualMachineView` starts rendering (tracked in the `gui_control.go` `runAppEventLoopUntil` refactor).

**Workaround:** change startup order so the VM starts before the window opens:

```bash
cove run -launch-order start-first
```

### Window Position Lost

Window frame is saved per-VM. If the saved position is off-screen (e.g., external display disconnected):

Delete the saved frame and restart. The frame autosave is handled by NSWindow and stored in macOS user defaults.

### Windows Backend and Display Issues

- **QEMU/HVF (`-windows-backend qemu`, Beta, recommended)**: run `cove doctor qemu` to verify QEMU, EFI firmware, and VirtIO drivers. Start with `-vnc :5901` if `cove gui -vm <name> status` reports `qemu-cocoa-or-headless`, then open the Cove viewer with `cove gui -vm <name> open`.
- **Apple VZ (`-windows-backend vz`, experimental)**: run `cove doctor windows-vz` to check host entitlements, PMU selector support, and the Windows GOP shim. Use `cove vz-display -vm <name>` for guest capture or `cove gui open` with the signed VirtIO display driver. If a newly signed receiver stalls, check the [macOS firewall](../runbooks/windows-recovery.md#macos-firewall).
- See the [Windows guide](./windows.md) for full backend setup and troubleshooting.

## Debugging

### First Support Bundle

Before collecting low-level logs, create a redacted support bundle:

```bash
cove support bundle
cove support bundle -vm default
```

The bundle includes host readiness, version/signing details, helper and daemon
status, recent run and recording metadata, trace capabilities, command
inventory, and optional VM control diagnostics.
Screenshots are omitted by default because they cannot be redacted; use
`-include-screenshot` only when support explicitly needs the visible VM screen.

### Verbose Output

```bash
cove run -verbose
VZ_DEBUG_INSTALL=1 cove install -ipsw restore.ipsw
VZ_DEBUG_INJECT=1 cove provision -user testuser -v
```

### Apple Unified Logs

Stream virtualization-related logs:

```bash
cove run -apple-log
cove run -apple-log -apple-log-predicate "subsystem == 'com.apple.Virtualization'"
```

### OCR Debug

Save screenshots with OCR bounding boxes:

```bash
cove run -debug-ocr
```

### pprof Diagnostics

```bash
cove run -pprof 6060
# Then: go tool pprof http://localhost:6060/debug/pprof/heap
```

### Control Socket Debug

Use `cove ctl` first; it handles the VM control token for you:

```bash
cove ctl -vm default status
cove ctl -vm default capabilities
```

The raw Unix-socket protocol is documented in
[`docs/reference/control-api.md`](../reference/control-api.md) for integration
debugging.

## Next steps

- [Tutorial: provision and snapshot your first VM](../getting-started/first-vm.md)
  -- a known-good path to compare against.
- [How cove works](../architecture/overview.md) -- what the moving parts are.

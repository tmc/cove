---
title: Security Research Sandbox
description: Use cove to run untrusted code in isolated, disposable macOS VMs.
icon: lightbulb
---
# Security Research Sandbox

Use cove to run untrusted code in isolated, disposable macOS VMs. Snapshots provide instant rollback, disposable mode auto-deletes the VM on shutdown, and network controls limit what the guest can reach.

## 1. Create a Base VM for Analysis

Install a base macOS VM with the tools you need for analysis:

```bash
cove -vm sandbox install -cpu 2 -memory 4 -disk-size 32
cove -vm sandbox provision -user analyst -skip-setup-assistant
```

Boot, install analysis tools, then shut down:

```bash
cove -vm sandbox run -headless &
cove ctl -vm sandbox agent-ping -wait 120s
cove ctl -vm sandbox agent-exec --daemon bash -c \
  "su -l analyst -c 'brew install radare2 yara strings'"
cove ctl -vm sandbox agent-shutdown
```

Save a clean snapshot:

```bash
cove -vm sandbox disk-snapshot save clean
```

## 2. Disposable VMs

The `-disposable` flag creates a linked clone (APFS copy-on-write) of the VM that is deleted on shutdown. Any changes the malware makes are discarded automatically:

```bash
cove -vm sandbox run -disposable -gui
```

This boots a temporary copy of the `sandbox` VM. When you close the window or shut down the guest, the clone is removed. The base VM is untouched.

To clean up any orphaned disposable clones:

```bash
cove gc
cove gc -dry-run              # preview what would be deleted
cove gc -older-than 24h       # only delete clones older than 24 hours
```

### Hardened runs

For untrusted code that must not reach the network or the host, add `-hardened`. It runs a disposable clone like `-disposable`, and also:

- attaches no network device, and rejects `-network` other than `none`;
- mounts no host shares: it rejects `-vol` and `-share-dir`, attaches no shared-folders device, and strips saved volumes and `shared_folders.json` from the clone;
- attaches no USB controller and no host microphone; the Linux Rosetta share is off;
- turns the serial console off unless you pass `-serial stdout`, and rejects `-serial <path>`;
- removes `autologin.json` from the clone and never loads saved login credentials; it warns if the base VM holds one;
- cold boots: it ignores the base VM's suspend state and leaves it untouched;
- rejects `-disk`, `-http`, `-vnc`, `-gdb`, `-port-forward`, `-proxy`, `-usb`, `-block`, `-clipboard`, `-rosetta`, `-pprof` (and `VZMAC_PPROF`), `-provision-user` and `-fork-from`;
- runs at `-sandbox-level minimal`, and rejects any other explicit level: `strict` and `-host-containment` remove vsock, and `off` contradicts `-hardened`;
- refuses to start while the base VM is running, and keeps the base VM from starting until the clone is made;
- caps the clone's directory with an APFS quota of its disk size plus 1 GB, so the guest cannot use more host disk than its virtual disk. If the host has no APFS directory quotas, it warns and runs without one.

The vsock device stays, so `cove exec` and `cove ctl` still reach the guest agent in the clone. The clone gets its own `control.token`.

"No clipboard" covers the escape-sequence path too. Guest output from `cove exec`, `cove shell`, `cove vzscript run` and `-serial stdout` passes through a filter that removes OSC 52 clipboard writes and every other OSC, DCS, APC, PM and SOS string, plus terminal queries and mode changes; colour and cursor movement pass. `-raw` turns the filter off for one command; `cove exec` and `cove shell` then print a warning. `cove ctl` (except `ctl -raw` JSON) and error messages always strip control characters from guest text.

While the clone runs, its control socket refuses every command that would add a host resource: `disk` swap and resize, `pit`, `usb` attach, `port-forward` start (including reverse forwards), `iterm2-proxy-start`, shared-folder applies, `snapshot` save, restore and delete, `agent-upgrade-stage`, `agent-mount-volumes`, and any command or action it does not know. Status, screenshots, input, stop and the guest agent (`cove exec`, `cove cp`) keep working. A copy out of the guest is limited to `COVE_AGENT_COPY_LIMIT` bytes, 64 GiB by default, and must match the size the guest declared. A directory copy creates only regular files and directories beneath the destination, with modes limited to 0755; it skips symlinks, hard links, devices and FIFOs and reports how many it skipped. Every `-sandbox-level` applies the same runtime rules.

The clone is marked with `hardened.marker`. If a clone outlives its run, cove refuses to boot it, or a clone of it, without `-hardened`, and refuses to mount its disk on the host: `inject`, `provision`, `verify`, `inject-agent` and the offline `ctl reset-password` fail on it. Delete such a clone.

To start every run from the same state, save a disk snapshot once with the base VM stopped, then name it on each run:

```bash
cove ctl -vm sandbox stop
cove -vm sandbox disk-snapshot save clean
cove -vm sandbox run -hardened -from-disk-snapshot clean -headless
```

The run prints the clone's name (`Rollback clone: ...`); target it with `cove exec <clone> -- <cmd>`. The clone gets a fresh machine identifier, and its disk is an APFS copy-on-write clone, so the base disk is never written.

## 3. Snapshot Before Executing Samples

For analysis that requires inspecting guest state after execution, use disk snapshots instead of disposable mode:

```bash
# Restore to clean state
cove -vm sandbox disk-snapshot restore clean

# Boot the VM
cove -vm sandbox run -gui -no-resume &

# Wait for agent
cove ctl -vm sandbox agent-ping -wait 60s

# Copy the sample into the guest
cove ctl -vm sandbox agent-cp ./suspicious-binary /tmp/sample

# Run it
cove ctl -vm sandbox agent-exec /tmp/sample &

# ... observe behavior, take screenshots ...
cove ctl -vm sandbox screenshot -o post-execution.png
```

When done, shut down and restore:

```bash
cove ctl -vm sandbox agent-shutdown
cove -vm sandbox disk-snapshot restore clean
```

## 4. Disable SIP for Deeper Access

Some analysis requires disabling System Integrity Protection to attach debuggers, load unsigned kexts, or inspect protected directories:

```bash
# Generate SIP disable automation
cove -vm sandbox sip disable-auto -user analyst

# Boot into recovery with the automation script
cove -vm sandbox run -recovery -no-resume -gui -unattended \
  -usb ~/.vz/vms/sandbox/recovery-disk.img \
  -boot-commands ~/.vz/vms/sandbox/sip-disable.vzscript
```

After recovery reboots the VM, verify:

```bash
cove -vm sandbox run -gui &
cove ctl -vm sandbox agent-ping -wait 60s
cove sip status
```

Save a new snapshot with SIP disabled:

```bash
cove ctl -vm sandbox agent-shutdown
cove -vm sandbox disk-snapshot save clean-sip-off
```

## 5. Network Isolation

Control what network access the guest has:

```bash
# No network at all -- fully air-gapped
cove -vm sandbox run -network none -gui

# NAT with default settings (guest can reach the internet)
cove -vm sandbox run -network nat -gui

# Packet capture for traffic analysis (filehandle network mode)
cove -vm sandbox run -network filehandle -pcap /tmp/capture.pcap -gui
```

For NAT mode, the guest gets a private IP on a virtual network. It can reach the internet but the host controls the gateway. Combine with host-side firewall rules for fine-grained control.

## 6. Automated Analysis Script

A script that runs a sample in a disposable VM, captures a screenshot and network traffic, and tears everything down:

```bash
#!/bin/bash
set -euo pipefail

VM=sandbox
SAMPLE="$1"
OUTPUT_DIR="$2"
mkdir -p "$OUTPUT_DIR"

# Restore clean state
cove -vm "$VM" disk-snapshot restore clean

# Boot headless with packet capture
cove -vm "$VM" run -headless -no-resume -network filehandle \
  -pcap "$OUTPUT_DIR/traffic.pcap" &
VM_PID=$!

# Wait for agent
cove ctl -vm "$VM" agent-ping -wait 120s

# Copy sample in
cove ctl -vm "$VM" agent-cp "$SAMPLE" /tmp/sample

# Execute with timeout
timeout 60 cove ctl -vm "$VM" agent-exec /tmp/sample > "$OUTPUT_DIR/stdout.log" 2>&1 || true

# Collect evidence
cove ctl -vm "$VM" screenshot -o "$OUTPUT_DIR/screen.png"
cove ctl -vm "$VM" agent-exec ps aux > "$OUTPUT_DIR/processes.log" 2>&1 || true
cove ctl -vm "$VM" agent-exec --daemon \
  bash -c "ls -laR /tmp /var/tmp" > "$OUTPUT_DIR/filesystem.log" 2>&1 || true

# Shut down
cove ctl -vm "$VM" agent-shutdown
wait "$VM_PID" 2>/dev/null || true

echo "Analysis complete. Results in $OUTPUT_DIR/"
```

## Tips

- **Disposable mode** is best for quick checks where you do not need to inspect the guest afterward. Use disk snapshots when you need to examine the post-execution state.
- **`-no-resume`** ensures each analysis session cold-boots from a known state rather than resuming a prior session.
- **Agent exec with `--daemon`** runs commands as root, useful for reading protected files or installing kernel extensions (with SIP disabled).
- **PCAP capture** requires `-network filehandle` mode. The pcap file is written on the host and is available immediately after shutdown.
- **Templates** can distribute a pre-configured sandbox to a team: `cove template save sandbox-base`, then `cove template create sandbox-base my-sandbox` on each analyst's machine.

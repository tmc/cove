---
title: Windows
description: Run Windows 11 ARM64 guests on the QEMU/HVF backend (Beta, recommended) or the experimental Apple VZ backend, with install media, display modes, input, clipboard, and automation.
icon: compass
---
# Windows

Windows 11 ARM64 runs on cove through two backends with very different maturity
and host requirements:

| Backend | Status | Host requirements | Display & viewer | Guest agent & automation |
|---|---|---|---|---|
| **QEMU/HVF (`-windows-backend qemu`, default)** | **QEMU/HVF: Beta, recommended** | Apple Silicon Mac with `qemu` installed; works with standard public entitlements and SIP enabled | Localhost VNC (`-vnc :5901`) + Cove window (`cove gui open`) or QEMU Cocoa | Full `vz-agent` (daemon + user session) over localhost TCP forwards: `exec`, `shell` (ConPTY), `cp`, screenshots, OCR, SPICE clipboard, SMB share, support bundles |
| **Apple VZ (`-windows-backend vz`)** | **Apple VZ: experimental** | Apple Silicon, public virtualization entitlement, PMU selector and guest GOP shim (check with `cove doctor windows-vz`) | In-guest `cove-screen` capture agent + host AppKit viewer (`cove vz-display`) over VZ NAT (`192.168.64.1:49191`) | Capture, input, opt-in clipboard, and isolated file transfer (`<out>/files`) via `cove-screen` (no remote `exec:`) |

`-windows-backend` defaults to `qemu`. `cove up -windows` supports both `qemu`
and `vz`.

Suspend and resume, snapshots, and the image store do not cover Windows VMs.
On APFS, Cove can clone or fork a stopped Windows VZ VM using copy-on-write.
The QEMU disk layout is unsupported for these operations. Neither backend
supplies a TPM. The unattended installer bypasses the Windows TPM 2.0
requirement.

The full VZ configuration includes a VirtIO sound output stream and, when
`-clipboard` is enabled, a SPICE console port. Audio needs a compatible
Windows ARM64 sound driver. SPICE needs a VirtIO serial driver and a
running SPICE guest agent. Check Device Manager for missing drivers if
these devices appear with Code 28. The [driver probe](../research/windows-vz-entitlements.md#virtio-serial)
verified two-way SPICE text exchange with the viewer stopped.

**Clipboard privacy.** SPICE clipboard sharing is off by default. Start
the VM with `-clipboard` to let the guest SPICE agent exchange text
with macOS independently of `cove vz-display`. The viewer's clipboard
actions use `cove-screen` over NAT. Leave `-clipboard-guest-to-host`
off to prevent that path from updating the host clipboard.

## Prerequisites

### QEMU/HVF (Beta, recommended)

An Apple Silicon Mac, since the backend runs QEMU with the `hvf` accelerator,
and QEMU on `PATH`:

```bash
brew install qemu
```

Check the QEMU backend prerequisites:

```bash
cove doctor qemu
cove doctor qemu -json
```

The check covers the host, `qemu-system-aarch64` and its version, `qemu-img`,
the AArch64 EFI pflash code image and vars template, the display-device and
screenshot/text backend overrides, the SPICE vdagent chardev used for clipboard
transport, the console session the Cove display window needs, an advisory check
for an `esd2iso` converter, and the cached VirtIO driver ISO.

`cove doctor host` runs these same QEMU checks itself when this host already has
a Windows VM, or when the invocation asks for Windows; `cove doctor qemu` is the
focused form.

### Apple VZ (experimental)

Before experimenting with `-windows-backend vz`, run:

```bash
cove doctor windows-vz
cove doctor windows-vz -json
```

On macOS 27.2.1 (26B131), Windows 11 ARM64 booted with the public
`com.apple.security.virtualization` entitlement on a host with custom SIP
settings. Stock SIP on a clean Mac with a Developer ID signed, notarized
release remains unverified and requires dedicated stock-SIP hardware without a
development toolchain. Cove enables PMU emulation through a private selector
and validates set/readback in `cove doctor windows-vz`. Keep VirtIO graphics
and serial selected (default). PL011, 16550 serial, and the linear framebuffer
require `com.apple.private.virtualization`; Cove rejects them when that
entitlement is absent. Its absence is informational in `doctor`. Neither Apple
VZ nor Cove's current QEMU/HVF configuration exposes a virtual TPM 2.0 device
or UEFI Secure Boot; Windows 11 requires installer bypass and is not
Microsoft-supported under this configuration. See the
[entitlement test results](../research/windows-vz-entitlements.md).

For a prepared Windows VZ disk, put the reproducible ARM64 GOP shim
(`INSTALLED.EFI`, built deterministically via `tools/windows-gop/build.sh`) at
`\EFI\BOOT\BOOTAA64.EFI` and `\EFI\Microsoft\Boot\bootmgfw.efi` (with
Microsoft's loader preserved as `bootmgfw-real.efi`) in the guest EFI system
partition. Start with a fresh `efi.nvram`. Cove binds `efi.nvram` to the
current disk identity (`efi.nvram.disk`) and automatically archives a stale or
empty store under `previous-efi-*` when a disk is newly installed or replaced,
while preserving `efi.nvram` across ordinary boots.

If a Windows Update overwrites `\EFI\Microsoft\Boot\bootmgfw.efi` or resets
UEFI `BootOrder`:
- When booted via `\EFI\BOOT\BOOTAA64.EFI`, `INSTALLED.EFI` falls back to
  `\EFI\Microsoft\Boot\bootmgfw.efi` if `bootmgfw-real.efi` is missing (while
  guarding against self-recursion when loaded from `bootmgfw.efi`).
- To recover a non-booting ESP after an update, mount the guest ESP, preserve
  the updated Microsoft `bootmgfw.efi` as `bootmgfw-real.efi`, reinstall
  `INSTALLED.EFI` at both `bootmgfw.efi` and `BOOTAA64.EFI`, and archive
  `efi.nvram` so firmware boots cleanly into the shim.

Check which boot manager the shim expects. The installed shim tested here
loads `\EFI\Microsoft\Boot\bootmgfw-real.efi`. The installer shim loads
`bootmgfw.efi` in the same directory.

For ISO installation, set `COVE_WINDOWS_GOP_SHIM` to the installer shim before
running `doctor` and `up`. Cove uses it on the EFI boot image and leaves
the ISO read-only. For prepared DMG media, include the shim in the image.
Cove writes the endpoint to a working copy. A missing host shim produces
a warning because the guest disk may already contain one.

With the [guest agent and endpoint](#apple-vz-display-cove-vz-display-and-cove-screen)
configured, start an installed VM and its viewer together.

```bash
cove up -windows -windows-backend vz -vm windows -gui
```

### Install a Windows VZ desktop from Microsoft media

Use a new VM directory on an Apple Silicon Mac. This unattended path
applies Windows 11 Pro ARM64, accepts the setup terms and enables automatic
sign-in for three logons. Use it only if you accept Microsoft's terms and
have usage rights. Protect the VM directory. The installer stores the
generated local password in `windows-password` with mode 0600 and embeds
credentials in the temporary setup image.

Install the Xcode command line tools, Homebrew `lld` and `wimlib`. From
the Cove source tree, with a public-entitlement-signed `cove` on PATH,
run the following. Use a local Microsoft ARM64 consumer ESD with media,
WinPE and Setup at indexes 1–3, or a retail ARM64 ISO containing
`sources/install.wim` or `sources/install.esd`. Both need a Windows 11 Pro
image. The ESD path was tested end to end.

```bash
vm="$HOME/.vz/windows-lab"
mkdir -m 700 "$vm"
bash tools/windows-gop/build.sh "$vm/efi"
GOOS=windows GOARCH=arm64 CGO_ENABLED=0 go build -o "$vm/cove-screen.exe" ./cmd/cove-screen
COVE_WINDOWS_SCREEN="$vm/cove-screen.exe" \
COVE_WINDOWS_GOP_SHIM="$vm/efi/INSTALLED.EFI" \
COVE_WINDOWS_MEDIA_TOPOLOGY=probe \
cove install -windows -windows-backend vz -headless -vm-dir "$vm" \
  -iso "$HOME/Downloads/windows.esd" -disk-format asif -cpu 4 -memory 8 -network nat
```

Cove prepares writable WinPE media, applies the image to a new NVMe
disk, installs NetKVM and puts the shim at both EFI boot paths. Check
`windows-install.log` after WinPE shuts down. Start the receiver in one
terminal and the guest in another with the same `vm` setting.

```bash
cove vz-display -vm-dir "$vm"
```

```bash
cove run -windows -windows-backend vz -headless -vm-dir "$vm" \
  -disk-format asif -cpu 4 -memory 8 -network nat -display 1920x1080 -clipboard=false
```

On the test Mac, updates and first sign-in took about 11 minutes.
The viewer waits through Windows setup until the Startup folder launches
`C:\Cove\screen.exe`. Keep `<vmDir>/display-endpoint.json` and guest
`C:\Cove\ENDPOINT.JSON` private; the display transport uses pinned TLS 1.3
with `Authorization: Bearer` header authentication.

### Disposable boots and recovery media

Add `-windows-disposable` to the run command for a temporary ASIF write
layer and fresh EFI variables. The helper needs Swift and the macOS 27
SDK. Normal shutdown discards the layer and EFI changes. Attached writable
devices, network effects and host VM metadata persist.

To build a recovery image from local driver ISOs, install 7-Zip (`7z`)
and use the [tested driver versions](../research/windows-vz-entitlements.md#virtio-serial).

```bash
GOOS=windows GOARCH=arm64 CGO_ENABLED=0 go build -o "$vm/cove-audio.exe" ./cmd/cove-audio
go run ./cmd/cove-windows-tools \
  -virtio-iso "$HOME/.vz/windows-drivers/virtio-win-0.1.285.iso" \
  -utm-iso "$HOME/Downloads/utm-guest-tools-0.1.276.iso" \
  -screen "$vm/cove-screen.exe" -audio "$vm/cove-audio.exe" -o recovery.cdr
cove ctl -socket "$vm/control.sock" usb attach-storage "$PWD/recovery.cdr:ro"
cove ctl -socket "$vm/control.sock" usb list
```

In elevated Windows PowerShell on the mounted drive, run
`.\install.ps1` for VirtIO serial. Add `-Clipboard` to install and start
the manual SPICE service. Boot with `-clipboard=true` for SPICE. Copy
optional executables separately. Detach with
`cove ctl -socket "$vm/control.sock" usb detach 0` using the listed index.

### Optional native VirtIO display

When building with `-virtio-iso`, the recovery image also includes the
ARM64 Red Hat display-only driver. From elevated Windows PowerShell on
the mounted drive, run `.\install.ps1 -Display` to install it alongside
VirtIO serial and register the signed `vgpusrv` resolution service.
The helper programs are installed in System32 because the service launches
`viogpuap.exe` by name. The script refuses to overwrite an existing service
or helper. The driver can change which monitor Windows uses. Test it
on a disposable boot first.

On the test VM, Windows extended the desktop to the VirtIO monitor.
`DisplaySwitch.exe /internal` selected VirtIO alone. After shutdown and
restart, `cove ctl -socket "$vm/control.sock" screenshot -o desktop.jpg`
showed sign-in and the desktop without a running display receiver.
Cove now converts captured images to an explicit RGBA bitmap; the earlier
red/blue reversal came from assuming every CGImage used BGRA bytes. Pure
red and blue patches pass the native screenshot check.

With virtio-win 0.1.285, Windows initially used 1024×768. Registering
the resolution service exposed 1920×1080, but forcing that mode produced
striped native output. A successful VZ resize response does not prove
that the guest accepted or rendered the mode correctly. Native 1080p and
dynamic HiDPI resizing remain unqualified. For the 1920×1080 capture path,
use the basic display. With both adapters present,
`DisplaySwitch.exe /external` selected it in this test. Check the monitor
assignments in Windows before switching. This driver supplies no 3D
acceleration.

### Optional audio over NAT

Install [VB-CABLE](https://vb-audio.com/Cable/) separately in Windows
under its own license and reboot. Select **CABLE Input** as the playback
device. With `ffplay` on the host PATH, start the receiver with
`cove vz-display -vm-dir "$vm" -audio`. In Windows, run
`cove-audio.exe --list` and then
`cove-audio.exe --endpoint-file C:\Cove\ENDPOINT.JSON`. This sends the virtual
cable's stereo output to the host at 48 kHz over the pinned TLS 1.3 display
connection. Stop the sender with Ctrl+C. The VirtIO sound device can remain
unconfigured.

### Clone a Windows VZ disk

Stop the parent VM, then clone or fork its registered name:

```bash
cove clone windows windows-test --linked
cove fork windows windows-fork
```

Both commands use APFS copy-on-write for `windows-disk.img`, copy
`efi.nvram` and the saved configuration, and generate a new Windows
machine identifier and MAC address. A fork also records its parent.
Suspend state is excluded. QEMU `windows.qcow2` layouts are not supported
by this clone path.

Installed guest credentials and capture endpoints remain inside the disk.
Prepare separate endpoints before running parent and child together.

### Windows VZ agent transport

This branch retains Bearer-authenticated TCP for Windows `vz-agent`.
The Windows listener and relay implementations do not implement
`AF_VSOCK`. The pinned `x/vzkit/vsock` package is a Darwin host adapter;
it does not provide a Windows listener for the `viosock` driver.
Installing that driver alone does not enable the agent protocol.

The tested `exec`, interactive ConPTY shell and `cp` routing uses the
QEMU backend's localhost TCP forwards. Equivalent Windows VZ agent
discovery and routing remain unverified. Use the display receiver's
confined file transfer for the Windows VZ workflow described here.
Keep separate daemon and user Bearer tokens and per-VM TLS certificates;
Windows TCP agent transport enforces pinned TLS 1.3 and Bearer header auth.

## QEMU install media

Pass an ISO explicitly:

```bash
cove up -windows -iso ~/Win11_ARM64.iso -user me
```

`-iso` also accepts a URL, which is downloaded into the VM directory.

With no `-iso`, cove looks for a Windows ISO in the VM directory and the cache
directory, and otherwise downloads the latest Windows ESD and converts it to an
ISO. The conversion needs an esd2iso implementation: `esd2iso.sh` or
`w11arm_esd2iso` on `PATH`, the copy inside CrystalFetch, or a path in
`COVE_ESD2ISO`. When no converter is found, cove reports where the ESD was
downloaded so you can convert it yourself and rerun.

## QEMU first boot

```bash
cove up -windows -iso ~/Win11_ARM64.iso -user me
```

Install is unattended. cove generates an Autounattend ISO carrying the user
account and agent configuration, attaches the VirtIO driver ISO, and, when
clipboard sharing is enabled, the SPICE guest tools installer. It also sends the
"press any key to boot" keypresses for you after a short delay.

After install, `up` runs the `windows-install` vzscript, plus
`windows-clipboard` when clipboard sharing is enabled. Pass `-vzscripts` to
choose recipes instead, and `-no-shutdown` to leave the VM running when the
scripts finish.

Installation refuses to overwrite an existing disk. Use a new disk for a fresh
installation, or boot the installed VM again with:

```bash
cove run -windows
```

The daemon and user agents are reached through host-forwarded localhost ports on
the NAT network. QEMU Windows VMs accept `-network nat` or `-network none`;
`none` disables the agent forwards along with guest networking.

## Display modes

To get a Cove-owned window, start the VM with a localhost VNC endpoint. `-vnc`
is a global flag, so its position depends on the subcommand: `cove run`
reparses flags after the subcommand, while `cove up` does not and needs `-vnc`
before it.

```bash
cove run -windows -vnc :5901
cove -vnc :5901 up -windows -iso ~/Win11_ARM64.iso -user me
```

The port must be 5900 or higher, and QEMU binds the VNC listener to `127.0.0.1`
only. Note that `-vnc-password` applies to the native Virtualization.framework
VNC server (macOS/Linux VMs) and is not wired to QEMU's localhost VNC endpoint;
keep the QEMU VNC listener local to `127.0.0.1`.

```bash
cove gui -vm windows status     # backend, display mode, input mode, VNC URL
cove gui -vm windows open       # open, or focus an already-open QEMU Cove window
cove gui -vm windows close      # close the Cove window, leave QEMU running
cove gui -vm windows diagnose   # screenshot plus detected screen state
```

`cove gui` manages QEMU/HVF (`qemu-vnc-cove`) and native VZ windows,
including Windows VZ with the signed VirtIO display driver installed.
For Windows VZ, opening the window requests the configured `-display`
dimensions through the public VZ display resize API. Windows views scale
the existing image when the window changes size; they do not advertise
every window backing size to the guest. The guest driver must support
the requested mode. Keep `cove vz-display` and `cove-screen`
available as the basic-display fallback.

Launch the viewer from a logged-in graphical session. From an SSH or otherwise
non-Aqua context the AppKit viewer cannot attach to the window server; start it
through the console session (`launchctl asuser <uid> cove gui -vm <name> open`
for QEMU/HVF) if you need to open it from headless tooling.

`gui status` reports one of three display modes:

- `qemu-vnc-cove` — the Cove-owned AppKit window over the guest's localhost VNC.
- `qemu-vnc-external` — a VNC endpoint exists but the Cove viewer is not
  running. `gui close` cannot close an external viewer window.
- `qemu-cocoa-or-headless` — no VNC endpoint; restart the VM with `-vnc` to get
  a window cove can manage.

See [GUI & Display](../features/gui-display.md) for how these relate to the
native Virtualization.framework window.

### Apple VZ Display (`cove vz-display` and `cove-screen`)

When running under `-windows-backend vz` (experimental),
Apple VZ does not expose a public linear GOP scanout. Cove pairs an in-guest
capture agent (`cmd/cove-screen`) with a host AppKit viewer (`cove vz-display`)
over the hypervisor NAT gateway (`192.168.64.1:49191`). Use
`cove vz-display` for the basic display, or let
`cove up -windows -windows-backend vz -gui` launch it. With the signed
VirtIO display driver installed, `cove gui open` provides the
[native view](#optional-native-virtio-display). Closing the capture viewer
leaves `up` waiting for the VM to stop.

If frames stop arriving after a rebuild, check the [macOS firewall](../runbooks/windows-recovery.md#macos-firewall).

Before the first NAT VM starts, the Mac may lack the gateway address.
In that case the viewer listens on all IPv4 interfaces and accepts only
loopback and `192.168.64.0/24` peers. Keep the token private and use a
trusted network. Only one receiver can stage files in a VM directory
at a time.

- **Transport**: The guest capture agent diffs 64x64 tiles and streams binary
  `COVERECT` dirty-tile frames to the host receiver (zero frame traffic while
  static).
- **Input & Clipboard**: Adaptive long-polling on `/control` delivers pointer,
  keyboard, file transfer, and opt-in clipboard actions
  (`-clipboard-guest-to-host`, disabled by default).
- **Security boundaries**: Remote command execution (`exec:`) was removed from
  `cove-screen` and rejected at the host `/input` endpoint. File transfers are
  strictly isolated under `<out>/files` via `os.Root` with validated relative
  paths so transfers cannot read or overwrite `ENDPOINT.JSON` or escape the
  transfer directory.
- **Agent State**: While waiting for the guest agent to connect, the viewer
  shows “Waiting for Windows display connection” and instructions to start
  `cove-screen`. This state does not establish whether the agent is installed.
  A responding agent without a frame and a stale connection have distinct
  messages and window title states.
- **Host viewer flags (`cove vz-display`)**:
  ```bash
  cove vz-display -vm windows
  cove vz-display -vm windows -listen 192.168.64.1:49191 -clipboard-guest-to-host
  ```
  Key flags: `-vm <name>` or `-vm-dir <dir>`, `-token-file <path>` (reads the
  per-VM Bearer token from file rather than argv; defaults to
  `<vmDir>/display-endpoint.json`), `-listen <addr>` (default
  `192.168.64.1:49191`), `-refresh` (default `16ms`), `-export-dir <dir>`
  (default `<vmDir>/export`), `-guest-root <path>` (default `C:\Cove\files`),
  `-clipboard` (default `false`, opt-in), `-clipboard-guest-to-host`
  (default `false`), and `-agent-file` / `-agent-version` / `-agent-sha256` to
  serve a verified `cove-screen.exe` artifact for guest staging.

  From a non-Aqua context (such as SSH), start the viewer in the logged-in
  console session with `launchctl asuser <uid> cove vz-display -vm <name>`.

- **Guest capture agent (`cove-screen`) build and setup**:
  Cross-compile the ARM64 Windows binary on macOS:
  ```bash
  GOOS=windows GOARCH=arm64 CGO_ENABLED=0 go build -o cove-screen.exe ./cmd/cove-screen
  ```
  Copy the viewer's `<vmDir>/display-endpoint.json` to `C:\Cove\ENDPOINT.JSON`
  in the guest. The endpoint config specifies the `https://192.168.64.1:49191`
  base URL, the per-VM leaf certificate SHA-256 pin (`cert_sha256`), and the
  256-bit hexadecimal Bearer token (`token`, sent only in the `Authorization:
  Bearer` header). The display transport enforces pinned TLS 1.3 and rejects
  tokens in URL paths or query strings. Keep `ENDPOINT.JSON` private and
  ACL-protected. For `C:\Cove`, transfer paths must be under `C:\Cove\files`.

  Choose a guest capture mode.

  - Foreground capture: `cove-screen.exe [--stop-event <name>] <out-dir>`
  - Register Windows service (Administrator):
    `cove-screen.exe --install-service <data-dir> <sha256>` (copies the
    hash-verified binary into a protected `Program Files\CoveScreen-<sha256>`
    directory, registers the manual-start `CoveScreen` service running
    `--service <data-dir>`, and hardens the service DACL and `ENDPOINT.JSON` ACL)
  - Service worker (invoked by SCM): `cove-screen.exe --service <data-dir>`
  - Stage a hash-verified update from `cove vz-display`:
    `cove-screen.exe --stage-agent <dir> <version> <sha256>`

### Stage and activate a capture update

On the host, pin the artifact by digest and choose a version label.

```bash
sha=$(shasum -a 256 cove-screen.exe | cut -d ' ' -f 1)
cove vz-display -vm windows -agent-file ./cove-screen.exe \
  -agent-version v2 -agent-sha256 "$sha"
```

In Windows, use the digest from the build host. Run the following from a
trusted guest console with an existing agent and `C:\Cove\ENDPOINT.JSON`.

```powershell
$sha = '<SHA-256 from the build host>'
C:\Cove\cove-screen.exe --stage-agent C:\Cove v2 $sha
```

Staging verifies and saves `C:\Cove\agents\<sha256>\screen.exe`. It leaves
the running process alone. For foreground capture, stop the old instance
and launch the staged executable with the same data directory. Keep a
second way to reach the guest during this switch. Service installation
requires administrator access and refuses to replace an existing service.

## QEMU display size

The guest display geometry is set with `-windows-display-size WxH`. The value is
persisted in the VM's `qemu/metadata.json`, so it applies to later runs of the
same VM without repeating the flag. Resolution is taken from, in order, the
flag, the persisted value, `COVE_QEMU_DISPLAY_SIZE`, and the built-in default of
1280x800. Sizes below 640x480 fall back to the default.

## Keyboard and pointer

The Cove window delivers keyboard and pointer events through ordinary AppKit
focus, reported as `input: responder` by `gui status`: events reach the guest
only while the window is focused, and no Accessibility grant is required.

Scripted input works without a window. `cove ctl` parses its own flags before
the command word, so `-vm` comes first and the command's arguments follow it:

```bash
cove ctl -vm windows key space
cove ctl -vm windows key return
cove ctl -vm windows text "notepad"
cove ctl -vm windows mouse 100 100 move
cove ctl -vm windows mouse 100 100 click
cove ctl -vm windows click-text "Recycle Bin"
```

`key` takes a key name such as `space`, `return`, `tab`, `escape`, `delete`, an
arrow name, a single letter or digit, or `f1` through `f12`; it also accepts the
macOS keycodes `36`, `48`, `49`, `51`, `53`, and `123` through `126`. `mouse`
takes `x y action`, where the action is `move`, `down`, `up`, or `click`, and
coordinates between 0 and 1 are treated as fractions of the framebuffer.

`text` input goes over the VNC/RFB connection when the VM has a VNC endpoint and
falls back to QEMU monitor `sendkey` otherwise. `mouse` requires a VNC endpoint.
The default pointer device is `usb-tablet`, so pointer coordinates are absolute
and match the visible desktop.

## Clipboard

Clipboard sharing uses the QEMU SPICE vdagent chardev plus the SPICE guest tools
installed during provisioning. Enable it at startup with `-clipboard` (default
`false`). Run `cove doctor qemu` to check whether the host QEMU has the
`qemu-vdagent` chardev.

```bash
cove ctl -vm windows clipboard-push "text"
cove ctl -vm windows clipboard-pull
cove ctl -vm windows clipboard-sync-to-guest
cove ctl -vm windows clipboard-sync-from-guest
```

The agent clipboard helpers must run in the logged-in user's desktop session;
the service session has a separate clipboard. Text is transferred as Unicode,
including empty text. Direct helper invocation can clear the clipboard with
`vz-agent.exe -clipboard-set-base64=`.

## Shared directory

QEMU Windows VMs do not use VirtioFS. `-windows-shared-dir PATH` exports a host
directory through QEMU's user-mode SMB server on the NAT network, reachable in
Windows as `\\10.0.2.4\qemu`:

```bash
cove run -windows -windows-shared-dir ~/share
```

The directory is persisted in the VM's `qemu/metadata.json`. The path is taken
from, in order, the flag, the persisted value, and `COVE_QEMU_SMB_DIR`. It must
be an existing directory and must not contain a comma, which QEMU's `-netdev
user` option cannot parse. Sharing needs a QEMU build with SMB support and is
unavailable with `-network none`. For one-off transfers, `cove cp` is simpler.

## Screenshots and OCR

```bash
cove ctl -vm windows -o /tmp/win.png screenshot
cove ctl -vm windows ocr
```

Screenshots prefer the RFB framebuffer when a VNC endpoint exists and fall back
to the QEMU monitor's `screendump`. `cove gui -vm windows status` shows which
backend was resolved.

Support bundles omit guest pixels by default:

```bash
cove support bundle -vm windows
cove support bundle -vm windows -include-screenshot
```

The bundle records QEMU metadata and the computed display mode and backends in
`vm/qemu-status.json`, with the guest password redacted. `-include-screenshot`
adds an unredacted screen image.

## Running commands and copying files

```bash
cove exec -vm windows whoami            # logged-in user session
cove exec -vm windows --daemon whoami   # service agent
cove -vm windows shell -- whoami        # one-shot command
cove cp ./app.log windows:/C:/Users/me/Desktop/app.log
cove cp windows:/C:/Users/me/out.txt ./out.txt
```

Commands execute directly, without an implicit shell. For shell syntax, pass
`cmd.exe /d /c` or a PowerShell command explicitly:

```bash
cove exec -vm windows cmd.exe /d /c "echo hello & whoami"
cove exec -vm windows powershell.exe -NoProfile -Command 'Get-NetIPConfiguration'
```

Guest paths are written as `vm:/C:/path`. Agent exec requests inherit the agent
environment and apply requested overrides in both service and user modes.
Guest time synchronization through the agent remains unsupported.

## Interactive terminal

The Windows daemon agent implements the existing bidirectional terminal protocol
using ConPTY. Update the guest agent first with `cove agent-upgrade -vm windows`
before using it:

```bash
cove shell windows
cove shell -interactive windows -- powershell.exe -NoLogo
cove shell -interactive -env DEMO=value windows -- cmd.exe
```

With no command, `shell` starts `cmd.exe`. An explicit command without
`-interactive` keeps the existing one-shot user-agent behavior. Interactive
terminals run under the daemon agent's identity, often SYSTEM; they do not run
as the logged-in desktop user, and user switching is unsupported.

ConPTY requires Windows 10 version 1809 or later (including Windows 11).
Older systems return an explicit unsupported error. Terminal output combines
stdout and stderr as UTF-8 with terminal escape sequences. Input, resize, and
exit status use the existing agent protocol; dimensions start at 80 columns
and 24 rows and accept resize values from 1 through 32767.

Ctrl+C is sent as terminal input. Signal 9 terminates the terminal job, including
its child processes; signal RPC values 2 and 15 are unsupported. Disconnecting,
canceling the RPC, or closing terminal stdin ends the terminal session. Unlike
pipe execution, terminal stdin closure does not leave the process running with
output open. Piped interactive input therefore ends the session at EOF; use
one-shot execution for batch commands. Descendants are also terminated when
the initial command exits.
For non-PTY exec, signal 9 still terminates only the tracked process.

The user-agent service has no bidirectional attach RPC. ConPTY does not add
interactive user-session execution, GUI application hosting, or support for
Windows drive-relative executable paths such as `C:tool.exe`. Use a full path
or a command found on the agent's PATH.

The host routing and transport tests run on macOS. The Windows ConPTY tests
cross-compile for ARM64 and AMD64; live guest execution is not yet verified.

## Shutdown

```bash
cove ctl -vm windows request-stop   # ACPI power button; the guest may ignore it
cove ctl -vm windows stop           # quit QEMU
```

`cove ctl -vm windows agent-shutdown` asks the guest agent to shut Windows down,
and `cove ctl -vm windows agent-shutdown force` forces it.

## Troubleshooting

- Run `cove doctor qemu` first (or `cove doctor windows-vz` when experimenting
  with `-windows-backend vz`): it names the missing tool, firmware image,
  entitlement/selector gap, or invalid override.
- No window, and `gui status` shows `qemu-cocoa-or-headless`: the VM was started
  without `-vnc`. Restart it with `-vnc :5901`.
- `gui open` prints a VNC fallback URL: the Cove viewer exited during startup.
  The last line of `<vm>/qemu/viewer.log` says why; use the VNC URL meanwhile.
- Input does not reach the guest: confirm the Cove window is focused and check
  the `input:` line in `gui status`. `COVE_QEMU_LEGACY_MONITORS=1` restores the
  older global-event path, which needs Accessibility permission and forwards
  events while unfocused.
- Agent commands time out while Windows is running: confirm NAT networking,
  that the daemon and user agent are running, and that the guest firewall allows
  their TCP listeners (ports 1024 and 1025 by default). A user agent requires a
  logged-in user. `-network none` disables both host forwards.
- The Windows agent listens on TCP, using `-tcp-listen` or
  `VZ_AGENT_TCP_LISTEN` to override its address. A guest loopback-only bind cannot
  receive QEMU NAT forwards. Repeat custom `COVE_QEMU_AGENT_GUEST_PORT` and
  `COVE_QEMU_USER_AGENT_GUEST_PORT` overrides on each run; saved metadata does
  not restore them. Keep the guest listeners configured to match.
  Windows TCP agent transport enforces pinned TLS 1.3 with per-VM leaf
  certificate pinning (`<vmDir>/tls/agent-{daemon,user}.crt`) and separate
  Bearer tokens. The SYSTEM daemon uses `agent-daemon.token` and the limited
  interactive task uses `agent-user.token`. Host copies live in `<vm>/qemu`
  and guest copies in `C:\ProgramData\cove`. Pass only file paths with
  `-auth-token-file`, `-tls-cert-file`, and `-tls-key-file`.
- QEMU guest tools require an administrator at first logon. Setup stages the
  tools in a protected directory and requests ejection of the OEMDRV disc
  before logon. If ejection fails, the agent installer stops. Treat the
  setup ISO as a secret because it contains both tokens. Do not reattach
  it to a running guest or distribute it with a VM image.
- Agent `-relay`, `-udp-relay`, and reverse relay options require vsock and are
  unsupported on Windows. Use QEMU networking or SMB for guest connectivity.
- QEMU monitor unavailable: the VM is not running, or has exited. Serial output
  is written to `<vm>/qemu/serial.log` unless `-serial` says otherwise.
- Collect everything at once with `cove support bundle -vm <name>`.

## Guest integration tests

On Windows with Go installed, run the agent tests from a checkout:

```powershell
go test ./cmd/vz-agent
```

These cover TCP RPC transport with HTTP/1.1 and HTTP/2, command output and exit
status, disk capacity, process termination, and shutdown command arguments.
ConPTY tests additionally exercise input, output, resize, cancellation, child
process cleanup, startup failure cleanup, and handle closure:

```powershell
go test ./cmd/vz-agent -run 'ConPTY' -count=1 -timeout=2m
```

Shutdown tests do not shut down the machine. Clipboard roundtrip tests are
opt-in because they replace all clipboard formats; run them in a disposable
logged-in desktop:

```powershell
$env:COVE_TEST_WINDOWS_CLIPBOARD = '1'
go test ./cmd/vz-agent -run Clipboard
```

Cross-compiling these tests on macOS checks compilation only.

## Diagnostic environment variables

The supported configuration surface is the command-line flags above. The
`COVE_QEMU_*` variables below exist for debugging and experiments; they are not
stable configuration, and `cove doctor qemu` validates several of them.

| Variable | Purpose |
|----------|---------|
| `COVE_QEMU_SYSTEM_AARCH64` | Path to `qemu-system-aarch64` instead of the one on `PATH` |
| `COVE_QEMU_IMG` | Path to `qemu-img` instead of the one on `PATH` |
| `COVE_QEMU_EFI_CODE` | Path to the AArch64 EFI pflash code image |
| `COVE_QEMU_EFI_VARS_TEMPLATE` | Path to the writable EFI pflash vars template |
| `COVE_QEMU_DISPLAY_DEVICE` | Display device: `ramfb`, `virtio-gpu-pci`, `ramfb+virtio-gpu-pci`, `bochs-display`, or `none` |
| `COVE_QEMU_DISPLAY_SIZE` | Guest display size as `WxH`; below `-windows-display-size` and the persisted value in precedence |
| `COVE_QEMU_INPUT_DEVICE` | Pointer device: `usb-tablet` (default, absolute) or `usb-mouse` |
| `COVE_QEMU_NODEFAULTS` | Set to `0` to keep QEMU's default devices instead of passing `-nodefaults` |
| `COVE_QEMU_AUTO_BOOT_KEY` | Set to `0` to stop cove sending the "press any key to boot" keypresses |
| `COVE_QEMU_BOOT_KEY_DELAY` | Delay before the first boot keypress |
| `COVE_QEMU_BOOT_KEY_COUNT` | Number of boot keypresses |
| `COVE_QEMU_BOOT_KEY_INTERVAL` | Interval between boot keypresses |
| `COVE_QEMU_SMB_DIR` | Host directory shared over SMB; below `-windows-shared-dir` and the persisted value in precedence |
| `COVE_QEMU_AGENT_FORWARD` | Set to `0` to disable both guest-agent host port forwards |
| `COVE_QEMU_AGENT_GUEST_PORT` | Daemon agent port inside the guest |
| `COVE_QEMU_AGENT_HOST_PORT` | Host port for the daemon agent |
| `COVE_QEMU_USER_AGENT_FORWARD` | Set to `0` to disable only the user-agent forward |
| `COVE_QEMU_USER_AGENT_GUEST_PORT` | User agent port inside the guest |
| `COVE_QEMU_USER_AGENT_HOST_PORT` | Host port for the user agent |
| `COVE_QEMU_SCREENSHOT_BACKEND` | Force the screenshot path: `auto`, `rfb`, or `monitor` |
| `COVE_QEMU_TEXT_BACKEND` | Force the text-input path: `auto`, `rfb`, or `monitor` |
| `COVE_QEMU_GUI_VIEWER` | Set to `external` to make `gui open` use the system VNC viewer instead of the Cove window |
| `COVE_QEMU_LEGACY_MONITORS` | Set to `1` to use the legacy global NSEvent input path, which needs Accessibility permission |
| `COVE_QEMU_DISPLAY_DEBUG` | Set to any value for verbose Cove display-viewer logging |

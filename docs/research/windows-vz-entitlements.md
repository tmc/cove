# Windows 11 ARM64 on Apple Virtualization

On 2026-12-20, a Windows 11 ARM64 guest reached a 1920×1080 desktop in
about 35 seconds on macOS 27.2.1 (26B131). The viewer received over 506
frames at 7.7–9.2 FPS. Pointer input and clipboard exchange worked. This
run used only the entitlements in `cmd/cove/vz.entitlements` and required
neither QEMU nor an AMFI override. These measurements describe one host.

## What the signature allows

| Component | Result on the tested build |
|---|---|
| Generic platform PMU emulation | The private selector `_setPerformanceMonitoringUnitEmulationEnabled:` worked with `com.apple.security.virtualization` alone for virtualization. |
| VirtIO console and networking | The public devices worked. The guest reached the viewer over NAT. |
| `_VZLinearFramebufferGraphicsDeviceConfiguration` | Requires `com.apple.private.virtualization`. |
| `_VZPL011SerialPortConfiguration` | Requires `com.apple.private.virtualization`. Keep the default VirtIO serial port. |

The follow-up test on the same macOS build used the public signature.
`csrutil status` reported a custom configuration with debugging restrictions
disabled. This run does not establish behavior under stock SIP settings.

### Stock SIP and clean-Mac qualification prerequisites

On the current development host (`Mac16,8`, macOS 27.2.1 / 26B131):

- `csrutil status` reports `unknown (Custom Configuration)` with
  `Debugging Restrictions: disabled`. Host SIP must never be weakened for
  testing, and this machine cannot satisfy stock-SIP qualification.
- `Developer ID Application` signing identities and `xcrun notarytool` 1.1.4
  are installed on the build host, and public-entitlement signing
  (`cmd/cove/vz.entitlements`) passes PMU selector availability and readback
  validation (`pmu-selector=true, pmu-validated=true,
  com.apple.security.virtualization=true,
  com.apple.private.virtualization=false`).
- **Missing qualification prerequisites**: a clean Apple Silicon Mac with
  stock SIP (`System Integrity Protection status: enabled.`), Full Security
  boot policy, and no development toolchain (no Xcode CLT, Go, or Homebrew)
  running a Developer ID signed and notarized release binary. Until that
  clean-Mac matrix is executed, `-windows-backend vz` remains opt-in
  (`experimental`) and `-windows-backend qemu` remains the default.

### TPM 2.0 and UEFI Secure Boot support gaps

Neither Windows backend currently provides a Microsoft-supported TPM 2.0 or
UEFI Secure Boot environment:

- **Apple Virtualization.framework (`-windows-backend vz`)**: Inspection of
  the macOS 27.2.1 SDK and `github.com/tmc/apple/virtualization` (public and
  private bindings) confirms that Apple's framework exposes no virtual TPM 2.0
  device configuration and no UEFI Secure Boot policy or key-enrollment API on
  `VZEFIBootLoader` or `VZEFIVariableStore`. In addition, the unsigned ARM64
  GOP shim (`INSTALLED.EFI`) required for `bootmgfw.efi` would not pass
  default Microsoft UEFI CA Secure Boot verification without custom key
  enrollment. Windows 11 installation relies on `LabConfig` bypass keys
  (`BypassTPMCheck=1`, `BypassSecureBootCheck=1`). Do not claim Microsoft
  support, hardware-backed BitLocker TPM attestation, or Secure Boot
  compliance for Windows on Apple VZ.
- **QEMU/HVF (`-windows-backend qemu`)**: Cove's QEMU/HVF backend currently
  ships without `swtpm` TPM 2.0 emulation or Secure-Boot-enrolled AArch64 EDK2
  pflash firmware and uses the same installer bypass keys. A future compliant
  QEMU/HVF configuration would require `swtpm` plus Secure-Boot-enabled
  AArch64 OVMF firmware with Microsoft KEK/db certificates enrolled.

The PMU selector remains undocumented. A public entitlement does not
guarantee that a private selector will remain available on later releases.
Cove checks both accessors, enables emulation and reads the value back in both
`cove doctor windows-vz` and launch preflight. Only a VM start exercises the
framework's full launch policy.

## Boot and display

The guest's EFI system partition needs the GOP shim at
`\EFI\BOOT\BOOTAA64.EFI` (the tested shim was `INSTALLED.EFI`). It provides
the graphics protocol expected by `bootmgfw.efi`. A stale EFI boot entry
can bypass the shim. Start with fresh `efi.nvram` when installing or
importing a disk. Preserve it across ordinary boots.

Once Windows starts, `cove-screen.exe` sends desktop updates through
`VZVirtioNetworkDeviceConfiguration` to `cove vz-display`. The viewer
cannot show firmware or diagnose a failure before the capture agent starts.
See the [Windows guide](../guides/windows.md) for media and token setup.

## Binding review at 308378b14062

- The generated private platform binding exposes
  `CanSetPerformanceMonitoringUnitEmulationEnabled` and
  `CanPerformanceMonitoringUnitEmulationEnabled`. Checking both matches
  the exact methods used by the setter and getter.
- `x/vzkit/windowsconfig.Build` accepts a MAC address for the VirtIO NIC.
  Cove passes the VM's saved MAC so Windows sees a stable adapter across
  boots. DHCP can still change the IP address.
- `x/vzkit/platform.CreateEFIBootLoader` loads an existing store or creates
  one if absent. Cove archives a previous store during installation.
- `x/vzkit/exp/serial.Available` tests class presence. Cove separately
  checks the private entitlement before selecting PL011. The same policy
  applies to the linear framebuffer.

## CPU and device checks on macOS 27.2.1

| Configuration | Observed result |
|---|---|
| PMU, fine-grained traps (FGT), VirtIO output and SPICE console | FGT read back as enabled. Windows 11 24H2 reached the 1920×1080 desktop. |
| Virtualization Host Extensions (VHE) without nested virtualization | VZ rejected the configuration during validation. |
| VHE with nested virtualization, with or without FGT | The flag read back as enabled and validation passed. VM start failed with VZErrorDomain code 1. |

Cove keeps VHE off on the standard Windows platform. The nested configuration
test exercises the bindings without starting a VM. Selector checks and a
successful readback alone cannot establish boot support.

Windows enumerated the sound and console devices but reported Code 28 for
both. The VirtIO Ethernet adapter worked. The tested clipboard path used
the desktop capture agent. The later driver probe below verified SPICE text exchange.
Audio playback remains unverified.

## Capture agent checks

On a disposable APFS clone of a Windows 11 24H2 installation, the first
ARM64 agent staged a second build using the viewer's pinned manifest.
A test supervisor signaled the first process to stop and launched the
staged executable. The first process exited in 73 ms. Both running image
digests matched the host builds. A dedicated viewer endpoint isolated
the new process from the preinstalled logon task.

The guest accepted pointer and keyboard input and returned a clipboard
marker. A 1 MiB transfer round trip preserved the digest. The host rejected
invalid paths with HTTP 403. The guest reported `err-path` for reads and
writes targeting the endpoint file, traversal paths and alternate data
streams. The endpoint was unchanged and an obsolete `exec:` command
created no marker. These checks covered foreground capture on an installed
disk. They did not exercise a fresh Windows installation or SCM registration.

The native agent test binaries passed on Windows ARM64, including desktop
capture, clipboard, ConPTY, child shutdown, owner loss and job termination.
One subsequent boot of a modified clone produced no frames within two
minutes. The same signed host build reached the desktop on a fresh clone
of the source disk. The cause of the missed boot is unknown.

## Disposable Windows boot and driver probe

On macOS 27.2.1, a local build of Cove at `328aefd0` used a Swift
DiskImageKit adapter for the NVMe attachment. The build used the public
virtualization entitlement. The CLI now provides the adapter through
`cove run -windows -windows-backend vz -windows-disposable`. A subsequent
test booted the prepared disk with this flag and verified layer cleanup
after shutdown. See the [recovery and audio instructions](../guides/windows.md#disposable-boots-and-recovery-media).

The probe made an APFS clone of the prepared 64 GiB raw disk, changed
the clone's display token, then opened the clone read-only. It used a
new machine identifier and EFI store. The viewer received five frames
at 1920×1080 by the 25-second check. The guest already had the GOP shim
and capture agent.

The adapter follows [UTM's disk attachment code](https://github.com/utmapp/UTM/blob/3d4b8d8cb1ce93a8b1a9610695c12487685f0c15/Services/UTMAppleDiskImage.swift#L251-L264).
Keep the layer and EFI store in the disposable run directory. Never
reuse an existing layer path or modify the base while a layer depends on it.

```swift
let disk = try DiskImageKit.DiskImage(opening: .open(url: base, mode: .readOnly))
let stack = try disk.appending(ASIFCreationConfiguration.layer(url: layer, type: .overlay))
let attachment = try VZDiskImageStorageDeviceAttachment(
    diskImage: stack, cachingMode: .automatic, synchronizationMode: .full)
```

After stopping the first VM, the probe booted the same read-only base
with a second empty layer and a fresh EFI store. The viewer received
six 1920×1080 frames by 20 seconds. Windows reported both serial devices
back at Code 28. Neither the VirtioSerial nor vdservice service existed,
and the driver test transcript was absent. The base's file size, block
count and modification time were unchanged. The first layer occupied
about 3.9 GiB on disk when stopped.

### Read-only recovery media

The existing runtime USB commands work on the Windows VZ configuration.
For a running VM with a free XHCI controller, put the recovery files in a
directory named `tools`. On the test host the following produced a disk
Windows mounted as `D:`. Check the volume label in the guest before
assuming a drive letter.

```sh
mkdir mount
hdiutil create -size 512m -fs 'MS-DOS FAT32' -layout GPTSPUD -volname COVELAB recovery.dmg
hdiutil attach -mountpoint "$PWD/mount" -nobrowse recovery.dmg
cp -R tools/. mount/
hdiutil detach "$PWD/mount"
hdiutil convert recovery.dmg -format UDTO -o recovery
cove ctl -socket "$vm/control.sock" usb attach-storage "$PWD/recovery.cdr:ro"
cove ctl -socket "$vm/control.sock" usb list
```

Windows reported a RAW disk for an ISO attached this way. A 128 MiB
MBR/FAT32 trial also yielded no drive letter. The GPT/FAT32 trial
returned the expected SHA-256 for `cove-screen.exe` and rejected a write
with a media write-protection error. After closing guest handles, use
`cove ctl -socket "$vm/control.sock" usb detach 0` if the list shows the
tools device at index 0 on controller 0. Use the device index for detach. The guest still needs a way to launch the tools.

### VirtIO serial

The Windows 11 ARM64 driver from virtio-win 0.1.285 lists subsystem
`11001AF4` and a compatible ID of `PCI\VEN_1AF4&DEV_1043`. VZ exposed
subsystem `00431AF4` and the same compatible ID. Windows verified the
catalog and accepted the unmodified package. Run in elevated PowerShell
with the original INF, SYS and CAT files together.

```powershell
$dir = 'D:\vioserial\w11\ARM64'
Get-AuthenticodeSignature "$dir\vioser.cat"
pnputil /add-driver "$dir\vioser.inf" /install
Get-PnpDevice -PresentOnly | Where-Object InstanceId -like 'PCI\VEN_1AF4&DEV_1043*'
sc.exe query VirtioSerial
```

Both present controllers changed from Code 28 to Code 0 and the
VirtioSerial service was running. The audio device (`DEV_1059`) still
reported Code 28.

### SPICE clipboard

The [UTM 0.1.276 guest tools image](https://github.com/utmapp/viogpu-wddm/releases/tag/v0.6)
matched the release SHA-256
`3acf5b779f8bffd2e6e783bb6c7a33eca359b9eb264c8480412192d2184c817f`.
The probe extracted `ARM64/vdservice.exe` and `ARM64/vdagent.exe` from
`utm-guest-tools.exe` with 7-Zip. Both were ARM64 PE images. The test
used only those two executables from UTM. It did not install the UTM
graphics driver or change the Windows boot files.

With `-clipboard=true`, the guest ran `vdservice` as a manual Windows
service in session 0 and `vdagent` in the interactive session. After
detaching the USB image and stopping the display receiver, the test
confirmed that port 49191 had no listener. The host then copied a new
marker. A delayed guest PowerShell command checked for that exact marker
and wrote a second one to the clipboard only on a match. The host read
the second marker. This verifies two-way text exchange on this host.
Images, file transfer through SPICE and persistence across logons were
not tested.

### Audio and display measurements

A disposable guest with VB-CABLE Pack 46 played a stereo test signal.
`cove-audio` captured CABLE Output and sent signed 16-bit PCM at 48 kHz to
`vz-display -audio`. Host playback was muted. A one-second interval of
the received samples gave the following sinusoid amplitudes, in PCM units.

| Channel | 997 Hz | 1501 Hz |
|---|---:|---:|
| Left | 7999.36 | 0.01 |
| Right | 0.00 | 7999.35 |

This checks channel separation up to the player input. Physical speaker
output and a Windows VirtIO sound driver remain unverified.

On an M4 Pro, `BenchmarkVZDisplayImage` with a black 1920×1080 frame took
11.51 ms with JPEG encoding and 0.565 ms with the AppKit bitmap copy
(200 ms benchmark duration). This measures host image construction.
Network transport, compositing and guest graphics acceleration are
outside the benchmark.

## Clean Windows 11 Pro ARM64 installation

The [desktop installer](../guides/windows.md#install-a-windows-vz-desktop-from-microsoft-media)
ran on macOS 27.2.1 (26B131) with public virtualization signing and
custom SIP settings. The Microsoft ESD matched the catalog size
4,527,171,158 bytes and SHA-1 `c78fd344e845d3b17cb91c40bf4a856459da1b6c`.
WinPE applied Windows 11 Pro to a new ASIF disk, installed NetKVM and
created both EFI entries. The first boot used a fresh EFI store.
Windows installed two updates. The first 1920×1080 frame arrived by
670 seconds from starting the installed disk. A subsequent cold boot
reached the same resolution by 61 seconds. These times exclude media
preparation and image application.

Keyboard input opened a command prompt showing build 26100.4349. Its
IPv4 address matched the lease for the test VM's MAC address. A 49-byte
file sent to `C:\Cove\files` appeared in the command prompt and returned
byte for byte. DxDiag identified Microsoft Basic Display. Both VirtIO
video (1050) and sound (1059) initially reported Code 28.

### VirtIO graphics without the display receiver

The Windows 11 ARM64 `viogpudo.inf` from virtio-win 0.1.285 includes
a compatible ID for `PCI\VEN_1AF4&DEV_1050`. Windows verified the
catalog signature. After `pnputil /add-driver D:\viogpudo.inf /install`
from read-only USB media, the Red Hat VirtIO GPU DOD controller started.
DxDiag reported WDDM 1.3, 1024×768 and no device problem. The basic
display was still active at 1920×1080.

After `DisplaySwitch.exe /internal`, the test stopped both `screen.exe`
and `vz-display`, verified that TCP port 49191 had no listener and
typed a new marker with `cove ctl text`. A native VZ screenshot showed
the marker. On the next cold boot, without a receiver, native screenshots
showed sign-in by 21 seconds and the desktop by 39 seconds. These are
observation times from a single run. The native images showed swapped
red and blue channels. EnumDisplaySettings offered 640×480, 1024×768
and 1024×800 at 32 bits per pixel despite a 1920×1080 VZ configuration.
This verifies display output only. It does not establish hardware 3D
acceleration, native 1080p or stock SIP compatibility.

### Native color and resize follow-up

The screenshot conversion in the pinned Apple capture helper assumed BGRA
bytes for every CGImage. Cove now draws into an explicit premultiplied RGBA
bitmap before encoding. Synthetic RGBA and BGRA images, alpha and image
orientation pass unit tests. A native-only guest rendered adjacent pure
`#FF0000` and `#0000FF` panels; the host PNG contained more than 150,000
exact pixels of each color in the expected positions. No guest driver
patch or presentation-layer channel swizzle was required.

On an APFS clone, the signed 0.1.285 `vgpusrv.exe` service and
`viogpuap.exe` session helper started after registration. The recovery
installer now verifies their signatures and registers the service.
The service launches its session helper by name, so both executables
must be available in System32. Existing services and helper files are
rejected rather than overwritten.

Opening the Windows VZ window now requests the configured pixel dimensions
through `VZGraphicsDisplay.ReconfigureWithSizeInPixelsError`. VZ reported
1920×1080 after accepting the request, but Windows initially remained at
1024×768. The mode became enumerable with the resolution service running.
Explicitly selecting 1920×1080 changed both WinForms screen bounds and
Win32_VideoController to that size, but produced striped native output.
Both window capture and view capture showed the corruption. The color
conversion fix does not fix this rendering problem. Native 1080p,
dynamic HiDPI resizing and a repeatable cold-boot limit of 45 seconds
remain open qualification requirements. Automatic reconfiguration to the
window backing size is disabled for Windows views: it can advertise sizes
the display-only driver does not support. Window resizing scales the
image while the explicit API requests the configured display size.

Root-cause analysis traced the `1920×1080` striping to an upstream
`viogpudo.sys` (`virtio-win-0.1.285`) mode-switch bug
(`virtio-win/kvm-guest-drivers-windows` Issue #1720, PRs #1687 and #1717),
rather than a Cove screenshot or IOSurface alignment issue. When switching from
the `1024×768` boot resource (`resource_id = 1`) to `1920×1080`, `viogpudo`
issues `VIRTIO_GPU_CMD_RESOURCE_UNREF` while `scanout[0]` still references
`resource[1]`. Apple VZ's `SoftwareVirtioGpuRenderer::resource_unref` refuses
with `0x1205` (`VIRTIO_GPU_RESP_ERR_INVALID_PARAMETER`), leaving `resource[1]`
stuck at the `1024px` boot-resource stride (`4096` B/row) when `viogpudo`
reuses `id = 1` and attaches the `1920×1080` (`7680` B/row) backing buffer.
Native `1920×1080` VirtIO display remains blocked on an upstream signed
`viogpudo.sys` containing the Issue #1720 fix; `cove-screen` + `cove vz-display`
remains the qualified 1080p display path.

A follow-up fetched the ARM64 display files from the official virtio-win
0.1.302 archive over HTTPS. Elevated PowerShell stalled before producing
an upgrade transcript. The guest stopped during a subsequent pnputil
attempt; no completed installation or working desktop was captured.
This does not qualify 0.1.302 or identify the cause of the stop. The
recovery image continues to pin 0.1.285.

### Windows clone and agent scope

`cove clone --linked` and `cove fork` now recognize the Windows VZ disk
layout. Tests cover fresh or preserved machine identity, disk overrides,
EFI copying, fork metadata, excluded suspend state and isolated child
writes. A CLI smoke test used APFS clonefile, and a clone of the prepared
Windows disk booted to the native desktop. That new guest identity
performed device discovery on first boot; it is not a comparable cold
boot measurement. All guest writes in these probes targeted disposable
APFS clones, never the source disk.

Windows `vz-agent` retains Bearer-authenticated TCP. The pinned host
`x/vzkit/vsock` adapter does not supply a Windows AF_VSOCK listener or
relay. Installing `viosock` alone would not connect the existing agent
protocol. Windows VZ agent discovery and the CLI exec/shell/cp routing
remain unqualified; the QEMU localhost forwarding results do not prove
the VZ path. No stock-SIP claim follows from these tests.

## Guest restart experiment (2026-12-31)

With the public entitlement, the default `_restartAction` read back as 0.
On a disposable Windows 11 ARM64 clone running build 26100.9711, a separate
test build set it to 1. VZ accepted the configuration and started Windows.
After a guest restart, VZ still reported a running VM but neither pinned
agent returned for more than two minutes. The experimental process trapped
on a host stop request. Cove does not set this option.

With the default setting, macOS recorded a SIGBUS in the VZ helper during
the observed guest restarts. The [qualification record](../release/windows-qualification.md#windows-update-and-restart-recovery-2026-12-31)
describes the recovery. The crash reports do not establish the cause.

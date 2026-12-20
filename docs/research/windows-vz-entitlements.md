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

The PMU selector remains undocumented. A public entitlement does not
guarantee that a private selector will remain available on later releases.
Cove checks both accessors, enables emulation and reads the value back.
Only a VM start exercises the framework's full launch policy.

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
the desktop capture agent. Audio playback and SPICE clipboard exchange
remain unverified.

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

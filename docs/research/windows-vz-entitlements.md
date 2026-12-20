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
  applies to the linear framebuffer. Other private switches such as guest
  type and fine-grained traps have no verified benefit for this boot path.

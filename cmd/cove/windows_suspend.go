package main

import "fmt"

// windowsSuspendUnsupportedError returns an actionable error for suspend,
// resume, and VM state snapshot operations on Windows guests.
//
// Assessment: Windows 11 ARM64 suspend/resume is gated off on both backends:
//   - Apple VZ: VZVirtualMachineConfiguration save/restore is unsupported or
//     unqualified for generic EFI Windows configurations (NVMe/XHCI/EFI NVRAM
//     state, ACPI/TSC clock drift, NAT DHCP lease expiration, and stale guest
//     agent TCP sockets).
//   - QEMU/HVF: qcow2/EFI live suspend and snapshot restore are unimplemented.
func windowsSuspendUnsupportedError(op string) error {
	return fmt.Errorf("%s is not supported for Windows VMs: Windows suspend/resume and VM state snapshots are unsupported; use 'cove ctl agent-shutdown' or 'cove ctl stop' instead", op)
}

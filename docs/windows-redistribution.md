# Windows ARM64 Redistribution Rights and Packaging Policy

This document records the redistribution review for Cove's Windows 11 ARM64
support and defines what Cove release artifacts may include.

## Component Matrix

| Component | Source / Owner | License | Bundled in Cove Releases? | Policy & Handling |
|---|---|---|---|---|
| `cove-screen.exe` | Cove (`cmd/cove-screen`) | Cove repository license (MIT) | **Yes** | Built reproducibly with `GOOS=windows GOARCH=arm64 CGO_ENABLED=0 -trimpath`; recorded in `manifest.json` with SHA-256 and signing metadata. |
| `vz-agent.exe` | Cove (`cmd/vz-agent`) | Cove repository license (MIT) | **Yes** | Built reproducibly for Windows ARM64; resolved from prebuilt tools bundle without requiring a runtime Go checkout or toolchain. |
| `cove-audio.exe` | Cove (`cmd/cove-audio`) | Cove repository license (MIT) | **Yes** | Optional guest audio sender; built reproducibly and recorded in `manifest.json`. |
| `INSTALLED.EFI`, `SHIM.EFI` | Cove (`tools/windows-gop/shim.c`) | Cove repository license (MIT) | **Yes** | Built reproducibly with `clang` + `lld-link /Brepro` and verified byte-identical across rebuilds (`tools/windows-gop/build.sh --verify-reproducible`). |
| `install.ps1`, `manifest.json` | Cove (`cmd/cove-windows-tools`) | Cove repository license (MIT) | **Yes** | Verifies artifact SHA-256 checksums before install/upgrade and supports versioned rollback and clean uninstall. |
| Windows 11 ARM64 media (`.esd`, `.iso`, `install.wim`) | Microsoft Corporation | Microsoft Software License Terms (proprietary) | **NO — PROHIBITED** | Never bundled or redistributed. Users supply their own licensed media (`-iso`) or fetch directly from Microsoft's official catalog (`internal/windows/esd`) and accept Microsoft's license terms before installation (`cove up -windows`). |
| VB-CABLE (Pack 46) | VB-Audio Software | Proprietary donationware / commercial license | **NO — PROHIBITED** | Never bundled or redistributed. Optional user-installed component obtained directly from VB-Audio under VB-Audio's own license. |
| `virtio-win-0.1.285.iso` (`NetKVM`, `vioserial`, `viogpudo`, `vgpusrv.exe`, `viogpuap.exe`) | Red Hat / Fedora virtio-win | Mixed open-source (BSD-3-Clause / Apache-2.0 / GPLv2 per driver) | **Fetched / user-supplied (pinned)** | Pinned by exact version and per-file SHA-256 in `cmd/cove-windows-tools`. Downloaded on the user's machine or supplied via `-virtio-iso`; Authenticode catalog signatures verified inside Windows before `pnputil /add-driver`. |
| `utm-guest-tools-0.1.276.iso` (`vdagent.exe`, `vdservice.exe`) | UTM / SPICE vdagent-win | GPL-2.0-or-later / LGPL-2.1 | **User-supplied (pinned)** | Pinned by exact ISO SHA-256 (`3acf5b77...`) and per-binary SHA-256 in `cmd/cove-windows-tools`. Never bundled into Cove's own release archives without corresponding GPLv2 source distribution. |

## Enforcement in Code

- `internal/windows.ValidateRedistributionName` rejects Windows 11 media
  (`.esd`, `install.wim`, `install*.swm`, `win11*.iso`, `windows*.iso`,
  `clientconsumer*`, `clientbusiness*`) and VB-CABLE filenames (`*vbcable*`,
  `*vb-cable*`, `*vb_cable*`) from any tools manifest or `cove-windows-tools`
  image build.
- `ToolsManifest.Validate` requires `redistribution_policy.no_windows_media: true`
  and `redistribution_policy.no_vb_cable: true`.
- `scripts/build-windows-tools.sh` defaults to `-tools-only` (Cove-owned
  artifacts only) unless the caller explicitly provides local pinned
  `COVE_VIRTIO_ISO` and `COVE_UTM_ISO` inputs for local recovery media.
- `cove up -windows` requires explicit acceptance of Microsoft Windows 11
  license terms via interactive prompt, `-accept-windows-license`, or
  `COVE_ACCEPT_WINDOWS_LICENSE=1`, and records a per-VM receipt in
  `<vmDir>/windows-license.json`.

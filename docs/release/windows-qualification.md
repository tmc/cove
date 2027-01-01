---
title: Windows Qualification and Release Criteria
description: Tested support matrix, executable qualification gates, repeatable test commands, and Preview/Beta/Production graduation criteria for Windows 11 ARM64 on cove.
icon: clipboard-check
---
# Windows Qualification and Release Criteria

This document defines the tested support matrix, executable qualification gates,
repeatable verification commands, and graduation criteria for Windows 11 ARM64
guests on `cove`. Untested gates are recorded as `NOT RUN` or `BLOCKED` and
never marked passed without recorded evidence.

## Tested support matrix

| Dimension | QEMU/HVF (`-windows-backend qemu`) | Apple VZ (`-windows-backend vz`) |
|---|---|---|
| Current release tier | **Beta (default, recommended)** | **Experimental / Preview (opt-in)** |
| Host architecture | Apple Silicon (`darwin/arm64`) | Apple Silicon (`darwin/arm64`) |
| Tested macOS host | macOS 14+ / 27.2.1 (26B131) | macOS 27.2.1 (26B131) on M4 Pro (single host) |
| Stock SIP verification | Verified (standard Homebrew QEMU + public signing) | **BLOCKED** — tested host ran custom SIP (`Debugging Restrictions: disabled`); stock SIP on >= 2 Apple Silicon generations not yet verified |
| Developer ID signed & notarized release | Supported | **NOT RUN** — clean-Mac notarized release check pending |
| Guest OS | Windows 11 Pro ARM64 (24H2) | Windows 11 Pro ARM64 (24H2, build 26100.4349 observed) |
| Pinned VirtIO drivers | `virtio-win-0.1.285.iso` | `virtio-win-0.1.285.iso` (`NetKVM`, `vioserial`, optional `viogpudo`/`vgpusrv`); `0.1.302` unqualified |
| SPICE clipboard tools | SPICE guest tools (opt-in target) | `utm-guest-tools-0.1.276.iso` (`vdservice.exe`, `vdagent.exe`, SHA-256 `3acf5b77...c817f`) |
| Display | Localhost VNC + `cove gui` or Cocoa | `cove-screen` + `cove vz-display` (1080p software fallback); native VirtIO `1920x1080` **BLOCKED** on upstream signed `viogpudo.sys` (`virtio-win/kvm-guest-drivers-windows` Issue #1720, PRs #1687/#1717: `SoftwareVirtioGpuRenderer::resource_unref` `0x1205` refusal leaves the `1024px` boot-resource stride stuck) |
| Audio | QEMU audio | Optional `cove-audio` over NAT (`VB-CABLE` Pack 46 licensed separately for disposable test VMs; VirtIO sound driver unverified) |
| Guest agent | `vz-agent` (SYSTEM daemon + user session) over localhost TCP forwards | `cove-screen` capture/input/confined transfer; pinned TLS to SYSTEM and user agents observed on a disposable VZ guest |
| Suspend / resume & snapshots | Unsupported (gated) | Unsupported (gated); stopped APFS `clone --linked` and `fork` supported |
| TPM 2.0 / Secure Boot | Bypassed in unattended install | No virtual TPM 2.0; bypassed in unattended install |

## Phase 2 integrated QA evidence ledger

Integrated QA on `windows-vz-clean` (`3787e14f`, 2026-12-21, physical Mac
`Mac16,8`, macOS `27.2.1` (`26B131`), custom SIP `Debugging Restrictions:
disabled`, ad-hoc signed with `cmd/cove/vz.entitlements`, ~18.8 GiB free on `/`)
recorded:

- **Automated gates (`tools/windows-qa/run-gates.sh`)**: `go build ./...`,
  `go vet ./...`, host `codesign` entitlement verification, Windows ARM64
  `CGO_ENABLED=0` build/vet/`go test -c` (`vz-agent.test.exe`,
  `cove-screen.test.exe`, `cove-audio.test.exe`, `internal/winclipboard`),
  targeted `-race` suites, and full `go test ./... -count=1` all **PASS**.
- **Reproducible ARM64 GOP shims (`scripts/build-windows-tools.sh` /
  `tools/windows-gop/build.sh --verify-reproducible`)**: **PASS**
  (`INSTALLED.EFI` `2b4be919...`, `SHIM.EFI` `c67f16de...`).
- **Support bundle redaction**: host `cove support bundle` **PASS** (redacted
  without screenshots).
- **Live disposable APFS clone smoke** (fresh `cp -c` clone of offline
  `target.img`, source inode/size/mtime verified unchanged before and after):
  Cycle 1 booted (`control_sock_ms=1034`, `pmu-selector=true,
  pmu-validated=true`, DHCP lease acquired, screenshot at 36.66s), but ACPI
  `request-stop` timed out at 45s and required forced `stop`. Cycle 2 (reusing
  `efi.nvram` after forced stop) exited early before the 35s screenshot probe.
  Live updated-guest E2E (TLS `ENDPOINT.JSON` + `vz-agent` + `install.ps1`
  upgrade/rollback), clean installs (`>= 30-40 GiB` free required), 24h soak,
  and multi-generation stock-SIP + Developer ID notarized + Windows
  Authenticode signing checks remain **BLOCKED** / **NOT RUN**.

**Tier readiness**: Preview tier gates are **PASS**; Beta and Production tiers
remain **BLOCKED** pending live updated-guest E2E, `>= 40 GiB` free disk space
for clean installs, `>= 2` stock-SIP Apple Silicon Macs, Developer ID
notarization, and Windows Authenticode signing.

Prior physical-Mac research evidence (`~/.vz/research/windows-vz-next-808e05ff`
and `~/.vz/research/windows-vz-reboot-20261220`, summarized in
[Windows VZ entitlements](../research/windows-vz-entitlements.md)) established:

- Single clean Windows 11 Pro ARM64 ESD install on macOS 27.2.1 (26B131) with
  public `com.apple.security.virtualization` entitlement and custom SIP reached
  1920x1080 desktop in 670s (first boot with updates) and 61s (subsequent cold
  boot).
- Disposable APFS clone + fresh EFI + private token reached 1920x1080 desktop
  in 19–25s on single runs; native VirtIO `viogpudo` cold boot reached desktop
  at 39s at 1024x768, while forcing 1920x1080 produced striped output.
- Native Windows ARM64 test binaries (`vz-agent`, `cove-screen`, `cove-audio`)
  passed in a disposable guest prior to this branch's Phase 1 changes.
- Stereo channel separation (997 Hz left / 1501 Hz right) verified via
  `cove-audio` + VB-CABLE Pack 46 up to host receiver input.

None of the long-horizon or multi-host production gates have been executed on
the integrated branch yet; their status remains `NOT RUN` or `BLOCKED` until
Phase 2 integrated QA and dedicated soak/hardware runs complete.

## Disposable desktop check, 2026-12-21 UTC

A Windows 11 ARM64 APFS clone with fresh EFI booted under the public
virtualization entitlement on macOS 27.2.1. A temporary receiver restricted
to the clone's DHCP address used the installed legacy screen agent to start
the TLS agent from read-only media. The guest IP matched the lease for the
clone's MAC and the receiver's established connections.

The host receiver was built from the merge of `14e9e0a6` and `effa5ecc`.
The guest tools and tests were rebuilt at `7f1659e2`. All three native
test binaries passed. The screen suite skipped ten opt-in or helper tests.
Desktop capture and key release passed separately with
`COVE_TEST_DESKTOP=1`. The agent suite included clipboard tests.

With the legacy receiver stopped, the permitted TLS receiver resumed
1920×1080 frames in 0.61 s after restart. A control-driven file round
trip completed by 0.85 s. A separate 1 MiB round trip matched SHA-256.
An interrupted host upload left no readable guest file and retry succeeded.
A parent-directory escape returned HTTP 403. Windows shut down from the
guest. The source disk inode, size and modification time were unchanged.

These are single-run observations. A newly signed host build at `7f1659e2`
reached the loopback status API but macOS queued guest connections pending
a firewall decision. The timing above excludes that build. The test used
foreground capture and did not qualify unattended provisioning, Windows
agent services, or release upgrades.

## Windows agent upgrade, 2026-12-21 Pacific

Two disposable Windows 11 ARM64 clones booted on macOS 27.2.1 with public
virtualization entitlements and custom SIP. On the first clone the daemon
updated from `effa5ecc` to `37f072cc`. The user task returned access denied.
Granting the task user read and execute access to the replacement executable
restored service. This run required manual intervention.

On a fresh clone with host `4a004d72`, the setup check ended before both
tasks started. Subsequent pinned TLS probes confirmed SYSTEM and interactive
user identities. The PowerShell launcher timed out after 30 seconds. A
read-only check found the old daemon and no completion marker before the
VM stopped. This run did not establish an unattended upgrade.

### Live retest with host `9590c3eb`

A third disposable clone reached the desktop with fresh EFI variables,
VirtIO serial, public virtualization entitlements and custom SIP. Setup
used manually staged FAT32 media, the generated agent install script and
the existing desktop capture agent. Unattended setup was outside this test.

**Agent upgrade passed.** After detaching the setup USB disk, one
`cove agent-upgrade -vm test` invocation updated `effa5ecc` (`561d2010b755`)
to the host build (`25d40f963d73`) without intervention. The completion
marker and daemon checksum matched. Both original TLS 1.3 pins matched
and authenticated commands returned SYSTEM and the interactive user.
The user had read and execute access to the binary. Only SYSTEM and
Administrators had access to the daemon token.

**Restart required recovery.** Windows restart stopped the VZ runner.
Relaunch with the existing EFI store stopped again. After moving the
stopped clone’s EFI store aside, a cold boot of the same disk restored
both roles with unchanged pins and the upgraded daemon hash. See the
[EFI recovery steps](../runbooks/windows-recovery.md). At final shutdown,
`ctl request-stop` timed out after 35 seconds. Windows shut down with
`shutdown /s /t 0`.

**Local guest-tools lifecycle passed.** Windows verified two unsigned
`cove-windows-tools -tools-only` images. The first used retained development
binaries from `effa5ecc`. The second used a separate Windows ARM64 build
at `9590c3eb`, so its daemon hash differs from the source upgrade above.

| Action | Daemon SHA-256 prefix | Observed result |
|---|---|---|
| Install | `561d2010b755` | Both tasks running |
| Upgrade | `498dadb8f0b7` | Previous version recorded as `effa5ecc` |
| Rollback | `561d2010b755` | Prior binaries and both agent roles restored |
| Uninstall | — | Both tasks, three executables and the tools directory removed |

After install, upgrade and rollback, both pinned roles executed commands.
After shutdown the host checked all nine recorded executable hashes against
the manifests. A published host and guest release transition remains untested.

Before retrying an interrupted upgrade, inspect
`C:\ProgramData\cove\upgrade-vz-agent.log`, both scheduled tasks and the
installed executable hash. Confirm the previous installer has exited.
Qualification requires a fresh unattended run with the matching completion
marker, replacement daemon checksum and a successful user command. Package
upgrade and rollback require separate testing.

## Windows VZ relaunch and shutdown, December 22–23, 2026

Both runs used disposable APFS clones, public virtualization entitlements
and ad-hoc signing on the same custom-SIP Mac. The source disk inode,
size and modification time were unchanged after each run.

On `7e50e3b8`, the first two boots reached the Windows desktop in 26.7 and
9.6 seconds. The third connected to the pinned agent in 8.1 seconds.
Cove reset the EFI store on both relaunches without operator intervention.
The native ARM64 agent suite reported 47 passes and two opt-in clipboard
skips. Windows shut down through the agent and ACPI in 4.5 and 4.8 seconds.
On the first shutdown the CLI timed out despite the clean exit because
the runner removed the control socket between status polls.

On `ae99f0c8`, the first boot reached the desktop using the existing capture
agent. We manually staged the new guest agent from a read-only FAT32 USB
disk, then detached it. On all three boots the daemon and user TLS 1.3
certificates matched the original pins. The daemon reported SHA-256 prefix
`79121f27d191`. Both relaunches used automatic EFI reset.

| Boot | `cove ctl request-stop --wait 35s` | Runner exit |
|---|---|---|
| Initial | Stopped in 6.61 s | 0 |
| First relaunch | Stopped in 5.93 s | 0 |
| Second relaunch | Stopped in 5.39 s | 0 |

Each command returned zero and printed `VM state: stopped`. Each runner
logged `method=agent+acpi`. These checks cover the shutdown wait fix.
The 100-cycle production gate also requires a connected TLS display
on every boot.

### Concurrent clones and rotation (2026-12-23)

On macOS 27.2.1 with custom SIP, the local ad-hoc build of `2fc392e4+dirty`
used only the public virtualization entitlement. We manually provisioned
two disposable APFS clones with independent display and agent credentials.
This exercises credential isolation after provisioning. Automatic credential
provisioning by `clone --linked` remains unverified.

Both receivers delivered 1920×1080 frames concurrently. The clones had
distinct disk inodes, MAC addresses, platform IDs and display sessions.
Simultaneous 8 KiB transfers to the same guest path returned the original
bytes on each clone. Each receiver rejected the other clone’s token (401).
The offline source inode, size and modification time stayed unchanged.

We rotated the second clone’s display and agent credentials, installed them
manually and repeated the concurrent transfer checks. The new pins matched,
and both SYSTEM and interactive commands succeeded. The old display token
and both stale and sibling agent tokens returned 401. A scan of seven host
logs found none of the nine raw tokens. The first clone reconnected after a
cold boot with its original pins.

The local binary also ran `version` and `doctor windows-vz` outside the
checkout with only system directories on PATH. Release checks still need
a notarized build and clean Macs. Signed Windows tool builds require
`osslsigncode` to verify each executable after signing.

### Local endurance trials (2026-12-23)

The first clean install used Microsoft’s Windows 11 ARM64 en-US consumer
ESD (26100.4349), selected Windows 11 Pro, and verified the catalog size
and SHA-1. The downloaded ESD’s SHA-256 was
`c01b6f474c772093159b63fb3a168d2666556b223d288f67efc37c4fbaeddd25`.
WinPE applied the disk in 313 seconds including media preparation. On
first boot, the pinned receiver showed a connected 1920×1080 desktop
747 seconds after starting the install. Keyboard input launched the
Windows shutdown command and the runner exited cleanly.

The initial endurance trial completed 15 cycles. Cycle 16 delivered an
interactive desktop in 19.755 seconds but exceeded the 35-second stop
wait. Windows later reported the prior shutdown as successful. The run
still failed because the harness could not confirm clean shutdown in time.
A second trial with a 120-second stop timeout failed on cycle 58. The
daemon connected after Cove had fallen back to ACPI, and Windows stayed
up. Cove now retries transient connection errors before sending a single
shutdown RPC. The CLI allows 20 seconds for acknowledgement before the
separate shutdown wait. A subsequent attempt timed out polling the local
display while other workloads ran.

### Isolated cold boots (2026-12-31)

The first post-restart attempt archived a stale EFI store and failed the
harness check. We left the archive in place and started a new series.
Session `winqa-20261231T120911Z-a6ae2500` completed 100 consecutive cycles
on a disposable APFS clone with the default GOP shim EFI reset policy.
The ad-hoc host build was `da70800a` with public virtualization entitlements.
The guest agent reported `2fc392e4`. The Mac ran custom SIP.

Every cycle fetched the input commands and sent a fresh 1920×1080 keyframe
over pinned TLS. The receiver measures input dequeue. The timing ends
before any independent readback of the Windows cursor position.
All 100 runner logs confirmed an agent shutdown request, ACPI signal and
clean stop. The shutdown wait was 120 seconds. The original offline disk’s
inode, size and modification time were unchanged.

| Measurement | p95 | Maximum |
|---|---|---|
| Launch to interactive desktop | 11.754 s | 20.005 s |
| Shutdown request through offline checks | 21.616 s | 40.545 s |

The retained `timings.jsonl` contains 200 samples and has SHA-256
`0e218d329aaf8f13536c4c86ff00ce091ffd83015c5fac3b12302a321ac3bafb`.

### Clean installs and input readback (2026-12-31)

All ten fresh disks reached a pinned 1920×1080 desktop on their first
launch after WinPE. The first four installs ran on December 23 and the
remaining six on December 31. All used the same local `2fc392e4+dirty`
installer and verified Windows 11 Pro media described above.

For each run we checked the WinPE log, `disk_applied` completion and at
least four live frames. Virtual keyboard input launched `shutdown /s /t 0`
in the guest. Both the installer and desktop runner exited cleanly.
Elapsed seconds from starting the installer to desktop were 747, 517,
685, 1182, 662, 641, 705, 695, 669 and 673 (median 679). A separate local
test loop performed the desktop checks before reclaiming each disk.

On the provisioned endurance clone we also sent pointer moves through
the pinned receiver. The interactive Windows agent read back the exact
requested positions (317, 243) and (1331, 769), then confirmed restoration
to (960, 540). This check ran separately from the 100-cycle timing series.

### Windows Update and restart recovery (2026-12-31)

Windows Update installed KB5127648 on the disposable endurance clone.
The Windows Update Agent returned result 2, HRESULT 0 and a pending
restart. Both the requested restart and a subsequent TrustedInstaller
restart ended the VZ process with `VZErrorDomain` code 1. Each required a
manual host relaunch. Windows logged successful prior shutdowns at both
boots. Unattended restart **failed**.

After the second relaunch, Windows reported build 26100.9711 (previously
26100.9445), KB5127648 installed and no pending reboot. The fallback
`BOOTAA64.EFI` and `bootmgfw-real.efi` hashes stayed the same.
`bootmgfw.efi` changed. The signed NetKVM driver remained at
100.101.104.28500. Both agent certificates matched their pins, the
daemon binary hash was unchanged, and the 1080p desktop and guest cursor
readback worked again.

The original host runner logged the two VZ failures but exited zero.
The integrated runner at `1c786a83` returned 1 on a separate guest
restart with the same VZ error. A development build of the fix returned
zero on explicit host stop and ordinary Windows shutdown. The generic
VZ error does not identify restart intent.

### Viewer memory (2026-12-31)

The original receiver reached a 165.6 GiB physical footprint. Its memory
map showed about 55 GiB each in CG Image, CoreAnimation and untagged
allocations. Host runner RSS alone did not capture this growth.

After adding a per-frame AppKit autorelease pool in `85b027ec`, we
replayed a 1920×1080 JPEG 1,200 times over pinned loopback TLS. The
receiver measured 135 MiB at each 100-frame sample and peaked at
168.7 MiB.

### Interrupted desktop soak (2026-12-31)

Session `winqa-20270101T015514Z-bb9029d6` reached the rebuilt receiver
at `1c786a83`. Windows reported both requested cursor positions before
the soak. Seven file round trips passed. Across 23 one-minute samples
starting about ten minutes into the test, the receiver reported
1920×1080, advancing frame presentation and zero reconnects. Its memory
footprint ranged from 126 to 152 MiB across 33 samples.

After 32 minutes 43 seconds of verified activity, the Mac entered idle
sleep on battery for 584 seconds. The next check exceeded the 15-second
monitoring limit and failed the run. The guest shut down cleanly.
This trial cannot establish 24-hour stability. Repeat the full test on
a powered host with an uninterrupted 24-hour window.

## Executable qualification gates

Gate IDs match `internal/winqa/gates.go` and `tools/windows-qa`. A gate with
zero observations or partial counts (for example 3/10 clean installs) never
evaluates to `PASS`.

| Gate ID | Min tier | Target | Current status |
|---|---|---|---|
| `build_and_vet` | Preview | `go build ./...`, `go vet ./...`, host `codesign` with `cmd/cove/vz.entitlements` | **PASS** (1/1 on `da70800a`, 2026-12-31) |
| `unit_and_race_tests` | Preview | `go test ./...` + targeted `-race` suites pass | **PASS** (1/1 on `da70800a`, 2026-12-31) |
| `windows_arm64_cross_compile` | Preview | `GOOS=windows GOARCH=arm64 CGO_ENABLED=0` build, vet, and `go test -c` | **PASS** (1/1 on `da70800a`, 2026-12-31, reproducible GOP shims checked separately) |
| `native_windows_guest_tests` | Beta | `vz-agent.test.exe`, `cove-screen.test.exe`, `cove-audio.test.exe` pass in guest | **PASS** (3/3 native binaries, see disposable desktop check) |
| `reconnect_under_5s` | Beta | Viewer and guest transport reconnect `< 5s` | **PASS** (one permitted receiver restart, frames and control by 0.85 s) |
| `byte_perfect_file_transfer` | Beta | SHA-256 match + interrupted transfer recovery + path confinement | **PASS** (1 MiB, interrupted upload and retry, traversal rejected) |
| `clone_isolation` | Beta | Concurrent APFS clones isolated; source disk inode/size/mtime unchanged | **PASS** (two manually provisioned clones, same-path transfers before and after rotation) |
| `credential_rotation` | Beta | Stale credentials rejected; rotated credentials accepted; zero log leaks | **PASS** (one manual rotation, both agent roles and display, seven host logs checked) |
| `release_upgrade_rollback` | Beta | Upgrade from prior release package and rollback cleanly | **BLOCKED** (local guest-tools lifecycle passed, prior published Windows package and host release transition still required) |
| `no_source_checkout` | Beta | Signed release binary runs outside git checkout with no Go toolchain | **BLOCKED** (local ad-hoc smoke passed, clean-Mac release test pending) |
| `clean_install_10x` | Production | `10/10` clean installs from verified Microsoft media | **PASS** (10/10 through first desktop and keyboard shutdown) |
| `cold_boot_shutdown_100x` | Production | `100/100` cold boot and clean shutdown cycles | **PASS** (100/100 on `da70800a`, 120-second stop wait) |
| `usable_desktop_p95_45s` | Production | Cold boot `p95 < 45s` to interactive 1080p desktop | **PASS** (11.754 s to input dequeue and fresh keyframe across 100 boots) |
| `soak_24h` | Production | `24h` continuous desktop soak without crash, hang, or leak | **FAIL** (host idle sleep interrupted monitoring after 32m43s) |
| `windows_update_reboot` | Production | EFI shim, drivers, and agent survive Windows Update reboot | **FAIL** (KB5127648 installed, desktop recovered after two manual relaunches) |
| `host_sleep_wake` | Production | Guest and viewer recover cleanly after macOS host sleep/wake | **BLOCKED** (requires dedicated host + `-allow-host-sleep`) |
| `stock_sip_multi_gen` | Production | `>= 2` stock-SIP Apple Silicon generations + notarized Developer ID build | **BLOCKED** (tested host is custom SIP `Mac16,8`, ad-hoc signed; requires `>= 2` stock-SIP Macs, Developer ID notarization, and Windows Authenticode cert) |

## Repeatable qualification commands

### 1. Host and Windows ARM64 build, vet, race, and codesign gates

Runs all compile, vet, unit, targeted `-race`, Windows ARM64 `CGO_ENABLED=0`
cross-compile/test-compile, and host `codesign` checks without leaving
binaries in the repository:

```bash
bash tools/windows-qa/run-gates.sh --artifacts-dir /tmp/cove-winqa-gates
```

### 2. Automated harness: gates and no-checkout smoke

```bash
go run ./tools/windows-qa \
  -artifacts-dir /tmp/cove-winqa \
  -scenarios gates-only
```

Each run creates a unique session directory (`/tmp/cove-winqa/winqa-<UTC>-<id>`)
containing `session.json`, `gates.json`, `report.md`, `timings.jsonl`, `logs/`,
and `screenshots/`.

### 3. Native Windows ARM64 guest tool tests (inside disposable guest)

After staging the compiled `*.test.exe` binaries from `run-gates.sh` into a
disposable Windows 11 ARM64 VM (never on a source image), run from PowerShell:

```powershell
.\run-guest-tests.ps1 -TestDir C:\Cove\tests -OutDir C:\Cove\test-results
# Optional clipboard roundtrip in a disposable logged-in desktop:
.\run-guest-tests.ps1 -TestDir C:\Cove\tests -OutDir C:\Cove\test-results -IncludeClipboard
```

### 4. Phase 2 disposable-clone E2E smoke (short run)

Never point `-source-disk` at an active VM; the harness verifies `lsof` offline
status, checks free disk space (`-min-free-gb`), creates a fresh APFS `cp -c`
clone with fresh EFI and private token, and verifies source inode/size/mtime
unchanged on exit:

```bash
go run ./tools/windows-qa \
  -artifacts-dir /tmp/cove-winqa \
  -source-disk "$HOME/.vz/research/windows-native-SehQUtFZ/target.img" \
  -scenarios build-gates,no-checkout-smoke,cold-boot,clone-isolation,reconnect,credential-rotation,file-transfer \
  -boot-cycles 3 \
  -min-free-gb 10
```

### 5. Full production qualification runs (long horizon)

The disk application test needs 40 GiB free before each cycle. It checks
the WinPE log and setup state before removing each stopped test VM. Use
`-keep-disposable` to retain them. The production gate also needs a usable
desktop on all ten first boots. The disk test alone leaves it blocked.

```bash
COVE_WINDOWS_SCREEN=/path/to/cove-screen.exe \
go run ./tools/windows-qa \
  -artifacts-dir /tmp/cove-winqa-install10 \
  -install-media "$HOME/Downloads/windows.esd" \
  -gop-shim /path/to/INSTALLED.EFI \
  -scenarios clean-install \
  -install-cycles 10
```

For the 100-cycle test, stop a disposable, provisioned VM and keep its
pinned `vz-display` receiver running. The test modifies the clone’s disk
and EFI store. Every cycle must deliver input and a new 1080p keyframe in
a fresh session and shut down cleanly. The p95 limit is 45 seconds.

```bash
go run ./tools/windows-qa \
  -artifacts-dir /tmp/cove-winqa-boot100 \
  -boot-vm-dir /path/to/stopped-disposable-vm -boot-vm-disposable \
  -shutdown-timeout 120s \
  -scenarios cold-boot \
  -boot-cycles 100
```

Run the 24-hour soak on a running disposable Windows VM with a pinned
`vz-display` receiver. The probe moves the pointer and writes a small file
in the guest transfer directory. It samples the VM runner’s memory every
five minutes. Review the samples in `timings.jsonl` for sustained growth.
Sample the receiver separately, including compressed memory. Runner RSS
alone cannot reveal a viewer leak. The caller owns shutdown of the VM
and receiver.

```bash
go run ./tools/windows-qa \
  -artifacts-dir /tmp/cove-winqa-soak24h \
  -soak-vm-dir /path/to/running-disposable-vm \
  -scenarios sustained-desktop \
  -soak-duration 24h
```

Host sleep/wake (dedicated physical Mac with scheduled wake):

```bash
go run ./tools/windows-qa \
  -artifacts-dir /tmp/cove-winqa-sleep \
  -source-disk /path/to/offline-installed.img \
  -scenarios host-sleep-wake \
  -allow-host-sleep
```

## Preview, Beta, and Production graduation criteria

Graduation is strictly cumulative and enforced by `winqa.TierSatisfied`:

- **Preview (experimental, opt-in)**:
  - All `preview` gates `PASS`: `build_and_vet`, `unit_and_race_tests`,
    `windows_arm64_cross_compile`.
  - Default backend remains `qemu`; Apple VZ stays opt-in (`-windows-backend vz`).
  - Known gaps (stock SIP, native 1080p VirtIO display, TPM 2.0) documented
    explicitly in release notes and `cove doctor`.
- **Beta (opt-in or recommended preview with recovery)**:
  - All `preview` + `beta` gates `PASS`: `native_windows_guest_tests`,
    `reconnect_under_5s`, `byte_perfect_file_transfer`, `clone_isolation`,
    `credential_rotation`, `release_upgrade_rollback`, `no_source_checkout`.
  - Zero plaintext tokens in URLs, argv, logs, or redacted support bundles.
  - Clipboard sharing opt-in across SPICE and viewer.
  - Independent security and release verification review completed with no
    open critical/high findings.
- **Production (default-eligible)**:
  - All `preview` + `beta` + `production` gates `PASS`: `clean_install_10x`
    (10/10), `cold_boot_shutdown_100x` (100/100), `usable_desktop_p95_45s`
    (p95 < 45s), `soak_24h` (24h), `windows_update_reboot`, `host_sleep_wake`,
    and `stock_sip_multi_gen` (>= 2 stock-SIP Apple Silicon generations with a
    Developer ID signed and notarized release binary on clean Macs with no
    source checkout or development toolchain).
  - Operational recovery runbook verified end-to-end.

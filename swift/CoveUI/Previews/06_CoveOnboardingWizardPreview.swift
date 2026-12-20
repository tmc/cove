import SwiftUI

internal struct CoveOnboardingWizardView: View {
    @State private var currentStep: WizardStep = .preset
    @State private var selectedPreset: CovePreset = .agentSandbox
    @State private var selectedImageID: String = "macos-15.4-ipsw"
    @State private var cpuCores: Double = 4
    @State private var memoryGB: Double = 8
    @State private var diskGB: Double = 64
    @State private var enableRosetta: Bool = true
    @State private var enableNestedVirt: Bool = false
    @State private var readOnlyWorkspaceMount: Bool = true
    @State private var isolateClipboard: Bool = true
    @State private var enableVZScript: Bool = true
    @State private var autoCheckpoint: Bool = true
    @State private var launched: Bool = false

    private let theme: CoveTheme = .deepHarbor

    var body: some View {
        VStack(spacing: 0) {
            wizardTitleBar
            doctorHostReadinessStrip

            HStack(alignment: .top, spacing: 16) {
                leftStepperRail
                    .frame(width: 282)
                activeStepPanel
                    .frame(maxWidth: .infinity, maxHeight: .infinity)
            }
            .padding(.horizontal, 20)
            .padding(.top, 14)
            .padding(.bottom, 12)

            wizardFooterBar
        }
        .frame(width: 1180, height: 760, alignment: .topLeading)
        .background(theme.canvas)
    }

    // MARK: - Title Bar

    private var wizardTitleBar: some View {
        HStack(spacing: 14) {
            CoveTrafficLights(active: true, theme: theme)

            HStack(spacing: 8) {
                ZStack {
                    RoundedRectangle(cornerRadius: 8, style: .continuous)
                        .fill(theme.accentContainer)
                        .overlay(
                            RoundedRectangle(cornerRadius: 8, style: .continuous)
                                .strokeBorder(theme.accentBorder, lineWidth: CoveStrokeWidth.subtle)
                        )
                    Image(systemName: "shield.lefthalf.filled")
                        .font(.system(size: 13, weight: .semibold))
                        .foregroundStyle(theme.accent)
                }
                .frame(width: 28, height: 28)

                VStack(alignment: .leading, spacing: 1) {
                    Text("Create a Safe Cove")
                        .font(.system(size: 15, weight: .semibold))
                        .foregroundStyle(theme.content)
                    Text("Guided VM provisioning with hardware isolation, VirtioFS boundaries, and instant APFS checkpoints")
                        .font(.system(size: 11))
                        .foregroundStyle(theme.contentSecondary)
                }
            }

            Spacer()

            HStack(spacing: 6) {
                CoveSafetyBadge("Sandboxed", style: .sandboxed, theme: theme)
                CoveSafetyBadge("APFS Clone", style: .checkpoint, theme: theme)
            }
        }
        .padding(.horizontal, 20)
        .frame(height: 54)
        .background(theme.surfaceSubtle)
        .overlay(alignment: .bottom) {
            Rectangle()
                .fill(theme.strokeSubtle)
                .frame(height: CoveStrokeWidth.hairline)
        }
    }

    // MARK: - cove doctor host Readiness Strip

    private var doctorHostReadinessStrip: some View {
        HStack(spacing: 10) {
            HStack(spacing: 6) {
                Image(systemName: "stethoscope")
                    .font(.system(size: 11, weight: .semibold))
                    .foregroundStyle(theme.accent)
                Text("cove doctor host")
                    .font(.system(size: 11, weight: .semibold, design: .monospaced))
                    .foregroundStyle(theme.content)
            }
            .padding(.horizontal, 9)
            .padding(.vertical, 4)
            .background(
                RoundedRectangle(cornerRadius: CoveCornerRadius.micro, style: .continuous)
                    .fill(theme.controlOnOverlay)
            )

            DoctorCheckBadge(label: "Apple Silicon", detail: "M4 Max", status: .ok, theme: theme)
            DoctorCheckBadge(label: "com.apple.security.virtualization", detail: "Entitled", status: .ok, theme: theme)
            DoctorCheckBadge(label: "IPSW Cache", detail: "15.4 · 14.2 GB", status: .ok, theme: theme)
            DoctorCheckBadge(label: "Rosetta 2", detail: "x86-64", status: .info, theme: theme)

            Spacer(minLength: 4)

            Text("4/4 passed")
                .font(.system(size: 10.5, weight: .medium, design: .monospaced))
                .foregroundStyle(theme.successOnContainer)
                .fixedSize()
        }
        .padding(.horizontal, 20)
        .frame(height: 44)
        .background(theme.surface)
        .overlay(alignment: .bottom) {
            Rectangle()
                .fill(theme.strokeSubtle)
                .frame(height: CoveStrokeWidth.hairline)
        }
    }

    // MARK: - Left Stepper & Live Manifest Rail

    private var leftStepperRail: some View {
        VStack(alignment: .leading, spacing: 14) {
            VStack(alignment: .leading, spacing: 8) {
                Text("PROVISIONING STEPS")
                    .font(.system(size: 10, weight: .semibold, design: .monospaced))
                    .foregroundStyle(theme.contentTertiary)
                    .padding(.horizontal, 4)

                ForEach(WizardStep.allCases) { step in
                    let isActive = step == currentStep
                    let isCompleted = step.rawValue < currentStep.rawValue
                    HStack(alignment: .top, spacing: 10) {
                        ZStack {
                            Circle()
                                .fill(isActive ? theme.accentSolid : (isCompleted ? theme.successContainer : theme.controlOnOverlay))
                                .overlay(
                                    Circle()
                                        .strokeBorder(isActive ? theme.accentBorder : (isCompleted ? theme.successBorder : theme.strokeSubtle), lineWidth: CoveStrokeWidth.subtle)
                                )
                            if isCompleted {
                                Image(systemName: "checkmark")
                                    .font(.system(size: 10, weight: .bold))
                                    .foregroundStyle(theme.successOnContainer)
                            } else {
                                Text("\(step.rawValue + 1)")
                                    .font(.system(size: 11, weight: .bold, design: .monospaced))
                                    .foregroundStyle(isActive ? theme.accentOnSolid : theme.contentSecondary)
                            }
                        }
                        .frame(width: 24, height: 24)

                        VStack(alignment: .leading, spacing: 2) {
                            Text(step.title)
                                .font(.system(size: 12, weight: isActive ? .semibold : .medium))
                                .foregroundStyle(isActive ? theme.content : theme.contentSecondary)
                            Text(step.subtitle)
                                .font(.system(size: 10))
                                .foregroundStyle(theme.contentTertiary)
                                .lineLimit(2)
                        }
                        Spacer(minLength: 2)
                    }
                    .padding(10)
                    .background(
                        RoundedRectangle(cornerRadius: CoveCornerRadius.compact, style: .continuous)
                            .fill(isActive ? theme.selection : theme.surface)
                    )
                    .overlay(
                        RoundedRectangle(cornerRadius: CoveCornerRadius.compact, style: .continuous)
                            .strokeBorder(isActive ? theme.accentBorder : theme.strokeSubtle, lineWidth: isActive ? CoveStrokeWidth.standard : CoveStrokeWidth.subtle)
                    )
                    .contentShape(RoundedRectangle(cornerRadius: CoveCornerRadius.compact, style: .continuous))
                    .onTapGesture {
                        currentStep = step
                    }
                }
            }

            // Live Manifest Summary
            VStack(alignment: .leading, spacing: 9) {
                HStack {
                    Text("COVE MANIFEST")
                        .font(.system(size: 10, weight: .semibold, design: .monospaced))
                        .foregroundStyle(theme.contentSecondary)
                    Spacer()
                    Text("v2.schema")
                        .font(.system(size: 9.5, design: .monospaced))
                        .foregroundStyle(theme.contentTertiary)
                }

                ManifestKeyValue(key: "Name", value: selectedPreset.defaultName, theme: theme)
                ManifestKeyValue(key: "Preset", value: selectedPreset.title, theme: theme)
                ManifestKeyValue(key: "Resources", value: "\(Int(cpuCores)) vCPU · \(Int(memoryGB)) GB · \(Int(diskGB)) GB", theme: theme)
                ManifestKeyValue(key: "VirtioFS", value: readOnlyWorkspaceMount ? "~/src (:ro isolated)" : "~/src (:rw scoped)", theme: theme)
                ManifestKeyValue(key: "Automation", value: enableVZScript ? "VZScript + vz-agentd" : "Manual console", theme: theme)
                ManifestKeyValue(key: "Rosetta", value: enableRosetta ? "x86-64 enabled" : "ARM64 native only", theme: theme)

                Rectangle()
                    .fill(theme.strokeSubtle)
                    .frame(height: CoveStrokeWidth.hairline)

                HStack {
                    Text("Estimated boot")
                        .font(.system(size: 10.5))
                        .foregroundStyle(theme.contentTertiary)
                    Spacer()
                    Text(selectedPreset.bootTime)
                        .font(.system(size: 11, weight: .semibold, design: .monospaced))
                        .foregroundStyle(theme.accent)
                }
            }
            .padding(12)
            .background(
                RoundedRectangle(cornerRadius: CoveCornerRadius.card, style: .continuous)
                    .fill(theme.surface)
            )
            .overlay(
                RoundedRectangle(cornerRadius: CoveCornerRadius.card, style: .continuous)
                    .strokeBorder(theme.strokeSubtle, lineWidth: CoveStrokeWidth.subtle)
            )
        }
    }

    // MARK: - Active Step Content

    @ViewBuilder
    private var activeStepPanel: some View {
        VStack(alignment: .leading, spacing: 14) {
            switch currentStep {
            case .preset:
                step1PresetAndImage
            case .hardware:
                step2HardwareAndRosetta
            case .boundary:
                step3VirtioFSAndSandbox
            case .provision:
                step4ProvisionAndLaunch
            }
        }
        .padding(18)
        .frame(maxWidth: .infinity, maxHeight: .infinity, alignment: .topLeading)
        .background(
            RoundedRectangle(cornerRadius: CoveCornerRadius.card, style: .continuous)
                .fill(theme.surface)
        )
        .overlay(
            RoundedRectangle(cornerRadius: CoveCornerRadius.card, style: .continuous)
                .strokeBorder(theme.strokeSubtle, lineWidth: CoveStrokeWidth.subtle)
        )
    }

    // MARK: Step 1 — Preset & OS Image

    private var step1PresetAndImage: some View {
        VStack(alignment: .leading, spacing: 14) {
            VStack(alignment: .leading, spacing: 3) {
                Text("1. Choose a Safety Preset & OS Image")
                    .font(.system(size: 16, weight: .semibold))
                    .foregroundStyle(theme.content)
                Text("Start from a hardened isolation profile tuned for coding agents, clean macOS builds, or ephemeral Linux CI.")
                    .font(.system(size: 11.5))
                    .foregroundStyle(theme.contentSecondary)
            }

            HStack(spacing: 12) {
                ForEach(CovePreset.allCases) { preset in
                    PresetSelectionCard(
                        preset: preset,
                        isSelected: preset == selectedPreset,
                        theme: theme
                    )
                    .onTapGesture {
                        selectedPreset = preset
                        cpuCores = Double(preset.defaultCPU)
                        memoryGB = Double(preset.defaultRAM)
                        diskGB = Double(preset.defaultDisk)
                        readOnlyWorkspaceMount = preset.defaultReadOnly
                        selectedImageID = preset.defaultImageID
                    }
                }
            }

            VStack(alignment: .leading, spacing: 8) {
                HStack {
                    Text("CACHED OS RESTORE IMAGES")
                        .font(.system(size: 10, weight: .semibold, design: .monospaced))
                        .foregroundStyle(theme.contentSecondary)
                    Spacer()
                    Text("~/Library/Caches/cove/images · APFS cloneable")
                        .font(.system(size: 10, design: .monospaced))
                        .foregroundStyle(theme.contentTertiary)
                }

                VStack(spacing: 7) {
                    ForEach(OSImageOption.samples) { image in
                        let isSelected = image.id == selectedImageID
                        HStack(spacing: 10) {
                            ZStack {
                                Circle()
                                    .strokeBorder(isSelected ? theme.accent : theme.stroke, lineWidth: 1.5)
                                    .frame(width: 15, height: 15)
                                if isSelected {
                                    Circle()
                                        .fill(theme.accent)
                                        .frame(width: 7, height: 7)
                                }
                            }
                            Image(systemName: image.icon)
                                .font(.system(size: 13, weight: .medium))
                                .foregroundStyle(isSelected ? theme.accent : theme.contentSecondary)
                                .frame(width: 18)
                            VStack(alignment: .leading, spacing: 1) {
                                Text(image.title)
                                    .font(.system(size: 12, weight: .semibold))
                                    .foregroundStyle(theme.content)
                                Text(image.subtitle)
                                    .font(.system(size: 10.5))
                                    .foregroundStyle(theme.contentSecondary)
                            }
                            Spacer()
                            Text(image.sizeLabel)
                                .font(.system(size: 10.5, design: .monospaced))
                                .foregroundStyle(theme.contentSecondary)
                            CoveSafetyBadge(image.cacheBadge, style: image.badgeStyle, theme: theme)
                        }
                        .padding(.horizontal, 12)
                        .padding(.vertical, 8.5)
                        .background(
                            RoundedRectangle(cornerRadius: CoveCornerRadius.compact, style: .continuous)
                                .fill(isSelected ? theme.selection : theme.surfaceSubtle)
                        )
                        .overlay(
                            RoundedRectangle(cornerRadius: CoveCornerRadius.compact, style: .continuous)
                                .strokeBorder(isSelected ? theme.accentBorder : theme.strokeSubtle, lineWidth: isSelected ? CoveStrokeWidth.standard : CoveStrokeWidth.subtle)
                        )
                        .contentShape(RoundedRectangle(cornerRadius: CoveCornerRadius.compact, style: .continuous))
                        .onTapGesture {
                            selectedImageID = image.id
                        }
                    }
                }
            }

            // Preview strip of default isolation & hardware posture for the selected preset
            HStack(spacing: 12) {
                PosturePreviewChip(icon: "cpu", label: "Hardware", value: "\(Int(cpuCores)) vCPU · \(Int(memoryGB)) GB RAM", theme: theme)
                PosturePreviewChip(icon: "lock.doc", label: "VirtioFS Boundary", value: readOnlyWorkspaceMount ? "Read-only :ro mount" : "Scoped :rw mount", theme: theme)
                PosturePreviewChip(icon: "terminal.fill", label: "VZScript Hook", value: enableVZScript ? "bootstrap.vzscript" : "Disabled", theme: theme)
                PosturePreviewChip(icon: "clock.arrow.circlepath", label: "Auto-Checkpoint", value: "Before first launch", theme: theme)
            }
        }
    }

    // MARK: Step 2 — Hardware & Rosetta

    private var step2HardwareAndRosetta: some View {
        VStack(alignment: .leading, spacing: 16) {
            VStack(alignment: .leading, spacing: 3) {
                Text("2. Hardware Allocation & Rosetta Runtime")
                    .font(.system(size: 16, weight: .semibold))
                    .foregroundStyle(theme.content)
                Text("Size CPU, memory ballooning, and APFS sparse disk while keeping host responsiveness protected.")
                    .font(.system(size: 11.5))
                    .foregroundStyle(theme.contentSecondary)
            }

            VStack(spacing: 14) {
                ScrubberSpecRow(
                    title: "Virtual CPU Cores",
                    valueText: "\(Int(cpuCores)) vCPU",
                    detail: "Host has 14 cores · 6 reserved for macOS host",
                    value: $cpuCores,
                    range: 2...10,
                    tint: theme.accent,
                    theme: theme
                )
                ScrubberSpecRow(
                    title: "Memory Allocation (Virtio Balloon)",
                    valueText: "\(Int(memoryGB)) GB",
                    detail: "Dynamic reclaim enabled under host pressure",
                    value: $memoryGB,
                    range: 4...32,
                    tint: theme.info,
                    theme: theme
                )
                ScrubberSpecRow(
                    title: "Sparse APFS Disk Volume",
                    valueText: "\(Int(diskGB)) GB",
                    detail: "Zero-copy APFS clones for instant checkpoints",
                    value: $diskGB,
                    range: 32...256,
                    tint: theme.success,
                    theme: theme
                )
            }

            HStack(spacing: 12) {
                WizardToggleCard(
                    icon: "arrow.triangle.2.circlepath",
                    title: "Rosetta 2 x86-64 Translation",
                    subtitle: "Mount Apple Rosetta directory share for x86-64 binaries inside Linux guests.",
                    isOn: $enableRosetta,
                    theme: theme
                )
                WizardToggleCard(
                    icon: "square.stack.3d.up",
                    title: "Nested Virtualization",
                    subtitle: "Expose EL2 hypervisor instructions on M3/M4 Apple Silicon hosts.",
                    isOn: $enableNestedVirt,
                    theme: theme
                )
            }
        }
    }

    // MARK: Step 3 — VirtioFS Boundary, VZScript & Sandbox

    private var step3VirtioFSAndSandbox: some View {
        VStack(alignment: .leading, spacing: 14) {
            VStack(alignment: .leading, spacing: 3) {
                Text("3. VirtioFS Boundary, VZScript & Sandbox")
                    .font(.system(size: 16, weight: .semibold))
                    .foregroundStyle(theme.content)
                Text("Define the exact host-to-guest boundary before the VM boots for the first time.")
                    .font(.system(size: 11.5))
                    .foregroundStyle(theme.contentSecondary)
            }

            HStack(spacing: 12) {
                WizardToggleCard(
                    icon: "lock.doc",
                    title: "Read-Only Workspace Mount (:ro)",
                    subtitle: "Expose ~/src/cove as /Volumes/cove read-only so guest agents cannot mutate host git trees.",
                    isOn: $readOnlyWorkspaceMount,
                    theme: theme
                )
                WizardToggleCard(
                    icon: "shield.lefthalf.filled",
                    title: "Strict Clipboard Isolation",
                    subtitle: "Block silent clipboard scraping; require explicit host paste confirmation.",
                    isOn: $isolateClipboard,
                    theme: theme
                )
            }

            HStack(spacing: 12) {
                WizardToggleCard(
                    icon: "scroll",
                    title: "Run VZScript Bootstrap",
                    subtitle: "Execute deterministic guest setup over vsock:4096 with structured step logs.",
                    isOn: $enableVZScript,
                    theme: theme
                )
                WizardToggleCard(
                    icon: "clock.arrow.circlepath",
                    title: "Baseline APFS Checkpoint",
                    subtitle: "Capture a clean-boot snapshot immediately after provisioning completes.",
                    isOn: $autoCheckpoint,
                    theme: theme
                )
            }

            VStack(alignment: .leading, spacing: 6) {
                Text("VZSCRIPT BOOTSTRAP PREVIEW")
                    .font(.system(size: 10, weight: .semibold, design: .monospaced))
                    .foregroundStyle(theme.contentTertiary)
                Text("wait-agent 30s && verify-mount /Volumes/cove ro && install-toolchain go1.24 && checkpoint clean-base")
                    .font(.system(size: 11.5, design: .monospaced))
                    .foregroundStyle(theme.consoleForeground)
                    .padding(10)
                    .frame(maxWidth: .infinity, alignment: .leading)
                    .background(
                        RoundedRectangle(cornerRadius: CoveCornerRadius.compact, style: .continuous)
                            .fill(theme.consoleBackground)
                    )
                    .overlay(
                        RoundedRectangle(cornerRadius: CoveCornerRadius.compact, style: .continuous)
                            .strokeBorder(theme.strokeSubtle, lineWidth: CoveStrokeWidth.subtle)
                    )
            }
        }
    }

    // MARK: Step 4 — Provision & Launch

    private var step4ProvisionAndLaunch: some View {
        VStack(alignment: .leading, spacing: 14) {
            VStack(alignment: .leading, spacing: 3) {
                Text("4. Review, Provision & Launch")
                    .font(.system(size: 16, weight: .semibold))
                    .foregroundStyle(theme.content)
                Text("Everything is verified against host entitlements and Apple Virtualization SLA limits.")
                    .font(.system(size: 11.5))
                    .foregroundStyle(theme.contentSecondary)
            }

            VStack(alignment: .leading, spacing: 8) {
                ProvisionCheckRow(step: "1", title: "Clone base APFS disk image", detail: "Zero-copy clone · < 0.2s", status: "Ready", theme: theme)
                ProvisionCheckRow(step: "2", title: "Attach VirtioFS boundary", detail: readOnlyWorkspaceMount ? "~/src/cove → /Volumes/cove (:ro)" : "~/src/cove → /Volumes/cove (:rw)", status: "Verified", theme: theme)
                ProvisionCheckRow(step: "3", title: "Boot Virtualization.framework guest", detail: "\(Int(cpuCores)) vCPU · \(Int(memoryGB)) GB · vmnet NAT", status: "Ready", theme: theme)
                ProvisionCheckRow(step: "4", title: "Execute VZScript & baseline checkpoint", detail: "vsock:4096 · snapshot clean-base", status: "Armed", theme: theme)
            }

            VStack(alignment: .leading, spacing: 6) {
                Text("EQUIVALENT CLI INVOCATION")
                    .font(.system(size: 10, weight: .semibold, design: .monospaced))
                    .foregroundStyle(theme.contentTertiary)
                Text("$ cove create \(selectedPreset.defaultName) --preset \(selectedPreset.cliSlug) --cpus \(Int(cpuCores)) --ram \(Int(memoryGB))G \(readOnlyWorkspaceMount ? "--ro-mount ~/src/cove" : "--rw-mount ~/src/cove")")
                    .font(.system(size: 11, design: .monospaced))
                    .foregroundStyle(theme.accentOnContainer)
                    .padding(11)
                    .frame(maxWidth: .infinity, alignment: .leading)
                    .background(
                        RoundedRectangle(cornerRadius: CoveCornerRadius.compact, style: .continuous)
                            .fill(theme.consoleBackground)
                    )
                    .overlay(
                        RoundedRectangle(cornerRadius: CoveCornerRadius.compact, style: .continuous)
                            .strokeBorder(theme.accentBorder, lineWidth: CoveStrokeWidth.subtle)
                    )
            }

            if launched {
                HStack(spacing: 8) {
                    Image(systemName: "checkmark.seal.fill")
                        .foregroundStyle(theme.success)
                    Text("Provisioning queued on coved.sock — booting \(selectedPreset.defaultName)...")
                        .font(.system(size: 11.5, weight: .medium))
                        .foregroundStyle(theme.successOnContainer)
                }
                .padding(10)
                .frame(maxWidth: .infinity, alignment: .leading)
                .background(RoundedRectangle(cornerRadius: CoveCornerRadius.compact, style: .continuous).fill(theme.successContainer))
                .overlay(RoundedRectangle(cornerRadius: CoveCornerRadius.compact, style: .continuous).strokeBorder(theme.successBorder, lineWidth: CoveStrokeWidth.subtle))
            }
        }
    }

    // MARK: - Footer Bar

    private var wizardFooterBar: some View {
        HStack(spacing: 12) {
            Text("Cancel")
                .font(.system(size: 12, weight: .medium))
                .foregroundStyle(theme.contentSecondary)
                .padding(.horizontal, 14)
                .padding(.vertical, 7)
                .background(RoundedRectangle(cornerRadius: CoveCornerRadius.compact, style: .continuous).fill(theme.control))
                .overlay(RoundedRectangle(cornerRadius: CoveCornerRadius.compact, style: .continuous).strokeBorder(theme.strokeSubtle, lineWidth: CoveStrokeWidth.subtle))

            Spacer()

            HStack(spacing: 6) {
                ForEach(WizardStep.allCases) { step in
                    Capsule(style: .continuous)
                        .fill(step == currentStep ? theme.accent : theme.controlOnOverlay)
                        .frame(width: step == currentStep ? 22 : 7, height: 5)
                }
                Text("Step \(currentStep.rawValue + 1) of 4")
                    .font(.system(size: 11, weight: .medium, design: .monospaced))
                    .foregroundStyle(theme.contentSecondary)
                    .padding(.leading, 6)
            }

            Spacer()

            if currentStep.rawValue > 0 {
                Text("Back")
                    .font(.system(size: 12, weight: .medium))
                    .foregroundStyle(theme.content)
                    .padding(.horizontal, 14)
                    .padding(.vertical, 7)
                    .background(RoundedRectangle(cornerRadius: CoveCornerRadius.compact, style: .continuous).fill(theme.controlOnOverlay))
                    .overlay(RoundedRectangle(cornerRadius: CoveCornerRadius.compact, style: .continuous).strokeBorder(theme.stroke, lineWidth: CoveStrokeWidth.subtle))
                    .onTapGesture {
                        if let prev = WizardStep(rawValue: currentStep.rawValue - 1) {
                            currentStep = prev
                        }
                    }
            }

            HStack(spacing: 6) {
                Text(currentStep == .provision ? "Provision & Launch Cove" : "Continue")
                    .font(.system(size: 12, weight: .semibold))
                Image(systemName: currentStep == .provision ? "play.fill" : "arrow.right")
                    .font(.system(size: 10.5, weight: .bold))
            }
            .foregroundStyle(theme.accentOnSolid)
            .padding(.horizontal, 16)
            .padding(.vertical, 7.5)
            .background(RoundedRectangle(cornerRadius: CoveCornerRadius.compact, style: .continuous).fill(theme.accentSolid))
            .contentShape(RoundedRectangle(cornerRadius: CoveCornerRadius.compact, style: .continuous))
            .onTapGesture {
                if let next = WizardStep(rawValue: currentStep.rawValue + 1) {
                    currentStep = next
                } else {
                    launched = true
                }
            }
        }
        .padding(.horizontal, 20)
        .frame(height: 56)
        .background(theme.surfaceSubtle)
        .overlay(alignment: .top) {
            Rectangle()
                .fill(theme.strokeSubtle)
                .frame(height: CoveStrokeWidth.hairline)
        }
    }
}

// MARK: - Private Models & Subviews

private enum WizardStep: Int, CaseIterable, Identifiable {
    case preset = 0
    case hardware = 1
    case boundary = 2
    case provision = 3

    var id: Int { rawValue }

    var title: String {
        switch self {
        case .preset: return "Preset & OS Image"
        case .hardware: return "Hardware & Rosetta"
        case .boundary: return "VirtioFS, VZScript & Sandbox"
        case .provision: return "Provision & Launch"
        }
    }

    var subtitle: String {
        switch self {
        case .preset: return "Safety profile and restore image"
        case .hardware: return "vCPU, balloon RAM, Rosetta x86-64"
        case .boundary: return ":ro mounts, clipboard, VZScript"
        case .provision: return "APFS clone and verified boot"
        }
    }
}

private enum CovePreset: String, CaseIterable, Identifiable {
    case agentSandbox
    case cleanDevMacOS
    case ephemeralLinuxCI

    var id: String { rawValue }

    var title: String {
        switch self {
        case .agentSandbox: return "Isolated Agent Sandbox"
        case .cleanDevMacOS: return "Clean Dev macOS"
        case .ephemeralLinuxCI: return "Ephemeral Linux CI"
        }
    }

    var cliSlug: String {
        switch self {
        case .agentSandbox: return "agent-sandbox"
        case .cleanDevMacOS: return "dev-macos"
        case .ephemeralLinuxCI: return "linux-ci"
        }
    }

    var defaultName: String {
        switch self {
        case .agentSandbox: return "agent-sandbox-02"
        case .cleanDevMacOS: return "dev-sequoia-02"
        case .ephemeralLinuxCI: return "ci-runner-arm64"
        }
    }

    var icon: String {
        switch self {
        case .agentSandbox: return "shield.lefthalf.filled"
        case .cleanDevMacOS: return "laptopcomputer"
        case .ephemeralLinuxCI: return "terminal.fill"
        }
    }

    var description: String {
        switch self {
        case .agentSandbox: return "Hardened guest for autonomous coding agents with :ro workspace mounts and auto-checkpoints."
        case .cleanDevMacOS: return "Fresh macOS 15.4 workstation for Xcode builds, signing tests, and clean-room verification."
        case .ephemeralLinuxCI: return "Fast-boot Ubuntu 24.04 ARM64 + Rosetta x86-64 runner that resets to APFS base on exit."
        }
    }

    var badgeText: String {
        switch self {
        case .agentSandbox: return "Agent VM"
        case .cleanDevMacOS: return "Sandboxed"
        case .ephemeralLinuxCI: return "Rosetta x86-64"
        }
    }

    var badgeStyle: CoveSafetyBadge.Style {
        switch self {
        case .agentSandbox: return .agentVM
        case .cleanDevMacOS: return .sandboxed
        case .ephemeralLinuxCI: return .rosetta
        }
    }

    var defaultCPU: Int {
        switch self {
        case .agentSandbox: return 4
        case .cleanDevMacOS: return 6
        case .ephemeralLinuxCI: return 4
        }
    }

    var defaultRAM: Int {
        switch self {
        case .agentSandbox: return 8
        case .cleanDevMacOS: return 16
        case .ephemeralLinuxCI: return 6
        }
    }

    var defaultDisk: Int {
        switch self {
        case .agentSandbox: return 64
        case .cleanDevMacOS: return 128
        case .ephemeralLinuxCI: return 32
        }
    }

    var defaultReadOnly: Bool {
        switch self {
        case .agentSandbox: return true
        case .cleanDevMacOS: return false
        case .ephemeralLinuxCI: return true
        }
    }

    var defaultImageID: String {
        switch self {
        case .agentSandbox, .cleanDevMacOS: return "macos-15.4-ipsw"
        case .ephemeralLinuxCI: return "ubuntu-24.04-arm64"
        }
    }

    var bootTime: String {
        switch self {
        case .agentSandbox: return "~8.4s"
        case .cleanDevMacOS: return "~9.2s"
        case .ephemeralLinuxCI: return "~2.1s"
        }
    }
}

private struct OSImageOption: Identifiable {
    let id: String
    let title: String
    let subtitle: String
    let sizeLabel: String
    let icon: String
    let cacheBadge: String
    let badgeStyle: CoveSafetyBadge.Style

    static let samples: [OSImageOption] = [
        OSImageOption(
            id: "macos-15.4-ipsw",
            title: "macOS Sequoia 15.4 (24E248)",
            subtitle: "Signed Apple IPSW · Pre-warmed APFS golden base with vz-agentd",
            sizeLabel: "14.2 GB",
            icon: "apple.logo",
            cacheBadge: "Cached Local",
            badgeStyle: .sandboxed
        ),
        OSImageOption(
            id: "ubuntu-24.04-arm64",
            title: "Ubuntu 24.04.2 LTS Server (ARM64 + Rosetta)",
            subtitle: "Cloud-init kernel + VirtioFS rootfs · binfmt_misc x86-64 ready",
            sizeLabel: "1.8 GB",
            icon: "server.rack",
            cacheBadge: "Rosetta x86-64",
            badgeStyle: .rosetta
        ),
        OSImageOption(
            id: "debian-12-minimal",
            title: "Debian 12 Bookworm Minimal (ARM64)",
            subtitle: "Ultra-lean 620 MB sandbox image for rapid ephemeral CLI builds",
            sizeLabel: "620 MB",
            icon: "shippingbox",
            cacheBadge: "Fast Boot",
            badgeStyle: .checkpoint
        ),
    ]
}

private enum DoctorStatus {
    case ok
    case info
}

private struct DoctorCheckBadge: View {
    let label: String
    let detail: String
    let status: DoctorStatus
    let theme: CoveTheme

    var body: some View {
        let fg = status == .ok ? theme.successOnContainer : theme.infoOnContainer
        let bg = status == .ok ? theme.successContainer : theme.infoContainer
        let border = status == .ok ? theme.successBorder : theme.infoBorder

        HStack(spacing: 5) {
            Image(systemName: status == .ok ? "checkmark.circle.fill" : "info.circle.fill")
                .font(.system(size: 10, weight: .semibold))
                .foregroundStyle(fg)
            Text(label)
                .font(.system(size: 10.5, weight: .semibold))
                .foregroundStyle(theme.content)
            Text(detail)
                .font(.system(size: 10, design: .monospaced))
                .foregroundStyle(fg)
        }
        .padding(.horizontal, 8.5)
        .padding(.vertical, 4)
        .background(Capsule(style: .continuous).fill(bg))
        .overlay(Capsule(style: .continuous).strokeBorder(border, lineWidth: CoveStrokeWidth.subtle))
        .fixedSize()
    }
}

private struct PresetSelectionCard: View {
    let preset: CovePreset
    let isSelected: Bool
    let theme: CoveTheme

    var body: some View {
        VStack(alignment: .leading, spacing: 9) {
            HStack {
                ZStack {
                    RoundedRectangle(cornerRadius: 8, style: .continuous)
                        .fill(isSelected ? theme.accentContainer : theme.controlOnOverlay)
                    Image(systemName: preset.icon)
                        .font(.system(size: 13.5, weight: .semibold))
                        .foregroundStyle(isSelected ? theme.accent : theme.contentSecondary)
                }
                .frame(width: 30, height: 30)

                Spacer()

                CoveSafetyBadge(preset.badgeText, style: preset.badgeStyle, theme: theme)
            }

            Text(preset.title)
                .font(.system(size: 13.5, weight: .semibold))
                .foregroundStyle(theme.content)

            Text(preset.description)
                .font(.system(size: 11))
                .foregroundStyle(theme.contentSecondary)
                .fixedSize(horizontal: false, vertical: true)
                .lineLimit(3)

            Spacer(minLength: 2)

            HStack {
                Text("\(preset.defaultCPU) vCPU · \(preset.defaultRAM) GB")
                    .font(.system(size: 10, weight: .medium, design: .monospaced))
                    .foregroundStyle(theme.contentTertiary)
                Spacer()
                Text(preset.defaultReadOnly ? "VirtioFS :ro" : "VirtioFS :rw")
                    .font(.system(size: 10, weight: .semibold, design: .monospaced))
                    .foregroundStyle(preset.defaultReadOnly ? theme.infoOnContainer : theme.warningOnContainer)
            }
        }
        .padding(13)
        .frame(maxWidth: .infinity, minHeight: 164, maxHeight: 164, alignment: .topLeading)
        .background(
            RoundedRectangle(cornerRadius: CoveCornerRadius.card, style: .continuous)
                .fill(isSelected ? theme.selection : theme.surfaceSubtle)
        )
        .overlay(
            RoundedRectangle(cornerRadius: CoveCornerRadius.card, style: .continuous)
                .strokeBorder(isSelected ? theme.accentBorder : theme.strokeSubtle, lineWidth: isSelected ? CoveStrokeWidth.standard : CoveStrokeWidth.subtle)
        )
        .contentShape(RoundedRectangle(cornerRadius: CoveCornerRadius.card, style: .continuous))
    }
}

private struct ManifestKeyValue: View {
    let key: String
    let value: String
    let theme: CoveTheme

    var body: some View {
        HStack {
            Text(key)
                .font(.system(size: 10.5))
                .foregroundStyle(theme.contentTertiary)
            Spacer(minLength: 6)
            Text(value)
                .font(.system(size: 10.5, weight: .medium, design: .monospaced))
                .foregroundStyle(theme.content)
                .lineLimit(1)
        }
    }
}

private struct PosturePreviewChip: View {
    let icon: String
    let label: String
    let value: String
    let theme: CoveTheme

    var body: some View {
        HStack(spacing: 8) {
            Image(systemName: icon)
                .font(.system(size: 12, weight: .semibold))
                .foregroundStyle(theme.accent)
            VStack(alignment: .leading, spacing: 1) {
                Text(label)
                    .font(.system(size: 9.5, weight: .medium))
                    .foregroundStyle(theme.contentTertiary)
                Text(value)
                    .font(.system(size: 10.5, weight: .semibold, design: .monospaced))
                    .foregroundStyle(theme.content)
                    .lineLimit(1)
            }
        }
        .padding(.horizontal, 10)
        .padding(.vertical, 8)
        .frame(maxWidth: .infinity, alignment: .leading)
        .background(
            RoundedRectangle(cornerRadius: CoveCornerRadius.compact, style: .continuous)
                .fill(theme.surfaceSubtle)
        )
        .overlay(
            RoundedRectangle(cornerRadius: CoveCornerRadius.compact, style: .continuous)
                .strokeBorder(theme.strokeSubtle, lineWidth: CoveStrokeWidth.subtle)
        )
    }
}

private struct ScrubberSpecRow: View {
    let title: String
    let valueText: String
    let detail: String
    @Binding var value: Double
    let range: ClosedRange<Double>
    let tint: Color
    let theme: CoveTheme

    var body: some View {
        VStack(alignment: .leading, spacing: 6) {
            HStack {
                Text(title)
                    .font(.system(size: 12.5, weight: .semibold))
                    .foregroundStyle(theme.content)
                Spacer()
                Text(valueText)
                    .font(.system(size: 12.5, weight: .bold, design: .monospaced))
                    .foregroundStyle(tint)
            }
            CoveScrubber(value: $value, range: range, theme: theme, tint: tint)
            Text(detail)
                .font(.system(size: 10.5))
                .foregroundStyle(theme.contentTertiary)
        }
        .padding(12)
        .background(RoundedRectangle(cornerRadius: CoveCornerRadius.compact, style: .continuous).fill(theme.surfaceSubtle))
        .overlay(RoundedRectangle(cornerRadius: CoveCornerRadius.compact, style: .continuous).strokeBorder(theme.strokeSubtle, lineWidth: CoveStrokeWidth.subtle))
    }
}

private struct WizardToggleCard: View {
    let icon: String
    let title: String
    let subtitle: String
    @Binding var isOn: Bool
    let theme: CoveTheme

    var body: some View {
        HStack(alignment: .top, spacing: 10) {
            Image(systemName: icon)
                .font(.system(size: 13, weight: .semibold))
                .foregroundStyle(isOn ? theme.accent : theme.contentSecondary)
                .frame(width: 22, height: 22)
            VStack(alignment: .leading, spacing: 3) {
                Text(title)
                    .font(.system(size: 12, weight: .semibold))
                    .foregroundStyle(theme.content)
                Text(subtitle)
                    .font(.system(size: 10.5))
                    .foregroundStyle(theme.contentSecondary)
                    .fixedSize(horizontal: false, vertical: true)
            }
            Spacer(minLength: 6)
            CoveCapsuleSwitch(isOn: $isOn, theme: theme)
        }
        .padding(12)
        .frame(maxWidth: .infinity, alignment: .topLeading)
        .background(RoundedRectangle(cornerRadius: CoveCornerRadius.compact, style: .continuous).fill(theme.surfaceSubtle))
        .overlay(RoundedRectangle(cornerRadius: CoveCornerRadius.compact, style: .continuous).strokeBorder(isOn ? theme.accentBorder : theme.strokeSubtle, lineWidth: CoveStrokeWidth.subtle))
    }
}

private struct ProvisionCheckRow: View {
    let step: String
    let title: String
    let detail: String
    let status: String
    let theme: CoveTheme

    var body: some View {
        HStack(spacing: 10) {
            Text(step)
                .font(.system(size: 10.5, weight: .bold, design: .monospaced))
                .foregroundStyle(theme.accentOnContainer)
                .frame(width: 22, height: 22)
                .background(Circle().fill(theme.accentContainer))
            VStack(alignment: .leading, spacing: 1) {
                Text(title)
                    .font(.system(size: 12, weight: .semibold))
                    .foregroundStyle(theme.content)
                Text(detail)
                    .font(.system(size: 10.5, design: .monospaced))
                    .foregroundStyle(theme.contentSecondary)
            }
            Spacer()
            CoveSafetyBadge(status, style: .sandboxed, theme: theme)
        }
        .padding(.horizontal, 12)
        .padding(.vertical, 9)
        .background(RoundedRectangle(cornerRadius: CoveCornerRadius.compact, style: .continuous).fill(theme.surfaceSubtle))
        .overlay(RoundedRectangle(cornerRadius: CoveCornerRadius.compact, style: .continuous).strokeBorder(theme.strokeSubtle, lineWidth: CoveStrokeWidth.subtle))
    }
}

#Preview("06 Cove Onboarding Wizard") {
    CoveOnboardingWizardView()
}

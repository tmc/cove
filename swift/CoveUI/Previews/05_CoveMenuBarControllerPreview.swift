import SwiftUI

internal struct CoveMenuBarControllerView: View {
    @State private var selectedVMID: String = "agent-sandbox-01"
    @State private var activeFilter: MenuFilter = .all
    @State private var lastActionMessage: String = "Ready · coved.sock connected (0.4 ms)"
    @State private var autoCheckpointBeforeAgent: Bool = true
    @State private var showIPInMenuBar: Bool = true
    @State private var pauseIdleOnBattery: Bool = false

    private let theme: CoveTheme = .deepHarbor

    private var filteredVMs: [MenuBarVMItem] {
        switch activeFilter {
        case .all: return MenuBarVMItem.samples
        case .running: return MenuBarVMItem.samples.filter { $0.state == .running }
        case .paused: return MenuBarVMItem.samples.filter { $0.state != .running }
        }
    }

    private var selectedVM: MenuBarVMItem {
        MenuBarVMItem.samples.first { $0.id == selectedVMID } ?? MenuBarVMItem.samples[0]
    }

    var body: some View {
        ZStack(alignment: .top) {
            desktopBackdrop

            VStack(spacing: 0) {
                macOSMenuBar
                popoverAndCompanionStage
            }
        }
        .frame(width: 1180, height: 760, alignment: .topLeading)
        .background(theme.canvas)
    }

    // MARK: - Backdrop

    private var desktopBackdrop: some View {
        ZStack {
            LinearGradient(
                colors: [
                    theme.canvas,
                    Color(.displayP3, red: 0.022, green: 0.056, blue: 0.095, opacity: 1.0),
                    Color(.displayP3, red: 0.018, green: 0.044, blue: 0.076, opacity: 1.0),
                ],
                startPoint: .topLeading,
                endPoint: .bottomTrailing
            )
            RadialGradient(
                colors: [
                    theme.accent.opacity(0.11),
                    theme.info.opacity(0.04),
                    Color.clear,
                ],
                center: UnitPoint(x: 0.78, y: 0.12),
                startRadius: 20,
                endRadius: 520
            )
            RadialGradient(
                colors: [
                    theme.info.opacity(0.08),
                    Color.clear,
                ],
                center: UnitPoint(x: 0.18, y: 0.82),
                startRadius: 20,
                endRadius: 460
            )
        }
    }

    // MARK: - macOS Menu Bar (NSStatusItem Anchor)

    private var macOSMenuBar: some View {
        HStack(spacing: 14) {
            HStack(spacing: 14) {
                Image(systemName: "apple.logo")
                    .font(.system(size: 12.5, weight: .semibold))
                    .foregroundStyle(theme.content)
                Text("Cove")
                    .font(.system(size: 12.5, weight: .bold))
                    .foregroundStyle(theme.content)
                ForEach(["Fleet", "Machine", "Snapshots", "Isolation", "Window", "Help"], id: \.self) { item in
                    Text(item)
                        .font(.system(size: 12, weight: .regular))
                        .foregroundStyle(theme.contentSecondary)
                }
            }

            Spacer(minLength: 12)

            HStack(spacing: 12) {
                if showIPInMenuBar {
                    Text("192.168.64.14")
                        .font(.system(size: 10.5, weight: .medium, design: .monospaced))
                        .foregroundStyle(theme.contentTertiary)
                }

                // Active Cove NSStatusItem anchor pill
                HStack(spacing: 5) {
                    Image(systemName: "shield.lefthalf.filled")
                        .font(.system(size: 11, weight: .semibold))
                        .foregroundStyle(theme.accent)
                    Text("2/2")
                        .font(.system(size: 10.5, weight: .semibold, design: .monospaced))
                        .foregroundStyle(theme.accentOnContainer)
                    Circle()
                        .fill(theme.success)
                        .frame(width: 5.5, height: 5.5)
                }
                .padding(.horizontal, 8)
                .padding(.vertical, 3)
                .background(
                    RoundedRectangle(cornerRadius: CoveCornerRadius.micro, style: .continuous)
                        .fill(theme.accentContainer)
                )
                .overlay(
                    RoundedRectangle(cornerRadius: CoveCornerRadius.micro, style: .continuous)
                        .strokeBorder(theme.accentBorder, lineWidth: CoveStrokeWidth.subtle)
                )

                Image(systemName: "wifi")
                    .font(.system(size: 11.5, weight: .medium))
                    .foregroundStyle(theme.contentSecondary)
                Image(systemName: "battery.100percent")
                    .font(.system(size: 12, weight: .medium))
                    .foregroundStyle(theme.contentSecondary)
                Image(systemName: "magnifyingglass")
                    .font(.system(size: 11.5, weight: .medium))
                    .foregroundStyle(theme.contentSecondary)
                Text("Sat Nov 28  12:35 PM")
                    .font(.system(size: 11.5, weight: .medium))
                    .foregroundStyle(theme.content)
            }
        }
        .padding(.horizontal, 16)
        .frame(height: 28)
        .background(theme.surfaceSubtle.opacity(0.92))
        .overlay(alignment: .bottom) {
            Rectangle()
                .fill(theme.strokeSubtle)
                .frame(height: CoveStrokeWidth.hairline)
        }
    }

    // MARK: - Main Stage

    private var popoverAndCompanionStage: some View {
        HStack(alignment: .top, spacing: 20) {
            companionFleetColumn
                .frame(width: 676)

            floatingPopoverColumn
                .frame(width: 444)
        }
        .padding(.horizontal, 20)
        .padding(.top, 8)
        .padding(.bottom, 18)
        .frame(maxWidth: .infinity, maxHeight: .infinity, alignment: .top)
    }

    // MARK: - Left Companion Column (Host SLA + Selected VM Quick Actions + Global Controls)

    private var companionFleetColumn: some View {
        VStack(alignment: .leading, spacing: 14) {
            companionHeaderStrip
            hostSLACard
            selectedVMQuickActionsCard
            globalMenuBarPreferencesCard
        }
        .padding(.top, 10)
    }

    private var companionHeaderStrip: some View {
        HStack(spacing: 10) {
            ZStack {
                RoundedRectangle(cornerRadius: CoveCornerRadius.compact, style: .continuous)
                    .fill(theme.accentContainer)
                    .overlay(
                        RoundedRectangle(cornerRadius: CoveCornerRadius.compact, style: .continuous)
                            .strokeBorder(theme.accentBorder, lineWidth: CoveStrokeWidth.subtle)
                    )
                Image(systemName: "menubar.rectangle")
                    .font(.system(size: 14, weight: .semibold))
                    .foregroundStyle(theme.accent)
            }
            .frame(width: 34, height: 34)

            VStack(alignment: .leading, spacing: 2) {
                HStack(spacing: 8) {
                    Text("Cove Menu Bar Controller")
                        .font(.system(size: 15.5, weight: .semibold))
                        .foregroundStyle(theme.content)
                    Text("NSStatusItem · 16.5pt Glass Popover")
                        .font(.system(size: 10.5, weight: .medium, design: .monospaced))
                        .foregroundStyle(theme.accentOnContainer)
                        .padding(.horizontal, 7)
                        .padding(.vertical, 2)
                        .background(Capsule(style: .continuous).fill(theme.accentContainer))
                        .overlay(Capsule(style: .continuous).strokeBorder(theme.accentBorder, lineWidth: CoveStrokeWidth.subtle))
                }
                Text("Zero-window-clutter fleet control anchored to the macOS menu bar with instant isolation and checkpoint actions.")
                    .font(.system(size: 11.5))
                    .foregroundStyle(theme.contentSecondary)
                    .lineLimit(1)
            }

            Spacer(minLength: 4)
        }
        .frame(height: 40)
    }

    private var hostSLACard: some View {
        VStack(alignment: .leading, spacing: 12) {
            HStack {
                HStack(spacing: 7) {
                    Circle()
                        .fill(theme.success)
                        .frame(width: 7, height: 7)
                    Text("HOST VIRTUALIZATION SLA")
                        .font(.system(size: 10.5, weight: .semibold, design: .monospaced))
                        .foregroundStyle(theme.contentSecondary)
                }
                Spacer()
                Text("2/2 macOS · 8 vCPU · 16 GB")
                    .font(.system(size: 11, weight: .semibold, design: .monospaced))
                    .foregroundStyle(theme.accentOnContainer)
                    .padding(.horizontal, 9)
                    .padding(.vertical, 3.5)
                    .background(Capsule(style: .continuous).fill(theme.accentContainer))
                    .overlay(Capsule(style: .continuous).strokeBorder(theme.accentBorder, lineWidth: CoveStrokeWidth.subtle))
            }

            HStack(spacing: 12) {
                SLAGaugeTile(
                    title: "macOS Guest Quota",
                    value: "2 / 2",
                    detail: "Apple SLA limit active",
                    fraction: 1.0,
                    tint: theme.warning,
                    theme: theme
                )
                SLAGaugeTile(
                    title: "Allocated vCPU",
                    value: "8 / 14",
                    detail: "6 host cores reserved",
                    fraction: 8.0 / 14.0,
                    tint: theme.accent,
                    theme: theme
                )
                SLAGaugeTile(
                    title: "Guest Memory",
                    value: "16 / 64 GB",
                    detail: "Balloon active · 0 swap",
                    fraction: 0.25,
                    tint: theme.info,
                    theme: theme
                )
                SLAGaugeTile(
                    title: "VirtioFS Mounts",
                    value: "2 :ro · 1 :rw",
                    detail: "Host paths isolated",
                    fraction: 0.66,
                    tint: theme.success,
                    theme: theme
                )
            }
        }
        .padding(14)
        .background(
            RoundedRectangle(cornerRadius: CoveCornerRadius.card, style: .continuous)
                .fill(theme.surface)
        )
        .overlay(
            RoundedRectangle(cornerRadius: CoveCornerRadius.card, style: .continuous)
                .strokeBorder(theme.strokeSubtle, lineWidth: CoveStrokeWidth.subtle)
        )
    }

    private var selectedVMQuickActionsCard: some View {
        VStack(alignment: .leading, spacing: 12) {
            HStack(alignment: .center, spacing: 10) {
                Circle()
                    .fill(selectedVM.state == .running ? theme.success : theme.warning)
                    .frame(width: 9, height: 9)
                VStack(alignment: .leading, spacing: 1.5) {
                    HStack(spacing: 7) {
                        Text(selectedVM.name)
                            .font(.system(size: 14, weight: .semibold))
                            .foregroundStyle(theme.content)
                        Text(selectedVM.osLabel)
                            .font(.system(size: 11, design: .monospaced))
                            .foregroundStyle(theme.contentSecondary)
                    }
                    Text("\(selectedVM.ipAddress) · \(selectedVM.resources) · \(selectedVM.uptime)")
                        .font(.system(size: 11, design: .monospaced))
                        .foregroundStyle(theme.contentTertiary)
                }

                Spacer()

                HStack(spacing: 6) {
                    ForEach(selectedVM.badges, id: \.title) { badge in
                        CoveSafetyBadge(badge.title, style: badge.style, theme: theme)
                    }
                }
            }

            Rectangle()
                .fill(theme.strokeSubtle)
                .frame(height: CoveStrokeWidth.hairline)

            HStack(spacing: 8) {
                QuickActionTile(icon: "macwindow", title: "Focus Display", shortcut: "⌘1", accent: true, theme: theme) {
                    lastActionMessage = "Focused \(selectedVM.name) guest display"
                }
                QuickActionTile(icon: "clock.arrow.circlepath", title: "Checkpoint", shortcut: "⌘S", accent: false, theme: theme) {
                    lastActionMessage = "Created APFS checkpoint for \(selectedVM.name)"
                }
                QuickActionTile(icon: "pause.circle", title: "Suspend", shortcut: "⌘P", accent: false, theme: theme) {
                    lastActionMessage = "Suspended \(selectedVM.name) state to disk"
                }
                QuickActionTile(icon: "terminal", title: "Open SSH", shortcut: "⌘T", accent: false, theme: theme) {
                    lastActionMessage = "Launched SSH session → \(selectedVM.ipAddress)"
                }
                QuickActionTile(icon: "doc.on.doc", title: "Copy IP", shortcut: "⌘C", accent: false, theme: theme) {
                    lastActionMessage = "Copied \(selectedVM.ipAddress) to host clipboard"
                }
            }

            HStack(spacing: 12) {
                VStack(alignment: .leading, spacing: 6) {
                    Text("RECENT CHECKPOINTS")
                        .font(.system(size: 9.5, weight: .semibold, design: .monospaced))
                        .foregroundStyle(theme.contentTertiary)
                    HStack(spacing: 8) {
                        CheckpointChip(name: "pre-agent-run", age: "12m ago", size: "184 MB Δ", active: true, theme: theme)
                        CheckpointChip(name: "clean-xcode-16", age: "4h ago", size: "1.1 GB Δ", active: false, theme: theme)
                    }
                }

                Spacer(minLength: 8)

                VStack(alignment: .trailing, spacing: 6) {
                    Text("CONTROL COMMAND")
                        .font(.system(size: 9.5, weight: .semibold, design: .monospaced))
                        .foregroundStyle(theme.contentTertiary)
                    HStack(spacing: 6) {
                        Text("$ cove ssh \(selectedVM.name)")
                            .font(.system(size: 11, weight: .medium, design: .monospaced))
                            .foregroundStyle(theme.consoleForeground)
                        CoveKeycap("↵", theme: theme)
                    }
                    .padding(.horizontal, 10)
                    .padding(.vertical, 6)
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

            HStack(spacing: 8) {
                Image(systemName: "bolt.horizontal.circle.fill")
                    .font(.system(size: 11))
                    .foregroundStyle(theme.accent)
                Text(lastActionMessage)
                    .font(.system(size: 11, design: .monospaced))
                    .foregroundStyle(theme.contentSecondary)
                    .lineLimit(1)
                Spacer()
                Text("vsock:4096 · vz-agentd ok")
                    .font(.system(size: 10, design: .monospaced))
                    .foregroundStyle(theme.successOnContainer)
            }
            .padding(.horizontal, 10)
            .padding(.vertical, 6.5)
            .background(
                RoundedRectangle(cornerRadius: CoveCornerRadius.compact, style: .continuous)
                    .fill(theme.surfaceSubtle)
            )
            .overlay(
                RoundedRectangle(cornerRadius: CoveCornerRadius.compact, style: .continuous)
                    .strokeBorder(theme.strokeSubtle, lineWidth: CoveStrokeWidth.subtle)
            )
        }
        .padding(14)
        .background(
            RoundedRectangle(cornerRadius: CoveCornerRadius.card, style: .continuous)
                .fill(theme.surface)
        )
        .overlay(
            RoundedRectangle(cornerRadius: CoveCornerRadius.card, style: .continuous)
                .strokeBorder(theme.strokeSubtle, lineWidth: CoveStrokeWidth.subtle)
        )
    }

    private var globalMenuBarPreferencesCard: some View {
        VStack(alignment: .leading, spacing: 10) {
            HStack {
                Text("MENU BAR AUTOMATION & GLOBAL HOTKEYS")
                    .font(.system(size: 10, weight: .semibold, design: .monospaced))
                    .foregroundStyle(theme.contentSecondary)
                Spacer()
                HStack(spacing: 6) {
                    Text("Toggle Popover")
                        .font(.system(size: 10.5))
                        .foregroundStyle(theme.contentTertiary)
                    CoveKeycap("⌃⌥C", theme: theme)
                    Text("Quick Checkpoint")
                        .font(.system(size: 10.5))
                        .foregroundStyle(theme.contentTertiary)
                    CoveKeycap("⌘⇧S", theme: theme)
                }
            }

            HStack(spacing: 12) {
                PreferenceTogglePill(
                    title: "Auto-checkpoint",
                    subtitle: "Snapshot before VZScript",
                    isOn: $autoCheckpointBeforeAgent,
                    theme: theme
                )
                PreferenceTogglePill(
                    title: "Menu bar IP",
                    subtitle: "Monospace status readout",
                    isOn: $showIPInMenuBar,
                    theme: theme
                )
                PreferenceTogglePill(
                    title: "Pause on battery",
                    subtitle: "After 15m idle guest I/O",
                    isOn: $pauseIdleOnBattery,
                    theme: theme
                )
            }
        }
        .padding(14)
        .background(
            RoundedRectangle(cornerRadius: CoveCornerRadius.card, style: .continuous)
                .fill(theme.surface)
        )
        .overlay(
            RoundedRectangle(cornerRadius: CoveCornerRadius.card, style: .continuous)
                .strokeBorder(theme.strokeSubtle, lineWidth: CoveStrokeWidth.subtle)
        )
    }

    // MARK: - Right Floating 16.5pt Glass Popover

    private var floatingPopoverColumn: some View {
        VStack(spacing: 0) {
            // Caret pointing directly up to the active NSStatusItem in the menu bar
            HStack {
                Spacer()
                PopoverCaretShape()
                    .fill(theme.surfaceRaised)
                    .frame(width: 18, height: 9)
                    .overlay(
                        PopoverCaretShape()
                            .stroke(theme.stroke, lineWidth: CoveStrokeWidth.subtle)
                    )
                    .padding(.trailing, 232)
            }
            .offset(y: 1)
            .zIndex(2)

            VStack(alignment: .leading, spacing: 11) {
                popoverHeader
                popoverFilterBar
                popoverVMList
                popoverFooter
            }
            .padding(14)
            .background(
                ZStack {
                    RoundedRectangle(cornerRadius: CoveCornerRadius.window, style: .continuous)
                        .fill(theme.surfaceRaised.opacity(0.96))
                    RoundedRectangle(cornerRadius: CoveCornerRadius.window, style: .continuous)
                        .fill(
                            LinearGradient(
                                colors: [
                                    theme.accent.opacity(0.06),
                                    Color.clear,
                                    theme.canvas.opacity(0.24),
                                ],
                                startPoint: .topLeading,
                                endPoint: .bottomTrailing
                            )
                        )
                }
            )
            .overlay(
                RoundedRectangle(cornerRadius: CoveCornerRadius.window, style: .continuous)
                    .strokeBorder(theme.stroke, lineWidth: CoveStrokeWidth.standard)
            )
            .shadow(color: Color.black.opacity(0.45), radius: 24, x: 0, y: 14)
        }
    }

    private var popoverHeader: some View {
        VStack(alignment: .leading, spacing: 8) {
            HStack(spacing: 8) {
                ZStack {
                    RoundedRectangle(cornerRadius: 8, style: .continuous)
                        .fill(theme.accentContainer)
                        .overlay(
                            RoundedRectangle(cornerRadius: 8, style: .continuous)
                                .strokeBorder(theme.accentBorder, lineWidth: CoveStrokeWidth.subtle)
                        )
                    Image(systemName: "shield.lefthalf.filled")
                        .font(.system(size: 12.5, weight: .semibold))
                        .foregroundStyle(theme.accent)
                }
                .frame(width: 28, height: 28)

                VStack(alignment: .leading, spacing: 1) {
                    Text("Cove Harbor")
                        .font(.system(size: 13.5, weight: .semibold))
                        .foregroundStyle(theme.content)
                    Text("2/2 macOS · 8 vCPU · 16 GB")
                        .font(.system(size: 10.5, weight: .medium, design: .monospaced))
                        .foregroundStyle(theme.accentOnContainer)
                }

                Spacer()

                HStack(spacing: 5) {
                    Image(systemName: "plus")
                        .font(.system(size: 10.5, weight: .bold))
                    Text("New Cove")
                        .font(.system(size: 11, weight: .semibold))
                }
                .foregroundStyle(theme.accentOnSolid)
                .padding(.horizontal, 9)
                .padding(.vertical, 5)
                .background(
                    RoundedRectangle(cornerRadius: CoveCornerRadius.compact, style: .continuous)
                        .fill(theme.accentSolid)
                )
            }
        }
    }

    private var popoverFilterBar: some View {
        HStack(spacing: 6) {
            ForEach(MenuFilter.allCases) { filter in
                let isSelected = filter == activeFilter
                HStack(spacing: 4) {
                    Text(filter.title)
                        .font(.system(size: 10.5, weight: isSelected ? .semibold : .medium))
                    Text("\(filter.count)")
                        .font(.system(size: 9.5, weight: .semibold, design: .monospaced))
                        .foregroundStyle(isSelected ? theme.accentOnContainer : theme.contentTertiary)
                }
                .foregroundStyle(isSelected ? theme.content : theme.contentSecondary)
                .padding(.horizontal, 9)
                .padding(.vertical, 4.5)
                .background(
                    Capsule(style: .continuous)
                        .fill(isSelected ? theme.accentContainer : theme.control)
                )
                .overlay(
                    Capsule(style: .continuous)
                        .strokeBorder(isSelected ? theme.accentBorder : theme.strokeSubtle, lineWidth: CoveStrokeWidth.subtle)
                )
                .onTapGesture {
                    activeFilter = filter
                }
            }

            Spacer()

            HStack(spacing: 4) {
                Circle()
                    .fill(theme.success)
                    .frame(width: 6, height: 6)
                Text("3 live")
                    .font(.system(size: 10.5, weight: .medium, design: .monospaced))
                    .foregroundStyle(theme.contentSecondary)
            }
        }
    }

    private var popoverVMList: some View {
        VStack(spacing: 8) {
            ForEach(filteredVMs) { vm in
                PopoverVMRow(
                    vm: vm,
                    isSelected: vm.id == selectedVMID,
                    theme: theme,
                    onSelect: { selectedVMID = vm.id },
                    onAction: { actionName in
                        selectedVMID = vm.id
                        lastActionMessage = "\(actionName) → \(vm.name) (\(vm.ipAddress))"
                    }
                )
            }
        }
    }

    private var popoverFooter: some View {
        VStack(spacing: 8) {
            Rectangle()
                .fill(theme.strokeSubtle)
                .frame(height: CoveStrokeWidth.hairline)

            HStack(spacing: 8) {
                PopoverFooterButton(icon: "rectangle.3.group", title: "Workspace", shortcut: "⌘0", theme: theme)
                PopoverFooterButton(icon: "waveform.path.ecg", title: "Diagnostics", shortcut: "⌘D", theme: theme)
                Spacer()
                HStack(spacing: 5) {
                    Text("Quit")
                        .font(.system(size: 11, weight: .medium))
                        .foregroundStyle(theme.contentSecondary)
                    CoveKeycap("⌘Q", theme: theme)
                }
                .padding(.horizontal, 8)
                .padding(.vertical, 4.5)
                .background(
                    RoundedRectangle(cornerRadius: CoveCornerRadius.micro, style: .continuous)
                        .fill(theme.control)
                )
            }
        }
    }
}

// MARK: - Private Models & Helpers

private enum MenuFilter: String, CaseIterable, Identifiable {
    case all
    case running
    case paused

    var id: String { rawValue }

    var title: String {
        switch self {
        case .all: return "All"
        case .running: return "Running"
        case .paused: return "Suspended"
        }
    }

    var count: Int {
        switch self {
        case .all: return 4
        case .running: return 3
        case .paused: return 1
        }
    }
}

private enum MenuBarVMState {
    case running
    case suspended
}

private struct MenuBarBadgeSpec {
    let title: String
    let style: CoveSafetyBadge.Style
}

private struct MenuBarVMItem: Identifiable {
    let id: String
    let name: String
    let osLabel: String
    let ipAddress: String
    let resources: String
    let uptime: String
    let state: MenuBarVMState
    let badges: [MenuBarBadgeSpec]

    static let samples: [MenuBarVMItem] = [
        MenuBarVMItem(
            id: "agent-sandbox-01",
            name: "agent-sandbox-01",
            osLabel: "macOS 15.4",
            ipAddress: "192.168.64.14",
            resources: "4 vCPU · 8 GB",
            uptime: "up 2h 14m",
            state: .running,
            badges: [
                MenuBarBadgeSpec(title: "Sandboxed", style: .sandboxed),
                MenuBarBadgeSpec(title: "Agent VM", style: .agentVM),
                MenuBarBadgeSpec(title: "Checkpoint", style: .checkpoint),
            ]
        ),
        MenuBarVMItem(
            id: "dev-sequoia-clean",
            name: "dev-sequoia-clean",
            osLabel: "macOS 15.4",
            ipAddress: "192.168.64.19",
            resources: "4 vCPU · 8 GB",
            uptime: "up 48m",
            state: .running,
            badges: [
                MenuBarBadgeSpec(title: "Sandboxed", style: .sandboxed),
                MenuBarBadgeSpec(title: "VirtioFS :ro", style: .virtioFSRo),
            ]
        ),
        MenuBarVMItem(
            id: "ci-ubuntu-arm64",
            name: "ci-ubuntu-arm64",
            osLabel: "Ubuntu 24.04",
            ipAddress: "192.168.64.22",
            resources: "2 vCPU · 4 GB",
            uptime: "up 19m",
            state: .running,
            badges: [
                MenuBarBadgeSpec(title: "Rosetta x86-64", style: .rosetta),
                MenuBarBadgeSpec(title: "VirtioFS :rw", style: .virtioFSRw),
            ]
        ),
        MenuBarVMItem(
            id: "win11-arm-audit",
            name: "win11-arm-audit",
            osLabel: "Windows 11 ARM",
            ipAddress: "192.168.64.31",
            resources: "2 vCPU · 4 GB",
            uptime: "saved 2h ago",
            state: .suspended,
            badges: [
                MenuBarBadgeSpec(title: "Checkpoint", style: .checkpoint),
                MenuBarBadgeSpec(title: "Suspended", style: .neutral),
            ]
        ),
    ]
}

private struct PopoverCaretShape: Shape {
    func path(in rect: CGRect) -> Path {
        var path = Path()
        path.move(to: CGPoint(x: rect.minX, y: rect.maxY))
        path.addLine(to: CGPoint(x: rect.midX, y: rect.minY))
        path.addLine(to: CGPoint(x: rect.maxX, y: rect.maxY))
        path.closeSubpath()
        return path
    }
}

private struct PopoverVMRow: View {
    let vm: MenuBarVMItem
    let isSelected: Bool
    let theme: CoveTheme
    let onSelect: () -> Void
    let onAction: (String) -> Void

    var body: some View {
        VStack(alignment: .leading, spacing: 8) {
            HStack(alignment: .center, spacing: 8) {
                ZStack {
                    Circle()
                        .fill((vm.state == .running ? theme.success : theme.warning).opacity(0.22))
                        .frame(width: 14, height: 14)
                    Circle()
                        .fill(vm.state == .running ? theme.success : theme.warning)
                        .frame(width: 7, height: 7)
                }

                VStack(alignment: .leading, spacing: 1) {
                    HStack(spacing: 6) {
                        Text(vm.name)
                            .font(.system(size: 12.5, weight: .semibold))
                            .foregroundStyle(theme.content)
                            .lineLimit(1)
                        Text(vm.osLabel)
                            .font(.system(size: 10, design: .monospaced))
                            .foregroundStyle(theme.contentTertiary)
                    }
                    Text("\(vm.ipAddress) · \(vm.resources) · \(vm.uptime)")
                        .font(.system(size: 10, design: .monospaced))
                        .foregroundStyle(theme.contentSecondary)
                }

                Spacer(minLength: 4)
            }

            HStack(spacing: 5) {
                ForEach(vm.badges, id: \.title) { badge in
                    CoveSafetyBadge(badge.title, style: badge.style, theme: theme)
                }
            }

            HStack(spacing: 5) {
                InlineActionPill(label: "Focus", icon: "macwindow", emphasized: isSelected, theme: theme) {
                    onAction("Focus")
                }
                InlineActionPill(label: vm.state == .running ? "Suspend" : "Resume", icon: vm.state == .running ? "pause.fill" : "play.fill", emphasized: false, theme: theme) {
                    onAction(vm.state == .running ? "Suspend" : "Resume")
                }
                InlineActionPill(label: "Checkpoint", icon: "clock.arrow.circlepath", emphasized: false, theme: theme) {
                    onAction("Checkpoint")
                }
                InlineActionPill(label: "SSH", icon: "terminal", emphasized: false, theme: theme) {
                    onAction("SSH")
                }
                InlineActionPill(label: "Copy IP", icon: "doc.on.doc", emphasized: false, theme: theme) {
                    onAction("Copy IP")
                }
            }
        }
        .padding(10)
        .background(
            RoundedRectangle(cornerRadius: CoveCornerRadius.card, style: .continuous)
                .fill(isSelected ? theme.selection : theme.surface)
        )
        .overlay(
            RoundedRectangle(cornerRadius: CoveCornerRadius.card, style: .continuous)
                .strokeBorder(isSelected ? theme.accentBorder : theme.strokeSubtle, lineWidth: isSelected ? CoveStrokeWidth.standard : CoveStrokeWidth.subtle)
        )
        .contentShape(RoundedRectangle(cornerRadius: CoveCornerRadius.card, style: .continuous))
        .onTapGesture {
            onSelect()
        }
    }
}

private struct InlineActionPill: View {
    let label: String
    let icon: String
    let emphasized: Bool
    let theme: CoveTheme
    let action: () -> Void

    var body: some View {
        HStack(spacing: 3.5) {
            Image(systemName: icon)
                .font(.system(size: 8.5, weight: .semibold))
            Text(label)
                .font(.system(size: 9.5, weight: .medium))
                .lineLimit(1)
        }
        .foregroundStyle(emphasized ? theme.accentOnSolid : theme.content)
        .padding(.horizontal, 7)
        .padding(.vertical, 4)
        .background(
            RoundedRectangle(cornerRadius: CoveCornerRadius.micro, style: .continuous)
                .fill(emphasized ? theme.accentSolid : theme.controlOnOverlay)
        )
        .overlay(
            RoundedRectangle(cornerRadius: CoveCornerRadius.micro, style: .continuous)
                .strokeBorder(emphasized ? theme.accentBorder : theme.strokeSubtle, lineWidth: CoveStrokeWidth.subtle)
        )
        .contentShape(RoundedRectangle(cornerRadius: CoveCornerRadius.micro, style: .continuous))
        .onTapGesture {
            action()
        }
    }
}

private struct SLAGaugeTile: View {
    let title: String
    let value: String
    let detail: String
    let fraction: Double
    let tint: Color
    let theme: CoveTheme

    var body: some View {
        VStack(alignment: .leading, spacing: 6) {
            Text(title)
                .font(.system(size: 10.5, weight: .medium))
                .foregroundStyle(theme.contentSecondary)
                .lineLimit(1)
            Text(value)
                .font(.system(size: 15, weight: .semibold, design: .monospaced))
                .foregroundStyle(theme.content)
            GeometryReader { geo in
                ZStack(alignment: .leading) {
                    Capsule(style: .continuous)
                        .fill(theme.controlOnOverlay)
                    Capsule(style: .continuous)
                        .fill(tint)
                        .frame(width: max(8, geo.size.width * min(max(fraction, 0), 1)))
                }
            }
            .frame(height: 5)
            Text(detail)
                .font(.system(size: 9.5))
                .foregroundStyle(theme.contentTertiary)
                .lineLimit(1)
        }
        .padding(10)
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

private struct QuickActionTile: View {
    let icon: String
    let title: String
    let shortcut: String
    let accent: Bool
    let theme: CoveTheme
    let action: () -> Void

    var body: some View {
        VStack(alignment: .leading, spacing: 7) {
            HStack {
                Image(systemName: icon)
                    .font(.system(size: 13, weight: .semibold))
                    .foregroundStyle(accent ? theme.accentOnSolid : theme.accent)
                Spacer()
                if accent {
                    Text(shortcut)
                        .font(.system(size: 9.5, weight: .semibold, design: .monospaced))
                        .foregroundStyle(theme.accentOnSolid.opacity(0.85))
                } else {
                    CoveKeycap(shortcut, theme: theme)
                }
            }
            Text(title)
                .font(.system(size: 11, weight: .semibold))
                .foregroundStyle(accent ? theme.accentOnSolid : theme.content)
                .lineLimit(1)
        }
        .padding(10)
        .frame(maxWidth: .infinity, alignment: .leading)
        .background(
            RoundedRectangle(cornerRadius: CoveCornerRadius.compact, style: .continuous)
                .fill(accent ? theme.accentSolid : theme.surfaceRaised)
        )
        .overlay(
            RoundedRectangle(cornerRadius: CoveCornerRadius.compact, style: .continuous)
                .strokeBorder(accent ? theme.accentBorder : theme.strokeSubtle, lineWidth: CoveStrokeWidth.subtle)
        )
        .contentShape(RoundedRectangle(cornerRadius: CoveCornerRadius.compact, style: .continuous))
        .onTapGesture {
            action()
        }
    }
}

private struct CheckpointChip: View {
    let name: String
    let age: String
    let size: String
    let active: Bool
    let theme: CoveTheme

    var body: some View {
        HStack(spacing: 6) {
            Image(systemName: "clock.arrow.circlepath")
                .font(.system(size: 10, weight: .semibold))
                .foregroundStyle(active ? theme.successOnContainer : theme.contentSecondary)
            VStack(alignment: .leading, spacing: 1) {
                Text(name)
                    .font(.system(size: 10.5, weight: .semibold, design: .monospaced))
                    .foregroundStyle(theme.content)
                Text("\(age) · \(size)")
                    .font(.system(size: 9.5, design: .monospaced))
                    .foregroundStyle(theme.contentTertiary)
            }
        }
        .padding(.horizontal, 9)
        .padding(.vertical, 6)
        .background(
            RoundedRectangle(cornerRadius: CoveCornerRadius.compact, style: .continuous)
                .fill(active ? theme.successContainer : theme.surfaceSubtle)
        )
        .overlay(
            RoundedRectangle(cornerRadius: CoveCornerRadius.compact, style: .continuous)
                .strokeBorder(active ? theme.successBorder : theme.strokeSubtle, lineWidth: CoveStrokeWidth.subtle)
        )
    }
}

private struct PreferenceTogglePill: View {
    let title: String
    let subtitle: String
    @Binding var isOn: Bool
    let theme: CoveTheme

    var body: some View {
        HStack(spacing: 8) {
            VStack(alignment: .leading, spacing: 2) {
                Text(title)
                    .font(.system(size: 11, weight: .medium))
                    .foregroundStyle(theme.content)
                    .lineLimit(1)
                Text(subtitle)
                    .font(.system(size: 9.5))
                    .foregroundStyle(theme.contentTertiary)
                    .lineLimit(1)
            }
            Spacer(minLength: 4)
            CoveCapsuleSwitch(isOn: $isOn, theme: theme)
        }
        .padding(10)
        .frame(maxWidth: .infinity)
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

private struct PopoverFooterButton: View {
    let icon: String
    let title: String
    let shortcut: String
    let theme: CoveTheme

    var body: some View {
        HStack(spacing: 5) {
            Image(systemName: icon)
                .font(.system(size: 10.5, weight: .medium))
                .foregroundStyle(theme.contentSecondary)
            Text(title)
                .font(.system(size: 11, weight: .medium))
                .foregroundStyle(theme.content)
            CoveKeycap(shortcut, theme: theme)
        }
        .padding(.horizontal, 8)
        .padding(.vertical, 4.5)
        .background(
            RoundedRectangle(cornerRadius: CoveCornerRadius.micro, style: .continuous)
                .fill(theme.control)
        )
        .overlay(
            RoundedRectangle(cornerRadius: CoveCornerRadius.micro, style: .continuous)
                .strokeBorder(theme.strokeSubtle, lineWidth: CoveStrokeWidth.subtle)
        )
    }
}

#Preview("05 Cove Menu Bar Controller") {
    CoveMenuBarControllerView()
}

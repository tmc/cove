import SwiftUI

internal struct CoveCommandPaletteView: View {
    private let theme: CoveTheme
    @State private var selectedMode: PaletteMode = .all
    @State private var selectedIndex: Int = 0

    internal init(theme: CoveTheme = .deepHarbor) {
        self.theme = theme
    }

    var body: some View {
        ZStack {
            // Dimmed Cove workspace backdrop
            PaletteWorkspaceBackdrop(theme: theme)

            // Scrim overlay focusing attention on the floating launcher
            Color.black.opacity(0.46)

            // Floating 16.5pt Glass Command Palette
            floatingPalettePanel
        }
        .frame(width: 1180, height: 760)
        .clipped()
    }

    private var floatingPalettePanel: some View {
        VStack(alignment: .leading, spacing: 0) {
            // Top Search Input Bar (pure SwiftUI, zero TextField)
            HStack(spacing: 10) {
                Image(systemName: "magnifyingglass")
                    .font(.system(size: 15, weight: .semibold))
                    .foregroundStyle(theme.accent)

                HStack(spacing: 2) {
                    Text("Type a Cove action, VM, snapshot, or script…")
                        .font(.system(size: 15, weight: .regular))
                        .foregroundStyle(theme.contentSecondary)
                    Rectangle()
                        .fill(theme.accent)
                        .frame(width: 2, height: 17)
                }

                Spacer(minLength: 8)

                HStack(spacing: 5) {
                    CoveSafetyBadge("macos-agent-01", style: .sandboxed, theme: theme)
                    CoveKeycap("ESC", theme: theme)
                }
            }
            .padding(.horizontal, 18)
            .padding(.vertical, 15)

            Rectangle()
                .fill(theme.strokeSubtle)
                .frame(height: CoveStrokeWidth.subtle)

            // 40pt Mode Capsule Bar
            HStack(spacing: 10) {
                HStack(spacing: 4) {
                    ForEach(PaletteMode.allCases) { mode in
                        let isSelected = mode == selectedMode
                        HStack(spacing: 5) {
                            Image(systemName: mode.icon)
                                .font(.system(size: 10.5, weight: .semibold))
                            Text(mode.title)
                                .font(.system(size: 11.5, weight: isSelected ? .semibold : .medium))
                        }
                        .foregroundStyle(isSelected ? theme.accentOnSolid : theme.contentSecondary)
                        .padding(.horizontal, 11)
                        .padding(.vertical, 6)
                        .background(
                            Capsule(style: .continuous)
                                .fill(isSelected ? theme.accentSolid : Color.clear)
                        )
                        .onTapGesture {
                            selectedMode = mode
                        }
                    }
                }
                .padding(4)
                .background(
                    RoundedRectangle(cornerRadius: CoveCornerRadius.capsuleContainer, style: .continuous)
                        .fill(theme.controlOnOverlay)
                )
                .overlay(
                    RoundedRectangle(cornerRadius: CoveCornerRadius.capsuleContainer, style: .continuous)
                        .strokeBorder(theme.strokeSubtle, lineWidth: CoveStrokeWidth.subtle)
                )

                Spacer()

                HStack(spacing: 5) {
                    Text("7 ACTIONS")
                        .font(.system(size: 9.5, weight: .semibold, design: .monospaced))
                        .foregroundStyle(theme.contentTertiary)
                    CoveKeycap("⇥", theme: theme)
                }
            }
            .padding(.horizontal, 16)
            .padding(.vertical, 10)
            .background(theme.surface.opacity(0.65))

            Rectangle()
                .fill(theme.strokeSubtle)
                .frame(height: CoveStrokeWidth.subtle)

            // Safety-first Actions List
            VStack(alignment: .leading, spacing: 4) {
                PaletteSectionLabel(title: "SAFETY & CHECKPOINTS", theme: theme)

                ForEach(Array(safetyActions.enumerated()), id: \.element.id) { idx, action in
                    PaletteActionRow(
                        action: action,
                        isSelected: selectedIndex == idx,
                        theme: theme
                    )
                    .onTapGesture { selectedIndex = idx }
                }

                PaletteSectionLabel(title: "WORKSPACE, CAPTURE & APPEARANCE", theme: theme)
                    .padding(.top, 6)

                ForEach(Array(workspaceActions.enumerated()), id: \.element.id) { offset, action in
                    let idx = safetyActions.count + offset
                    PaletteActionRow(
                        action: action,
                        isSelected: selectedIndex == idx,
                        theme: theme
                    )
                    .onTapGesture { selectedIndex = idx }
                }
            }
            .padding(.horizontal, 12)
            .padding(.vertical, 10)

            Rectangle()
                .fill(theme.strokeSubtle)
                .frame(height: CoveStrokeWidth.subtle)

            // Palette Footer
            HStack(spacing: 14) {
                HStack(spacing: 5) {
                    CoveKeycap("↑↓", theme: theme)
                    Text("Navigate")
                        .font(.system(size: 10.5))
                        .foregroundStyle(theme.contentSecondary)
                }
                HStack(spacing: 5) {
                    CoveKeycap("↵", theme: theme)
                    Text("Run Action")
                        .font(.system(size: 10.5))
                        .foregroundStyle(theme.contentSecondary)
                }
                HStack(spacing: 5) {
                    CoveKeycap("⌘K", theme: theme)
                    Text("Toggle Launcher")
                        .font(.system(size: 10.5))
                        .foregroundStyle(theme.contentSecondary)
                }

                Spacer()

                HStack(spacing: 5) {
                    Image(systemName: "shield.lefthalf.filled")
                        .font(.system(size: 10.5, weight: .semibold))
                        .foregroundStyle(theme.success)
                    Text("All guest actions respect host :ro boundary")
                        .font(.system(size: 10.5, weight: .medium))
                        .foregroundStyle(theme.contentSecondary)
                }
            }
            .padding(.horizontal, 16)
            .padding(.vertical, 10)
            .background(theme.surface)
        }
        .frame(width: 720)
        .background(
            RoundedRectangle(cornerRadius: CoveCornerRadius.window, style: .continuous)
                .fill(theme.surfaceRaised)
        )
        .clipShape(RoundedRectangle(cornerRadius: CoveCornerRadius.window, style: .continuous))
        .overlay(
            RoundedRectangle(cornerRadius: CoveCornerRadius.window, style: .continuous)
                .strokeBorder(theme.accentBorder, lineWidth: CoveStrokeWidth.standard)
        )
        .shadow(color: Color.black.opacity(0.55), radius: 34, x: 0, y: 18)
    }

    private var safetyActions: [PaletteActionItem] {
        [
            PaletteActionItem(
                id: "save-checkpoint",
                title: "Save Checkpoint",
                subtitle: "Create instant APFS CoW snapshot on macos-agent-01 (~38ms)",
                icon: "clock.arrow.circlepath",
                category: "Snapshot",
                badgeTitle: "Safe · CoW",
                badgeStyle: .checkpoint,
                shortcut: "⌘S"
            ),
            PaletteActionItem(
                id: "rollback-clean",
                title: "Rollback to Clean Snapshot",
                subtitle: "Restore disk & memory state to \"clean-pre-agent\" (12m ago)",
                icon: "arrow.uturn.backward",
                category: "Snapshot",
                badgeTitle: "1-Click Revert",
                badgeStyle: .warning,
                shortcut: "⌘⇧R"
            ),
            PaletteActionItem(
                id: "fork-ephemeral",
                title: "Fork Ephemeral Agent VM",
                subtitle: "Clone macos-15-golden with :ro VirtioFS and auto-cleanup on exit",
                icon: "cpu",
                category: "VM",
                badgeTitle: "Agent VM",
                badgeStyle: .agentVM,
                shortcut: "⌘⇧F"
            ),
            PaletteActionItem(
                id: "open-virtiofs",
                title: "Open VirtioFS Folder",
                subtitle: "Inspect host ~/go/src/github.com/tmc/cove mounted :ro in guest",
                icon: "lock.doc",
                category: "VM",
                badgeTitle: "VirtioFS :ro",
                badgeStyle: .virtioFSRo,
                shortcut: "⌘⇧O"
            )
        ]
    }

    private var workspaceActions: [PaletteActionItem] {
        [
            PaletteActionItem(
                id: "screenshot",
                title: "Screenshot",
                subtitle: "Capture @2x guest display PNG to clipboard & ~/Desktop/cove-shots",
                icon: "camera",
                category: "VM",
                badgeTitle: nil,
                badgeStyle: nil,
                shortcut: "⌘⇧4"
            ),
            PaletteActionItem(
                id: "run-vzscript",
                title: "Run VZScript",
                subtitle: "Execute deterministic guest automation over vsock:2048",
                icon: "terminal",
                category: "Script",
                badgeTitle: "vsock",
                badgeStyle: .sandboxed,
                shortcut: "⌘⇧X"
            ),
            PaletteActionItem(
                id: "switch-theme",
                title: "Switch Theme",
                subtitle: "Deep Harbor · Slate Dock · Amber Console · Seafoam Light · Porcelain",
                icon: "paintpalette",
                category: "Theme",
                badgeTitle: "5 P3 Themes",
                badgeStyle: .neutral,
                shortcut: "⌘⇧T"
            )
        ]
    }
}

// MARK: - Private Types & Subviews

private enum PaletteMode: String, CaseIterable, Identifiable {
    case all
    case vm
    case snapshot
    case script
    case theme

    var id: String { rawValue }

    var title: String {
        switch self {
        case .all: return "All"
        case .vm: return "VM"
        case .snapshot: return "Snapshot"
        case .script: return "Script"
        case .theme: return "Theme"
        }
    }

    var icon: String {
        switch self {
        case .all: return "sparkles"
        case .vm: return "laptopcomputer"
        case .snapshot: return "clock.arrow.circlepath"
        case .script: return "terminal"
        case .theme: return "paintpalette"
        }
    }
}

private struct PaletteActionItem: Identifiable {
    let id: String
    let title: String
    let subtitle: String
    let icon: String
    let category: String
    let badgeTitle: String?
    let badgeStyle: CoveSafetyBadge.Style?
    let shortcut: String
}

private struct PaletteSectionLabel: View {
    let title: String
    let theme: CoveTheme

    var body: some View {
        Text(title)
            .font(.system(size: 9.5, weight: .semibold, design: .monospaced))
            .foregroundStyle(theme.contentTertiary)
            .padding(.horizontal, 10)
            .padding(.vertical, 3)
    }
}

private struct PaletteActionRow: View {
    let action: PaletteActionItem
    let isSelected: Bool
    let theme: CoveTheme

    var body: some View {
        HStack(spacing: 11) {
            ZStack {
                RoundedRectangle(cornerRadius: 8, style: .continuous)
                    .fill(isSelected ? theme.accentContainer : theme.controlOnOverlay)
                    .overlay(
                        RoundedRectangle(cornerRadius: 8, style: .continuous)
                            .strokeBorder(isSelected ? theme.accentBorder : theme.strokeSubtle, lineWidth: CoveStrokeWidth.subtle)
                    )
                Image(systemName: action.icon)
                    .font(.system(size: 13, weight: .semibold))
                    .foregroundStyle(isSelected ? theme.accent : theme.contentSecondary)
            }
            .frame(width: 32, height: 32)

            VStack(alignment: .leading, spacing: 2) {
                HStack(spacing: 7) {
                    Text(action.title)
                        .font(.system(size: 13, weight: .semibold))
                        .foregroundStyle(isSelected ? theme.selectionForeground : theme.content)
                    Text(action.category)
                        .font(.system(size: 9.5, weight: .medium, design: .monospaced))
                        .foregroundStyle(theme.contentTertiary)
                        .padding(.horizontal, 5.5)
                        .padding(.vertical, 1.5)
                        .background(Capsule(style: .continuous).fill(theme.control))
                }
                Text(action.subtitle)
                    .font(.system(size: 11))
                    .foregroundStyle(isSelected ? theme.content : theme.contentSecondary)
                    .lineLimit(1)
            }

            Spacer(minLength: 8)

            if let badgeTitle = action.badgeTitle, let badgeStyle = action.badgeStyle {
                CoveSafetyBadge(badgeTitle, style: badgeStyle, theme: theme)
            }

            CoveKeycap(action.shortcut, theme: theme)
        }
        .padding(.horizontal, 10)
        .padding(.vertical, 8)
        .background(
            RoundedRectangle(cornerRadius: CoveCornerRadius.compact, style: .continuous)
                .fill(isSelected ? theme.selection : Color.clear)
        )
        .overlay(
            RoundedRectangle(cornerRadius: CoveCornerRadius.compact, style: .continuous)
                .strokeBorder(isSelected ? theme.accentBorder : Color.clear, lineWidth: CoveStrokeWidth.standard)
        )
    }
}

private struct PaletteWorkspaceBackdrop: View {
    let theme: CoveTheme

    var body: some View {
        VStack(spacing: 0) {
            // Top bar
            HStack(spacing: 10) {
                CoveTrafficLights(active: false, theme: theme)
                RoundedRectangle(cornerRadius: CoveCornerRadius.tabSelection, style: .continuous)
                    .fill(theme.surfaceRaised)
                    .frame(width: 170, height: 26)
                RoundedRectangle(cornerRadius: CoveCornerRadius.tabSelection, style: .continuous)
                    .fill(theme.control)
                    .frame(width: 150, height: 26)
                Spacer()
                RoundedRectangle(cornerRadius: CoveCornerRadius.compact, style: .continuous)
                    .fill(theme.control)
                    .frame(width: 180, height: 26)
            }
            .padding(.horizontal, 14)
            .frame(height: 46)
            .background(theme.surface)

            Rectangle().fill(theme.strokeSubtle).frame(height: 0.7)

            HStack(spacing: 0) {
                // Left Sidebar silhouette
                VStack(alignment: .leading, spacing: 10) {
                    RoundedRectangle(cornerRadius: 10, style: .continuous)
                        .fill(theme.surfaceRaised)
                        .frame(height: 62)
                    ForEach(0..<5, id: \.self) { idx in
                        RoundedRectangle(cornerRadius: 8, style: .continuous)
                            .fill(idx == 0 ? theme.accentContainer : theme.control)
                            .frame(height: idx < 2 ? 56 : 32)
                    }
                    Spacer()
                }
                .padding(12)
                .frame(width: 242)
                .background(theme.surfaceSubtle)

                Rectangle().fill(theme.strokeSubtle).frame(width: 0.7)

                // Right guest display + console silhouette
                VStack(spacing: 12) {
                    RoundedRectangle(cornerRadius: CoveCornerRadius.card, style: .continuous)
                        .fill(
                            LinearGradient(
                                colors: [
                                    Color(.displayP3, red: 0.08, green: 0.16, blue: 0.27),
                                    Color(.displayP3, red: 0.12, green: 0.22, blue: 0.34),
                                    Color(.displayP3, red: 0.05, green: 0.10, blue: 0.18)
                                ],
                                startPoint: .topLeading,
                                endPoint: .bottomTrailing
                            )
                        )
                        .overlay(
                            RoundedRectangle(cornerRadius: CoveCornerRadius.card, style: .continuous)
                                .strokeBorder(theme.accentDim, lineWidth: 1)
                        )
                        .frame(maxWidth: .infinity, maxHeight: .infinity)

                    RoundedRectangle(cornerRadius: CoveCornerRadius.compact, style: .continuous)
                        .fill(theme.consoleBackground)
                        .overlay(
                            RoundedRectangle(cornerRadius: CoveCornerRadius.compact, style: .continuous)
                                .strokeBorder(theme.strokeSubtle, lineWidth: 0.7)
                        )
                        .frame(height: 168)
                }
                .padding(14)
                .frame(maxWidth: .infinity, maxHeight: .infinity)
                .background(theme.canvas)
            }

            Rectangle().fill(theme.strokeSubtle).frame(height: 0.7)

            HStack {
                Text("CPU 18% · RAM 3.4 / 8 GB · 192.168.64.14")
                    .font(.system(size: 10.5, design: .monospaced))
                    .foregroundStyle(theme.contentTertiary)
                Spacer()
                Text("vsock :2048 · clean-pre-agent")
                    .font(.system(size: 10.5, design: .monospaced))
                    .foregroundStyle(theme.contentTertiary)
            }
            .padding(.horizontal, 14)
            .frame(height: 36)
            .background(theme.surface)
        }
        .frame(width: 1180, height: 760)
    }
}

#Preview("Cove Command Palette (⌘K)") {
    CoveCommandPaletteView()
}

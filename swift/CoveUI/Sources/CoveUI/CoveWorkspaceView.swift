import AppKit
import SwiftUI

public struct CoveWorkspaceVM: Identifiable, Hashable, Sendable {
    public let id: String
    public let name: String
    public let subtitle: String
    public let state: CoveVMState
    public let isSandboxed: Bool

    public init(
        id: String? = nil,
        name: String,
        subtitle: String = "macOS guest",
        state: CoveVMState = .stopped,
        isSandboxed: Bool = true
    ) {
        self.id = id ?? name
        self.name = name
        self.subtitle = subtitle
        self.state = state
        self.isSandboxed = isSandboxed
    }
}

public enum CoveWorkspaceTab: String, CaseIterable, Identifiable, Hashable, Sendable {
    case display
    case console
    case snapshots
    case shares

    public var id: String { rawValue }

    public var title: String {
        switch self {
        case .display: return "Display"
        case .console: return "Console"
        case .snapshots: return "Snapshots"
        case .shares: return "Shares"
        }
    }

    public var systemImage: String {
        switch self {
        case .display: return "macwindow"
        case .console: return "terminal"
        case .snapshots: return "clock.arrow.circlepath"
        case .shares: return "folder"
        }
    }
}

public struct CoveWorkspaceView: View {
    @ObservedObject public var themeStore: CoveThemeStore
    @ObservedObject public var bridge: CoveControlBridge
    @Environment(\.colorScheme) private var colorScheme

    public var vms: [CoveWorkspaceVM]
    public var selectedVMID: String?
    public var isWindowActive: Bool
    public var showTrafficLights: Bool
    public var onSelectVM: ((CoveWorkspaceVM) -> Void)?
    public var onOpenCommandPalette: (() -> Void)?
    public var onOpenSettings: (() -> Void)?

    @State private var activeTab: CoveWorkspaceTab = .display
    @State private var searchQuery: String = ""
    @State private var isViewportFocused: Bool = true

    public init(
        themeStore: CoveThemeStore,
        bridge: CoveControlBridge,
        vms: [CoveWorkspaceVM] = [],
        selectedVMID: String? = nil,
        isWindowActive: Bool = true,
        showTrafficLights: Bool = false,
        onSelectVM: ((CoveWorkspaceVM) -> Void)? = nil,
        onOpenCommandPalette: (() -> Void)? = nil,
        onOpenSettings: (() -> Void)? = nil
    ) {
        self.themeStore = themeStore
        self.bridge = bridge
        self.vms = vms
        self.selectedVMID = selectedVMID
        self.isWindowActive = isWindowActive
        self.showTrafficLights = showTrafficLights
        self.onSelectVM = onSelectVM
        self.onOpenCommandPalette = onOpenCommandPalette
        self.onOpenSettings = onOpenSettings
    }

    private var theme: CoveTheme {
        themeStore.resolvedTheme(for: colorScheme)
    }

    private var displayedVMs: [CoveWorkspaceVM] {
        let base: [CoveWorkspaceVM]
        if vms.isEmpty {
            base = [
                CoveWorkspaceVM(
                    id: bridge.vmName,
                    name: bridge.vmName,
                    subtitle: bridge.connectionState.label,
                    state: bridge.vmState,
                    isSandboxed: bridge.isolation.isSandboxed
                )
            ]
        } else {
            base = vms
        }
        guard !searchQuery.isEmpty else { return base }
        return base.filter {
            $0.name.localizedCaseInsensitiveContains(searchQuery)
                || $0.subtitle.localizedCaseInsensitiveContains(searchQuery)
        }
    }

    public var body: some View {
        HStack(spacing: 0) {
            sidebar
            Divider().overlay(theme.strokeSubtle)
            mainColumn
        }
        .coveMaterialBackground(
            style: themeStore.materialStyle,
            theme: theme,
            cornerRadius: CoveCornerRadius.window,
            isActive: isWindowActive
        )
        .preferredColorScheme(theme.isDark ? .dark : .light)
        .onChange(of: colorScheme) { _, newScheme in
            themeStore.syncWithSystemAppearance(newScheme)
        }
    }

    // MARK: - Sidebar

    private var sidebar: some View {
        VStack(alignment: .leading, spacing: 10) {
            if showTrafficLights {
                HStack {
                    CoveTrafficLights(active: isWindowActive, theme: theme)
                    Spacer()
                }
                .padding(.bottom, 2)
            }

            HStack(spacing: 6) {
                Image(systemName: "shield.lefthalf.filled")
                    .font(.system(size: 13, weight: .semibold))
                    .foregroundStyle(theme.accent)
                Text("Cove")
                    .font(.system(size: 13.5, weight: .semibold))
                    .foregroundStyle(theme.content)
                Spacer()
                Button {
                    onOpenCommandPalette?()
                } label: {
                    CoveKeycap("⌘K", theme: theme)
                }
                .buttonStyle(.plain)
                .help("Open Cove Command Palette (⌘K)")
            }

            CoveSearchField(text: searchQuery, theme: theme)

            ScrollView {
                LazyVStack(spacing: 4) {
                    ForEach(displayedVMs) { vm in
                        sidebarRow(for: vm)
                    }
                }
            }

            Spacer(minLength: 0)

            sidebarFooter
        }
        .padding(themeStore.density.panelPadding)
        .frame(width: 224)
        .background(theme.surfaceSubtle.opacity(themeStore.materialStyle.usesLiquidGlass ? 0.55 : 0.92))
    }

    private func sidebarRow(for vm: CoveWorkspaceVM) -> some View {
        let isSelected = (selectedVMID ?? bridge.vmName) == vm.id
        return Button {
            onSelectVM?(vm)
        } label: {
            HStack(spacing: 8) {
                Circle()
                    .fill(statusColor(for: vm.state))
                    .frame(width: 7, height: 7)
                VStack(alignment: .leading, spacing: 1.5) {
                    Text(vm.name)
                        .font(.system(size: 12.5, weight: isSelected ? .semibold : .medium))
                        .foregroundStyle(isSelected ? theme.selectionForeground : theme.content)
                        .lineLimit(1)
                    Text(vm.subtitle)
                        .font(.system(size: 10.5))
                        .foregroundStyle(theme.contentSecondary)
                        .lineLimit(1)
                }
                Spacer(minLength: 4)
                if vm.isSandboxed {
                    Image(systemName: "lock.shield")
                        .font(.system(size: 10))
                        .foregroundStyle(theme.success)
                }
            }
            .padding(.horizontal, 9)
            .padding(.vertical, themeStore.density.rowVerticalPadding)
            .background(
                RoundedRectangle(cornerRadius: CoveCornerRadius.compact, style: .continuous)
                    .fill(isSelected ? theme.selection : Color.clear)
            )
            .overlay(
                RoundedRectangle(cornerRadius: CoveCornerRadius.compact, style: .continuous)
                    .strokeBorder(isSelected ? theme.accentBorder : Color.clear, lineWidth: CoveStrokeWidth.subtle)
            )
        }
        .buttonStyle(.plain)
    }

    private var sidebarFooter: some View {
        VStack(alignment: .leading, spacing: 6) {
            Divider().overlay(theme.strokeSubtle)
            Button {
                onOpenSettings?()
            } label: {
                HStack(spacing: 6) {
                    Text(theme.name)
                        .font(.system(size: 10.5, weight: .medium))
                        .foregroundStyle(theme.contentSecondary)
                        .lineLimit(1)
                    Spacer()
                    Text(themeStore.materialStyle.displayName)
                        .font(.system(size: 10, weight: .medium, design: .monospaced))
                        .foregroundStyle(theme.contentTertiary)
                    Image(systemName: "slider.horizontal.3")
                        .font(.system(size: 10))
                        .foregroundStyle(theme.contentTertiary)
                }
            }
            .buttonStyle(.plain)
            .help("Open Appearance & Settings (⌘,)")
        }
    }

    // MARK: - Main Column

    private var mainColumn: some View {
        VStack(spacing: 0) {
            topToolbar
            Divider().overlay(theme.strokeSubtle)
            safetyStrip
            Divider().overlay(theme.strokeSubtle)
            viewportContainer
                .padding(themeStore.density.panelPadding)
        }
        .frame(maxWidth: .infinity, maxHeight: .infinity)
    }

    private var topToolbar: some View {
        HStack(spacing: themeStore.density.toolbarSpacing) {
            pillTabBar
            Spacer(minLength: 8)
            quickCheckpointToolbar
        }
        .padding(.horizontal, themeStore.density.panelPadding)
        .padding(.vertical, 9)
        .background(theme.surface.opacity(themeStore.materialStyle.usesLiquidGlass ? 0.60 : 0.96))
    }

    private var pillTabBar: some View {
        HStack(spacing: 3) {
            ForEach(CoveWorkspaceTab.allCases) { tab in
                let selected = activeTab == tab
                Button {
                    withAnimation(.easeInOut(duration: 0.14)) {
                        activeTab = tab
                    }
                } label: {
                    HStack(spacing: 5) {
                        Image(systemName: tab.systemImage)
                            .font(.system(size: 11, weight: .medium))
                        Text(tab.title)
                            .font(.system(size: 11.5, weight: selected ? .semibold : .medium))
                    }
                    .foregroundStyle(selected ? theme.accentOnContainer : theme.contentSecondary)
                    .padding(.horizontal, 10)
                    .padding(.vertical, 5)
                    .background(
                        RoundedRectangle(cornerRadius: CoveCornerRadius.tabSelection, style: .continuous)
                            .fill(selected ? theme.accentContainer : Color.clear)
                    )
                    .overlay(
                        RoundedRectangle(cornerRadius: CoveCornerRadius.tabSelection, style: .continuous)
                            .strokeBorder(selected ? theme.accentBorder : Color.clear, lineWidth: CoveStrokeWidth.subtle)
                    )
                }
                .buttonStyle(.plain)
            }
        }
        .padding(3)
        .background(
            RoundedRectangle(cornerRadius: CoveCornerRadius.capsuleContainer, style: .continuous)
                .fill(theme.control)
        )
        .overlay(
            RoundedRectangle(cornerRadius: CoveCornerRadius.capsuleContainer, style: .continuous)
                .strokeBorder(theme.strokeSubtle, lineWidth: CoveStrokeWidth.subtle)
        )
    }

    private var quickCheckpointToolbar: some View {
        HStack(spacing: 6) {
            toolbarButton(
                title: "Checkpoint",
                icon: "plus.circle",
                prominent: true,
                disabled: bridge.isBusy || !bridge.connectionState.isConnected
            ) {
                let stamp = Self.checkpointTimestamp()
                Task { await bridge.saveCheckpoint(name: "quick-\(stamp)") }
            }

            toolbarButton(
                title: "Rollback",
                icon: "arrow.uturn.backward.circle",
                prominent: false,
                disabled: bridge.isBusy || bridge.isolation.lastCheckpointName == nil
            ) {
                if let latest = bridge.isolation.lastCheckpointName {
                    Task { await bridge.restoreCheckpoint(name: latest) }
                }
            }

            toolbarButton(
                title: "Refresh",
                icon: "arrow.clockwise",
                prominent: false,
                disabled: bridge.isBusy
            ) {
                Task { await bridge.refresh() }
            }
        }
    }

    private func toolbarButton(
        title: String,
        icon: String,
        prominent: Bool,
        disabled: Bool,
        action: @escaping () -> Void
    ) -> some View {
        Button(action: action) {
            HStack(spacing: 5) {
                Image(systemName: icon)
                    .font(.system(size: 11, weight: .semibold))
                Text(title)
                    .font(.system(size: 11.5, weight: .medium))
            }
            .foregroundStyle(prominent ? theme.accentOnSolid : theme.content)
            .padding(.horizontal, 10)
            .padding(.vertical, 5.5)
            .background(
                RoundedRectangle(cornerRadius: CoveCornerRadius.compact, style: .continuous)
                    .fill(prominent ? theme.accentSolid : theme.controlOnOverlay)
            )
            .overlay(
                RoundedRectangle(cornerRadius: CoveCornerRadius.compact, style: .continuous)
                    .strokeBorder(prominent ? theme.accentBorder : theme.strokeSubtle, lineWidth: CoveStrokeWidth.subtle)
            )
        }
        .buttonStyle(.plain)
        .disabled(disabled)
        .opacity(disabled ? 0.55 : 1.0)
    }

    // MARK: - Safety & Isolation Strip

    private var safetyStrip: some View {
        ScrollView(.horizontal, showsIndicators: false) {
            HStack(spacing: 6) {
                if bridge.isolation.sipDisabled {
                    CoveSafetyBadge(style: .breach, theme: theme)
                } else if bridge.isolation.isSandboxed {
                    CoveSafetyBadge(style: .sandboxed, theme: theme)
                } else {
                    CoveSafetyBadge("Unsandboxed", style: .warning, theme: theme)
                }

                CoveSafetyBadge(
                    bridge.isolation.checkpointAgeLabel(),
                    style: bridge.isolation.lastCheckpointName != nil ? .checkpoint : .neutral,
                    theme: theme
                )

                if bridge.isolation.readOnlyShareCount > 0 {
                    CoveSafetyBadge(
                        "VirtioFS :ro (\(bridge.isolation.readOnlyShareCount))",
                        style: .virtioFSRo,
                        theme: theme
                    )
                }

                if bridge.isolation.readWriteShareCount > 0 {
                    CoveSafetyBadge(
                        "VirtioFS :rw (\(bridge.isolation.readWriteShareCount))",
                        style: .virtioFSRw,
                        theme: theme
                    )
                }

                if bridge.isolation.agentReachable {
                    let label = bridge.isolation.agentVersion.map { "Agent \($0)" } ?? "Agent VM"
                    CoveSafetyBadge(label, style: .agentVM, theme: theme)
                }

                if bridge.isolation.rosettaEnabled {
                    CoveSafetyBadge(style: .rosetta, theme: theme)
                }

                if let error = bridge.lastError, !error.isEmpty {
                    CoveSafetyBadge(error, style: .warning, theme: theme)
                }
            }
            .padding(.horizontal, themeStore.density.panelPadding)
            .padding(.vertical, 7)
        }
        .background(theme.surfaceSubtle.opacity(0.65))
    }

    // MARK: - Viewport & Active Focus Ring

    private var viewportContainer: some View {
        let shape = RoundedRectangle(cornerRadius: CoveCornerRadius.card, style: .continuous)
        return Group {
            switch activeTab {
            case .display:
                displayPane
            case .console:
                consolePane
            case .snapshots:
                snapshotsPane
            case .shares:
                sharesPane
            }
        }
        .frame(maxWidth: .infinity, maxHeight: .infinity)
        .background(shape.fill(activeTab == .console ? theme.consoleBackground : theme.surfaceRaised))
        .clipShape(shape)
        .overlay(
            shape.strokeBorder(
                isViewportFocused && isWindowActive ? theme.accentBorder : theme.strokeSubtle,
                lineWidth: isViewportFocused && isWindowActive ? CoveStrokeWidth.standard : CoveStrokeWidth.subtle
            )
        )
        .shadow(
            color: isViewportFocused && isWindowActive ? theme.accentRingOuter : .clear,
            radius: 6,
            x: 0,
            y: 0
        )
        .onTapGesture {
            isViewportFocused = true
        }
    }

    @ViewBuilder
    private var displayPane: some View {
        if let frame = bridge.latestScreenshot, let image = NSImage(data: frame.imageData) {
            Image(nsImage: image)
                .resizable()
                .aspectRatio(contentMode: .fit)
                .frame(maxWidth: .infinity, maxHeight: .infinity)
        } else {
            VStack(spacing: 10) {
                Image(systemName: "desktopcomputer")
                    .font(.system(size: 28, weight: .light))
                    .foregroundStyle(theme.accent)
                Text(bridge.vmName)
                    .font(.system(size: 15, weight: .semibold))
                    .foregroundStyle(theme.content)
                Text("\(bridge.vmState.displayName) • \(bridge.connectionState.label)")
                    .font(.system(size: 12))
                    .foregroundStyle(theme.contentSecondary)
            }
            .frame(maxWidth: .infinity, maxHeight: .infinity)
        }
    }

    private var consolePane: some View {
        VStack(alignment: .leading, spacing: 6) {
            HStack {
                Text("vsock://\(bridge.vmName)")
                    .font(.system(size: 11, weight: .medium, design: .monospaced))
                    .foregroundStyle(theme.contentSecondary)
                Spacer()
                Text(bridge.isolation.agentReachable ? "agent online" : "agent offline")
                    .font(.system(size: 10.5, weight: .medium, design: .monospaced))
                    .foregroundStyle(bridge.isolation.agentReachable ? theme.success : theme.contentTertiary)
            }
            Divider().overlay(theme.strokeSubtle)
            Text(bridge.lastActionMessage ?? "Ready for guest console output.")
                .font(.system(size: 12, design: .monospaced))
                .foregroundStyle(theme.consoleForeground)
                .frame(maxWidth: .infinity, maxHeight: .infinity, alignment: .topLeading)
        }
        .padding(12)
    }

    private var snapshotsPane: some View {
        Group {
            if bridge.snapshots.isEmpty {
                VStack(spacing: 8) {
                    Image(systemName: "clock.arrow.circlepath")
                        .font(.system(size: 24, weight: .light))
                        .foregroundStyle(theme.contentTertiary)
                    Text("No checkpoints yet")
                        .font(.system(size: 13, weight: .medium))
                        .foregroundStyle(theme.contentSecondary)
                }
            } else {
                ScrollView {
                    LazyVStack(spacing: 6) {
                        ForEach(bridge.snapshots) { snap in
                            HStack {
                                VStack(alignment: .leading, spacing: 2) {
                                    Text(snap.name)
                                        .font(.system(size: 12.5, weight: .semibold))
                                        .foregroundStyle(theme.content)
                                    Text(snap.created)
                                        .font(.system(size: 10.5, design: .monospaced))
                                        .foregroundStyle(theme.contentSecondary)
                                }
                                Spacer()
                                Button("Restore") {
                                    Task { await bridge.restoreCheckpoint(name: snap.name) }
                                }
                                .buttonStyle(.plain)
                                .font(.system(size: 11, weight: .medium))
                                .foregroundStyle(theme.accent)
                            }
                            .padding(10)
                            .background(
                                RoundedRectangle(cornerRadius: CoveCornerRadius.compact, style: .continuous)
                                    .fill(theme.control)
                            )
                        }
                    }
                    .padding(12)
                }
            }
        }
    }

    private var sharesPane: some View {
        Group {
            if bridge.sharedFolders.isEmpty {
                VStack(spacing: 8) {
                    Image(systemName: "folder.badge.questionmark")
                        .font(.system(size: 24, weight: .light))
                        .foregroundStyle(theme.contentTertiary)
                    Text("No VirtioFS shared folders mounted")
                        .font(.system(size: 13, weight: .medium))
                        .foregroundStyle(theme.contentSecondary)
                }
            } else {
                ScrollView {
                    LazyVStack(spacing: 6) {
                        ForEach(bridge.sharedFolders) { share in
                            HStack {
                                VStack(alignment: .leading, spacing: 2) {
                                    Text(share.guestTag)
                                        .font(.system(size: 12.5, weight: .semibold))
                                        .foregroundStyle(theme.content)
                                    Text(share.hostPath)
                                        .font(.system(size: 10.5, design: .monospaced))
                                        .foregroundStyle(theme.contentSecondary)
                                }
                                Spacer()
                                CoveSafetyBadge(
                                    style: share.readOnly ? .virtioFSRo : .virtioFSRw,
                                    theme: theme
                                )
                            }
                            .padding(10)
                            .background(
                                RoundedRectangle(cornerRadius: CoveCornerRadius.compact, style: .continuous)
                                    .fill(theme.control)
                            )
                        }
                    }
                    .padding(12)
                }
            }
        }
    }

    // MARK: - Helpers

    private func statusColor(for state: CoveVMState) -> Color {
        switch state {
        case .running: return theme.success
        case .paused: return theme.warning
        case .starting, .stopping: return theme.info
        case .stopped, .unknown: return theme.contentTertiary
        }
    }

    private static func checkpointTimestamp() -> String {
        let formatter = DateFormatter()
        formatter.dateFormat = "HHmmss"
        return formatter.string(from: Date())
    }
}

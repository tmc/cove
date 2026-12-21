import AppKit
import CoveUI
import SwiftUI
import VZControl

@main
struct CoveDesktopApp: App {
    @NSApplicationDelegateAdaptor(CoveAppDelegate.self) private var appDelegate
    @StateObject private var themeStore = CoveThemeStore()
    @StateObject private var model = CoveAppModel()

    var body: some Scene {
        WindowGroup("Cove", id: "main") {
            CoveRootView(themeStore: themeStore, model: model)
                .frame(minWidth: 960, minHeight: 620)
        }
        .windowStyle(.hiddenTitleBar)
        .defaultSize(width: 1220, height: 780)
        .commands {
            CommandGroup(after: .appSettings) {
                Button("Appearance & Settings…") {
                    model.showSettings.toggle()
                }
                .keyboardShortcut(",", modifiers: .command)
            }
            CommandMenu("Cove") {
                Button("Command Palette") {
                    model.showCommandPalette.toggle()
                }
                .keyboardShortcut("k", modifiers: .command)

                Button("Refresh VM Fleet") {
                    Task { await model.reloadVMs() }
                }
                .keyboardShortcut("r", modifiers: .command)

                Divider()

                Button("Replay Launch Reveal") {
                    model.triggerLaunchReveal()
                }
                .keyboardShortcut("l", modifiers: [.command, .shift])

                Divider()

                Menu("Theme") {
                    ForEach(CoveTheme.all) { t in
                        Button(t.name) {
                            themeStore.themeID = t.id
                        }
                    }
                }
                Menu("Material Style") {
                    ForEach(CoveMaterialStyle.allCases) { style in
                        Button(style.displayName) {
                            themeStore.materialStyle = style
                        }
                    }
                }
            }
        }

        MenuBarExtra("Cove", systemImage: "shield.lefthalf.filled") {
            Text("Cove · \(model.discoveredVMs.count) VMs")
            Divider()
            ForEach(model.discoveredVMs) { vm in
                Button("\(vm.hasControlSocket ? "● " : "○ ")\(vm.name)") {
                    model.selectVM(vm)
                    NSApp.activate(ignoringOtherApps: true)
                }
            }
            Divider()
            Button("Command Palette (⌘K)") {
                model.showCommandPalette = true
                NSApp.activate(ignoringOtherApps: true)
            }
            Button("Settings (⌘,)") {
                model.showSettings = true
                NSApp.activate(ignoringOtherApps: true)
            }
            Button("Refresh Fleet") {
                Task { await model.reloadVMs() }
            }
            Divider()
            Button("Quit Cove") {
                NSApp.terminate(nil)
            }
        }
    }
}

final class CoveAppDelegate: NSObject, NSApplicationDelegate {
    func applicationDidFinishLaunching(_ notification: Notification) {
        NSApp.setActivationPolicy(.regular)
        NSApp.activate(ignoringOtherApps: true)
    }

    func applicationShouldTerminateAfterLastWindowClosed(_ sender: NSApplication) -> Bool {
        false
    }
}

@MainActor
final class CoveAppModel: ObservableObject {
    @Published var discoveredVMs: [CoveDiscoveredVM] = []
    @Published var selectedVMID: String?
    @Published var showCommandPalette: Bool = false
    @Published var showSettings: Bool = false
    @Published var showLaunchReveal: Bool = true
    @Published var launchRevealStart: Date = Date()
    @Published var bridge: CoveControlBridge = CoveControlBridge(vmName: "cove-vm")

    init() {
        let found = CoveVMScanner.scan()
        self.discoveredVMs = found
        if let first = found.first {
            applySelection(first, refreshNow: false)
        }
    }

    var workspaceVMs: [CoveWorkspaceVM] {
        discoveredVMs.map(\.workspaceVM)
    }

    func reloadVMs() async {
        let found = CoveVMScanner.scan()
        discoveredVMs = found
        if let currentID = selectedVMID, let match = found.first(where: { $0.id == currentID }) {
            applySelection(match, refreshNow: true)
        } else if let first = found.first {
            applySelection(first, refreshNow: true)
        }
    }

    func selectVM(_ vm: CoveDiscoveredVM) {
        applySelection(vm, refreshNow: true)
    }

    func selectWorkspaceVM(_ vm: CoveWorkspaceVM) {
        if let match = discoveredVMs.first(where: { $0.id == vm.id }) {
            applySelection(match, refreshNow: true)
        }
    }

    func triggerLaunchReveal() {
        launchRevealStart = Date()
        showLaunchReveal = true
    }

    func launchSelectedVM() {
        guard let vm = discoveredVMs.first(where: { $0.id == selectedVMID }) else { return }
        let coveBin = FileManager.default.homeDirectoryForCurrentUser
            .appendingPathComponent("go/bin/cove").path
        guard FileManager.default.isExecutableFile(atPath: coveBin) else { return }
        let proc = Process()
        proc.executableURL = URL(fileURLWithPath: coveBin)
        proc.arguments = ["run", "--", vm.name]
        try? proc.run()
    }

    private func applySelection(_ vm: CoveDiscoveredVM, refreshNow: Bool) {
        selectedVMID = vm.id
        bridge.vmName = vm.name
        bridge.updateSharedFolders(vm.sharedFolders)
        if vm.hasControlSocket {
            bridge.setTransport(VZControlClient(vmDir: vm.vmDir))
            if refreshNow {
                Task {
                    await bridge.refresh()
                    await bridge.captureScreenshot()
                }
            }
        } else {
            bridge.setTransport(nil)
        }
    }
}

struct CoveRootView: View {
    @ObservedObject var themeStore: CoveThemeStore
    @ObservedObject var model: CoveAppModel
    @Environment(\.colorScheme) private var colorScheme
    @Environment(\.accessibilityReduceMotion) private var reduceMotion

    private var theme: CoveTheme {
        themeStore.resolvedTheme(for: colorScheme)
    }

    var body: some View {
        ZStack {
            CoveWorkspaceView(
                themeStore: themeStore,
                bridge: model.bridge,
                vms: model.workspaceVMs,
                selectedVMID: model.selectedVMID,
                isWindowActive: true,
                showTrafficLights: false,
                onSelectVM: { vm in
                    model.selectWorkspaceVM(vm)
                },
                onOpenCommandPalette: {
                    withAnimation(.easeOut(duration: 0.16)) {
                        model.showCommandPalette.toggle()
                    }
                },
                onOpenSettings: {
                    model.showSettings = true
                }
            )

            if model.showCommandPalette {
                CoveCommandPaletteOverlay(
                    themeStore: themeStore,
                    model: model,
                    theme: theme
                )
                .transition(.opacity.combined(with: .scale(scale: 0.98)))
                .zIndex(20)
            }

            if model.showLaunchReveal {
                TimelineView(.animation) { ctx in
                    let elapsed = ctx.date.timeIntervalSince(model.launchRevealStart)
                    let total = reduceMotion ? CoveLaunchRevealMath.reduceMotionTotal : CoveLaunchRevealMath.totalDuration
                    CoveLaunchReveal(
                        time: min(elapsed, total),
                        reduceMotion: reduceMotion,
                        theme: theme
                    )
                    .allowsHitTesting(elapsed < total)
                    .onChange(of: elapsed >= total) { _, done in
                        if done {
                            model.showLaunchReveal = false
                        }
                    }
                }
                .zIndex(30)
            }
        }
        .sheet(isPresented: $model.showSettings) {
            CoveSettingsSheet(themeStore: themeStore, model: model)
        }
        .task {
            await model.reloadVMs()
        }
    }
}

private struct CoveCommandPaletteOverlay: View {
    @ObservedObject var themeStore: CoveThemeStore
    @ObservedObject var model: CoveAppModel
    let theme: CoveTheme

    @State private var query: String = ""
    @State private var selectedMode: String = "All"

    private let modes = ["All", "VM", "Theme", "Material"]

    private struct ActionItem: Identifiable {
        let id: String
        let mode: String
        let title: String
        let subtitle: String
        let icon: String
        let keycap: String?
        let run: () -> Void
    }

    private var actions: [ActionItem] {
        var list: [ActionItem] = [
            ActionItem(
                id: "refresh",
                mode: "VM",
                title: "Refresh VM Fleet (~/.vz/vms)",
                subtitle: "Scan local .covevm bundles & control sockets",
                icon: "arrow.clockwise",
                keycap: "⌘R",
                run: { Task { await model.reloadVMs() } }
            ),
            ActionItem(
                id: "launch-vm",
                mode: "VM",
                title: "Launch Selected VM (\(model.bridge.vmName))",
                subtitle: "Run via ~/go/bin/cove run",
                icon: "play.circle",
                keycap: nil,
                run: { model.launchSelectedVM() }
            ),
            ActionItem(
                id: "settings",
                mode: "Theme",
                title: "Open Appearance & Settings",
                subtitle: "Themes, Liquid Glass MaterialStyles, Density",
                icon: "slider.horizontal.3",
                keycap: "⌘,",
                run: { model.showSettings = true }
            ),
            ActionItem(
                id: "reveal",
                mode: "Theme",
                title: "Replay Sheltered-Harbor Launch Reveal",
                subtitle: "4-phase damped spring + .destinationOut portal cutout",
                icon: "sparkles",
                keycap: "⇧⌘L",
                run: { model.triggerLaunchReveal() }
            )
        ]

        for t in CoveTheme.all {
            list.append(ActionItem(
                id: "theme-\(t.id)",
                mode: "Theme",
                title: "Theme: \(t.name)",
                subtitle: t.isDark ? "Display-P3 Dark" : "Display-P3 Light",
                icon: "paintpalette",
                keycap: themeStore.themeID == t.id ? "Active" : nil,
                run: { themeStore.themeID = t.id }
            ))
        }

        for style in CoveMaterialStyle.allCases {
            list.append(ActionItem(
                id: "mat-\(style.rawValue)",
                mode: "Material",
                title: "Material: \(style.displayName)",
                subtitle: style.usesLiquidGlass ? "Liquid Glass (NSGlassEffectView / hudWindow)" : "Solid / System surface",
                icon: "square.3.layers.3d",
                keycap: themeStore.materialStyle == style ? "Active" : nil,
                run: { themeStore.materialStyle = style }
            ))
        }

        return list.filter { item in
            let modeOK = selectedMode == "All" || item.mode == selectedMode
            let queryOK = query.isEmpty
                || item.title.localizedCaseInsensitiveContains(query)
                || item.subtitle.localizedCaseInsensitiveContains(query)
            return modeOK && queryOK
        }
    }

    var body: some View {
        ZStack {
            Color.black.opacity(0.45)
                .ignoresSafeArea()
                .onTapGesture {
                    model.showCommandPalette = false
                }

            VStack(spacing: 12) {
                HStack(spacing: 10) {
                    Image(systemName: "magnifyingglass")
                        .font(.system(size: 14, weight: .medium))
                        .foregroundStyle(theme.accent)
                    TextField("Search Cove actions, VMs, Display-P3 themes…", text: $query)
                        .textFieldStyle(.plain)
                        .font(.system(size: 14))
                        .foregroundStyle(theme.content)
                    Button("Esc") {
                        model.showCommandPalette = false
                    }
                    .buttonStyle(.plain)
                    .font(.system(size: 11, design: .monospaced))
                    .foregroundStyle(theme.contentSecondary)
                    .padding(.horizontal, 6)
                    .padding(.vertical, 3)
                    .background(RoundedRectangle(cornerRadius: 5).fill(theme.control))
                }
                .padding(.horizontal, 14)
                .padding(.vertical, 11)
                .background(
                    RoundedRectangle(cornerRadius: CoveCornerRadius.compact, style: .continuous)
                        .fill(theme.surfaceSubtle)
                )
                .overlay(
                    RoundedRectangle(cornerRadius: CoveCornerRadius.compact, style: .continuous)
                        .strokeBorder(theme.strokeSubtle, lineWidth: CoveStrokeWidth.subtle)
                )

                HStack(spacing: 6) {
                    ForEach(modes, id: \.self) { mode in
                        let active = selectedMode == mode
                        Button(mode) {
                            selectedMode = mode
                        }
                        .buttonStyle(.plain)
                        .font(.system(size: 11.5, weight: active ? .semibold : .medium))
                        .foregroundStyle(active ? theme.accentOnContainer : theme.contentSecondary)
                        .padding(.horizontal, 12)
                        .padding(.vertical, 5)
                        .background(
                            Capsule().fill(active ? theme.accentContainer : Color.clear)
                        )
                        .overlay(
                            Capsule().strokeBorder(active ? theme.accentBorder : Color.clear, lineWidth: CoveStrokeWidth.subtle)
                        )
                    }
                    Spacer()
                }
                .padding(4)
                .background(Capsule().fill(theme.control))
                .overlay(Capsule().strokeBorder(theme.strokeSubtle, lineWidth: CoveStrokeWidth.subtle))

                ScrollView {
                    LazyVStack(spacing: 4) {
                        ForEach(actions) { item in
                            Button {
                                item.run()
                                model.showCommandPalette = false
                            } label: {
                                HStack(spacing: 10) {
                                    Image(systemName: item.icon)
                                        .font(.system(size: 13))
                                        .foregroundStyle(theme.accent)
                                        .frame(width: 22)
                                    VStack(alignment: .leading, spacing: 1.5) {
                                        Text(item.title)
                                            .font(.system(size: 12.5, weight: .semibold))
                                            .foregroundStyle(theme.content)
                                        Text(item.subtitle)
                                            .font(.system(size: 11))
                                            .foregroundStyle(theme.contentSecondary)
                                    }
                                    Spacer()
                                    if let keycap = item.keycap {
                                        CoveKeycap(keycap, theme: theme)
                                    }
                                }
                                .padding(.horizontal, 10)
                                .padding(.vertical, 8)
                                .background(
                                    RoundedRectangle(cornerRadius: CoveCornerRadius.compact, style: .continuous)
                                        .fill(theme.control)
                                )
                            }
                            .buttonStyle(.plain)
                        }
                    }
                }
                .frame(maxHeight: 340)
            }
            .padding(16)
            .frame(width: 580)
            .coveMaterialBackground(
                style: themeStore.materialStyle,
                theme: theme,
                cornerRadius: CoveCornerRadius.window,
                isActive: true
            )
            .overlay(
                RoundedRectangle(cornerRadius: CoveCornerRadius.window, style: .continuous)
                    .strokeBorder(theme.accentBorder, lineWidth: CoveStrokeWidth.standard)
            )
            .shadow(color: Color.black.opacity(0.45), radius: 28, y: 12)
        }
    }
}

private struct CoveSettingsSheet: View {
    @ObservedObject var themeStore: CoveThemeStore
    @ObservedObject var model: CoveAppModel
    @Environment(\.colorScheme) private var colorScheme
    @Environment(\.dismiss) private var dismiss

    private var theme: CoveTheme {
        themeStore.resolvedTheme(for: colorScheme)
    }

    var body: some View {
        VStack(alignment: .leading, spacing: 16) {
            HStack {
                Image(systemName: "slider.horizontal.3")
                    .foregroundStyle(theme.accent)
                Text("Cove Appearance & Materials")
                    .font(.system(size: 16, weight: .semibold))
                    .foregroundStyle(theme.content)
                Spacer()
                Button("Done") { dismiss() }
                    .buttonStyle(.plain)
                    .font(.system(size: 12, weight: .semibold))
                    .foregroundStyle(theme.accentOnSolid)
                    .padding(.horizontal, 12)
                    .padding(.vertical, 6)
                    .background(RoundedRectangle(cornerRadius: CoveCornerRadius.compact).fill(theme.accentSolid))
            }

            Divider().overlay(theme.strokeSubtle)

            VStack(alignment: .leading, spacing: 8) {
                Text("Display-P3 Theme")
                    .font(.system(size: 12, weight: .semibold))
                    .foregroundStyle(theme.contentSecondary)
                HStack(spacing: 8) {
                    ForEach(CoveTheme.all) { candidate in
                        let selected = themeStore.themeID == candidate.id
                        Button {
                            themeStore.themeID = candidate.id
                        } label: {
                            VStack(alignment: .leading, spacing: 6) {
                                HStack(spacing: 4) {
                                    Circle().fill(candidate.canvas).frame(width: 14, height: 14)
                                        .overlay(Circle().strokeBorder(candidate.stroke, lineWidth: 0.7))
                                    Circle().fill(candidate.accent).frame(width: 14, height: 14)
                                    Circle().fill(candidate.success).frame(width: 10, height: 10)
                                }
                                Text(candidate.name)
                                    .font(.system(size: 11, weight: .semibold))
                                    .foregroundStyle(theme.content)
                                    .lineLimit(1)
                            }
                            .padding(10)
                            .frame(maxWidth: .infinity, alignment: .leading)
                            .background(
                                RoundedRectangle(cornerRadius: CoveCornerRadius.card, style: .continuous)
                                    .fill(selected ? theme.accentContainer : theme.control)
                            )
                            .overlay(
                                RoundedRectangle(cornerRadius: CoveCornerRadius.card, style: .continuous)
                                    .strokeBorder(selected ? theme.accentBorder : theme.strokeSubtle, lineWidth: selected ? 1.0 : 0.7)
                            )
                        }
                        .buttonStyle(.plain)
                    }
                }
            }

            VStack(alignment: .leading, spacing: 8) {
                Text("MaterialStyle v2 (Liquid Glass)")
                    .font(.system(size: 12, weight: .semibold))
                    .foregroundStyle(theme.contentSecondary)
                HStack(spacing: 8) {
                    ForEach(CoveMaterialStyle.allCases) { style in
                        let selected = themeStore.materialStyle == style
                        Button {
                            themeStore.materialStyle = style
                        } label: {
                            Text(style.displayName)
                                .font(.system(size: 11.5, weight: selected ? .semibold : .medium))
                                .foregroundStyle(selected ? theme.accentOnContainer : theme.content)
                                .padding(.horizontal, 12)
                                .padding(.vertical, 7)
                                .background(
                                    RoundedRectangle(cornerRadius: CoveCornerRadius.compact, style: .continuous)
                                        .fill(selected ? theme.accentContainer : theme.control)
                                )
                                .overlay(
                                    RoundedRectangle(cornerRadius: CoveCornerRadius.compact, style: .continuous)
                                        .strokeBorder(selected ? theme.accentBorder : theme.strokeSubtle, lineWidth: 0.7)
                                )
                        }
                        .buttonStyle(.plain)
                    }
                }
            }

            HStack {
                VStack(alignment: .leading, spacing: 2) {
                    Text("Layout Density")
                        .font(.system(size: 12, weight: .semibold))
                        .foregroundStyle(theme.content)
                    Text("Comfortable vs compact panel rhythm")
                        .font(.system(size: 11))
                        .foregroundStyle(theme.contentSecondary)
                }
                Spacer()
                ForEach(CoveDensity.allCases) { density in
                    let selected = themeStore.density == density
                    Button(density.rawValue.capitalized) {
                        themeStore.density = density
                    }
                    .buttonStyle(.plain)
                    .font(.system(size: 11.5, weight: selected ? .semibold : .medium))
                    .foregroundStyle(selected ? theme.accentOnContainer : theme.content)
                    .padding(.horizontal, 12)
                    .padding(.vertical, 6)
                    .background(
                        RoundedRectangle(cornerRadius: CoveCornerRadius.compact).fill(selected ? theme.accentContainer : theme.control)
                    )
                }
            }

            HStack {
                VStack(alignment: .leading, spacing: 2) {
                    Text("Follow System Appearance")
                        .font(.system(size: 12, weight: .semibold))
                        .foregroundStyle(theme.content)
                    Text("Pairs Deep Harbor (dark) with Porcelain Light (light)")
                        .font(.system(size: 11))
                        .foregroundStyle(theme.contentSecondary)
                }
                Spacer()
                CoveCapsuleSwitch(isOn: $themeStore.followSystemAppearance, theme: theme)
            }
        }
        .padding(20)
        .frame(width: 660)
        .background(theme.surface)
        .preferredColorScheme(theme.isDark ? .dark : .light)
    }
}

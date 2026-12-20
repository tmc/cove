import SwiftUI

internal struct CoveWorkspaceChromeView: View {
    private let theme: CoveTheme
    @State private var selectedVMID: String = "macos-agent-01"
    @State private var selectedConsoleTab: Int = 0
    @State private var sidebarExpanded: Bool = true

    internal init(theme: CoveTheme = .deepHarbor) {
        self.theme = theme
    }

    var body: some View {
        VStack(spacing: 0) {
            topTabChrome
            Rectangle()
                .fill(theme.strokeSubtle)
                .frame(height: CoveStrokeWidth.subtle)

            HStack(spacing: 0) {
                if sidebarExpanded {
                    vmSidebar
                    Rectangle()
                        .fill(theme.strokeSubtle)
                        .frame(width: CoveStrokeWidth.subtle)
                }

                VStack(spacing: 0) {
                    isolationHeaderBar
                    Rectangle()
                        .fill(theme.strokeSubtle)
                        .frame(height: CoveStrokeWidth.subtle)

                    guestDesktopStage
                        .padding(12)

                    Rectangle()
                        .fill(theme.strokeSubtle)
                        .frame(height: CoveStrokeWidth.subtle)

                    consoleSplitPane
                }
                .frame(maxWidth: .infinity, maxHeight: .infinity)
                .background(theme.canvas)
            }
            .frame(maxWidth: .infinity, maxHeight: .infinity)

            Rectangle()
                .fill(theme.strokeSubtle)
                .frame(height: CoveStrokeWidth.subtle)

            bottomTelemetryStrip
        }
        .frame(width: 1180, height: 760)
        .background(theme.canvas)
    }

    // MARK: - Top Tab Chrome

    private var topTabChrome: some View {
        HStack(spacing: 10) {
            CoveTrafficLights(active: true, theme: theme)

            Button(action: { sidebarExpanded.toggle() }) {
                Image(systemName: "sidebar.left")
                    .font(.system(size: 13, weight: .medium))
                    .foregroundStyle(theme.contentSecondary)
                    .frame(width: 26, height: 26)
                    .background(
                        RoundedRectangle(cornerRadius: CoveCornerRadius.micro, style: .continuous)
                            .fill(theme.control)
                    )
                    .overlay(
                        RoundedRectangle(cornerRadius: CoveCornerRadius.micro, style: .continuous)
                            .strokeBorder(theme.strokeSubtle, lineWidth: CoveStrokeWidth.subtle)
                    )
            }
            .buttonStyle(.plain)

            HStack(spacing: 6) {
                ZStack {
                    RoundedRectangle(cornerRadius: 6, style: .continuous)
                        .fill(theme.accentContainer)
                        .overlay(
                            RoundedRectangle(cornerRadius: 6, style: .continuous)
                                .strokeBorder(theme.accentBorder, lineWidth: CoveStrokeWidth.subtle)
                        )
                    Image(systemName: "shield.lefthalf.filled")
                        .font(.system(size: 11, weight: .semibold))
                        .foregroundStyle(theme.accent)
                }
                .frame(width: 22, height: 22)

                Text("Cove")
                    .font(.system(size: 12.5, weight: .semibold))
                    .foregroundStyle(theme.content)
            }
            .padding(.trailing, 4)

            // 16.5pt Pill Tab Bar
            HStack(spacing: 6) {
                ChromeTabPill(
                    title: "macos-agent-01",
                    subtitle: "macOS 15.4",
                    icon: "laptopcomputer",
                    isRunning: true,
                    isActive: true,
                    theme: theme
                )
                ChromeTabPill(
                    title: "ubuntu-dev-arm64",
                    subtitle: "Linux",
                    icon: "terminal",
                    isRunning: true,
                    isActive: false,
                    theme: theme
                )
                ChromeTabPill(
                    title: "ci-clean-build",
                    subtitle: "Snapshot",
                    icon: "clock.arrow.circlepath",
                    isRunning: false,
                    isActive: false,
                    theme: theme
                )

                ZStack {
                    Circle()
                        .fill(theme.control)
                        .overlay(Circle().strokeBorder(theme.strokeSubtle, lineWidth: CoveStrokeWidth.subtle))
                    Image(systemName: "plus")
                        .font(.system(size: 11, weight: .semibold))
                        .foregroundStyle(theme.contentSecondary)
                }
                .frame(width: 26, height: 26)
            }

            Spacer(minLength: 8)

            CoveSearchField(
                text: "",
                placeholder: "Quick Actions…",
                shortcut: "⌘K",
                theme: theme
            )
            .frame(width: 192)

            HStack(spacing: 6) {
                ChromeIconButton(icon: "camera", theme: theme)
                ChromeIconButton(icon: "rectangle.split.2x1", active: true, theme: theme)
                ChromeIconButton(icon: "gearshape", theme: theme)
            }
        }
        .padding(.horizontal, 14)
        .frame(height: 46)
        .background(theme.surface)
    }

    // MARK: - Collapsible VM Sidebar

    private var vmSidebar: some View {
        VStack(alignment: .leading, spacing: 10) {
            // macOS SLA Card (2/2 macOS limit)
            VStack(alignment: .leading, spacing: 6) {
                HStack {
                    Text("APPLE SLA · MACOS VMS")
                        .font(.system(size: 9.5, weight: .semibold, design: .monospaced))
                        .foregroundStyle(theme.contentTertiary)
                    Spacer()
                    Text("2/2 macOS")
                        .font(.system(size: 10, weight: .semibold, design: .monospaced))
                        .foregroundStyle(theme.successOnContainer)
                        .padding(.horizontal, 6)
                        .padding(.vertical, 2)
                        .background(Capsule(style: .continuous).fill(theme.successContainer))
                        .overlay(Capsule(style: .continuous).strokeBorder(theme.successBorder, lineWidth: CoveStrokeWidth.subtle))
                }
                HStack(spacing: 5) {
                    Capsule(style: .continuous)
                        .fill(theme.accent)
                        .frame(height: 4)
                    Capsule(style: .continuous)
                        .fill(theme.success)
                        .frame(height: 4)
                }
                Text("2 macOS guests active · Linux unlimited")
                    .font(.system(size: 10))
                    .foregroundStyle(theme.contentTertiary)
                    .lineLimit(1)
            }
            .padding(9)
            .background(
                RoundedRectangle(cornerRadius: CoveCornerRadius.compact, style: .continuous)
                    .fill(theme.surfaceRaised)
            )
            .overlay(
                RoundedRectangle(cornerRadius: CoveCornerRadius.compact, style: .continuous)
                    .strokeBorder(theme.strokeSubtle, lineWidth: CoveStrokeWidth.subtle)
            )

            // Running
            SidebarSectionHeader(title: "RUNNING", count: "2", theme: theme)
            VStack(spacing: 5) {
                SidebarVMRow(
                    item: SidebarVMItem(
                        id: "macos-agent-01",
                        name: "macos-agent-01",
                        osBadge: "macOS 15.4",
                        spec: "4 vCPU · 8 GB · :ro",
                        isRunning: true,
                        isAgentVM: true,
                        icon: "laptopcomputer"
                    ),
                    isSelected: selectedVMID == "macos-agent-01",
                    theme: theme
                )
                .onTapGesture { selectedVMID = "macos-agent-01" }

                SidebarVMRow(
                    item: SidebarVMItem(
                        id: "ubuntu-dev-arm64",
                        name: "ubuntu-dev-arm64",
                        osBadge: "Ubuntu 24.04",
                        spec: "4 vCPU · 6 GB · Rosetta",
                        isRunning: true,
                        isAgentVM: false,
                        icon: "terminal"
                    ),
                    isSelected: selectedVMID == "ubuntu-dev-arm64",
                    theme: theme
                )
                .onTapGesture { selectedVMID = "ubuntu-dev-arm64" }
            }

            // Stopped
            SidebarSectionHeader(title: "STOPPED", count: "2", theme: theme)
            VStack(spacing: 4) {
                SidebarCompactRow(
                    name: "macos-release-qa",
                    badge: "macOS 15.3",
                    meta: "42 GB APFS",
                    icon: "laptopcomputer",
                    theme: theme
                )
                SidebarCompactRow(
                    name: "alpine-sandbox",
                    badge: "Linux",
                    meta: "2.1 GB",
                    icon: "server.rack",
                    theme: theme
                )
            }

            // Templates
            SidebarSectionHeader(title: "TEMPLATES", count: "2", theme: theme)
            VStack(spacing: 4) {
                SidebarCompactRow(
                    name: "macos-15-golden",
                    badge: "Base",
                    meta: "Locked",
                    icon: "square.stack.3d.up",
                    theme: theme
                )
                SidebarCompactRow(
                    name: "ubuntu-24-agent",
                    badge: "Cloud-Init",
                    meta: "Ready",
                    icon: "square.stack.3d.up",
                    theme: theme
                )
            }

            // Snapshots
            SidebarSectionHeader(title: "SNAPSHOTS", count: "2", theme: theme)
            VStack(spacing: 4) {
                SidebarSnapshotRow(
                    name: "clean-pre-agent",
                    meta: "12m ago · 0 B",
                    isCurrent: true,
                    theme: theme
                )
                SidebarSnapshotRow(
                    name: "fresh-brew-deps",
                    meta: "2h ago · 418 MB",
                    isCurrent: false,
                    theme: theme
                )
            }

            Spacer(minLength: 4)

            // Bottom Sidebar Actions
            HStack(spacing: 6) {
                HStack(spacing: 5) {
                    Image(systemName: "plus")
                        .font(.system(size: 10.5, weight: .semibold))
                    Text("New VM")
                        .font(.system(size: 11, weight: .medium))
                }
                .foregroundStyle(theme.accentOnContainer)
                .frame(maxWidth: .infinity)
                .padding(.vertical, 6)
                .background(
                    RoundedRectangle(cornerRadius: CoveCornerRadius.compact, style: .continuous)
                        .fill(theme.accentContainer)
                )
                .overlay(
                    RoundedRectangle(cornerRadius: CoveCornerRadius.compact, style: .continuous)
                        .strokeBorder(theme.accentBorder, lineWidth: CoveStrokeWidth.subtle)
                )

                HStack(spacing: 5) {
                    Image(systemName: "cpu")
                        .font(.system(size: 10.5, weight: .semibold))
                    Text("Fork")
                        .font(.system(size: 11, weight: .medium))
                }
                .foregroundStyle(theme.contentSecondary)
                .padding(.horizontal, 10)
                .padding(.vertical, 6)
                .background(
                    RoundedRectangle(cornerRadius: CoveCornerRadius.compact, style: .continuous)
                        .fill(theme.control)
                )
                .overlay(
                    RoundedRectangle(cornerRadius: CoveCornerRadius.compact, style: .continuous)
                        .strokeBorder(theme.strokeSubtle, lineWidth: CoveStrokeWidth.subtle)
                )
            }
        }
        .padding(11)
        .frame(width: 242, alignment: .topLeading)
        .frame(maxHeight: .infinity)
        .background(theme.surfaceSubtle)
    }

    // MARK: - Host-vs-Guest Isolation Banner

    private var isolationHeaderBar: some View {
        HStack(spacing: 8) {
            HStack(spacing: 6) {
                Circle()
                    .fill(theme.success)
                    .frame(width: 7, height: 7)
                Text("macos-agent-01")
                    .font(.system(size: 12.5, weight: .semibold))
                    .foregroundStyle(theme.content)
                    .lineLimit(1)
                    .fixedSize()
            }

            CoveSafetyBadge(style: .sandboxed, theme: theme)
            CoveSafetyBadge("Checkpoint: clean-pre-agent", style: .checkpoint, theme: theme)
            CoveSafetyBadge("VirtioFS :ro", style: .virtioFSRo, theme: theme)

            Spacer(minLength: 8)

            HStack(spacing: 6) {
                HStack(spacing: 4) {
                    Image(systemName: "lock.fill")
                        .font(.system(size: 9.5, weight: .semibold))
                        .foregroundStyle(theme.success)
                    Text("Host Sealed")
                        .font(.system(size: 10.5, weight: .medium))
                        .foregroundStyle(theme.contentSecondary)
                        .lineLimit(1)
                }
                .fixedSize()
                .padding(.horizontal, 8)
                .padding(.vertical, 4)
                .background(Capsule(style: .continuous).fill(theme.control))
                .overlay(Capsule(style: .continuous).strokeBorder(theme.strokeSubtle, lineWidth: CoveStrokeWidth.subtle))

                HeaderActionPill(icon: "clock.arrow.circlepath", title: "Checkpoint", theme: theme)
                HeaderActionPill(icon: "pause.fill", title: "Suspend", theme: theme)
            }
        }
        .padding(.horizontal, 12)
        .frame(height: 38)
        .background(theme.surface)
    }

    // MARK: - Guest macOS Desktop with 1.0pt Active Accent Focus Ring

    private var guestDesktopStage: some View {
        ZStack {
            // Subtle outer accent glow halo
            RoundedRectangle(cornerRadius: CoveCornerRadius.card + 2, style: .continuous)
                .stroke(theme.accentRingOuter, lineWidth: 3)
                .padding(-1.5)

            // Realistic Guest macOS Desktop Canvas
            ZStack(alignment: .top) {
                // Distinct guest twilight coastal wallpaper (clearly separated from Cove's host chrome)
                LinearGradient(
                    colors: [
                        Color(.displayP3, red: 0.085, green: 0.165, blue: 0.285, opacity: 1),
                        Color(.displayP3, red: 0.145, green: 0.255, blue: 0.375, opacity: 1),
                        Color(.displayP3, red: 0.095, green: 0.205, blue: 0.295, opacity: 1),
                        Color(.displayP3, red: 0.055, green: 0.110, blue: 0.195, opacity: 1)
                    ],
                    startPoint: .topLeading,
                    endPoint: .bottomTrailing
                )

                // Soft atmospheric wallpaper light arcs
                Circle()
                    .fill(Color(.displayP3, red: 0.32, green: 0.72, blue: 0.78, opacity: 0.16))
                    .frame(width: 420, height: 420)
                    .offset(x: 240, y: -120)

                Circle()
                    .fill(Color(.displayP3, red: 0.48, green: 0.42, blue: 0.84, opacity: 0.12))
                    .frame(width: 340, height: 340)
                    .offset(x: -240, y: 120)

                VStack(spacing: 0) {
                    // Guest macOS Menu Bar
                    guestMenuBar

                    // Guest Desktop Windows Area
                    ZStack {
                        // Secondary Guest Finder Window (right)
                        guestFinderWindow
                            .offset(x: 245, y: 12)

                        // Primary Guest Terminal / Agent Window (left-center)
                        guestTerminalWindow
                            .offset(x: -145, y: -4)

                        // Top-right floating guest telemetry pill
                        VStack {
                            HStack {
                                Spacer()
                                HStack(spacing: 6) {
                                    Circle()
                                        .fill(theme.accent)
                                        .frame(width: 6, height: 6)
                                    Text("GUEST DISPLAY · 2560×1600 HiDPI · 60 FPS")
                                        .font(.system(size: 9.5, weight: .semibold, design: .monospaced))
                                        .foregroundStyle(Color.white.opacity(0.88))
                                }
                                .padding(.horizontal, 8)
                                .padding(.vertical, 4)
                                .background(
                                    Capsule(style: .continuous)
                                        .fill(Color.black.opacity(0.42))
                                )
                                .overlay(
                                    Capsule(style: .continuous)
                                        .strokeBorder(theme.accentBorder, lineWidth: CoveStrokeWidth.subtle)
                                )
                            }
                            Spacer()
                        }
                        .padding(10)
                    }
                    .frame(maxWidth: .infinity, maxHeight: .infinity)

                    // Guest macOS Dock
                    guestDock
                        .padding(.bottom, 8)
                }
            }
            .clipShape(RoundedRectangle(cornerRadius: CoveCornerRadius.card, style: .continuous))
            .overlay(
                // Exact 1.0pt active accent focus ring
                RoundedRectangle(cornerRadius: CoveCornerRadius.card, style: .continuous)
                    .strokeBorder(theme.accentLine, lineWidth: CoveStrokeWidth.standard)
            )
        }
        .frame(maxWidth: .infinity, maxHeight: .infinity)
    }

    private var guestMenuBar: some View {
        HStack(spacing: 12) {
            HStack(spacing: 10) {
                Image(systemName: "laptopcomputer")
                    .font(.system(size: 10, weight: .semibold))
                Text("Terminal")
                    .font(.system(size: 10.5, weight: .bold))
                Text("Shell")
                    .font(.system(size: 10.5))
                Text("Edit")
                    .font(.system(size: 10.5))
                Text("View")
                    .font(.system(size: 10.5))
                Text("Window")
                    .font(.system(size: 10.5))
            }
            .foregroundStyle(Color.white.opacity(0.92))

            Spacer()

            HStack(spacing: 10) {
                Text("GUEST · macOS 15.4")
                    .font(.system(size: 9, weight: .semibold, design: .monospaced))
                    .foregroundStyle(theme.accentOnContainer)
                    .padding(.horizontal, 6)
                    .padding(.vertical, 1.5)
                    .background(Capsule(style: .continuous).fill(theme.accentContainer))
                Image(systemName: "wifi")
                    .font(.system(size: 9.5))
                Text("100%")
                    .font(.system(size: 10, design: .monospaced))
                Text("Tue 12:35 PM")
                    .font(.system(size: 10, weight: .medium))
            }
            .foregroundStyle(Color.white.opacity(0.86))
        }
        .padding(.horizontal, 12)
        .frame(height: 22)
        .background(Color.black.opacity(0.36))
    }

    private var guestTerminalWindow: some View {
        VStack(alignment: .leading, spacing: 0) {
            HStack(spacing: 8) {
                CoveTrafficLights(active: true, theme: theme)
                Spacer()
                HStack(spacing: 5) {
                    Image(systemName: "terminal")
                        .font(.system(size: 9.5))
                        .foregroundStyle(theme.accent)
                    Text("agent@macos-agent-01 — /Volumes/workspace (:ro)")
                        .font(.system(size: 10.5, weight: .medium))
                        .foregroundStyle(Color.white.opacity(0.84))
                }
                Spacer()
                Text("zsh")
                    .font(.system(size: 9.5, design: .monospaced))
                    .foregroundStyle(Color.white.opacity(0.45))
            }
            .padding(.horizontal, 10)
            .frame(height: 26)
            .background(Color(.displayP3, red: 0.11, green: 0.14, blue: 0.18, opacity: 0.96))

            VStack(alignment: .leading, spacing: 4) {
                GuestTerminalLine(prompt: "agent@guest", cmd: "mount | grep workspace", color: theme.accent)
                GuestTerminalOutput(text: "virtiofs on /Volumes/workspace (virtiofs, read-only, nosuid)", color: theme.infoOnContainer)
                GuestTerminalLine(prompt: "agent@guest", cmd: "go test ./internal/vm/... -count=1", color: theme.accent)
                GuestTerminalOutput(text: "ok   github.com/tmc/cove/internal/vm/apfs      0.118s", color: theme.successOnContainer)
                GuestTerminalOutput(text: "ok   github.com/tmc/cove/internal/vm/virtiofs  0.204s", color: theme.successOnContainer)
                GuestTerminalOutput(text: "ok   github.com/tmc/cove/internal/vm/vsock     0.092s", color: theme.successOnContainer)
                GuestTerminalLine(prompt: "agent@guest", cmd: "touch /Volumes/workspace/.probe", color: theme.accent)
                GuestTerminalOutput(text: "touch: /Volumes/workspace/.probe: Read-only file system", color: theme.warningOnContainer)
                HStack(spacing: 4) {
                    Text("agent@guest %")
                        .font(.system(size: 10.5, weight: .semibold, design: .monospaced))
                        .foregroundStyle(theme.accent)
                    Rectangle()
                        .fill(theme.consoleCursor)
                        .frame(width: 6.5, height: 12)
                }
                .padding(.top, 2)
            }
            .padding(11)
            .frame(maxWidth: .infinity, maxHeight: .infinity, alignment: .topLeading)
            .background(Color(.displayP3, red: 0.045, green: 0.068, blue: 0.098, opacity: 0.96))
        }
        .frame(width: 470, height: 248)
        .clipShape(RoundedRectangle(cornerRadius: 10, style: .continuous))
        .overlay(
            RoundedRectangle(cornerRadius: 10, style: .continuous)
                .strokeBorder(Color.white.opacity(0.16), lineWidth: 0.8)
        )
        .shadow(color: Color.black.opacity(0.45), radius: 14, x: 0, y: 8)
    }

    private var guestFinderWindow: some View {
        VStack(alignment: .leading, spacing: 0) {
            HStack(spacing: 8) {
                CoveTrafficLights(active: false, theme: theme)
                Text("workspace")
                    .font(.system(size: 10.5, weight: .semibold))
                    .foregroundStyle(Color.white.opacity(0.84))
                Spacer()
                HStack(spacing: 3) {
                    Image(systemName: "lock.fill")
                        .font(.system(size: 8.5))
                    Text("Read-Only")
                        .font(.system(size: 9, weight: .semibold))
                }
                .foregroundStyle(theme.infoOnContainer)
                .padding(.horizontal, 6)
                .padding(.vertical, 2)
                .background(Capsule(style: .continuous).fill(theme.infoContainer))
            }
            .padding(.horizontal, 10)
            .frame(height: 26)
            .background(Color(.displayP3, red: 0.13, green: 0.16, blue: 0.21, opacity: 0.94))

            VStack(alignment: .leading, spacing: 6) {
                GuestFinderRow(icon: "folder.fill", name: "cmd", meta: "Dir · :ro", tint: theme.info)
                GuestFinderRow(icon: "folder.fill", name: "internal", meta: "Dir · :ro", tint: theme.info)
                GuestFinderRow(icon: "folder.fill", name: "swift/CoveUI", meta: "Dir · :ro", tint: theme.info)
                GuestFinderRow(icon: "doc.text.fill", name: "go.mod", meta: "2.4 KB", tint: theme.contentSecondary)
                GuestFinderRow(icon: "doc.text.fill", name: "Makefile", meta: "4.1 KB", tint: theme.contentSecondary)
                GuestFinderRow(icon: "doc.text.fill", name: "README.md", meta: "8.9 KB", tint: theme.contentSecondary)
            }
            .padding(10)
            .frame(maxWidth: .infinity, maxHeight: .infinity, alignment: .topLeading)
            .background(Color(.displayP3, red: 0.085, green: 0.115, blue: 0.155, opacity: 0.94))
        }
        .frame(width: 256, height: 214)
        .clipShape(RoundedRectangle(cornerRadius: 10, style: .continuous))
        .overlay(
            RoundedRectangle(cornerRadius: 10, style: .continuous)
                .strokeBorder(Color.white.opacity(0.14), lineWidth: 0.7)
        )
        .shadow(color: Color.black.opacity(0.35), radius: 10, x: 0, y: 6)
    }

    private var guestDock: some View {
        HStack(spacing: 8) {
            GuestDockTile(icon: "folder.fill", color: theme.info)
            GuestDockTile(icon: "terminal.fill", color: theme.accent)
            GuestDockTile(icon: "globe", color: Color(.displayP3, red: 0.35, green: 0.65, blue: 0.95))
            GuestDockTile(icon: "doc.text.fill", color: theme.warning)
            GuestDockTile(icon: "gearshape.fill", color: theme.contentSecondary)
        }
        .padding(.horizontal, 10)
        .padding(.vertical, 5)
        .background(
            Capsule(style: .continuous)
                .fill(Color.black.opacity(0.38))
        )
        .overlay(
            Capsule(style: .continuous)
                .strokeBorder(Color.white.opacity(0.16), lineWidth: 0.6)
        )
    }

    // MARK: - Serial / vz-agent Console Split Pane

    private var consoleSplitPane: some View {
        VStack(alignment: .leading, spacing: 0) {
            // Console Header
            HStack(spacing: 8) {
                HStack(spacing: 4) {
                    ConsoleTabButton(title: "vz-agent (vsock:2048)", active: selectedConsoleTab == 0, theme: theme)
                        .onTapGesture { selectedConsoleTab = 0 }
                    ConsoleTabButton(title: "Serial ttyS0", active: selectedConsoleTab == 1, theme: theme)
                        .onTapGesture { selectedConsoleTab = 1 }
                    ConsoleTabButton(title: "VirtioFS Audit", active: selectedConsoleTab == 2, theme: theme)
                        .onTapGesture { selectedConsoleTab = 2 }
                }

                Spacer()

                HStack(spacing: 6) {
                    Circle()
                        .fill(theme.success)
                        .frame(width: 6, height: 6)
                    Text("vsock connected · 0.4ms RTT")
                        .font(.system(size: 10, design: .monospaced))
                        .foregroundStyle(theme.contentSecondary)
                }

                CoveKeycap("⌘J", theme: theme)
            }
            .padding(.horizontal, 12)
            .frame(height: 30)
            .background(theme.surface)

            Rectangle()
                .fill(theme.strokeSubtle)
                .frame(height: CoveStrokeWidth.subtle)

            // Console Log Output
            VStack(alignment: .leading, spacing: 3.5) {
                ConsoleLogRow(time: "12:34:02.114", tag: "vz-agent", tagColor: theme.accent, text: "vsock handshake verified (cid=4, guest=macOS-15.4-arm64, proto=v2)", theme: theme)
                ConsoleLogRow(time: "12:34:02.408", tag: "virtiofs", tagColor: theme.info, text: "mounted ~/go/src/github.com/tmc/cove -> /Volumes/workspace mode=:ro (host protected)", theme: theme)
                ConsoleLogRow(time: "12:34:05.891", tag: "snapshot", tagColor: theme.success, text: "APFS clone \"clean-pre-agent\" committed in 38ms (0 B copy-on-write delta)", theme: theme)
                ConsoleLogRow(time: "12:34:18.042", tag: "rosetta ", tagColor: theme.info, text: "x86-64 translation daemon ready · AOT cache warm", theme: theme)
                ConsoleLogRow(time: "12:35:11.620", tag: "boundary", tagColor: theme.warning, text: "blocked guest write to /Volumes/workspace/.probe (EROFS enforced by host)", theme: theme)
                ConsoleLogRow(time: "12:35:12.044", tag: "vz-agent", tagColor: theme.success, text: "guest test run passed (14/14) · workspace clean · ready for next command", theme: theme)

                HStack(spacing: 6) {
                    Text("cove-ctl@macos-agent-01 %")
                        .font(.system(size: 10.5, weight: .semibold, design: .monospaced))
                        .foregroundStyle(theme.accent)
                    Text("cove snapshot status --vm macos-agent-01")
                        .font(.system(size: 10.5, design: .monospaced))
                        .foregroundStyle(theme.consoleForeground)
                    Rectangle()
                        .fill(theme.consoleCursor)
                        .frame(width: 6, height: 11)
                }
                .padding(.top, 2)
            }
            .padding(.horizontal, 12)
            .padding(.vertical, 8)
            .frame(maxWidth: .infinity, maxHeight: .infinity, alignment: .topLeading)
            .background(theme.consoleBackground)
        }
        .frame(height: 176)
    }

    // MARK: - Quiet Bottom Telemetry & Safety Strip

    private var bottomTelemetryStrip: some View {
        HStack(spacing: 12) {
            TelemetryMeter(label: "CPU", valueText: "18%", fraction: 0.18, color: theme.accent, theme: theme)
            TelemetryMeter(label: "RAM", valueText: "3.4 / 8 GB", fraction: 0.425, color: theme.info, theme: theme)

            HStack(spacing: 5) {
                Text("GUEST IP")
                    .font(.system(size: 9.5, weight: .semibold, design: .monospaced))
                    .foregroundStyle(theme.contentTertiary)
                Text("192.168.64.14")
                    .font(.system(size: 10.5, weight: .medium, design: .monospaced))
                    .foregroundStyle(theme.content)
            }

            Rectangle()
                .fill(theme.strokeSubtle)
                .frame(width: 1, height: 16)

            CoveSafetyBadge(style: .rosetta, theme: theme)

            HStack(spacing: 5) {
                Circle()
                    .fill(theme.success)
                    .frame(width: 6, height: 6)
                Text("vsock :2048")
                    .font(.system(size: 10.5, weight: .medium, design: .monospaced))
                    .foregroundStyle(theme.contentSecondary)
            }

            Spacer(minLength: 8)

            // One-click rollback pill
            HStack(spacing: 6) {
                Image(systemName: "arrow.uturn.backward")
                    .font(.system(size: 10, weight: .semibold))
                Text("Rollback to clean-pre-agent")
                    .font(.system(size: 10.5, weight: .semibold))
                CoveKeycap("⌘⇧R", theme: theme)
            }
            .foregroundStyle(theme.accentOnContainer)
            .padding(.leading, 9)
            .padding(.trailing, 5)
            .padding(.vertical, 4)
            .background(
                Capsule(style: .continuous)
                    .fill(theme.accentContainer)
            )
            .overlay(
                Capsule(style: .continuous)
                    .strokeBorder(theme.accentBorder, lineWidth: CoveStrokeWidth.subtle)
            )
        }
        .padding(.horizontal, 14)
        .frame(height: 36)
        .background(theme.surface)
    }
}

// MARK: - Private Helpers

private struct ChromeTabPill: View {
    let title: String
    let subtitle: String
    let icon: String
    let isRunning: Bool
    let isActive: Bool
    let theme: CoveTheme

    var body: some View {
        HStack(spacing: 6) {
            Circle()
                .fill(isRunning ? theme.success : theme.contentTertiary)
                .frame(width: 6, height: 6)
            Image(systemName: icon)
                .font(.system(size: 10.5, weight: .medium))
                .foregroundStyle(isActive ? theme.accent : theme.contentSecondary)
            Text(title)
                .font(.system(size: 11.5, weight: isActive ? .semibold : .medium))
                .foregroundStyle(isActive ? theme.content : theme.contentSecondary)
                .lineLimit(1)
            Text(subtitle)
                .font(.system(size: 9.5, design: .monospaced))
                .foregroundStyle(theme.contentTertiary)
                .lineLimit(1)
            if isActive {
                Image(systemName: "xmark")
                    .font(.system(size: 8.5, weight: .semibold))
                    .foregroundStyle(theme.contentTertiary)
            }
        }
        .padding(.horizontal, 11)
        .padding(.vertical, 5.5)
        .background(
            RoundedRectangle(cornerRadius: CoveCornerRadius.tabSelection, style: .continuous)
                .fill(isActive ? theme.surfaceRaised : theme.control)
        )
        .overlay(
            RoundedRectangle(cornerRadius: CoveCornerRadius.tabSelection, style: .continuous)
                .strokeBorder(isActive ? theme.accentBorder : theme.strokeSubtle, lineWidth: isActive ? CoveStrokeWidth.standard : CoveStrokeWidth.subtle)
        )
    }
}

private struct ChromeIconButton: View {
    let icon: String
    var active: Bool = false
    let theme: CoveTheme

    var body: some View {
        Image(systemName: icon)
            .font(.system(size: 12, weight: .medium))
            .foregroundStyle(active ? theme.accent : theme.contentSecondary)
            .frame(width: 26, height: 26)
            .background(
                RoundedRectangle(cornerRadius: CoveCornerRadius.micro, style: .continuous)
                    .fill(active ? theme.accentContainer : theme.control)
            )
            .overlay(
                RoundedRectangle(cornerRadius: CoveCornerRadius.micro, style: .continuous)
                    .strokeBorder(active ? theme.accentBorder : theme.strokeSubtle, lineWidth: CoveStrokeWidth.subtle)
            )
    }
}

private struct SidebarSectionHeader: View {
    let title: String
    let count: String
    let theme: CoveTheme

    var body: some View {
        HStack {
            Text(title)
                .font(.system(size: 9.5, weight: .semibold, design: .monospaced))
                .foregroundStyle(theme.contentTertiary)
            Spacer()
            Text(count)
                .font(.system(size: 9.5, weight: .medium, design: .monospaced))
                .foregroundStyle(theme.contentTertiary)
        }
        .padding(.horizontal, 3)
        .padding(.top, 2)
    }
}

private struct SidebarVMItem {
    let id: String
    let name: String
    let osBadge: String
    let spec: String
    let isRunning: Bool
    let isAgentVM: Bool
    let icon: String
}

private struct SidebarVMRow: View {
    let item: SidebarVMItem
    let isSelected: Bool
    let theme: CoveTheme

    var body: some View {
        VStack(alignment: .leading, spacing: 5) {
            HStack(spacing: 6) {
                Circle()
                    .fill(item.isRunning ? theme.success : theme.contentTertiary)
                    .frame(width: 6.5, height: 6.5)
                Image(systemName: item.icon)
                    .font(.system(size: 10.5, weight: .medium))
                    .foregroundStyle(isSelected ? theme.accent : theme.contentSecondary)
                Text(item.name)
                    .font(.system(size: 11.5, weight: .semibold))
                    .foregroundStyle(isSelected ? theme.selectionForeground : theme.content)
                    .lineLimit(1)
                Spacer(minLength: 2)
            }

            HStack(spacing: 5) {
                Text(item.osBadge)
                    .font(.system(size: 9, weight: .medium, design: .monospaced))
                    .foregroundStyle(theme.contentSecondary)
                    .padding(.horizontal, 5)
                    .padding(.vertical, 1.5)
                    .background(Capsule(style: .continuous).fill(theme.controlOnOverlay))

                if item.isAgentVM {
                    CoveSafetyBadge("Agent VM", style: .agentVM, theme: theme)
                } else {
                    Text("Rosetta")
                        .font(.system(size: 9, weight: .medium, design: .monospaced))
                        .foregroundStyle(theme.infoOnContainer)
                        .padding(.horizontal, 5)
                        .padding(.vertical, 1.5)
                        .background(Capsule(style: .continuous).fill(theme.infoContainer))
                }
            }

            Text(item.spec)
                .font(.system(size: 9.5, design: .monospaced))
                .foregroundStyle(theme.contentTertiary)
                .lineLimit(1)
        }
        .padding(8)
        .frame(maxWidth: .infinity, alignment: .leading)
        .background(
            RoundedRectangle(cornerRadius: CoveCornerRadius.compact, style: .continuous)
                .fill(isSelected ? theme.accentContainer : theme.surface)
        )
        .overlay(
            RoundedRectangle(cornerRadius: CoveCornerRadius.compact, style: .continuous)
                .strokeBorder(isSelected ? theme.accentBorder : theme.strokeSubtle, lineWidth: isSelected ? CoveStrokeWidth.standard : CoveStrokeWidth.subtle)
        )
    }
}

private struct SidebarCompactRow: View {
    let name: String
    let badge: String
    let meta: String
    let icon: String
    let theme: CoveTheme

    var body: some View {
        HStack(spacing: 6) {
            Image(systemName: icon)
                .font(.system(size: 10))
                .foregroundStyle(theme.contentTertiary)
            Text(name)
                .font(.system(size: 11, weight: .medium))
                .foregroundStyle(theme.contentSecondary)
                .lineLimit(1)
            Spacer(minLength: 4)
            Text(badge)
                .font(.system(size: 9, design: .monospaced))
                .foregroundStyle(theme.contentTertiary)
                .padding(.horizontal, 5)
                .padding(.vertical, 1.5)
                .background(Capsule(style: .continuous).fill(theme.control))
        }
        .padding(.horizontal, 8)
        .padding(.vertical, 5.5)
        .background(
            RoundedRectangle(cornerRadius: 8, style: .continuous)
                .fill(theme.control)
        )
    }
}

private struct SidebarSnapshotRow: View {
    let name: String
    let meta: String
    let isCurrent: Bool
    let theme: CoveTheme

    var body: some View {
        HStack(spacing: 6) {
            Image(systemName: "clock.arrow.circlepath")
                .font(.system(size: 10, weight: .semibold))
                .foregroundStyle(isCurrent ? theme.success : theme.contentTertiary)
            VStack(alignment: .leading, spacing: 1) {
                Text(name)
                    .font(.system(size: 10.5, weight: isCurrent ? .semibold : .medium))
                    .foregroundStyle(isCurrent ? theme.content : theme.contentSecondary)
                    .lineLimit(1)
                Text(meta)
                    .font(.system(size: 9, design: .monospaced))
                    .foregroundStyle(theme.contentTertiary)
            }
            Spacer(minLength: 2)
            if isCurrent {
                Text("HEAD")
                    .font(.system(size: 8.5, weight: .semibold, design: .monospaced))
                    .foregroundStyle(theme.successOnContainer)
                    .padding(.horizontal, 5)
                    .padding(.vertical, 1.5)
                    .background(Capsule(style: .continuous).fill(theme.successContainer))
            }
        }
        .padding(.horizontal, 8)
        .padding(.vertical, 5)
        .background(
            RoundedRectangle(cornerRadius: 8, style: .continuous)
                .fill(isCurrent ? theme.surfaceRaised : theme.control)
        )
        .overlay(
            RoundedRectangle(cornerRadius: 8, style: .continuous)
                .strokeBorder(isCurrent ? theme.successBorder : Color.clear, lineWidth: CoveStrokeWidth.subtle)
        )
    }
}

private struct HeaderActionPill: View {
    let icon: String
    let title: String
    let theme: CoveTheme

    var body: some View {
        HStack(spacing: 4.5) {
            Image(systemName: icon)
                .font(.system(size: 9.5, weight: .semibold))
            Text(title)
                .font(.system(size: 10.5, weight: .medium))
                .lineLimit(1)
        }
        .fixedSize()
        .foregroundStyle(theme.content)
        .padding(.horizontal, 8)
        .padding(.vertical, 4)
        .background(
            RoundedRectangle(cornerRadius: CoveCornerRadius.micro + 2, style: .continuous)
                .fill(theme.controlOnOverlay)
        )
        .overlay(
            RoundedRectangle(cornerRadius: CoveCornerRadius.micro + 2, style: .continuous)
                .strokeBorder(theme.strokeSubtle, lineWidth: CoveStrokeWidth.subtle)
        )
    }
}

private struct GuestTerminalLine: View {
    let prompt: String
    let cmd: String
    let color: Color

    var body: some View {
        HStack(spacing: 6) {
            Text("\(prompt) %")
                .font(.system(size: 10.5, weight: .semibold, design: .monospaced))
                .foregroundStyle(color)
            Text(cmd)
                .font(.system(size: 10.5, design: .monospaced))
                .foregroundStyle(Color.white.opacity(0.92))
                .lineLimit(1)
        }
    }
}

private struct GuestTerminalOutput: View {
    let text: String
    let color: Color

    var body: some View {
        Text(text)
            .font(.system(size: 10, design: .monospaced))
            .foregroundStyle(color)
            .lineLimit(1)
    }
}

private struct GuestFinderRow: View {
    let icon: String
    let name: String
    let meta: String
    let tint: Color

    var body: some View {
        HStack(spacing: 7) {
            Image(systemName: icon)
                .font(.system(size: 11))
                .foregroundStyle(tint)
                .frame(width: 14)
            Text(name)
                .font(.system(size: 10.5, weight: .medium))
                .foregroundStyle(Color.white.opacity(0.88))
                .lineLimit(1)
            Spacer()
            Text(meta)
                .font(.system(size: 9.5, design: .monospaced))
                .foregroundStyle(Color.white.opacity(0.48))
        }
    }
}

private struct GuestDockTile: View {
    let icon: String
    let color: Color

    var body: some View {
        ZStack {
            RoundedRectangle(cornerRadius: 6, style: .continuous)
                .fill(color.opacity(0.24))
                .overlay(
                    RoundedRectangle(cornerRadius: 6, style: .continuous)
                        .strokeBorder(color.opacity(0.55), lineWidth: 0.7)
                )
            Image(systemName: icon)
                .font(.system(size: 11, weight: .semibold))
                .foregroundStyle(color)
        }
        .frame(width: 24, height: 24)
    }
}

private struct ConsoleTabButton: View {
    let title: String
    let active: Bool
    let theme: CoveTheme

    var body: some View {
        Text(title)
            .font(.system(size: 10.5, weight: active ? .semibold : .medium, design: .monospaced))
            .foregroundStyle(active ? theme.content : theme.contentTertiary)
            .padding(.horizontal, 8)
            .padding(.vertical, 3.5)
            .background(
                RoundedRectangle(cornerRadius: CoveCornerRadius.micro, style: .continuous)
                    .fill(active ? theme.surfaceRaised : Color.clear)
            )
            .overlay(
                RoundedRectangle(cornerRadius: CoveCornerRadius.micro, style: .continuous)
                    .strokeBorder(active ? theme.strokeSubtle : Color.clear, lineWidth: CoveStrokeWidth.subtle)
            )
    }
}

private struct ConsoleLogRow: View {
    let time: String
    let tag: String
    let tagColor: Color
    let text: String
    let theme: CoveTheme

    var body: some View {
        HStack(spacing: 8) {
            Text("[\(time)]")
                .font(.system(size: 10, design: .monospaced))
                .foregroundStyle(theme.contentTertiary)
            Text(tag)
                .font(.system(size: 10, weight: .semibold, design: .monospaced))
                .foregroundStyle(tagColor)
                .frame(width: 58, alignment: .leading)
            Text(text)
                .font(.system(size: 10.5, design: .monospaced))
                .foregroundStyle(theme.consoleForeground)
                .lineLimit(1)
            Spacer(minLength: 0)
        }
    }
}

private struct TelemetryMeter: View {
    let label: String
    let valueText: String
    let fraction: CGFloat
    let color: Color
    let theme: CoveTheme

    var body: some View {
        HStack(spacing: 6) {
            Text(label)
                .font(.system(size: 9.5, weight: .semibold, design: .monospaced))
                .foregroundStyle(theme.contentTertiary)
            ZStack(alignment: .leading) {
                Capsule(style: .continuous)
                    .fill(theme.controlOnOverlay)
                    .frame(width: 44, height: 5)
                Capsule(style: .continuous)
                    .fill(color)
                    .frame(width: max(4, 44 * fraction), height: 5)
            }
            Text(valueText)
                .font(.system(size: 10.5, weight: .medium, design: .monospaced))
                .foregroundStyle(theme.content)
        }
    }
}

#Preview("Cove Workspace Chrome") {
    CoveWorkspaceChromeView()
}

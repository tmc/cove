import SwiftUI

internal struct CoveSettingsShellView: View {
    private let theme: CoveTheme
    @State private var selectedSection: SettingsNavSection = .isolationSharedFolders
    @State private var gateGuestClipboard: Bool = true
    @State private var allowHostPaste: Bool = true
    @State private var blockHostDragDrop: Bool = true
    @State private var routeHTTPProxy: Bool = true
    @State private var allowlistOnly: Bool = true
    @State private var isolateLAN: Bool = true
    @State private var previewTheme: CoveTheme = .deepHarbor
    @State private var previewMaterial: CoveMaterialStyle = .modern

    internal init(theme: CoveTheme = .deepHarbor) {
        self.theme = theme
        self._previewTheme = State(initialValue: theme)
    }

    var body: some View {
        VStack(spacing: 0) {
            settingsTopBar
            Rectangle()
                .fill(theme.strokeSubtle)
                .frame(height: CoveStrokeWidth.subtle)

            HStack(spacing: 0) {
                leftNavRail
                Rectangle()
                    .fill(theme.strokeSubtle)
                    .frame(width: CoveStrokeWidth.subtle)

                rightDetailPane
            }
            .frame(maxWidth: .infinity, maxHeight: .infinity)
        }
        .frame(width: 1180, height: 760)
        .background(theme.canvas)
    }

    // MARK: - Top Bar

    private var settingsTopBar: some View {
        HStack(spacing: 12) {
            CoveTrafficLights(active: true, theme: theme)

            HStack(spacing: 8) {
                Image(systemName: "gearshape.fill")
                    .font(.system(size: 13, weight: .semibold))
                    .foregroundStyle(theme.accent)
                Text("Cove Settings")
                    .font(.system(size: 13.5, weight: .semibold))
                    .foregroundStyle(theme.content)
            }

            HStack(spacing: 6) {
                Text("TARGET VM:")
                    .font(.system(size: 9.5, weight: .semibold, design: .monospaced))
                    .foregroundStyle(theme.contentTertiary)
                Text("macos-agent-01")
                    .font(.system(size: 11.5, weight: .semibold, design: .monospaced))
                    .foregroundStyle(theme.content)
                CoveSafetyBadge(style: .agentVM, theme: theme)
                CoveSafetyBadge(style: .sandboxed, theme: theme)
            }
            .padding(.horizontal, 10)
            .padding(.vertical, 4.5)
            .background(
                Capsule(style: .continuous)
                    .fill(theme.surfaceRaised)
            )
            .overlay(
                Capsule(style: .continuous)
                    .strokeBorder(theme.strokeSubtle, lineWidth: CoveStrokeWidth.subtle)
            )

            Spacer(minLength: 8)

            CoveSearchField(
                text: "",
                placeholder: "Search settings…",
                shortcut: "⌘F",
                theme: theme
            )
            .frame(width: 210)

            Text("Reset Policy")
                .font(.system(size: 11, weight: .medium))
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
        .padding(.horizontal, 16)
        .frame(height: 48)
        .background(theme.surface)
    }

    // MARK: - Left Navigation Rail

    private var leftNavRail: some View {
        VStack(alignment: .leading, spacing: 12) {
            // Scope toggle capsule
            HStack(spacing: 4) {
                Text("VM Policy")
                    .font(.system(size: 11, weight: .semibold))
                    .foregroundStyle(theme.accentOnSolid)
                    .frame(maxWidth: .infinity)
                    .padding(.vertical, 5.5)
                    .background(Capsule(style: .continuous).fill(theme.accentSolid))
                Text("App Global")
                    .font(.system(size: 11, weight: .medium))
                    .foregroundStyle(theme.contentSecondary)
                    .frame(maxWidth: .infinity)
                    .padding(.vertical, 5.5)
            }
            .padding(3)
            .background(
                RoundedRectangle(cornerRadius: CoveCornerRadius.capsuleContainer, style: .continuous)
                    .fill(theme.controlOnOverlay)
            )
            .overlay(
                RoundedRectangle(cornerRadius: CoveCornerRadius.capsuleContainer, style: .continuous)
                    .strokeBorder(theme.strokeSubtle, lineWidth: CoveStrokeWidth.subtle)
            )

            Text("CONFIGURATION")
                .font(.system(size: 9.5, weight: .semibold, design: .monospaced))
                .foregroundStyle(theme.contentTertiary)
                .padding(.horizontal, 6)

            VStack(spacing: 5) {
                ForEach(SettingsNavSection.allCases) { section in
                    let isSelected = section == selectedSection
                    HStack(spacing: 9) {
                        Image(systemName: section.icon)
                            .font(.system(size: 12.5, weight: .semibold))
                            .foregroundStyle(isSelected ? theme.accent : theme.contentSecondary)
                            .frame(width: 18)

                        VStack(alignment: .leading, spacing: 1.5) {
                            Text(section.title)
                                .font(.system(size: 12, weight: isSelected ? .semibold : .medium))
                                .foregroundStyle(isSelected ? theme.selectionForeground : theme.content)
                                .lineLimit(1)
                            Text(section.subtitle)
                                .font(.system(size: 9.5))
                                .foregroundStyle(theme.contentTertiary)
                                .lineLimit(1)
                        }
                        Spacer(minLength: 2)
                    }
                    .padding(.horizontal, 10)
                    .padding(.vertical, 8.5)
                    .background(
                        RoundedRectangle(cornerRadius: CoveCornerRadius.compact, style: .continuous)
                            .fill(isSelected ? theme.accentContainer : Color.clear)
                    )
                    .overlay(
                        RoundedRectangle(cornerRadius: CoveCornerRadius.compact, style: .continuous)
                            .strokeBorder(isSelected ? theme.accentBorder : Color.clear, lineWidth: CoveStrokeWidth.standard)
                    )
                    .onTapGesture { selectedSection = section }
                }
            }

            Spacer(minLength: 8)

            // Bottom Isolation Posture Summary Card
            VStack(alignment: .leading, spacing: 8) {
                HStack(spacing: 6) {
                    Image(systemName: "shield.lefthalf.filled")
                        .font(.system(size: 12, weight: .semibold))
                        .foregroundStyle(theme.success)
                    Text("STRICT HARBOR")
                        .font(.system(size: 10, weight: .bold, design: .monospaced))
                        .foregroundStyle(theme.successOnContainer)
                    Spacer()
                    Text("ACTIVE")
                        .font(.system(size: 9, weight: .semibold, design: .monospaced))
                        .foregroundStyle(theme.success)
                }

                VStack(alignment: .leading, spacing: 4) {
                    PostureMetricLine(label: "VirtioFS Mounts", value: "2 :ro · 1 :rw", theme: theme)
                    PostureMetricLine(label: "Clipboard Gate", value: "Host Protected", theme: theme)
                    PostureMetricLine(label: "HTTP Proxy", value: "127.0.0.1:8899", theme: theme)
                    PostureMetricLine(label: "Host Loopback", value: "Blocked", theme: theme)
                }
            }
            .padding(11)
            .background(
                RoundedRectangle(cornerRadius: CoveCornerRadius.card, style: .continuous)
                    .fill(theme.surfaceRaised)
            )
            .overlay(
                RoundedRectangle(cornerRadius: CoveCornerRadius.card, style: .continuous)
                    .strokeBorder(theme.successBorder, lineWidth: CoveStrokeWidth.subtle)
            )
        }
        .padding(14)
        .frame(width: 256, alignment: .topLeading)
        .frame(maxHeight: .infinity)
        .background(theme.surfaceSubtle)
    }

    // MARK: - Right Detail Pane (Isolation & Shared Folders)

    private var rightDetailPane: some View {
        VStack(alignment: .leading, spacing: 14) {
            // Pane Header
            HStack(alignment: .center, spacing: 10) {
                VStack(alignment: .leading, spacing: 3) {
                    HStack(spacing: 8) {
                        Text("Isolation & Shared Folders")
                            .font(.system(size: 17, weight: .semibold))
                            .foregroundStyle(theme.content)
                        CoveSafetyBadge("Host Protected", style: .sandboxed, theme: theme)
                        CoveSafetyBadge("VirtioFS :ro Default", style: .virtioFSRo, theme: theme)
                    }
                    Text("Define exact host→guest VirtioFS mount boundaries, clipboard gates, and egress HTTP proxy rules for this VM.")
                        .font(.system(size: 11.5))
                        .foregroundStyle(theme.contentSecondary)
                        .lineLimit(1)
                }

                Spacer(minLength: 8)

                HStack(spacing: 5) {
                    Image(systemName: "plus")
                        .font(.system(size: 10.5, weight: .semibold))
                    Text("Add Shared Folder")
                        .font(.system(size: 11.5, weight: .semibold))
                }
                .foregroundStyle(theme.accentOnSolid)
                .padding(.horizontal, 11)
                .padding(.vertical, 7)
                .background(
                    RoundedRectangle(cornerRadius: CoveCornerRadius.compact, style: .continuous)
                        .fill(theme.accentSolid)
                )
            }

            // Section 1: Host -> Guest Shared Folders Matrix
            sharedFoldersMatrixCard

            // Section 2: Clipboard Gate + HTTP Proxy (2-column)
            HStack(alignment: .top, spacing: 12) {
                clipboardGateCard
                httpProxyCard
            }

            // Section 3: Quick Material & Theme Preview Card
            materialThemeQuickPreviewCard
        }
        .padding(18)
        .frame(maxWidth: .infinity, maxHeight: .infinity, alignment: .topLeading)
        .background(theme.canvas)
    }

    private var sharedFoldersMatrixCard: some View {
        VStack(alignment: .leading, spacing: 0) {
            HStack {
                Text("HOST → GUEST VIRTIOFS BOUNDARY MATRIX")
                    .font(.system(size: 10, weight: .semibold, design: .monospaced))
                    .foregroundStyle(theme.contentSecondary)
                Spacer()
                Text("Read-only (:ro) enforced at hypervisor layer")
                    .font(.system(size: 10, design: .monospaced))
                    .foregroundStyle(theme.contentTertiary)
            }
            .padding(.horizontal, 14)
            .padding(.vertical, 9)
            .background(theme.surface)

            Rectangle().fill(theme.strokeSubtle).frame(height: CoveStrokeWidth.subtle)

            // Column Headers
            HStack(spacing: 10) {
                Text("HOST PATH")
                    .frame(width: 256, alignment: .leading)
                Text("GUEST MOUNT")
                    .frame(width: 164, alignment: .leading)
                Text("BOUNDARY MODE")
                    .frame(width: 136, alignment: .leading)
                Text("AUDIT")
                    .frame(width: 136, alignment: .leading)
                Spacer()
                Text("MOUNTED")
                    .frame(width: 66, alignment: .trailing)
            }
            .font(.system(size: 9.5, weight: .semibold, design: .monospaced))
            .foregroundStyle(theme.contentTertiary)
            .padding(.horizontal, 14)
            .padding(.vertical, 7)
            .background(theme.surfaceSubtle.opacity(0.6))

            VStack(spacing: 0) {
                SharedFolderMatrixRow(
                    hostPath: "~/go/src/github.com/tmc/cove",
                    guestMount: "/Volumes/workspace",
                    badgeTitle: "VirtioFS :ro",
                    badgeStyle: .virtioFSRo,
                    auditText: "0 writes blocked",
                    isEnabled: true,
                    theme: theme
                )
                Rectangle().fill(theme.strokeSubtle).frame(height: CoveStrokeWidth.hairline)
                SharedFolderMatrixRow(
                    hostPath: "~/Datasets/cove-eval-fixtures",
                    guestMount: "/Volumes/fixtures",
                    badgeTitle: "VirtioFS :ro",
                    badgeStyle: .virtioFSRo,
                    auditText: "Immutable",
                    isEnabled: true,
                    theme: theme
                )
                Rectangle().fill(theme.strokeSubtle).frame(height: CoveStrokeWidth.hairline)
                SharedFolderMatrixRow(
                    hostPath: "~/tmp/cove-agent-artifacts",
                    guestMount: "/Volumes/output",
                    badgeTitle: "VirtioFS :rw",
                    badgeStyle: .virtioFSRw,
                    auditText: "14 files · 2.1 MB",
                    isEnabled: true,
                    theme: theme
                )
                Rectangle().fill(theme.strokeSubtle).frame(height: CoveStrokeWidth.hairline)
                SharedFolderMatrixRow(
                    hostPath: "~/.ssh  &  ~/.aws",
                    guestMount: "Blocked by Policy",
                    badgeTitle: "Host Denied",
                    badgeStyle: .breach,
                    auditText: "Never exposed",
                    isEnabled: false,
                    theme: theme
                )
            }
        }
        .background(
            RoundedRectangle(cornerRadius: CoveCornerRadius.card, style: .continuous)
                .fill(theme.surfaceRaised)
        )
        .clipShape(RoundedRectangle(cornerRadius: CoveCornerRadius.card, style: .continuous))
        .overlay(
            RoundedRectangle(cornerRadius: CoveCornerRadius.card, style: .continuous)
                .strokeBorder(theme.strokeSubtle, lineWidth: CoveStrokeWidth.subtle)
        )
    }

    private var clipboardGateCard: some View {
        VStack(alignment: .leading, spacing: 10) {
            HStack {
                Image(systemName: "doc.on.clipboard")
                    .font(.system(size: 12, weight: .semibold))
                    .foregroundStyle(theme.accent)
                Text("Clipboard Gate & Host Input")
                    .font(.system(size: 12.5, weight: .semibold))
                    .foregroundStyle(theme.content)
                Spacer()
                CoveSafetyBadge("Gated", style: .sandboxed, theme: theme)
            }

            SettingsSwitchRow(
                title: "Gate Guest → Host Clipboard",
                subtitle: "Prompt before guest writes to macOS pasteboard",
                isOn: $gateGuestClipboard,
                theme: theme
            )
            SettingsSwitchRow(
                title: "Allow Host → Guest Paste",
                subtitle: "Permit one-way ⌘V paste into active guest",
                isOn: $allowHostPaste,
                theme: theme
            )
            SettingsSwitchRow(
                title: "Block Drag-and-Drop to Host",
                subtitle: "Prevent guest files from dropping onto host Desktop",
                isOn: $blockHostDragDrop,
                theme: theme
            )
        }
        .padding(13)
        .frame(maxWidth: .infinity, minHeight: 174, maxHeight: 174, alignment: .topLeading)
        .background(
            RoundedRectangle(cornerRadius: CoveCornerRadius.card, style: .continuous)
                .fill(theme.surfaceRaised)
        )
        .overlay(
            RoundedRectangle(cornerRadius: CoveCornerRadius.card, style: .continuous)
                .strokeBorder(theme.strokeSubtle, lineWidth: CoveStrokeWidth.subtle)
        )
    }

    private var httpProxyCard: some View {
        VStack(alignment: .leading, spacing: 10) {
            HStack {
                Image(systemName: "network")
                    .font(.system(size: 12, weight: .semibold))
                    .foregroundStyle(theme.info)
                Text("HTTP Proxy & Egress Boundary")
                    .font(.system(size: 12.5, weight: .semibold))
                    .foregroundStyle(theme.content)
                Spacer()
                Text("127.0.0.1:8899")
                    .font(.system(size: 10, weight: .semibold, design: .monospaced))
                    .foregroundStyle(theme.infoOnContainer)
                    .padding(.horizontal, 7)
                    .padding(.vertical, 2.5)
                    .background(Capsule(style: .continuous).fill(theme.infoContainer))
            }

            SettingsSwitchRow(
                title: "Route Guest HTTP/S via Host Proxy",
                subtitle: "Transparent vsock proxy with request logging",
                isOn: $routeHTTPProxy,
                theme: theme
            )
            SettingsSwitchRow(
                title: "Restrict to Allowlisted Domains",
                subtitle: "github.com, proxy.golang.org, api.anthropic.com",
                isOn: $allowlistOnly,
                theme: theme
            )
            SettingsSwitchRow(
                title: "Isolate LAN & Host Loopback",
                subtitle: "Drop guest traffic to 192.168.0.0/16 & host ports",
                isOn: $isolateLAN,
                theme: theme
            )
        }
        .padding(13)
        .frame(maxWidth: .infinity, minHeight: 174, maxHeight: 174, alignment: .topLeading)
        .background(
            RoundedRectangle(cornerRadius: CoveCornerRadius.card, style: .continuous)
                .fill(theme.surfaceRaised)
        )
        .overlay(
            RoundedRectangle(cornerRadius: CoveCornerRadius.card, style: .continuous)
                .strokeBorder(theme.strokeSubtle, lineWidth: CoveStrokeWidth.subtle)
        )
    }

    private var materialThemeQuickPreviewCard: some View {
        HStack(spacing: 16) {
            // Left: Theme & Material selector
            VStack(alignment: .leading, spacing: 10) {
                HStack(spacing: 7) {
                    Image(systemName: "paintpalette")
                        .font(.system(size: 12, weight: .semibold))
                        .foregroundStyle(theme.accent)
                    Text("Quick Material & Theme Preview")
                        .font(.system(size: 12.5, weight: .semibold))
                        .foregroundStyle(theme.content)
                    Text("MaterialStyles v2")
                        .font(.system(size: 9.5, weight: .medium, design: .monospaced))
                        .foregroundStyle(theme.contentTertiary)
                        .padding(.horizontal, 6)
                        .padding(.vertical, 2)
                        .background(Capsule(style: .continuous).fill(theme.control))
                }

                // 5 Theme Swatch Pills
                HStack(spacing: 7) {
                    ForEach(CoveTheme.all) { item in
                        let selected = item.id == previewTheme.id
                        HStack(spacing: 5) {
                            ZStack {
                                Circle().fill(item.canvas).frame(width: 13, height: 13)
                                Circle().fill(item.accent).frame(width: 6, height: 6)
                            }
                            .overlay(Circle().strokeBorder(theme.stroke, lineWidth: 0.6))

                            Text(item.name)
                                .font(.system(size: 10.5, weight: selected ? .semibold : .medium))
                                .foregroundStyle(selected ? theme.content : theme.contentSecondary)
                                .lineLimit(1)
                        }
                        .padding(.horizontal, 8)
                        .padding(.vertical, 5)
                        .background(
                            RoundedRectangle(cornerRadius: CoveCornerRadius.micro + 2, style: .continuous)
                                .fill(selected ? theme.accentContainer : theme.control)
                        )
                        .overlay(
                            RoundedRectangle(cornerRadius: CoveCornerRadius.micro + 2, style: .continuous)
                                .strokeBorder(selected ? theme.accentBorder : theme.strokeSubtle, lineWidth: selected ? CoveStrokeWidth.standard : CoveStrokeWidth.subtle)
                        )
                        .onTapGesture { previewTheme = item }
                    }
                }

                // 5 Material Style Pills
                HStack(spacing: 6) {
                    ForEach(CoveMaterialStyle.allCases) { style in
                        let selected = style == previewMaterial
                        Text(style.displayName)
                            .font(.system(size: 10.5, weight: selected ? .semibold : .medium))
                            .foregroundStyle(selected ? theme.accentOnSolid : theme.contentSecondary)
                            .padding(.horizontal, 9)
                            .padding(.vertical, 4.5)
                            .background(
                                Capsule(style: .continuous)
                                    .fill(selected ? theme.accentSolid : theme.control)
                            )
                            .overlay(
                                Capsule(style: .continuous)
                                    .strokeBorder(selected ? Color.clear : theme.strokeSubtle, lineWidth: CoveStrokeWidth.subtle)
                            )
                            .onTapGesture { previewMaterial = style }
                    }
                }

                Text("\(previewTheme.name) · \(previewMaterial.displayName) (\(previewMaterial.windowMaterial)) — \(previewMaterial.summary)")
                    .font(.system(size: 10.5))
                    .foregroundStyle(theme.contentSecondary)
                    .lineLimit(1)
            }
            .frame(maxWidth: .infinity, alignment: .leading)

            // Right: Live Mini Chrome Specimen
            VStack(alignment: .leading, spacing: 6) {
                HStack(spacing: 5) {
                    CoveTrafficLights(active: true, theme: previewTheme)
                    Spacer()
                    CoveSafetyBadge(style: .sandboxed, theme: previewTheme)
                }
                RoundedRectangle(cornerRadius: 8, style: .continuous)
                    .fill(
                        LinearGradient(
                            colors: [
                                previewTheme.surface,
                                previewTheme.consoleBackground
                            ],
                            startPoint: .topLeading,
                            endPoint: .bottomTrailing
                        )
                    )
                    .overlay(
                        HStack(spacing: 6) {
                            Image(systemName: "laptopcomputer")
                                .font(.system(size: 12, weight: .semibold))
                                .foregroundStyle(previewTheme.accent)
                            VStack(alignment: .leading, spacing: 1) {
                                Text("Guest Frame · 1.0pt Ring")
                                    .font(.system(size: 10, weight: .semibold))
                                    .foregroundStyle(previewTheme.content)
                                Text(previewTheme.hexAccent)
                                    .font(.system(size: 9, design: .monospaced))
                                    .foregroundStyle(previewTheme.contentSecondary)
                            }
                            Spacer()
                        }
                        .padding(.horizontal, 8)
                    )
                    .overlay(
                        RoundedRectangle(cornerRadius: 8, style: .continuous)
                            .strokeBorder(previewTheme.accentLine, lineWidth: CoveStrokeWidth.standard)
                    )
                    .frame(height: 54)
            }
            .padding(10)
            .frame(width: 244)
            .background(
                RoundedRectangle(cornerRadius: CoveCornerRadius.card, style: .continuous)
                    .fill(previewTheme.canvas)
            )
            .overlay(
                RoundedRectangle(cornerRadius: CoveCornerRadius.card, style: .continuous)
                    .strokeBorder(previewTheme.accentBorder, lineWidth: CoveStrokeWidth.subtle)
            )
        }
        .padding(13)
        .frame(maxWidth: .infinity, alignment: .leading)
        .background(
            RoundedRectangle(cornerRadius: CoveCornerRadius.card, style: .continuous)
                .fill(theme.surfaceRaised)
        )
        .overlay(
            RoundedRectangle(cornerRadius: CoveCornerRadius.card, style: .continuous)
                .strokeBorder(theme.strokeSubtle, lineWidth: CoveStrokeWidth.subtle)
        )
    }
}

// MARK: - Private Helpers

private enum SettingsNavSection: String, CaseIterable, Identifiable {
    case generalIsolation
    case hardwareRosetta
    case storageSnapshots
    case isolationSharedFolders
    case networkPorts
    case appearanceMaterials

    var id: String { rawValue }

    var title: String {
        switch self {
        case .generalIsolation: return "General & Isolation"
        case .hardwareRosetta: return "Hardware & Rosetta"
        case .storageSnapshots: return "Storage & APFS Snapshots"
        case .isolationSharedFolders: return "Isolation & Shared Folders"
        case .networkPorts: return "Network & Port Forwards"
        case .appearanceMaterials: return "Appearance & Materials"
        }
    }

    var subtitle: String {
        switch self {
        case .generalIsolation: return "VM name, SLA guard, auto-rollback"
        case .hardwareRosetta: return "4 vCPU · 8 GB · Rosetta x86-64"
        case .storageSnapshots: return "APFS CoW clones & retention"
        case .isolationSharedFolders: return "VirtioFS :ro/:rw, clipboard, proxy"
        case .networkPorts: return "NAT, vsock:2048, port forwards"
        case .appearanceMaterials: return "5 P3 themes · MaterialStyles v2"
        }
    }

    var icon: String {
        switch self {
        case .generalIsolation: return "shield.lefthalf.filled"
        case .hardwareRosetta: return "cpu"
        case .storageSnapshots: return "internaldrive"
        case .isolationSharedFolders: return "lock.doc"
        case .networkPorts: return "network"
        case .appearanceMaterials: return "paintpalette"
        }
    }
}

private struct PostureMetricLine: View {
    let label: String
    let value: String
    let theme: CoveTheme

    var body: some View {
        HStack {
            Text(label)
                .font(.system(size: 10.5))
                .foregroundStyle(theme.contentSecondary)
            Spacer()
            Text(value)
                .font(.system(size: 10.5, weight: .semibold, design: .monospaced))
                .foregroundStyle(theme.content)
        }
    }
}

private struct SharedFolderMatrixRow: View {
    let hostPath: String
    let guestMount: String
    let badgeTitle: String
    let badgeStyle: CoveSafetyBadge.Style
    let auditText: String
    let isEnabled: Bool
    let theme: CoveTheme

    var body: some View {
        HStack(spacing: 10) {
            HStack(spacing: 6) {
                Image(systemName: isEnabled ? "folder.fill" : "lock.fill")
                    .font(.system(size: 11))
                    .foregroundStyle(isEnabled ? theme.info : theme.danger)
                Text(hostPath)
                    .font(.system(size: 11, weight: .medium, design: .monospaced))
                    .foregroundStyle(isEnabled ? theme.content : theme.contentTertiary)
                    .lineLimit(1)
            }
            .frame(width: 256, alignment: .leading)

            Text(guestMount)
                .font(.system(size: 11, design: .monospaced))
                .foregroundStyle(isEnabled ? theme.contentSecondary : theme.dangerOnContainer)
                .lineLimit(1)
                .frame(width: 164, alignment: .leading)

            HStack {
                CoveSafetyBadge(badgeTitle, style: badgeStyle, theme: theme)
                Spacer(minLength: 0)
            }
            .frame(width: 136, alignment: .leading)

            Text(auditText)
                .font(.system(size: 10, design: .monospaced))
                .foregroundStyle(theme.contentTertiary)
                .lineLimit(1)
                .frame(width: 136, alignment: .leading)

            Spacer(minLength: 4)

            CoveCapsuleSwitch(value: isEnabled, theme: theme)
                .frame(width: 66, alignment: .trailing)
        }
        .padding(.horizontal, 14)
        .padding(.vertical, 9.5)
    }
}

private struct SettingsSwitchRow: View {
    let title: String
    let subtitle: String
    @Binding var isOn: Bool
    let theme: CoveTheme

    var body: some View {
        HStack(spacing: 10) {
            VStack(alignment: .leading, spacing: 2) {
                Text(title)
                    .font(.system(size: 11.5, weight: .medium))
                    .foregroundStyle(theme.content)
                    .lineLimit(1)
                Text(subtitle)
                    .font(.system(size: 10))
                    .foregroundStyle(theme.contentSecondary)
                    .lineLimit(1)
            }
            Spacer(minLength: 8)
            CoveCapsuleSwitch(isOn: $isOn, theme: theme)
        }
    }
}

#Preview("Cove Settings Shell") {
    CoveSettingsShellView()
}

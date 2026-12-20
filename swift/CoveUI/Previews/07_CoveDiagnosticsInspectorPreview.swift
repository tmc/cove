import SwiftUI

internal struct CoveDiagnosticsInspectorView: View {
    @State private var selectedChannel: LogChannel = .all
    @State private var bundleExported: Bool = false

    private let theme: CoveTheme = .deepHarbor

    private var filteredLogs: [DiagLogEntry] {
        if selectedChannel == .all {
            return DiagLogEntry.samples
        }
        return DiagLogEntry.samples.filter { $0.channel == selectedChannel }
    }

    var body: some View {
        VStack(alignment: .leading, spacing: 12) {
            inspectorHeader
            telemetrySparklineRow
            postureAndReadinessRow
            logTimelinePanel
        }
        .padding(18)
        .frame(width: 1180, height: 760, alignment: .topLeading)
        .background(theme.canvas)
    }

    // MARK: - Header

    private var inspectorHeader: some View {
        HStack(spacing: 12) {
            ZStack {
                RoundedRectangle(cornerRadius: CoveCornerRadius.compact, style: .continuous)
                    .fill(theme.accentContainer)
                    .overlay(
                        RoundedRectangle(cornerRadius: CoveCornerRadius.compact, style: .continuous)
                            .strokeBorder(theme.accentBorder, lineWidth: CoveStrokeWidth.subtle)
                    )
                Image(systemName: "waveform.path.ecg")
                    .font(.system(size: 15, weight: .semibold))
                    .foregroundStyle(theme.accent)
            }
            .frame(width: 36, height: 36)

            VStack(alignment: .leading, spacing: 2) {
                HStack(spacing: 8) {
                    Text("Live Diagnostics & Telemetry Inspector")
                        .font(.system(size: 15.5, weight: .semibold))
                        .foregroundStyle(theme.content)
                    Text("agent-sandbox-01 · macOS 15.4 · PID 48291")
                        .font(.system(size: 10.5, weight: .medium, design: .monospaced))
                        .foregroundStyle(theme.contentSecondary)
                        .padding(.horizontal, 8)
                        .padding(.vertical, 2.5)
                        .background(Capsule(style: .continuous).fill(theme.controlOnOverlay))
                }
                HStack(spacing: 7) {
                    Circle()
                        .fill(theme.success)
                        .frame(width: 6, height: 6)
                    Text("1.0 Hz live telemetry via coved.sock · vsock:4096 healthy · uptime 02h 14m 38s")
                        .font(.system(size: 11, design: .monospaced))
                        .foregroundStyle(theme.contentSecondary)
                }
            }

            Spacer(minLength: 8)

            CoveSafetyBadge("Sandboxed", style: .sandboxed, theme: theme)
            CoveSafetyBadge("Checkpoint 12m", style: .checkpoint, theme: theme)

            HStack(spacing: 6) {
                Image(systemName: bundleExported ? "checkmark.circle.fill" : "square.and.arrow.up")
                    .font(.system(size: 11, weight: .semibold))
                Text(bundleExported ? "Bundle Exported (.tar.gz)" : "Export Redacted Support Bundle")
                    .font(.system(size: 11.5, weight: .semibold))
            }
            .foregroundStyle(bundleExported ? theme.successOnSolid : theme.accentOnSolid)
            .padding(.horizontal, 12)
            .padding(.vertical, 7)
            .background(
                RoundedRectangle(cornerRadius: CoveCornerRadius.compact, style: .continuous)
                    .fill(bundleExported ? theme.successSolid : theme.accentSolid)
            )
            .contentShape(RoundedRectangle(cornerRadius: CoveCornerRadius.compact, style: .continuous))
            .onTapGesture {
                bundleExported.toggle()
            }
        }
        .frame(height: 44)
    }

    // MARK: - Row 1: 4 Live Canvas Sparkline Cards

    private var telemetrySparklineRow: some View {
        HStack(spacing: 12) {
            TelemetrySparklineCard(
                title: "GUEST CPU",
                primaryValue: "34.2%",
                secondaryMeta: "4 vCPU · P:28% E:6%",
                peakLabel: "peak 61%",
                samples: [0.22, 0.26, 0.31, 0.28, 0.44, 0.58, 0.61, 0.49, 0.41, 0.36, 0.38, 0.33, 0.35, 0.34],
                strokeColor: theme.accent,
                theme: theme
            )
            TelemetrySparklineCard(
                title: "RAM & BALLOON",
                primaryValue: "5.4 / 8 GB",
                secondaryMeta: "Balloon 1.2 GB",
                peakLabel: "68% wired",
                samples: [0.52, 0.54, 0.57, 0.61, 0.64, 0.68, 0.72, 0.70, 0.66, 0.65, 0.67, 0.66, 0.67, 0.68],
                strokeColor: theme.info,
                theme: theme
            )
            TelemetrySparklineCard(
                title: "VIRTIOFS I/O",
                primaryValue: "148 MB/s",
                secondaryMeta: "R:132 · W:16 · 2 :ro",
                peakLabel: "0 denied",
                samples: [0.18, 0.24, 0.42, 0.68, 0.51, 0.34, 0.29, 0.45, 0.74, 0.62, 0.48, 0.39, 0.44, 0.52],
                strokeColor: theme.success,
                theme: theme
            )
            TelemetrySparklineCard(
                title: "NETWORK (VMNET)",
                primaryValue: "18.4 Mbps",
                secondaryMeta: "RX 14.2 · TX 4.2",
                peakLabel: "192.168.64.14",
                samples: [0.12, 0.19, 0.25, 0.21, 0.33, 0.46, 0.38, 0.29, 0.22, 0.31, 0.42, 0.36, 0.28, 0.34],
                strokeColor: theme.warning,
                theme: theme
            )
        }
        .frame(height: 138)
    }

    // MARK: - Row 2: Host-vs-Guest Security Posture Matrix + Entitlement & Rosetta Grid

    private var postureAndReadinessRow: some View {
        HStack(alignment: .top, spacing: 12) {
            securityPostureMatrix
                .frame(width: 636)
            entitlementAndRosettaGrid
                .frame(maxWidth: .infinity)
        }
        .frame(height: 244)
    }

    private var securityPostureMatrix: some View {
        VStack(alignment: .leading, spacing: 8) {
            HStack {
                Text("HOST-VS-GUEST SECURITY POSTURE")
                    .font(.system(size: 10.5, weight: .semibold, design: .monospaced))
                    .foregroundStyle(theme.contentSecondary)
                Spacer()
                Text("6 enforced boundaries · 0 escalations")
                    .font(.system(size: 10, design: .monospaced))
                    .foregroundStyle(theme.successOnContainer)
            }

            // Column headers
            HStack(spacing: 8) {
                Text("SURFACE")
                    .frame(width: 128, alignment: .leading)
                Text("HOST POLICY")
                    .frame(width: 162, alignment: .leading)
                Text("GUEST VIEW")
                    .frame(maxWidth: .infinity, alignment: .leading)
                Text("POSTURE")
                    .frame(width: 104, alignment: .trailing)
            }
            .font(.system(size: 9.5, weight: .semibold, design: .monospaced))
            .foregroundStyle(theme.contentTertiary)
            .padding(.horizontal, 8)

            VStack(spacing: 5) {
                ForEach(PostureRowSpec.samples) { row in
                    HStack(spacing: 8) {
                        Text(row.surface)
                            .font(.system(size: 11, weight: .semibold))
                            .foregroundStyle(theme.content)
                            .frame(width: 128, alignment: .leading)
                            .lineLimit(1)
                        Text(row.hostPolicy)
                            .font(.system(size: 10.5, design: .monospaced))
                            .foregroundStyle(theme.contentSecondary)
                            .frame(width: 162, alignment: .leading)
                            .lineLimit(1)
                        Text(row.guestView)
                            .font(.system(size: 10.5, design: .monospaced))
                            .foregroundStyle(theme.contentTertiary)
                            .frame(maxWidth: .infinity, alignment: .leading)
                            .lineLimit(1)
                        HStack {
                            Spacer(minLength: 0)
                            CoveSafetyBadge(row.badgeTitle, style: row.badgeStyle, theme: theme)
                        }
                        .frame(width: 104, alignment: .trailing)
                    }
                    .padding(.horizontal, 8)
                    .padding(.vertical, 5)
                    .background(
                        RoundedRectangle(cornerRadius: CoveCornerRadius.micro, style: .continuous)
                            .fill(theme.surfaceSubtle)
                    )
                }
            }
        }
        .padding(12)
        .frame(maxHeight: .infinity, alignment: .topLeading)
        .background(
            RoundedRectangle(cornerRadius: CoveCornerRadius.card, style: .continuous)
                .fill(theme.surface)
        )
        .overlay(
            RoundedRectangle(cornerRadius: CoveCornerRadius.card, style: .continuous)
                .strokeBorder(theme.strokeSubtle, lineWidth: CoveStrokeWidth.subtle)
        )
    }

    private var entitlementAndRosettaGrid: some View {
        VStack(alignment: .leading, spacing: 8) {
            HStack {
                Text("ENTITLEMENT & ROSETTA READINESS")
                    .font(.system(size: 10.5, weight: .semibold, design: .monospaced))
                    .foregroundStyle(theme.contentSecondary)
                Spacer()
                Text("codesign + HV verified")
                    .font(.system(size: 10, design: .monospaced))
                    .foregroundStyle(theme.accentOnContainer)
            }

            VStack(spacing: 8) {
                HStack(spacing: 8) {
                    ReadinessTile(
                        icon: "checkmark.shield.fill",
                        title: "Virtualization Entitlement",
                        code: "com.apple.security.virtualization",
                        status: "Signed · Active",
                        tint: theme.success,
                        theme: theme
                    )
                    ReadinessTile(
                        icon: "arrow.triangle.2.circlepath",
                        title: "Rosetta 2 x86-64",
                        code: "VZLinuxRosettaDirectoryShare",
                        status: "Installed · binfmt",
                        tint: theme.info,
                        theme: theme
                    )
                }
                HStack(spacing: 8) {
                    ReadinessTile(
                        icon: "cpu.fill",
                        title: "Hypervisor & Silicon",
                        code: "M4 Max · Nested EL2",
                        status: "2/2 macOS SLA",
                        tint: theme.accent,
                        theme: theme
                    )
                    ReadinessTile(
                        icon: "point.3.connected.trianglepath.dotted",
                        title: "Control Socket",
                        code: "coved.sock · vsock:4096",
                        status: "0.4ms RTT",
                        tint: theme.success,
                        theme: theme
                    )
                }
                HStack(spacing: 8) {
                    ReadinessTile(
                        icon: "internaldrive.fill",
                        title: "APFS Snapshot Store",
                        code: "Zero-copy COW clones",
                        status: "428 GB free",
                        tint: theme.info,
                        theme: theme
                    )
                    ReadinessTile(
                        icon: "eye.slash.fill",
                        title: "Bundle Redaction",
                        code: "Tokens · IPs · Home paths",
                        status: "Strict scrubber",
                        tint: theme.accent,
                        theme: theme
                    )
                }
            }
        }
        .padding(12)
        .frame(maxHeight: .infinity, alignment: .topLeading)
        .background(
            RoundedRectangle(cornerRadius: CoveCornerRadius.card, style: .continuous)
                .fill(theme.surface)
        )
        .overlay(
            RoundedRectangle(cornerRadius: CoveCornerRadius.card, style: .continuous)
                .strokeBorder(theme.strokeSubtle, lineWidth: CoveStrokeWidth.subtle)
        )
    }

    // MARK: - Row 3: Filterable Log Timeline

    private var logTimelinePanel: some View {
        VStack(alignment: .leading, spacing: 8) {
            HStack(spacing: 8) {
                Text("LIVE LOG TIMELINE")
                    .font(.system(size: 10.5, weight: .semibold, design: .monospaced))
                    .foregroundStyle(theme.contentSecondary)

                HStack(spacing: 5) {
                    ForEach(LogChannel.allCases) { channel in
                        let isSelected = channel == selectedChannel
                        HStack(spacing: 4) {
                            if channel != .all {
                                Circle()
                                    .fill(channel.color(in: theme))
                                    .frame(width: 5.5, height: 5.5)
                            }
                            Text(channel.label)
                                .font(.system(size: 10.5, weight: isSelected ? .semibold : .medium, design: .monospaced))
                        }
                        .foregroundStyle(isSelected ? theme.content : theme.contentSecondary)
                        .padding(.horizontal, 8.5)
                        .padding(.vertical, 4)
                        .background(
                            Capsule(style: .continuous)
                                .fill(isSelected ? theme.accentContainer : theme.control)
                        )
                        .overlay(
                            Capsule(style: .continuous)
                                .strokeBorder(isSelected ? theme.accentBorder : theme.strokeSubtle, lineWidth: CoveStrokeWidth.subtle)
                        )
                        .contentShape(Capsule())
                        .onTapGesture {
                            selectedChannel = channel
                        }
                    }
                }

                Spacer(minLength: 8)

                CoveSearchField(
                    text: "",
                    placeholder: "Filter events, vsock frames…",
                    shortcut: "⌘F",
                    theme: theme
                )
                .frame(width: 280)

                Text("\(filteredLogs.count) events")
                    .font(.system(size: 10, design: .monospaced))
                    .foregroundStyle(theme.contentTertiary)
            }

            VStack(spacing: 4) {
                ForEach(filteredLogs.prefix(7)) { entry in
                    HStack(spacing: 10) {
                        Text(entry.timestamp)
                            .font(.system(size: 10.5, design: .monospaced))
                            .foregroundStyle(theme.contentTertiary)
                            .frame(width: 82, alignment: .leading)

                        Text(entry.channel.label)
                            .font(.system(size: 9.5, weight: .semibold, design: .monospaced))
                            .foregroundStyle(entry.channel.color(in: theme))
                            .padding(.horizontal, 6.5)
                            .padding(.vertical, 2)
                            .frame(width: 102)
                            .background(
                                RoundedRectangle(cornerRadius: CoveCornerRadius.micro, style: .continuous)
                                    .fill(entry.channel.color(in: theme).opacity(0.14))
                            )

                        Text(entry.level)
                            .font(.system(size: 9.5, weight: .bold, design: .monospaced))
                            .foregroundStyle(entry.levelColor(in: theme))
                            .frame(width: 42, alignment: .leading)

                        Text(entry.message)
                            .font(.system(size: 11, design: .monospaced))
                            .foregroundStyle(theme.consoleForeground)
                            .lineLimit(1)

                        Spacer(minLength: 4)

                        Text(entry.latency)
                            .font(.system(size: 10, design: .monospaced))
                            .foregroundStyle(theme.contentTertiary)
                    }
                    .padding(.horizontal, 10)
                    .padding(.vertical, 5)
                    .background(
                        RoundedRectangle(cornerRadius: CoveCornerRadius.micro, style: .continuous)
                            .fill(theme.surfaceSubtle.opacity(0.65))
                    )
                }
            }
            .padding(8)
            .frame(maxWidth: .infinity, maxHeight: .infinity, alignment: .topLeading)
            .background(
                RoundedRectangle(cornerRadius: CoveCornerRadius.compact, style: .continuous)
                    .fill(theme.consoleBackground)
            )
            .overlay(
                RoundedRectangle(cornerRadius: CoveCornerRadius.compact, style: .continuous)
                    .strokeBorder(theme.strokeSubtle, lineWidth: CoveStrokeWidth.subtle)
            )
        }
        .padding(12)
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
}

// MARK: - Private Models & Subviews

private enum LogChannel: String, CaseIterable, Identifiable {
    case all
    case kernel
    case vzAgent
    case vzScript
    case controlSocket

    var id: String { rawValue }

    var label: String {
        switch self {
        case .all: return "all"
        case .kernel: return "kernel"
        case .vzAgent: return "vz-agent"
        case .vzScript: return "vzscript"
        case .controlSocket: return "control-socket"
        }
    }

    func color(in theme: CoveTheme) -> Color {
        switch self {
        case .all: return theme.contentSecondary
        case .kernel: return theme.warning
        case .vzAgent: return theme.accent
        case .vzScript: return theme.info
        case .controlSocket: return theme.success
        }
    }
}

private struct DiagLogEntry: Identifiable {
    let id: Int
    let timestamp: String
    let channel: LogChannel
    let level: String
    let message: String
    let latency: String

    func levelColor(in theme: CoveTheme) -> Color {
        switch level {
        case "WARN": return theme.warning
        case "AUDIT": return theme.accent
        default: return theme.contentSecondary
        }
    }

    static let samples: [DiagLogEntry] = [
        DiagLogEntry(id: 1, timestamp: "12:35:19.402", channel: .controlSocket, level: "INFO", message: "rpc.Status vm=agent-sandbox-01 state=running cpu=34.2% balloon=1.2GB", latency: "0.4ms"),
        DiagLogEntry(id: 2, timestamp: "12:35:18.910", channel: .vzAgent, level: "AUDIT", message: "virtiofs /Volumes/cove (:ro) blocked guest write attempt (EROFS enforced)", latency: "0.1ms"),
        DiagLogEntry(id: 3, timestamp: "12:35:16.205", channel: .vzScript, level: "INFO", message: "step[4/4] go test -short ./internal/vm/... exited 0 (34 passed)", latency: "1.82s"),
        DiagLogEntry(id: 4, timestamp: "12:35:12.044", channel: .kernel, level: "INFO", message: "virtio-balloon: reclaimed 256 MiB from guest page cache (pressure=low)", latency: "4.1ms"),
        DiagLogEntry(id: 5, timestamp: "12:35:08.771", channel: .controlSocket, level: "INFO", message: "rpc.SnapshotCreate tag=pre-agent-run method=apfs_clone delta=184MiB", latency: "142ms"),
        DiagLogEntry(id: 6, timestamp: "12:35:04.119", channel: .vzAgent, level: "INFO", message: "vsock:4096 heartbeat ok · guest clock drift +0.3ms · clipboard=isolated", latency: "0.6ms"),
        DiagLogEntry(id: 7, timestamp: "12:34:58.650", channel: .kernel, level: "WARN", message: "vmnet-nat: transient egress burst 42.1 Mbps throttled to policy ceiling", latency: "1.2ms"),
    ]
}

private struct PostureRowSpec: Identifiable {
    let id: String
    let surface: String
    let hostPolicy: String
    let guestView: String
    let badgeTitle: String
    let badgeStyle: CoveSafetyBadge.Style

    static let samples: [PostureRowSpec] = [
        PostureRowSpec(id: "fs", surface: "VirtioFS Mount", hostPolicy: "~/src/cove (:ro)", guestView: "/Volumes/cove (read-only)", badgeTitle: "VirtioFS :ro", badgeStyle: .virtioFSRo),
        PostureRowSpec(id: "hv", surface: "Hypervisor Ring", hostPolicy: "Virtualization.framework", guestView: "EL1 isolated guest kernel", badgeTitle: "Sandboxed", badgeStyle: .sandboxed),
        PostureRowSpec(id: "clip", surface: "Clipboard Bridge", hostPolicy: "Explicit host confirm", guestView: "Silent paste blocked", badgeTitle: "Sandboxed", badgeStyle: .sandboxed),
        PostureRowSpec(id: "net", surface: "Network Egress", hostPolicy: "Scoped vmnet NAT", guestView: "192.168.64.14/24", badgeTitle: "Agent VM", badgeStyle: .agentVM),
        PostureRowSpec(id: "vsock", surface: "Control Channel", hostPolicy: "vsock:4096 + HMAC", guestView: "vz-agentd v0.9.4", badgeTitle: "Sandboxed", badgeStyle: .sandboxed),
        PostureRowSpec(id: "snap", surface: "Rollback Safety", hostPolicy: "APFS zero-copy clone", guestView: "pre-agent-run (12m ago)", badgeTitle: "Checkpoint", badgeStyle: .checkpoint),
    ]
}

private struct TelemetrySparklineCard: View {
    let title: String
    let primaryValue: String
    let secondaryMeta: String
    let peakLabel: String
    let samples: [Double]
    let strokeColor: Color
    let theme: CoveTheme

    var body: some View {
        VStack(alignment: .leading, spacing: 6) {
            HStack {
                Text(title)
                    .font(.system(size: 10, weight: .semibold, design: .monospaced))
                    .foregroundStyle(theme.contentSecondary)
                Spacer()
                Text(peakLabel)
                    .font(.system(size: 9.5, weight: .medium, design: .monospaced))
                    .foregroundStyle(theme.contentTertiary)
            }

            HStack(alignment: .firstTextBaseline, spacing: 8) {
                Text(primaryValue)
                    .font(.system(size: 19, weight: .semibold, design: .monospaced))
                    .foregroundStyle(theme.content)
                Spacer(minLength: 2)
                Text(secondaryMeta)
                    .font(.system(size: 9.5, design: .monospaced))
                    .foregroundStyle(theme.contentTertiary)
                    .lineLimit(1)
            }

            Canvas { context, size in
                guard samples.count > 1 else { return }

                // Subtle horizontal reference gridlines
                for ratio in [0.25, 0.5, 0.75] {
                    var grid = Path()
                    let y = size.height * ratio
                    grid.move(to: CGPoint(x: 0, y: y))
                    grid.addLine(to: CGPoint(x: size.width, y: y))
                    context.stroke(
                        grid,
                        with: .color(theme.strokeSubtle),
                        style: StrokeStyle(lineWidth: 0.6, dash: [3, 3])
                    )
                }

                let stepX = size.width / CGFloat(samples.count - 1)
                let points: [CGPoint] = samples.enumerated().map { idx, val in
                    let clamped = min(max(val, 0.04), 0.96)
                    let x = CGFloat(idx) * stepX
                    let y = size.height * (1.0 - CGFloat(clamped))
                    return CGPoint(x: x, y: y)
                }

                var fillPath = Path()
                fillPath.move(to: CGPoint(x: 0, y: size.height))
                for pt in points {
                    fillPath.addLine(to: pt)
                }
                fillPath.addLine(to: CGPoint(x: size.width, y: size.height))
                fillPath.closeSubpath()

                context.fill(
                    fillPath,
                    with: .linearGradient(
                        Gradient(colors: [strokeColor.opacity(0.28), strokeColor.opacity(0.02)]),
                        startPoint: CGPoint(x: 0, y: 0),
                        endPoint: CGPoint(x: 0, y: size.height)
                    )
                )

                var linePath = Path()
                linePath.move(to: points[0])
                for pt in points.dropFirst() {
                    linePath.addLine(to: pt)
                }
                context.stroke(
                    linePath,
                    with: .color(strokeColor),
                    style: StrokeStyle(lineWidth: 1.8, lineCap: .round, lineJoin: .round)
                )

                if let last = points.last {
                    let glowRect = CGRect(x: last.x - 5, y: last.y - 5, width: 10, height: 10)
                    context.fill(Path(ellipseIn: glowRect), with: .color(strokeColor.opacity(0.28)))
                    let dotRect = CGRect(x: last.x - 2.5, y: last.y - 2.5, width: 5, height: 5)
                    context.fill(Path(ellipseIn: dotRect), with: .color(strokeColor))
                }
            }
            .frame(height: 58)
        }
        .padding(12)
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
}

private struct ReadinessTile: View {
    let icon: String
    let title: String
    let code: String
    let status: String
    let tint: Color
    let theme: CoveTheme

    var body: some View {
        VStack(alignment: .leading, spacing: 4) {
            HStack(spacing: 6) {
                Image(systemName: icon)
                    .font(.system(size: 11.5, weight: .semibold))
                    .foregroundStyle(tint)
                Text(title)
                    .font(.system(size: 11, weight: .semibold))
                    .foregroundStyle(theme.content)
                    .lineLimit(1)
            }
            Text(code)
                .font(.system(size: 9.5, design: .monospaced))
                .foregroundStyle(theme.contentTertiary)
                .lineLimit(1)
            HStack(spacing: 4) {
                Circle()
                    .fill(tint)
                    .frame(width: 5, height: 5)
                Text(status)
                    .font(.system(size: 10, weight: .medium, design: .monospaced))
                    .foregroundStyle(theme.contentSecondary)
                    .lineLimit(1)
            }
        }
        .padding(9)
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

#Preview("07 Cove Diagnostics Inspector") {
    CoveDiagnosticsInspectorView()
}

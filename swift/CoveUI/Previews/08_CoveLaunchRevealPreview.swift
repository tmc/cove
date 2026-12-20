import SwiftUI

internal struct CoveLaunchRevealPreviewView: View {
    @State private var isLiveMode: Bool
    @State private var isPlaying: Bool = true
    @State private var playbackStart: Date = Date().addingTimeInterval(-0.98)
    @State private var manualTime: Double = 0.98
    @State private var speed: Double = 1.0
    @State private var reduceMotion: Bool = false

    private let theme: CoveTheme = .deepHarbor

    internal init(liveMode: Bool = false) {
        self._isLiveMode = State(initialValue: liveMode)
    }

    private var activeDuration: Double {
        reduceMotion ? CoveLaunchRevealMath.reduceMotionTotal : CoveLaunchRevealMath.totalDuration
    }

    var body: some View {
        VStack(alignment: .leading, spacing: 14) {
            headerBar
            if isLiveMode {
                liveInteractiveBody
            } else {
                storyboardBody
            }
        }
        .padding(20)
        .frame(width: 1180, height: 760, alignment: .topLeading)
        .background(theme.canvas)
    }

    private var headerBar: some View {
        HStack(spacing: 12) {
            CoveHarborEmblem(size: 36, beaconAperture: 1.0, isDarkSurface: true)

            VStack(alignment: .leading, spacing: 2) {
                HStack(spacing: 8) {
                    Text("Cove Launch Reveal")
                        .font(.system(size: 16, weight: .semibold))
                        .foregroundStyle(theme.content)
                    Text("4-Phase Spring + .destinationOut Portal · 1.32s")
                        .font(.system(size: 11, weight: .medium, design: .monospaced))
                        .foregroundStyle(theme.accentOnContainer)
                        .padding(.horizontal, 8)
                        .padding(.vertical, 2.5)
                        .background(Capsule(style: .continuous).fill(theme.accentContainer))
                        .overlay(Capsule(style: .continuous).strokeBorder(theme.accentBorder, lineWidth: CoveStrokeWidth.subtle))
                }
                Text("Sheltered-Harbor Emblem transitioning from Deep Harbor backdrop directly into the live sandboxed VZVirtualMachineView.")
                    .font(.system(size: 11.5))
                    .foregroundStyle(theme.contentSecondary)
                    .lineLimit(1)
            }

            Spacer(minLength: 8)

            HStack(spacing: 4) {
                modePill(title: "2×3 Storyboard", selected: !isLiveMode) {
                    isLiveMode = false
                }
                modePill(title: "Live Interactive", selected: isLiveMode) {
                    isLiveMode = true
                    playbackStart = Date()
                }
            }
            .padding(3)
            .background(Capsule(style: .continuous).fill(theme.surfaceRaised))
            .overlay(Capsule(style: .continuous).strokeBorder(theme.strokeSubtle, lineWidth: CoveStrokeWidth.subtle))
        }
        .frame(height: 44)
    }

    private func modePill(title: String, selected: Bool, action: @escaping () -> Void) -> some View {
        Text(title)
            .font(.system(size: 11, weight: selected ? .semibold : .medium))
            .foregroundStyle(selected ? theme.accentOnSolid : theme.contentSecondary)
            .padding(.horizontal, 11)
            .padding(.vertical, 5)
            .background(Capsule(style: .continuous).fill(selected ? theme.accentSolid : Color.clear))
            .contentShape(Capsule())
            .onTapGesture(perform: action)
    }

    // MARK: - 2x3 Keyframe Storyboard Mode

    private var storyboardBody: some View {
        HStack(alignment: .top, spacing: 14) {
            // Left: 2x3 deterministic keyframe grid
            VStack(spacing: 12) {
                HStack(spacing: 12) {
                    StoryboardKeyframeTile(t: 0.08, title: "Spring Entry", detail: "Damped cosine launch", theme: theme)
                    StoryboardKeyframeTile(t: 0.38, title: "Damped Settle", detail: "Overshoot decay → 1.0×", theme: theme)
                    StoryboardKeyframeTile(t: 0.51, title: "Beacon Pulse", detail: "Sinusoidal aperture dip", theme: theme)
                }
                HStack(spacing: 12) {
                    StoryboardKeyframeTile(t: 0.72, title: "Wind-Up", detail: "Smoothstep -5° + squash", theme: theme)
                    StoryboardKeyframeTile(t: 0.98, title: "Portal Cutout", detail: ".destinationOut silhouette", theme: theme)
                    StoryboardKeyframeTile(t: 1.18, title: "Workspace Reveal", detail: "Log-space exponential zoom", theme: theme)
                }
            }
            .frame(width: 786, height: 662, alignment: .topLeading)

            // Right: Emblem specimens + Choreography math + Compositing spec
            VStack(alignment: .leading, spacing: 12) {
                // Dark & Light Emblem Specimens
                HStack(spacing: 10) {
                    EmblemSpecimenCard(
                        title: "Deep Harbor",
                        subtitle: "Dark P3",
                        bg: CoveTheme.deepHarbor.canvas,
                        fg: CoveTheme.deepHarbor.content,
                        border: CoveTheme.deepHarbor.strokeSubtle,
                        isDark: true
                    )
                    EmblemSpecimenCard(
                        title: "Seafoam Light",
                        subtitle: "Light P3",
                        bg: CoveTheme.seafoamLight.canvas,
                        fg: CoveTheme.seafoamLight.content,
                        border: CoveTheme.seafoamLight.strokeSubtle,
                        isDark: false
                    )
                }
                .frame(height: 150)

                // Choreography Spec Card
                VStack(alignment: .leading, spacing: 9) {
                    HStack {
                        Text("4-PHASE CHOREOGRAPHY")
                            .font(.system(size: 10.5, weight: .semibold, design: .monospaced))
                            .foregroundStyle(theme.contentSecondary)
                        Spacer()
                        Text("1.32s total")
                            .font(.system(size: 10, design: .monospaced))
                            .foregroundStyle(theme.accent)
                    }

                    PhaseSpecRow(
                        window: "0.00–0.42s",
                        name: "Phase 1 · Damped-Cosine Spring",
                        formula: "s = -(e^(-5u)·cos(3πu))(1-u) · scale 1+0.7s · 14°",
                        theme: theme
                    )
                    PhaseSpecRow(
                        window: "0.44–0.58s",
                        name: "Phase 2 · Beacon Aperture Pulse",
                        formula: "aperture = 1 + sin(u·-π)·0.92",
                        theme: theme
                    )
                    PhaseSpecRow(
                        window: "0.58–0.80s",
                        name: "Phase 3 · Wind-Up Anticipation",
                        formula: "wind = 1 - 0.16·smoothstep(u) · -5° · 0.05 sq",
                        theme: theme
                    )
                    PhaseSpecRow(
                        window: "0.80–1.22s",
                        name: "Phase 4 · .destinationOut Portal",
                        formula: "exp(ln(w) + (ln(e) - ln(w))·u^2.2)",
                        theme: theme
                    )
                    PhaseSpecRow(
                        window: "Reduce Motion",
                        name: "Accessible Crossfade",
                        formula: "0.50s static hold + 0.30s linear opacity fade",
                        theme: theme
                    )
                }
                .padding(13)
                .frame(maxWidth: .infinity, minHeight: 344, maxHeight: 344, alignment: .topLeading)
                .background(RoundedRectangle(cornerRadius: CoveCornerRadius.card, style: .continuous).fill(theme.surface))
                .overlay(RoundedRectangle(cornerRadius: CoveCornerRadius.card, style: .continuous).strokeBorder(theme.strokeSubtle, lineWidth: CoveStrokeWidth.subtle))

                // P3 Gradient & Compositing Card
                VStack(alignment: .leading, spacing: 8) {
                    Text("DISPLAY-P3 GRADIENT & COMPOSITING")
                        .font(.system(size: 10.5, weight: .semibold, design: .monospaced))
                        .foregroundStyle(theme.contentSecondary)

                    RoundedRectangle(cornerRadius: 7, style: .continuous)
                        .fill(
                            LinearGradient(
                                colors: [
                                    Color(.displayP3, red: 0.620, green: 0.965, blue: 0.885),
                                    Color(.displayP3, red: 0.318, green: 0.888, blue: 0.765),
                                    Color(.displayP3, red: 0.145, green: 0.542, blue: 0.512),
                                    Color(.displayP3, red: 0.068, green: 0.215, blue: 0.310),
                                ],
                                startPoint: .leading,
                                endPoint: .trailing
                            )
                        )
                        .frame(height: 22)
                        .overlay(RoundedRectangle(cornerRadius: 7, style: .continuous).strokeBorder(theme.strokeSubtle, lineWidth: CoveStrokeWidth.hairline))

                    HStack(spacing: 6) {
                        CoveSafetyBadge(".nonLinear P3", style: .sandboxed, icon: "sparkles", theme: theme)
                        CoveSafetyBadge(".destinationOut", style: .agentVM, icon: "circle.dashed", theme: theme)
                        Spacer(minLength: 0)
                    }

                    Text("Offscreen Canvas layer punches the emblem silhouette via .destinationOut directly into the live VM.")
                        .font(.system(size: 10.5))
                        .foregroundStyle(theme.contentSecondary)
                        .lineLimit(2)
                        .fixedSize(horizontal: false, vertical: true)
                }
                .padding(13)
                .frame(maxWidth: .infinity, minHeight: 144, maxHeight: 144, alignment: .topLeading)
                .background(RoundedRectangle(cornerRadius: CoveCornerRadius.card, style: .continuous).fill(theme.surface))
                .overlay(RoundedRectangle(cornerRadius: CoveCornerRadius.card, style: .continuous).strokeBorder(theme.strokeSubtle, lineWidth: CoveStrokeWidth.subtle))
            }
            .frame(width: 340, height: 662, alignment: .topLeading)
        }
    }

    // MARK: - Interactive Live Mode

    private var liveInteractiveBody: some View {
        TimelineView(.animation(paused: !isPlaying)) { timeline in
            let currentT: Double = {
                if isPlaying {
                    let elapsed = timeline.date.timeIntervalSince(playbackStart) * speed
                    let cycle = activeDuration + 0.45
                    let looped = elapsed.truncatingRemainder(dividingBy: cycle)
                    return min(max(looped, 0), activeDuration)
                }
                return min(max(manualTime, 0), activeDuration)
            }()
            let pose = CoveLaunchRevealPose.evaluate(at: currentT, reduceMotion: reduceMotion)

            VStack(spacing: 12) {
                // Stage: Simulated VM Workspace underneath CoveLaunchReveal overlay
                ZStack {
                    MockShelteredWorkspaceBackdrop(theme: theme, compact: false)
                    CoveLaunchReveal(
                        time: currentT,
                        reduceMotion: reduceMotion,
                        theme: theme,
                        emblemRadius: 56
                    )
                }
                .frame(maxWidth: .infinity, minHeight: 492, maxHeight: 492)
                .clipShape(RoundedRectangle(cornerRadius: CoveCornerRadius.window, style: .continuous))
                .overlay(
                    RoundedRectangle(cornerRadius: CoveCornerRadius.window, style: .continuous)
                        .strokeBorder(theme.stroke, lineWidth: CoveStrokeWidth.standard)
                )

                // Pure-SwiftUI Transport & Telemetry Deck
                VStack(spacing: 10) {
                    HStack(spacing: 12) {
                        Button(action: {
                            if isPlaying {
                                manualTime = currentT
                                isPlaying = false
                            } else {
                                playbackStart = Date().addingTimeInterval(-manualTime / max(speed, 0.1))
                                isPlaying = true
                            }
                        }) {
                            HStack(spacing: 5) {
                                Image(systemName: isPlaying ? "pause.fill" : "play.fill")
                                    .font(.system(size: 11))
                                Text(isPlaying ? "Pause" : "Play")
                                    .font(.system(size: 11.5, weight: .semibold))
                            }
                            .foregroundStyle(theme.accentOnSolid)
                            .padding(.horizontal, 12)
                            .padding(.vertical, 6)
                            .background(Capsule(style: .continuous).fill(theme.accentSolid))
                        }
                        .buttonStyle(.plain)

                        Button(action: {
                            manualTime = 0
                            playbackStart = Date()
                            isPlaying = true
                        }) {
                            HStack(spacing: 5) {
                                Image(systemName: "arrow.counterclockwise")
                                    .font(.system(size: 11))
                                Text("Replay")
                                    .font(.system(size: 11.5, weight: .medium))
                            }
                            .foregroundStyle(theme.content)
                            .padding(.horizontal, 11)
                            .padding(.vertical, 6)
                            .background(Capsule(style: .continuous).fill(theme.controlOnOverlay))
                            .overlay(Capsule(style: .continuous).strokeBorder(theme.strokeSubtle, lineWidth: CoveStrokeWidth.subtle))
                        }
                        .buttonStyle(.plain)

                        CoveScrubber(
                            value: Binding(
                                get: { currentT },
                                set: { newValue in
                                    isPlaying = false
                                    manualTime = newValue
                                }
                            ),
                            range: 0...activeDuration,
                            theme: theme
                        )

                        // Speed selector
                        HStack(spacing: 4) {
                            ForEach([0.25, 0.5, 1.0], id: \.self) { mult in
                                let selected = abs(speed - mult) < 0.01
                                let label = mult == 1.0 ? "1×" : (mult == 0.5 ? "0.5×" : "0.25×")
                                Text(label)
                                    .font(.system(size: 10.5, weight: .semibold, design: .monospaced))
                                    .foregroundStyle(selected ? theme.accentOnContainer : theme.contentSecondary)
                                    .padding(.horizontal, 8)
                                    .padding(.vertical, 4)
                                    .background(Capsule(style: .continuous).fill(selected ? theme.accentContainer : theme.control))
                                    .overlay(Capsule(style: .continuous).strokeBorder(selected ? theme.accentBorder : theme.strokeSubtle, lineWidth: CoveStrokeWidth.hairline))
                                    .onTapGesture { speed = mult }
                            }
                        }

                        HStack(spacing: 7) {
                            CoveCapsuleSwitch(isOn: $reduceMotion, theme: theme)
                            Text("Reduce Motion")
                                .font(.system(size: 11, weight: .medium))
                                .foregroundStyle(theme.contentSecondary)
                        }
                    }

                    HStack(spacing: 10) {
                        // Keyframe preset pills
                        HStack(spacing: 6) {
                            Text("KEYFRAMES")
                                .font(.system(size: 9.5, weight: .semibold, design: .monospaced))
                                .foregroundStyle(theme.contentTertiary)
                            ForEach([0.08, 0.38, 0.51, 0.72, 0.98, 1.18], id: \.self) { stamp in
                                Text(String(format: "%.2fs", stamp))
                                    .font(.system(size: 10.5, weight: .medium, design: .monospaced))
                                    .foregroundStyle(abs(currentT - stamp) < 0.03 ? theme.accentOnContainer : theme.contentSecondary)
                                    .padding(.horizontal, 8)
                                    .padding(.vertical, 3.5)
                                    .background(Capsule(style: .continuous).fill(abs(currentT - stamp) < 0.03 ? theme.accentContainer : theme.control))
                                    .overlay(Capsule(style: .continuous).strokeBorder(abs(currentT - stamp) < 0.03 ? theme.accentBorder : theme.strokeSubtle, lineWidth: CoveStrokeWidth.hairline))
                                    .onTapGesture {
                                        isPlaying = false
                                        manualTime = stamp
                                    }
                            }
                        }

                        Spacer(minLength: 8)

                        // Live pose telemetry
                        HStack(spacing: 12) {
                            TelemetryPill(label: "t", value: String(format: "%.2fs", pose.time), theme: theme)
                            TelemetryPill(label: "phase", value: pose.phase.rawValue, theme: theme)
                            TelemetryPill(label: "scale", value: String(format: "%.2f×", pose.scale), theme: theme)
                            TelemetryPill(label: "rot", value: String(format: "%.1f°", pose.rotationDegrees), theme: theme)
                            TelemetryPill(label: "cutout", value: String(format: "%.0f%%", pose.cutoutProgress * 100), theme: theme)
                        }
                    }
                }
                .padding(14)
                .frame(maxWidth: .infinity, minHeight: 96, maxHeight: 96)
                .background(RoundedRectangle(cornerRadius: CoveCornerRadius.card, style: .continuous).fill(theme.surface))
                .overlay(RoundedRectangle(cornerRadius: CoveCornerRadius.card, style: .continuous).strokeBorder(theme.strokeSubtle, lineWidth: CoveStrokeWidth.subtle))
            }
            .frame(height: 662, alignment: .topLeading)
        }
    }
}

private struct StoryboardKeyframeTile: View {
    let t: Double
    let title: String
    let detail: String
    let theme: CoveTheme

    var body: some View {
        let pose = CoveLaunchRevealPose.evaluate(at: t, reduceMotion: false)
        VStack(alignment: .leading, spacing: 8) {
            ZStack(alignment: .topLeading) {
                MockShelteredWorkspaceBackdrop(theme: theme, compact: true)
                CoveLaunchReveal(time: t, reduceMotion: false, theme: theme, emblemRadius: 34)

                Text(String(format: "t = %.2fs", t))
                    .font(.system(size: 10, weight: .semibold, design: .monospaced))
                    .foregroundStyle(theme.accentOnContainer)
                    .padding(.horizontal, 7)
                    .padding(.vertical, 3)
                    .background(Capsule(style: .continuous).fill(theme.canvas.opacity(0.82)))
                    .overlay(Capsule(style: .continuous).strokeBorder(theme.accentBorder, lineWidth: CoveStrokeWidth.hairline))
                    .padding(8)
            }
            .frame(maxWidth: .infinity, minHeight: 242, maxHeight: 242)
            .clipShape(RoundedRectangle(cornerRadius: CoveCornerRadius.compact, style: .continuous))
            .overlay(
                RoundedRectangle(cornerRadius: CoveCornerRadius.compact, style: .continuous)
                    .strokeBorder(theme.strokeSubtle, lineWidth: CoveStrokeWidth.subtle)
            )

            VStack(alignment: .leading, spacing: 3) {
                HStack {
                    Text(title)
                        .font(.system(size: 12, weight: .semibold))
                        .foregroundStyle(theme.content)
                    Spacer()
                    Text(String(format: "%.2f× · %.1f°", pose.scale, pose.rotationDegrees))
                        .font(.system(size: 10, design: .monospaced))
                        .foregroundStyle(theme.accent)
                }
                HStack {
                    Text(detail)
                        .font(.system(size: 10.5))
                        .foregroundStyle(theme.contentSecondary)
                        .lineLimit(1)
                    Spacer()
                    if pose.cutoutProgress > 0 {
                        Text(String(format: "cutout %.0f%%", pose.cutoutProgress * 100))
                            .font(.system(size: 9.5, design: .monospaced))
                            .foregroundStyle(theme.info)
                    } else if pose.phase == .beaconPulse {
                        Text(String(format: "ap %.2f", pose.beaconAperture))
                            .font(.system(size: 9.5, design: .monospaced))
                            .foregroundStyle(theme.success)
                    }
                }
            }
            .padding(.horizontal, 2)
        }
        .padding(10)
        .frame(maxWidth: .infinity, minHeight: 324, maxHeight: 324, alignment: .topLeading)
        .background(RoundedRectangle(cornerRadius: CoveCornerRadius.card, style: .continuous).fill(theme.surface))
        .overlay(RoundedRectangle(cornerRadius: CoveCornerRadius.card, style: .continuous).strokeBorder(theme.strokeSubtle, lineWidth: CoveStrokeWidth.subtle))
    }
}

private struct MockShelteredWorkspaceBackdrop: View {
    let theme: CoveTheme
    let compact: Bool

    var body: some View {
        VStack(spacing: 0) {
            // Top window bar
            HStack(spacing: 8) {
                CoveTrafficLights(active: true, theme: theme)
                if !compact {
                    Text("macos-sandbox-01 · Sheltered Workspace")
                        .font(.system(size: 11, weight: .medium))
                        .foregroundStyle(theme.contentSecondary)
                }
                Spacer()
                CoveSafetyBadge(compact ? "Sandboxed" : "Sandboxed · Checkpoint 2m", style: .sandboxed, theme: theme)
            }
            .padding(.horizontal, compact ? 8 : 14)
            .padding(.vertical, compact ? 6 : 10)
            .background(theme.surfaceSubtle)

            // Split body: Sidebar + Guest Display
            HStack(spacing: compact ? 6 : 10) {
                VStack(alignment: .leading, spacing: compact ? 5 : 8) {
                    RoundedRectangle(cornerRadius: 5, style: .continuous)
                        .fill(theme.selection)
                        .overlay(
                            HStack(spacing: 5) {
                                Circle().fill(theme.success).frame(width: 6, height: 6)
                                Text(compact ? "macOS" : "macos-sandbox-01")
                                    .font(.system(size: compact ? 9 : 11, weight: .semibold))
                                    .foregroundStyle(theme.selectionForeground)
                                    .lineLimit(1)
                            }
                            .padding(.horizontal, 6),
                            alignment: .leading
                        )
                        .frame(height: compact ? 22 : 30)

                    RoundedRectangle(cornerRadius: 5, style: .continuous)
                        .fill(theme.control)
                        .frame(height: compact ? 18 : 26)
                    RoundedRectangle(cornerRadius: 5, style: .continuous)
                        .fill(theme.control)
                        .frame(height: compact ? 18 : 26)
                    Spacer()
                }
                .padding(compact ? 6 : 10)
                .frame(width: compact ? 68 : 184)
                .background(RoundedRectangle(cornerRadius: 8, style: .continuous).fill(theme.surfaceSubtle))

                // Active Guest VM Display with Host-vs-Guest accent border
                VStack(alignment: .leading, spacing: compact ? 6 : 12) {
                    HStack(spacing: 4) {
                        Text(compact ? "VZDisplay" : "VZVirtualMachineView · macOS 15.4 ARM64")
                            .font(.system(size: compact ? 8.5 : 12, weight: .semibold, design: .monospaced))
                            .foregroundStyle(theme.accent)
                            .lineLimit(1)
                        Spacer(minLength: 2)
                        Text(compact ? "10.0.0.12" : "192.168.64.12")
                            .font(.system(size: compact ? 8 : 10.5, design: .monospaced))
                            .foregroundStyle(theme.contentSecondary)
                            .lineLimit(1)
                    }

                    RoundedRectangle(cornerRadius: 6, style: .continuous)
                        .fill(
                            LinearGradient(
                                colors: [
                                    Color(.displayP3, red: 0.085, green: 0.165, blue: 0.245),
                                    Color(.displayP3, red: 0.048, green: 0.105, blue: 0.168)
                                ],
                                startPoint: .topLeading,
                                endPoint: .bottomTrailing
                            )
                        )
                        .overlay(
                            VStack(alignment: .leading, spacing: 5) {
                                Text("$ cove checkpoint create pre-refactor")
                                    .font(.system(size: compact ? 8 : 11, design: .monospaced))
                                    .foregroundStyle(theme.consoleForeground)
                                Text("✓ APFS CoW snapshot saved (14ms)")
                                    .font(.system(size: compact ? 8 : 11, design: .monospaced))
                                    .foregroundStyle(theme.success)
                                if !compact {
                                    Text("✓ VirtioFS share /workspace mounted :ro · vsock vz-agent ready")
                                        .font(.system(size: 11, design: .monospaced))
                                        .foregroundStyle(theme.info)
                                }
                            }
                            .padding(compact ? 8 : 14),
                            alignment: .topLeading
                        )
                }
                .padding(compact ? 8 : 14)
                .frame(maxWidth: .infinity, maxHeight: .infinity, alignment: .topLeading)
                .background(RoundedRectangle(cornerRadius: 8, style: .continuous).fill(theme.surface))
                .overlay(
                    RoundedRectangle(cornerRadius: 8, style: .continuous)
                        .strokeBorder(theme.accentBorder, lineWidth: CoveStrokeWidth.standard)
                )
            }
            .padding(compact ? 6 : 12)
            .frame(maxWidth: .infinity, maxHeight: .infinity)
            .background(theme.canvas)
        }
    }
}

private struct EmblemSpecimenCard: View {
    let title: String
    let subtitle: String
    let bg: Color
    let fg: Color
    let border: Color
    let isDark: Bool

    var body: some View {
        VStack(spacing: 8) {
            CoveHarborEmblem(size: 84, beaconAperture: 1.0, isDarkSurface: isDark)
            VStack(spacing: 1) {
                Text(title)
                    .font(.system(size: 11.5, weight: .semibold))
                    .foregroundStyle(fg)
                Text(subtitle)
                    .font(.system(size: 9.5, design: .monospaced))
                    .foregroundStyle(fg.opacity(0.62))
            }
        }
        .padding(12)
        .frame(maxWidth: .infinity, minHeight: 150, maxHeight: 150)
        .background(RoundedRectangle(cornerRadius: CoveCornerRadius.card, style: .continuous).fill(bg))
        .overlay(RoundedRectangle(cornerRadius: CoveCornerRadius.card, style: .continuous).strokeBorder(border, lineWidth: CoveStrokeWidth.subtle))
    }
}

private struct PhaseSpecRow: View {
    let window: String
    let name: String
    let formula: String
    let theme: CoveTheme

    var body: some View {
        VStack(alignment: .leading, spacing: 2.5) {
            HStack {
                Text(name)
                    .font(.system(size: 11, weight: .semibold))
                    .foregroundStyle(theme.content)
                    .lineLimit(1)
                Spacer(minLength: 4)
                Text(window)
                    .font(.system(size: 9.5, weight: .medium, design: .monospaced))
                    .foregroundStyle(theme.accent)
            }
            Text(formula)
                .font(.system(size: 9.5, design: .monospaced))
                .foregroundStyle(theme.contentSecondary)
                .lineLimit(1)
        }
        .padding(.horizontal, 9)
        .padding(.vertical, 7)
        .frame(maxWidth: .infinity, alignment: .leading)
        .background(RoundedRectangle(cornerRadius: 8, style: .continuous).fill(theme.control))
        .overlay(RoundedRectangle(cornerRadius: 8, style: .continuous).strokeBorder(theme.strokeSubtle, lineWidth: CoveStrokeWidth.hairline))
    }
}

private struct TelemetryPill: View {
    let label: String
    let value: String
    let theme: CoveTheme

    var body: some View {
        HStack(spacing: 4) {
            Text(label)
                .font(.system(size: 9.5, design: .monospaced))
                .foregroundStyle(theme.contentTertiary)
            Text(value)
                .font(.system(size: 10.5, weight: .semibold, design: .monospaced))
                .foregroundStyle(theme.content)
                .lineLimit(1)
        }
    }
}

#Preview("Cove Launch Reveal — 2×3 Keyframe Storyboard") {
    CoveLaunchRevealPreviewView(liveMode: false)
}

#Preview("Cove Launch Reveal — Interactive Live") {
    CoveLaunchRevealPreviewView(liveMode: true)
}

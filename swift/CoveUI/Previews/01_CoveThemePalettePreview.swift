import SwiftUI

internal struct CoveThemePaletteView: View {
    @State private var selectedTheme: CoveTheme = .deepHarbor
    @State private var demoSwitchOn: Bool = true
    @State private var demoSwitchOff: Bool = false
    @State private var demoScrubber: Double = 0.64

    var body: some View {
        let theme = selectedTheme
        VStack(alignment: .leading, spacing: 14) {
            headerBar(theme: theme)
            themeGalleryRow(activeTheme: theme)
            middleContentRow(theme: theme)
            materialStylesRow(theme: theme)
        }
        .padding(20)
        .frame(width: 1180, height: 760, alignment: .topLeading)
        .background(theme.canvas)
    }

    private func headerBar(theme: CoveTheme) -> some View {
        HStack(spacing: 12) {
            ZStack {
                RoundedRectangle(cornerRadius: CoveCornerRadius.compact, style: .continuous)
                    .fill(theme.accentContainer)
                    .overlay(
                        RoundedRectangle(cornerRadius: CoveCornerRadius.compact, style: .continuous)
                            .strokeBorder(theme.accentBorder, lineWidth: CoveStrokeWidth.subtle)
                    )
                Image(systemName: "shield.lefthalf.filled")
                    .font(.system(size: 15, weight: .semibold))
                    .foregroundStyle(theme.accent)
            }
            .frame(width: 34, height: 34)

            VStack(alignment: .leading, spacing: 2) {
                HStack(spacing: 8) {
                    Text("Cove Display-P3 Design System")
                        .font(.system(size: 16, weight: .semibold))
                        .foregroundStyle(theme.content)
                    Text("69 P3 Tokens · 5 Themes · MaterialStyles v2")
                        .font(.system(size: 11, weight: .medium, design: .monospaced))
                        .foregroundStyle(theme.accentOnContainer)
                        .padding(.horizontal, 8)
                        .padding(.vertical, 2.5)
                        .background(Capsule(style: .continuous).fill(theme.accentContainer))
                        .overlay(Capsule(style: .continuous).strokeBorder(theme.accentBorder, lineWidth: CoveStrokeWidth.subtle))
                }
                Text("Calm, sheltered harbor palette engineered for wide-gamut Display-P3 clarity around bright macOS, Linux, and Windows ARM64 guest VMs.")
                    .font(.system(size: 11.5))
                    .foregroundStyle(theme.contentSecondary)
                    .lineLimit(1)
            }

            Spacer(minLength: 8)

            HStack(spacing: 6) {
                Text("ACTIVE:")
                    .font(.system(size: 10, weight: .semibold, design: .monospaced))
                    .foregroundStyle(theme.contentTertiary)
                Text(theme.name)
                    .font(.system(size: 11.5, weight: .semibold))
                    .foregroundStyle(theme.content)
                Text(theme.hexCanvas)
                    .font(.system(size: 10.5, weight: .medium, design: .monospaced))
                    .foregroundStyle(theme.contentSecondary)
            }
            .padding(.horizontal, 10)
            .padding(.vertical, 6)
            .background(RoundedRectangle(cornerRadius: CoveCornerRadius.compact, style: .continuous).fill(theme.surfaceRaised))
            .overlay(RoundedRectangle(cornerRadius: CoveCornerRadius.compact, style: .continuous).strokeBorder(theme.strokeSubtle, lineWidth: CoveStrokeWidth.subtle))
        }
        .frame(height: 44)
    }

    private func themeGalleryRow(activeTheme: CoveTheme) -> some View {
        HStack(spacing: 10) {
            ForEach(CoveTheme.all) { item in
                let isSelected = item.id == activeTheme.id
                ThemeSpecimenCard(theme: item, isSelected: isSelected)
                    .onTapGesture {
                        withAnimation(.easeInOut(duration: 0.16)) {
                            selectedTheme = item
                        }
                    }
            }
        }
        .frame(height: 122)
    }

    private func middleContentRow(theme: CoveTheme) -> some View {
        HStack(alignment: .top, spacing: 14) {
            // Left: Semantic & Status Swatch Matrix + ANSI 0-15
            VStack(alignment: .leading, spacing: 10) {
                HStack {
                    Text("SEMANTIC DISPLAY-P3 TOKENS")
                        .font(.system(size: 10.5, weight: .semibold, design: .monospaced))
                        .foregroundStyle(theme.contentSecondary)
                    Spacer()
                    Text("\(theme.name) · Color(.displayP3)")
                        .font(.system(size: 10.5, design: .monospaced))
                        .foregroundStyle(theme.contentTertiary)
                }

                // Row 1: Surfaces (5)
                SwatchStripRow(
                    title: "Surfaces",
                    theme: theme,
                    swatches: [
                        ("canvas", theme.canvas),
                        ("subtle", theme.surfaceSubtle),
                        ("surface", theme.surface),
                        ("raised", theme.surfaceRaised),
                        ("console", theme.consoleBackground),
                    ]
                )

                // Row 2: Strokes, Controls & Accent
                SwatchStripRow(
                    title: "Accent & UI",
                    theme: theme,
                    swatches: [
                        ("accent", theme.accent),
                        ("solid", theme.accentSolid),
                        ("container", theme.accentContainer),
                        ("selection", theme.selection),
                        ("content", theme.content),
                    ]
                )

                // Status & Safety-Boundary Matrix (4 x 4)
                VStack(alignment: .leading, spacing: 6) {
                    HStack {
                        Text("Status & Safety Boundaries (24 tokens)")
                            .font(.system(size: 10.5, weight: .medium))
                            .foregroundStyle(theme.contentSecondary)
                        Spacer()
                        Text("base · solid · container · border")
                            .font(.system(size: 9.5, design: .monospaced))
                            .foregroundStyle(theme.contentTertiary)
                    }
                    HStack(spacing: 8) {
                        StatusFamilyCard(
                            label: "Success / Safe",
                            role: "Sandboxed · Checkpoint",
                            base: theme.success,
                            solid: theme.successSolid,
                            container: theme.successContainer,
                            border: theme.successBorder,
                            onContainer: theme.successOnContainer,
                            theme: theme
                        )
                        StatusFamilyCard(
                            label: "Info / Boundary",
                            role: "Agent VM · VirtioFS :ro",
                            base: theme.info,
                            solid: theme.infoSolid,
                            container: theme.infoContainer,
                            border: theme.infoBorder,
                            onContainer: theme.infoOnContainer,
                            theme: theme
                        )
                    }
                    HStack(spacing: 8) {
                        StatusFamilyCard(
                            label: "Warning / Caution",
                            role: "VirtioFS :rw · SLA 2/2",
                            base: theme.warning,
                            solid: theme.warningSolid,
                            container: theme.warningContainer,
                            border: theme.warningBorder,
                            onContainer: theme.warningOnContainer,
                            theme: theme
                        )
                        StatusFamilyCard(
                            label: "Danger / Breach",
                            role: "SIP Off · Force Stop",
                            base: theme.danger,
                            solid: theme.dangerSolid,
                            container: theme.dangerContainer,
                            border: theme.dangerBorder,
                            onContainer: theme.dangerOnContainer,
                            theme: theme
                        )
                    }
                }

                // Console & ANSI 0..15 strip
                VStack(alignment: .leading, spacing: 5) {
                    HStack {
                        Text("Serial / SSH Console & ANSI 0–15")
                            .font(.system(size: 10.5, weight: .medium))
                            .foregroundStyle(theme.contentSecondary)
                        Spacer()
                        HStack(spacing: 6) {
                            Text("cove@macos-sandbox ~ %")
                                .font(.system(size: 10, design: .monospaced))
                                .foregroundStyle(theme.consoleForeground)
                            Rectangle()
                                .fill(theme.consoleCursor)
                                .frame(width: 6, height: 11)
                        }
                        .padding(.horizontal, 7)
                        .padding(.vertical, 2)
                        .background(RoundedRectangle(cornerRadius: 4, style: .continuous).fill(theme.consoleBackground))
                        .overlay(RoundedRectangle(cornerRadius: 4, style: .continuous).strokeBorder(theme.strokeSubtle, lineWidth: CoveStrokeWidth.hairline))
                    }

                    HStack(spacing: 4) {
                        ForEach(0..<16, id: \.self) { idx in
                            RoundedRectangle(cornerRadius: 4, style: .continuous)
                                .fill(theme.ansi[idx])
                                .overlay(
                                    RoundedRectangle(cornerRadius: 4, style: .continuous)
                                        .strokeBorder(theme.strokeSubtle, lineWidth: CoveStrokeWidth.hairline)
                                )
                                .frame(height: 20)
                        }
                    }
                    .padding(6)
                    .background(RoundedRectangle(cornerRadius: CoveCornerRadius.compact, style: .continuous).fill(theme.consoleBackground))
                    .overlay(RoundedRectangle(cornerRadius: CoveCornerRadius.compact, style: .continuous).strokeBorder(theme.strokeSubtle, lineWidth: CoveStrokeWidth.subtle))
                }
            }
            .padding(14)
            .frame(width: 676, height: 346, alignment: .topLeading)
            .background(RoundedRectangle(cornerRadius: CoveCornerRadius.card, style: .continuous).fill(theme.surface))
            .overlay(RoundedRectangle(cornerRadius: CoveCornerRadius.card, style: .continuous).strokeBorder(theme.strokeSubtle, lineWidth: CoveStrokeWidth.subtle))

            // Right: Safety Badges, Pure-SwiftUI Controls, Corner/Stroke Metrics
            VStack(alignment: .leading, spacing: 10) {
                // Safety-Boundary Badges
                VStack(alignment: .leading, spacing: 8) {
                    HStack {
                        Text("SAFETY-BOUNDARY BADGES")
                            .font(.system(size: 10.5, weight: .semibold, design: .monospaced))
                            .foregroundStyle(theme.contentSecondary)
                        Spacer()
                        Text("CoveSafetyBadge")
                            .font(.system(size: 10, design: .monospaced))
                            .foregroundStyle(theme.contentTertiary)
                    }

                    HStack(spacing: 6) {
                        CoveSafetyBadge("Sandboxed", style: .sandboxed, theme: theme)
                        CoveSafetyBadge("Checkpoint 2m", style: .checkpoint, theme: theme)
                        CoveSafetyBadge("VirtioFS :ro", style: .virtioFSRo, theme: theme)
                        Spacer(minLength: 0)
                    }
                    HStack(spacing: 6) {
                        CoveSafetyBadge("Agent VM", style: .agentVM, theme: theme)
                        CoveSafetyBadge("VirtioFS :rw", style: .virtioFSRw, theme: theme)
                        CoveSafetyBadge("Rosetta x86-64", style: .rosetta, theme: theme)
                        Spacer(minLength: 0)
                    }
                    HStack(spacing: 6) {
                        CoveSafetyBadge("SLA 2/2 macOS", style: .warning, theme: theme)
                        CoveSafetyBadge("SIP Disabled", style: .breach, theme: theme)
                        CoveSafetyBadge("Stopped", style: .neutral, theme: theme)
                        Spacer(minLength: 0)
                    }
                }
                .padding(12)
                .frame(maxWidth: .infinity, minHeight: 112, maxHeight: 112, alignment: .topLeading)
                .background(RoundedRectangle(cornerRadius: CoveCornerRadius.card, style: .continuous).fill(theme.surface))
                .overlay(RoundedRectangle(cornerRadius: CoveCornerRadius.card, style: .continuous).strokeBorder(theme.strokeSubtle, lineWidth: CoveStrokeWidth.subtle))

                // Pure-SwiftUI Micro-Controls
                VStack(alignment: .leading, spacing: 8) {
                    HStack {
                        Text("PURE-SWIFTUI CONTROLS")
                            .font(.system(size: 10.5, weight: .semibold, design: .monospaced))
                            .foregroundStyle(theme.contentSecondary)
                        Spacer()
                        Text("Zero AppKit Placeholders")
                            .font(.system(size: 10, design: .monospaced))
                            .foregroundStyle(theme.success)
                    }

                    CoveSearchField(text: "", placeholder: "Checkpoint, rollback, or switch VM…", shortcut: "⌘K", theme: theme)

                    HStack(spacing: 12) {
                        HStack(spacing: 7) {
                            CoveCapsuleSwitch(isOn: $demoSwitchOn, theme: theme)
                            Text("Host Gate")
                                .font(.system(size: 11, weight: .medium))
                                .foregroundStyle(theme.content)
                        }
                        HStack(spacing: 7) {
                            CoveCapsuleSwitch(isOn: $demoSwitchOff, theme: theme)
                            Text("Writable Share")
                                .font(.system(size: 11, weight: .medium))
                                .foregroundStyle(theme.contentSecondary)
                        }
                        Spacer(minLength: 4)
                        CoveTrafficLights(active: true, theme: theme)
                    }

                    HStack(spacing: 10) {
                        Text("Scrubber")
                            .font(.system(size: 10.5, weight: .medium))
                            .foregroundStyle(theme.contentSecondary)
                        CoveScrubber(value: $demoScrubber, theme: theme)
                        HStack(spacing: 4) {
                            CoveKeycap("⌘K", theme: theme)
                            CoveKeycap("⌘⇧S", theme: theme)
                            CoveKeycap("ESC", theme: theme)
                        }
                    }
                }
                .padding(12)
                .frame(maxWidth: .infinity, minHeight: 124, maxHeight: 124, alignment: .topLeading)
                .background(RoundedRectangle(cornerRadius: CoveCornerRadius.card, style: .continuous).fill(theme.surface))
                .overlay(RoundedRectangle(cornerRadius: CoveCornerRadius.card, style: .continuous).strokeBorder(theme.strokeSubtle, lineWidth: CoveStrokeWidth.subtle))

                // Corner Radii & Stroke Geometry
                VStack(alignment: .leading, spacing: 7) {
                    HStack {
                        Text("CORNER RADII & STROKES")
                            .font(.system(size: 10.5, weight: .semibold, design: .monospaced))
                            .foregroundStyle(theme.contentSecondary)
                        Spacer()
                        Text("0.5 · 0.7 · 1.0pt")
                            .font(.system(size: 10, design: .monospaced))
                            .foregroundStyle(theme.contentTertiary)
                    }
                    HStack(spacing: 8) {
                        RadiusChip(label: "10pt", name: "compact", radius: CoveCornerRadius.compact, stroke: CoveStrokeWidth.subtle, theme: theme)
                        RadiusChip(label: "12pt", name: "card", radius: CoveCornerRadius.card, stroke: CoveStrokeWidth.subtle, theme: theme)
                        RadiusChip(label: "16.5pt", name: "window", radius: CoveCornerRadius.window, stroke: CoveStrokeWidth.standard, theme: theme)
                        RadiusChip(label: "40pt", name: "capsule", radius: CoveCornerRadius.capsuleContainer, stroke: CoveStrokeWidth.standard, theme: theme)
                    }
                }
                .padding(12)
                .frame(maxWidth: .infinity, minHeight: 90, maxHeight: 90, alignment: .topLeading)
                .background(RoundedRectangle(cornerRadius: CoveCornerRadius.card, style: .continuous).fill(theme.surface))
                .overlay(RoundedRectangle(cornerRadius: CoveCornerRadius.card, style: .continuous).strokeBorder(theme.strokeSubtle, lineWidth: CoveStrokeWidth.subtle))
            }
            .frame(width: 450, height: 346, alignment: .topLeading)
        }
    }

    private func materialStylesRow(theme: CoveTheme) -> some View {
        VStack(alignment: .leading, spacing: 8) {
            HStack {
                Text("MATERIALSTYLES V2 & LIQUID GLASS CHROME")
                    .font(.system(size: 10.5, weight: .semibold, design: .monospaced))
                    .foregroundStyle(theme.contentSecondary)
                Spacer()
                Text("Inactive Pane Dimming: 0.70 – 0.85 · Active Host-vs-Guest Focus Ring: 1.0pt")
                    .font(.system(size: 10.5, design: .monospaced))
                    .foregroundStyle(theme.contentTertiary)
            }

            HStack(spacing: 10) {
                ForEach(CoveMaterialStyle.allCases) { style in
                    MaterialStyleCard(style: style, theme: theme)
                }
            }
        }
        .frame(height: 166, alignment: .topLeading)
    }
}

private struct ThemeSpecimenCard: View {
    let theme: CoveTheme
    let isSelected: Bool

    var body: some View {
        VStack(alignment: .leading, spacing: 7) {
            // Mini sheltered window chrome preview
            HStack(spacing: 5) {
                CoveTrafficLights(active: true, theme: theme)
                Spacer(minLength: 4)
                Text(theme.isDark ? "DARK" : "LIGHT")
                    .font(.system(size: 8.5, weight: .bold, design: .monospaced))
                    .foregroundStyle(theme.accentOnContainer)
                    .padding(.horizontal, 5)
                    .padding(.vertical, 1.5)
                    .background(Capsule(style: .continuous).fill(theme.accentContainer))
            }

            // Simulated sidebar + active VM focus frame
            HStack(spacing: 5) {
                RoundedRectangle(cornerRadius: 4, style: .continuous)
                    .fill(theme.surfaceSubtle)
                    .overlay(
                        VStack(alignment: .leading, spacing: 3) {
                            RoundedRectangle(cornerRadius: 2).fill(theme.accent).frame(width: 24, height: 3)
                            RoundedRectangle(cornerRadius: 2).fill(theme.contentTertiary).frame(width: 18, height: 2.5)
                        }
                        .padding(4),
                        alignment: .topLeading
                    )
                    .frame(width: 44, height: 28)

                RoundedRectangle(cornerRadius: 5, style: .continuous)
                    .fill(theme.surface)
                    .overlay(
                        RoundedRectangle(cornerRadius: 5, style: .continuous)
                            .strokeBorder(theme.accentBorder, lineWidth: CoveStrokeWidth.standard)
                    )
                    .overlay(
                        HStack(spacing: 4) {
                            Circle().fill(theme.success).frame(width: 5, height: 5)
                            Circle().fill(theme.info).frame(width: 5, height: 5)
                            Circle().fill(theme.warning).frame(width: 5, height: 5)
                            Circle().fill(theme.danger).frame(width: 5, height: 5)
                        }
                    )
                    .frame(maxWidth: .infinity, minHeight: 28, maxHeight: 28)
            }

            VStack(alignment: .leading, spacing: 2) {
                HStack(spacing: 5) {
                    Text(theme.name)
                        .font(.system(size: 12, weight: .semibold))
                        .foregroundStyle(theme.content)
                        .lineLimit(1)
                    if isSelected {
                        Circle().fill(theme.accent).frame(width: 6, height: 6)
                    }
                }
                HStack(spacing: 6) {
                    Text(theme.hexCanvas)
                        .font(.system(size: 9.5, design: .monospaced))
                        .foregroundStyle(theme.contentSecondary)
                    Text("·")
                        .foregroundStyle(theme.contentTertiary)
                    Text(theme.hexAccent)
                        .font(.system(size: 9.5, design: .monospaced))
                        .foregroundStyle(theme.accent)
                }
            }
        }
        .padding(10)
        .frame(maxWidth: .infinity, minHeight: 120, maxHeight: 120, alignment: .topLeading)
        .background(
            RoundedRectangle(cornerRadius: CoveCornerRadius.card, style: .continuous)
                .fill(theme.canvas)
        )
        .overlay(
            RoundedRectangle(cornerRadius: CoveCornerRadius.card, style: .continuous)
                .strokeBorder(isSelected ? theme.accent : theme.stroke, lineWidth: isSelected ? 1.5 : CoveStrokeWidth.subtle)
        )
    }
}

private struct SwatchStripRow: View {
    let title: String
    let theme: CoveTheme
    let swatches: [(String, Color)]

    var body: some View {
        HStack(spacing: 8) {
            Text(title)
                .font(.system(size: 10.5, weight: .medium))
                .foregroundStyle(theme.contentSecondary)
                .frame(width: 72, alignment: .leading)

            HStack(spacing: 6) {
                ForEach(Array(swatches.enumerated()), id: \.offset) { _, item in
                    HStack(spacing: 6) {
                        RoundedRectangle(cornerRadius: 5, style: .continuous)
                            .fill(item.1)
                            .overlay(
                                RoundedRectangle(cornerRadius: 5, style: .continuous)
                                    .strokeBorder(theme.stroke, lineWidth: CoveStrokeWidth.hairline)
                            )
                            .frame(width: 22, height: 22)
                        Text(item.0)
                            .font(.system(size: 10, design: .monospaced))
                            .foregroundStyle(theme.content)
                            .lineLimit(1)
                        Spacer(minLength: 0)
                    }
                    .padding(.horizontal, 6)
                    .padding(.vertical, 4)
                    .frame(maxWidth: .infinity)
                    .background(RoundedRectangle(cornerRadius: 7, style: .continuous).fill(theme.control))
                    .overlay(RoundedRectangle(cornerRadius: 7, style: .continuous).strokeBorder(theme.strokeSubtle, lineWidth: CoveStrokeWidth.hairline))
                }
            }
        }
    }
}

private struct StatusFamilyCard: View {
    let label: String
    let role: String
    let base: Color
    let solid: Color
    let container: Color
    let border: Color
    let onContainer: Color
    let theme: CoveTheme

    var body: some View {
        HStack(spacing: 8) {
            VStack(alignment: .leading, spacing: 2) {
                Text(label)
                    .font(.system(size: 11, weight: .semibold))
                    .foregroundStyle(onContainer)
                    .lineLimit(1)
                Text(role)
                    .font(.system(size: 9.5))
                    .foregroundStyle(theme.contentSecondary)
                    .lineLimit(1)
            }
            Spacer(minLength: 4)
            HStack(spacing: 4) {
                Circle().fill(base).frame(width: 14, height: 14)
                Circle().fill(solid).frame(width: 14, height: 14)
                RoundedRectangle(cornerRadius: 4, style: .continuous)
                    .fill(container)
                    .overlay(RoundedRectangle(cornerRadius: 4, style: .continuous).strokeBorder(border, lineWidth: 1))
                    .frame(width: 18, height: 14)
            }
        }
        .padding(.horizontal, 10)
        .padding(.vertical, 8)
        .frame(maxWidth: .infinity, minHeight: 46, maxHeight: 46, alignment: .leading)
        .background(RoundedRectangle(cornerRadius: CoveCornerRadius.compact, style: .continuous).fill(container))
        .overlay(RoundedRectangle(cornerRadius: CoveCornerRadius.compact, style: .continuous).strokeBorder(border, lineWidth: CoveStrokeWidth.subtle))
    }
}

private struct RadiusChip: View {
    let label: String
    let name: String
    let radius: CGFloat
    let stroke: CGFloat
    let theme: CoveTheme

    var body: some View {
        VStack(spacing: 3) {
            Text(label)
                .font(.system(size: 10.5, weight: .semibold, design: .monospaced))
                .foregroundStyle(theme.content)
            Text(name)
                .font(.system(size: 9))
                .foregroundStyle(theme.contentTertiary)
        }
        .frame(maxWidth: .infinity, minHeight: 44, maxHeight: 44)
        .background(
            RoundedRectangle(cornerRadius: min(radius, 22), style: .continuous)
                .fill(theme.surfaceRaised)
        )
        .overlay(
            RoundedRectangle(cornerRadius: min(radius, 22), style: .continuous)
                .strokeBorder(theme.accentBorder, lineWidth: stroke)
        )
    }
}

private struct MaterialStyleCard: View {
    let style: CoveMaterialStyle
    let theme: CoveTheme

    var body: some View {
        VStack(alignment: .leading, spacing: 8) {
            HStack(spacing: 6) {
                Text(style.displayName)
                    .font(.system(size: 12.5, weight: .semibold))
                    .foregroundStyle(theme.content)
                Spacer(minLength: 4)
                Text(style.usesLiquidGlass ? "Liquid Glass" : style.paletteSource)
                    .font(.system(size: 9, weight: .semibold, design: .monospaced))
                    .foregroundStyle(style.usesLiquidGlass ? theme.accentOnContainer : theme.contentSecondary)
                    .padding(.horizontal, 6)
                    .padding(.vertical, 2)
                    .background(Capsule(style: .continuous).fill(style.usesLiquidGlass ? theme.accentContainer : theme.controlOnOverlay))
                    .overlay(Capsule(style: .continuous).strokeBorder(style.usesLiquidGlass ? theme.accentBorder : theme.strokeSubtle, lineWidth: CoveStrokeWidth.hairline))
            }

            // Mini active vs inactive split pane demonstration
            HStack(spacing: 5) {
                RoundedRectangle(cornerRadius: 6, style: .continuous)
                    .fill(theme.surfaceRaised)
                    .overlay(
                        RoundedRectangle(cornerRadius: 6, style: .continuous)
                            .strokeBorder(theme.accentBorder, lineWidth: CoveStrokeWidth.standard)
                    )
                    .overlay(
                        Text("Active 1.0")
                            .font(.system(size: 8.5, weight: .medium, design: .monospaced))
                            .foregroundStyle(theme.accent)
                    )
                RoundedRectangle(cornerRadius: 6, style: .continuous)
                    .fill(theme.surfaceSubtle)
                    .overlay(
                        RoundedRectangle(cornerRadius: 6, style: .continuous)
                            .strokeBorder(theme.strokeSubtle, lineWidth: CoveStrokeWidth.subtle)
                    )
                    .overlay(
                        Text(String(format: "Dim %.2f", style.inactivePaneOpacity))
                            .font(.system(size: 8.5, weight: .medium, design: .monospaced))
                            .foregroundStyle(theme.contentSecondary)
                    )
                    .opacity(style.inactivePaneOpacity)
            }
            .frame(height: 30)

            HStack(spacing: 6) {
                Text(style.windowMaterial)
                    .font(.system(size: 9.5, design: .monospaced))
                    .foregroundStyle(theme.contentSecondary)
                Spacer()
                Text(style.hasWindowInnerShadow ? "Inner Rim" : "Flat")
                    .font(.system(size: 9.5, design: .monospaced))
                    .foregroundStyle(theme.contentTertiary)
            }

            Text(style.summary)
                .font(.system(size: 10.5))
                .foregroundStyle(theme.contentSecondary)
                .lineLimit(2)
                .fixedSize(horizontal: false, vertical: true)
        }
        .padding(11)
        .frame(maxWidth: .infinity, minHeight: 138, maxHeight: 138, alignment: .topLeading)
        .background(
            RoundedRectangle(cornerRadius: CoveCornerRadius.card, style: .continuous)
                .fill(style.usesLiquidGlass ? theme.surfaceRaised : theme.surface)
        )
        .overlay(
            RoundedRectangle(cornerRadius: CoveCornerRadius.card, style: .continuous)
                .strokeBorder(style == .modern ? theme.accentBorder : theme.strokeSubtle, lineWidth: style == .modern ? CoveStrokeWidth.standard : CoveStrokeWidth.subtle)
        )
    }
}

#Preview("Cove Theme Palette & MaterialStyles v2") {
    CoveThemePaletteView()
}

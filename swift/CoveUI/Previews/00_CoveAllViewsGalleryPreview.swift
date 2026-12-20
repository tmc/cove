import SwiftUI

internal struct CoveAllViewsGalleryView: View {
    @State private var selectedIndex: Int = 1 // Default to 02 Workspace Chrome hero view

    private let theme: CoveTheme = .deepHarbor
    private let items: [GalleryItem] = GalleryItem.all

    private var activeItem: GalleryItem {
        items[min(max(selectedIndex, 0), items.count - 1)]
    }

    var body: some View {
        HStack(spacing: 0) {
            navigatorRail
                .frame(width: 256)
            stageColumn
                .frame(maxWidth: .infinity, maxHeight: .infinity)
        }
        .frame(width: 1180, height: 760, alignment: .topLeading)
        .background(theme.canvas)
    }

    // MARK: - Fixed-Height Left Navigator Rail (No ScrollView)

    private var navigatorRail: some View {
        VStack(alignment: .leading, spacing: 10) {
            // Brand header
            HStack(spacing: 9) {
                ZStack {
                    RoundedRectangle(cornerRadius: 8, style: .continuous)
                        .fill(theme.accentContainer)
                        .overlay(
                            RoundedRectangle(cornerRadius: 8, style: .continuous)
                                .strokeBorder(theme.accentBorder, lineWidth: CoveStrokeWidth.subtle)
                        )
                    Image(systemName: "shield.lefthalf.filled")
                        .font(.system(size: 13.5, weight: .semibold))
                        .foregroundStyle(theme.accent)
                }
                .frame(width: 30, height: 30)

                VStack(alignment: .leading, spacing: 1) {
                    Text("Cove UI Gallery")
                        .font(.system(size: 13.5, weight: .semibold))
                        .foregroundStyle(theme.content)
                    Text("8 Live Views · Display-P3")
                        .font(.system(size: 10, weight: .medium, design: .monospaced))
                        .foregroundStyle(theme.accentOnContainer)
                }
                Spacer(minLength: 0)
            }
            .padding(.bottom, 2)

            Rectangle()
                .fill(theme.strokeSubtle)
                .frame(height: CoveStrokeWidth.hairline)

            // 8 fixed-height rows (01–08)
            VStack(spacing: 6) {
                ForEach(Array(items.enumerated()), id: \.element.id) { idx, item in
                    let isSelected = idx == selectedIndex
                    HStack(spacing: 9) {
                        Text(item.code)
                            .font(.system(size: 10, weight: .bold, design: .monospaced))
                            .foregroundStyle(isSelected ? theme.accentOnSolid : theme.contentTertiary)
                            .frame(width: 24, height: 22)
                            .background(
                                RoundedRectangle(cornerRadius: CoveCornerRadius.micro, style: .continuous)
                                    .fill(isSelected ? theme.accentSolid : theme.controlOnOverlay)
                            )

                        VStack(alignment: .leading, spacing: 1.5) {
                            HStack(spacing: 5) {
                                Image(systemName: item.icon)
                                    .font(.system(size: 10, weight: .semibold))
                                    .foregroundStyle(isSelected ? theme.accent : theme.contentSecondary)
                                Text(item.title)
                                    .font(.system(size: 11.5, weight: isSelected ? .semibold : .medium))
                                    .foregroundStyle(isSelected ? theme.content : theme.contentSecondary)
                                    .lineLimit(1)
                            }
                            Text(item.subtitle)
                                .font(.system(size: 9.5))
                                .foregroundStyle(theme.contentTertiary)
                                .lineLimit(1)
                        }

                        Spacer(minLength: 2)
                    }
                    .padding(.horizontal, 9)
                    .padding(.vertical, 8)
                    .background(
                        RoundedRectangle(cornerRadius: CoveCornerRadius.compact, style: .continuous)
                            .fill(isSelected ? theme.selection : theme.surface)
                    )
                    .overlay(
                        RoundedRectangle(cornerRadius: CoveCornerRadius.compact, style: .continuous)
                            .strokeBorder(isSelected ? theme.accentBorder : theme.strokeSubtle, lineWidth: isSelected ? CoveStrokeWidth.standard : CoveStrokeWidth.subtle)
                    )
                    .contentShape(RoundedRectangle(cornerRadius: CoveCornerRadius.compact, style: .continuous))
                    .onTapGesture {
                        selectedIndex = idx
                    }
                }
            }

            Spacer(minLength: 4)

            Rectangle()
                .fill(theme.strokeSubtle)
                .frame(height: CoveStrokeWidth.hairline)

            // Prev / Next Controls
            HStack(spacing: 8) {
                GalleryNavButton(label: "Prev", icon: "chevron.left", leading: true, theme: theme) {
                    selectedIndex = (selectedIndex - 1 + items.count) % items.count
                }

                Spacer()

                Text("\(selectedIndex + 1) / \(items.count)")
                    .font(.system(size: 11, weight: .semibold, design: .monospaced))
                    .foregroundStyle(theme.contentSecondary)

                Spacer()

                GalleryNavButton(label: "Next", icon: "chevron.right", leading: false, theme: theme) {
                    selectedIndex = (selectedIndex + 1) % items.count
                }
            }
        }
        .padding(14)
        .frame(maxHeight: .infinity, alignment: .topLeading)
        .background(theme.surfaceSubtle)
        .overlay(alignment: .trailing) {
            Rectangle()
                .fill(theme.strokeSubtle)
                .frame(width: CoveStrokeWidth.hairline)
        }
    }

    // MARK: - Live Scaled Stage

    private var stageColumn: some View {
        VStack(alignment: .leading, spacing: 12) {
            // Stage top bar
            HStack(spacing: 10) {
                CoveTrafficLights(active: true, theme: theme)

                Text(activeItem.code)
                    .font(.system(size: 10.5, weight: .bold, design: .monospaced))
                    .foregroundStyle(theme.accentOnContainer)
                    .padding(.horizontal, 7)
                    .padding(.vertical, 2.5)
                    .background(Capsule(style: .continuous).fill(theme.accentContainer))
                    .overlay(Capsule(style: .continuous).strokeBorder(theme.accentBorder, lineWidth: CoveStrokeWidth.subtle))

                Text(activeItem.title)
                    .font(.system(size: 14, weight: .semibold))
                    .foregroundStyle(theme.content)

                Text("— \(activeItem.subtitle)")
                    .font(.system(size: 11.5))
                    .foregroundStyle(theme.contentSecondary)
                    .lineLimit(1)

                Spacer(minLength: 8)

                CoveSafetyBadge("Deep Harbor · P3", style: .sandboxed, theme: theme)
                Text("1180×760 @2x")
                    .font(.system(size: 10, weight: .medium, design: .monospaced))
                    .foregroundStyle(theme.contentTertiary)
            }
            .padding(.horizontal, 16)
            .frame(height: 46)
            .background(theme.surfaceSubtle)
            .overlay(alignment: .bottom) {
                Rectangle()
                    .fill(theme.strokeSubtle)
                    .frame(height: CoveStrokeWidth.hairline)
            }

            // Scaled live view frame
            ZStack {
                RoundedRectangle(cornerRadius: CoveCornerRadius.window, style: .continuous)
                    .fill(theme.surface)
                    .overlay(
                        RoundedRectangle(cornerRadius: CoveCornerRadius.window, style: .continuous)
                            .strokeBorder(theme.stroke, lineWidth: CoveStrokeWidth.standard)
                    )
                    .shadow(color: Color.black.opacity(0.42), radius: 22, x: 0, y: 12)

                activeLiveView
                    .frame(width: 1180, height: 760)
                    .scaleEffect(0.742, anchor: .center)
                    .frame(width: 876, height: 564)
                    .clipShape(RoundedRectangle(cornerRadius: CoveCornerRadius.window - 1, style: .continuous))
            }
            .frame(width: 882, height: 570)
            .frame(maxWidth: .infinity, maxHeight: .infinity, alignment: .center)

            // Bottom provenance strip
            HStack(spacing: 12) {
                HStack(spacing: 6) {
                    Image(systemName: "swift")
                        .font(.system(size: 11, weight: .semibold))
                        .foregroundStyle(theme.accent)
                    Text(activeItem.fileName)
                        .font(.system(size: 10.5, weight: .medium, design: .monospaced))
                        .foregroundStyle(theme.content)
                }

                Text("struct \(activeItem.structName)")
                    .font(.system(size: 10.5, design: .monospaced))
                    .foregroundStyle(theme.contentSecondary)

                Spacer()

                HStack(spacing: 6) {
                    Text("Navigate")
                        .font(.system(size: 10))
                        .foregroundStyle(theme.contentTertiary)
                    CoveKeycap("←", theme: theme)
                    CoveKeycap("→", theme: theme)
                }
            }
            .padding(.horizontal, 16)
            .padding(.bottom, 14)
        }
    }

    @ViewBuilder
    private var activeLiveView: some View {
        switch activeItem.id {
        case "01":
            CoveThemePaletteView()
        case "02":
            CoveWorkspaceChromeView()
        case "03":
            CoveCommandPaletteView()
        case "04":
            CoveSettingsShellView()
        case "05":
            CoveMenuBarControllerView()
        case "06":
            CoveOnboardingWizardView()
        case "07":
            CoveDiagnosticsInspectorView()
        default:
            CoveLaunchRevealPreviewView()
        }
    }
}

// MARK: - Private Models & Subviews

private struct GalleryItem: Identifiable {
    let id: String
    let code: String
    let title: String
    let subtitle: String
    let icon: String
    let fileName: String
    let structName: String

    static let all: [GalleryItem] = [
        GalleryItem(
            id: "01",
            code: "01",
            title: "Theme Palette",
            subtitle: "5 Display-P3 themes & MaterialStyles v2",
            icon: "paintpalette.fill",
            fileName: "01_CoveThemePalettePreview.swift",
            structName: "CoveThemePaletteView"
        ),
        GalleryItem(
            id: "02",
            code: "02",
            title: "Workspace Chrome",
            subtitle: "VM fleet sidebar, pill tabs & safety bar",
            icon: "rectangle.3.group.fill",
            fileName: "02_CoveWorkspaceChromePreview.swift",
            structName: "CoveWorkspaceChromeView"
        ),
        GalleryItem(
            id: "03",
            code: "03",
            title: "Command Palette",
            subtitle: "⌘K VM, snapshot & isolation launcher",
            icon: "command",
            fileName: "03_CoveCommandPalettePreview.swift",
            structName: "CoveCommandPaletteView"
        ),
        GalleryItem(
            id: "04",
            code: "04",
            title: "Settings Shell",
            subtitle: "Theme, glass material & sandbox defaults",
            icon: "slider.horizontal.3",
            fileName: "04_CoveSettingsShellPreview.swift",
            structName: "CoveSettingsShellView"
        ),
        GalleryItem(
            id: "05",
            code: "05",
            title: "Menu Bar Controller",
            subtitle: "NSStatusItem 16.5pt glass fleet popover",
            icon: "menubar.rectangle",
            fileName: "05_CoveMenuBarControllerPreview.swift",
            structName: "CoveMenuBarControllerView"
        ),
        GalleryItem(
            id: "06",
            code: "06",
            title: "Onboarding Wizard",
            subtitle: "4-step Create a Safe Cove & doctor host",
            icon: "wand.and.stars",
            fileName: "06_CoveOnboardingWizardPreview.swift",
            structName: "CoveOnboardingWizardView"
        ),
        GalleryItem(
            id: "07",
            code: "07",
            title: "Diagnostics Inspector",
            subtitle: "Canvas sparklines, posture & log stream",
            icon: "waveform.path.ecg",
            fileName: "07_CoveDiagnosticsInspectorPreview.swift",
            structName: "CoveDiagnosticsInspectorView"
        ),
        GalleryItem(
            id: "08",
            code: "08",
            title: "Launch Reveal",
            subtitle: "4-phase sheltered-harbor portal zoom",
            icon: "sparkles",
            fileName: "08_CoveLaunchRevealPreview.swift",
            structName: "CoveLaunchRevealPreviewView"
        ),
    ]
}

private struct GalleryNavButton: View {
    let label: String
    let icon: String
    let leading: Bool
    let theme: CoveTheme
    let action: () -> Void

    var body: some View {
        HStack(spacing: 4) {
            if leading {
                Image(systemName: icon)
                    .font(.system(size: 10, weight: .semibold))
            }
            Text(label)
                .font(.system(size: 11, weight: .medium))
            if !leading {
                Image(systemName: icon)
                    .font(.system(size: 10, weight: .semibold))
            }
        }
        .foregroundStyle(theme.content)
        .padding(.horizontal, 10)
        .padding(.vertical, 6)
        .background(
            RoundedRectangle(cornerRadius: CoveCornerRadius.compact, style: .continuous)
                .fill(theme.controlOnOverlay)
        )
        .overlay(
            RoundedRectangle(cornerRadius: CoveCornerRadius.compact, style: .continuous)
                .strokeBorder(theme.strokeSubtle, lineWidth: CoveStrokeWidth.subtle)
        )
        .contentShape(RoundedRectangle(cornerRadius: CoveCornerRadius.compact, style: .continuous))
        .onTapGesture {
            action()
        }
    }
}

#Preview("00 Cove All Views Gallery") {
    CoveAllViewsGalleryView()
}

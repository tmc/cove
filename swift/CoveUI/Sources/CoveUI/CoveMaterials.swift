import AppKit
import SwiftUI

public enum CoveMaterialRuntime {
    public static var glassEffectViewClass: NSView.Type? {
        NSClassFromString("NSGlassEffectView") as? NSView.Type
    }

    public static var isLiquidGlassAvailable: Bool {
        glassEffectViewClass != nil
    }
}

public struct CoveGlassHostView: NSViewRepresentable {
    public var materialStyle: CoveMaterialStyle
    public var tintColor: NSColor?
    public var cornerRadius: CGFloat
    public var blendingMode: NSVisualEffectView.BlendingMode

    public init(
        materialStyle: CoveMaterialStyle = .modern,
        tintColor: NSColor? = nil,
        cornerRadius: CGFloat = CoveCornerRadius.window,
        blendingMode: NSVisualEffectView.BlendingMode = .behindWindow
    ) {
        self.materialStyle = materialStyle
        self.tintColor = tintColor
        self.cornerRadius = cornerRadius
        self.blendingMode = blendingMode
    }

    public func makeNSView(context: Context) -> NSView {
        if shouldUseLiquidGlass, let glassClass = CoveMaterialRuntime.glassEffectViewClass {
            let glassView = glassClass.init(frame: .zero)
            glassView.wantsLayer = true
            configureGlassView(glassView)
            return glassView
        }

        let effectView = NSVisualEffectView(frame: .zero)
        effectView.wantsLayer = true
        configureVisualEffectView(effectView)
        return effectView
    }

    public func updateNSView(_ nsView: NSView, context: Context) {
        if let effectView = nsView as? NSVisualEffectView {
            configureVisualEffectView(effectView)
        } else {
            configureGlassView(nsView)
        }
    }

    private var shouldUseLiquidGlass: Bool {
        guard materialStyle.usesLiquidGlass else { return false }
        guard !NSWorkspace.shared.accessibilityDisplayShouldReduceTransparency else { return false }
        return CoveMaterialRuntime.isLiquidGlassAvailable
    }

    private func configureGlassView(_ view: NSView) {
        if view.responds(to: NSSelectorFromString("setCornerRadius:")) {
            view.setValue(cornerRadius, forKey: "cornerRadius")
        }
        if view.responds(to: NSSelectorFromString("setTintColor:")) {
            view.setValue(materialStyle == .blendTheme ? tintColor : nil, forKey: "tintColor")
        }
        view.layer?.cornerRadius = cornerRadius
        view.layer?.masksToBounds = true
    }

    private func configureVisualEffectView(_ view: NSVisualEffectView) {
        switch materialStyle {
        case .modern, .blendTheme:
            view.material = .hudWindow
        case .sequoia:
            view.material = .windowBackground
        case .system:
            view.material = .underWindowBackground
        case .useTheme:
            view.material = .contentBackground
        }
        view.blendingMode = blendingMode
        view.state = .followsWindowActiveState
        view.layer?.cornerRadius = cornerRadius
        view.layer?.masksToBounds = true
    }
}

public struct CoveMaterialBackground: ViewModifier {
    public let style: CoveMaterialStyle
    public let theme: CoveTheme
    public let cornerRadius: CGFloat
    public let isActive: Bool

    public init(
        style: CoveMaterialStyle,
        theme: CoveTheme,
        cornerRadius: CGFloat = CoveCornerRadius.window,
        isActive: Bool = true
    ) {
        self.style = style
        self.theme = theme
        self.cornerRadius = cornerRadius
        self.isActive = isActive
    }

    public func body(content: Content) -> some View {
        let shape = RoundedRectangle(cornerRadius: cornerRadius, style: .continuous)
        content
            .background {
                backgroundLayer
                    .clipShape(shape)
            }
            .overlay {
                if style.hasWindowInnerShadow {
                    shape
                        .strokeBorder(
                            LinearGradient(
                                colors: [
                                    theme.content.opacity(theme.isDark ? 0.14 : 0.22),
                                    theme.strokeSubtle,
                                ],
                                startPoint: .top,
                                endPoint: .bottom
                            ),
                            lineWidth: CoveStrokeWidth.subtle
                        )
                        .allowsHitTesting(false)
                } else {
                    shape
                        .strokeBorder(theme.strokeSubtle, lineWidth: CoveStrokeWidth.subtle)
                        .allowsHitTesting(false)
                }
            }
            .opacity(isActive ? 1.0 : style.inactivePaneOpacity)
    }

    @ViewBuilder
    private var backgroundLayer: some View {
        switch style {
        case .modern:
            ZStack {
                CoveGlassHostView(
                    materialStyle: .modern,
                    tintColor: nil,
                    cornerRadius: cornerRadius
                )
                theme.canvas.opacity(theme.isDark ? 0.42 : 0.36)
            }
        case .blendTheme:
            ZStack {
                CoveGlassHostView(
                    materialStyle: .blendTheme,
                    tintColor: NSColor(theme.canvas),
                    cornerRadius: cornerRadius
                )
                theme.canvas.opacity(theme.isDark ? 0.64 : 0.58)
            }
        case .useTheme:
            theme.canvas
        case .system:
            ZStack {
                CoveGlassHostView(
                    materialStyle: .system,
                    tintColor: nil,
                    cornerRadius: cornerRadius
                )
                Color(nsColor: .windowBackgroundColor).opacity(0.65)
            }
        case .sequoia:
            ZStack {
                CoveGlassHostView(
                    materialStyle: .sequoia,
                    tintColor: nil,
                    cornerRadius: cornerRadius
                )
                theme.canvas.opacity(theme.isDark ? 0.50 : 0.44)
            }
        }
    }
}

public extension View {
    func coveMaterialBackground(
        style: CoveMaterialStyle,
        theme: CoveTheme,
        cornerRadius: CGFloat = CoveCornerRadius.window,
        isActive: Bool = true
    ) -> some View {
        modifier(
            CoveMaterialBackground(
                style: style,
                theme: theme,
                cornerRadius: cornerRadius,
                isActive: isActive
            )
        )
    }
}

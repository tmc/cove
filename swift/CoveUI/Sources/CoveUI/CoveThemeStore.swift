import Foundation
import SwiftUI

public enum CoveDensity: String, CaseIterable, Identifiable, Hashable, Sendable {
    case comfortable
    case compact

    public var id: String { rawValue }

    public var displayName: String {
        switch self {
        case .comfortable: return "Comfortable"
        case .compact: return "Compact"
        }
    }

    public var rowVerticalPadding: CGFloat {
        switch self {
        case .comfortable: return 8
        case .compact: return 5
        }
    }

    public var panelPadding: CGFloat {
        switch self {
        case .comfortable: return 14
        case .compact: return 10
        }
    }

    public var toolbarSpacing: CGFloat {
        switch self {
        case .comfortable: return 10
        case .compact: return 6
        }
    }
}

@MainActor
public final class CoveThemeStore: ObservableObject {
    public enum Keys {
        public static let themeID = "cove.appearance.themeID"
        public static let materialStyle = "cove.appearance.materialStyle"
        public static let density = "cove.appearance.density"
        public static let followSystemAppearance = "cove.appearance.followSystemAppearance"
    }

    public static let defaultThemeID = CoveTheme.defaultTheme.id
    public static let defaultMaterialStyle: CoveMaterialStyle = .modern
    public static let defaultDensity: CoveDensity = .comfortable

    private let defaults: UserDefaults

    @Published public var themeID: String {
        didSet {
            let normalized = CoveTheme.theme(id: themeID).id
            if normalized != themeID {
                themeID = normalized
                return
            }
            defaults.set(normalized, forKey: Keys.themeID)
        }
    }

    @Published public var materialStyle: CoveMaterialStyle {
        didSet {
            defaults.set(materialStyle.rawValue, forKey: Keys.materialStyle)
        }
    }

    @Published public var density: CoveDensity {
        didSet {
            defaults.set(density.rawValue, forKey: Keys.density)
        }
    }

    @Published public var followSystemAppearance: Bool {
        didSet {
            defaults.set(followSystemAppearance, forKey: Keys.followSystemAppearance)
        }
    }

    public init(defaults: UserDefaults = .standard) {
        self.defaults = defaults

        if let storedThemeID = defaults.string(forKey: Keys.themeID) {
            self.themeID = CoveTheme.theme(id: storedThemeID).id
        } else {
            self.themeID = Self.defaultThemeID
        }

        if let rawMaterial = defaults.string(forKey: Keys.materialStyle),
           let parsedMaterial = CoveMaterialStyle(rawValue: rawMaterial) {
            self.materialStyle = parsedMaterial
        } else {
            self.materialStyle = Self.defaultMaterialStyle
        }

        if let rawDensity = defaults.string(forKey: Keys.density),
           let parsedDensity = CoveDensity(rawValue: rawDensity) {
            self.density = parsedDensity
        } else {
            self.density = Self.defaultDensity
        }

        self.followSystemAppearance = defaults.bool(forKey: Keys.followSystemAppearance)
    }

    public var theme: CoveTheme {
        CoveTheme.theme(id: themeID)
    }

    public func selectTheme(_ theme: CoveTheme) {
        followSystemAppearance = false
        themeID = theme.id
    }

    /// Pairs Deep Harbor (dark) and Porcelain Light (light) when following system appearance.
    public static func systemTheme(for colorScheme: ColorScheme) -> CoveTheme {
        switch colorScheme {
        case .dark:
            return .deepHarbor
        case .light:
            return .porcelainLight
        @unknown default:
            return .deepHarbor
        }
    }

    public func resolvedTheme(for colorScheme: ColorScheme) -> CoveTheme {
        if followSystemAppearance {
            return Self.systemTheme(for: colorScheme)
        }
        return theme
    }

    public func syncWithSystemAppearance(_ colorScheme: ColorScheme) {
        guard followSystemAppearance else { return }
        let target = Self.systemTheme(for: colorScheme)
        if themeID != target.id {
            themeID = target.id
        }
    }

    public func resetToDefaults() {
        followSystemAppearance = false
        themeID = Self.defaultThemeID
        materialStyle = Self.defaultMaterialStyle
        density = Self.defaultDensity
    }
}

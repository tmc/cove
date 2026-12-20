import SwiftUI

public enum CoveLaunchRevealPhase: String, CaseIterable, Sendable {
    case entranceSpring = "Phase 1 · Spring Entry"
    case settle = "Phase 1 · Settle"
    case beaconPulse = "Phase 2 · Beacon Pulse"
    case windUp = "Phase 3 · Wind-Up"
    case portalCutout = "Phase 4 · Portal Cutout"
    case complete = "Complete"
    case reduceMotionHold = "Reduce Motion · Hold"
    case reduceMotionFade = "Reduce Motion · Fade"
}

public struct CoveLaunchRevealPose: Sendable, Equatable {
    public let time: Double
    public let phase: CoveLaunchRevealPhase
    public let scale: Double
    public let scaleX: Double
    public let scaleY: Double
    public let rotationDegrees: Double
    public let opacity: Double
    public let beaconAperture: Double
    public let cutoutProgress: Double
    public let backdropOpacity: Double

    public static func evaluate(at rawTime: Double, reduceMotion: Bool = false) -> CoveLaunchRevealPose {
        if reduceMotion {
            let t = min(max(rawTime, 0), CoveLaunchRevealMath.reduceMotionTotal)
            if t <= CoveLaunchRevealMath.reduceMotionHold {
                return CoveLaunchRevealPose(
                    time: t,
                    phase: .reduceMotionHold,
                    scale: 1.0,
                    scaleX: 1.0,
                    scaleY: 1.0,
                    rotationDegrees: 0.0,
                    opacity: 1.0,
                    beaconAperture: 1.0,
                    cutoutProgress: 0.0,
                    backdropOpacity: 1.0
                )
            }
            let uFade = min(max((t - CoveLaunchRevealMath.reduceMotionHold) / CoveLaunchRevealMath.reduceMotionFade, 0), 1)
            let alpha = 1.0 - uFade
            return CoveLaunchRevealPose(
                time: t,
                phase: uFade >= 1.0 ? .complete : .reduceMotionFade,
                scale: 1.0,
                scaleX: 1.0,
                scaleY: 1.0,
                rotationDegrees: 0.0,
                opacity: alpha,
                beaconAperture: 1.0,
                cutoutProgress: 0.0,
                backdropOpacity: alpha
            )
        }

        let t = min(max(rawTime, 0), CoveLaunchRevealMath.totalDuration)

        // Phase 1 (0.00–0.42s): damped-cosine spring
        if t < 0.42 {
            let u = t / 0.42
            let spring = -(exp(-5.0 * u) * cos(3.0 * .pi * u)) * (1.0 - u)
            let scale = 1.0 + 0.7 * spring
            let rotation = spring * 14.0
            let opacity = min(u * 4.0, 1.0)
            return CoveLaunchRevealPose(
                time: t,
                phase: u < 0.72 ? .entranceSpring : .settle,
                scale: scale,
                scaleX: scale,
                scaleY: scale,
                rotationDegrees: rotation,
                opacity: opacity,
                beaconAperture: 1.0,
                cutoutProgress: 0.0,
                backdropOpacity: 1.0
            )
        }

        // Brief settle (0.42–0.44s)
        if t < 0.44 {
            return CoveLaunchRevealPose(
                time: t,
                phase: .settle,
                scale: 1.0,
                scaleX: 1.0,
                scaleY: 1.0,
                rotationDegrees: 0.0,
                opacity: 1.0,
                beaconAperture: 1.0,
                cutoutProgress: 0.0,
                backdropOpacity: 1.0
            )
        }

        // Phase 2 (0.44–0.58s): beacon aperture pulse
        if t < 0.58 {
            let u = (t - 0.44) / 0.14
            let aperture = 1.0 + sin(u * -.pi) * 0.92
            return CoveLaunchRevealPose(
                time: t,
                phase: .beaconPulse,
                scale: 1.0,
                scaleX: 1.0,
                scaleY: 1.0,
                rotationDegrees: 0.0,
                opacity: 1.0,
                beaconAperture: aperture,
                cutoutProgress: 0.0,
                backdropOpacity: 1.0
            )
        }

        // Phase 3 (0.58–0.80s): wind-up smoothstep anticipation
        if t < 0.80 {
            let raw = (t - 0.58) / 0.22
            let uWind = raw * raw * (3.0 - 2.0 * raw)
            let windScale = 1.0 - 0.16 * uWind
            let tilt = -5.0 * uWind
            let squashX = windScale * (1.0 + 0.05 * uWind)
            let squashY = windScale * (1.0 - 0.05 * uWind)
            return CoveLaunchRevealPose(
                time: t,
                phase: .windUp,
                scale: windScale,
                scaleX: squashX,
                scaleY: squashY,
                rotationDegrees: tilt,
                opacity: 1.0,
                beaconAperture: 1.0,
                cutoutProgress: 0.0,
                backdropOpacity: 1.0
            )
        }

        // Phase 4 (0.80–1.22s): .destinationOut log-space portal cutout zoom
        let windScale = 0.84
        let exitScale = 18.0
        if t < 1.22 {
            let uExit = (t - 0.80) / 0.42
            let eased = pow(uExit, 2.2)
            let scale = exp(log(windScale) + (log(exitScale) - log(windScale)) * eased)
            let tilt = -5.0 * (1.0 - uExit)
            let backdropAlpha = t > 1.14 ? max(0.0, 1.0 - (t - 1.14) / 0.18) : 1.0
            return CoveLaunchRevealPose(
                time: t,
                phase: .portalCutout,
                scale: scale,
                scaleX: scale,
                scaleY: scale,
                rotationDegrees: tilt,
                opacity: 1.0,
                beaconAperture: 1.0,
                cutoutProgress: uExit,
                backdropOpacity: backdropAlpha
            )
        }

        // Tail fade (1.22–1.32s)
        let tailFade = max(0.0, 1.0 - (t - 1.22) / 0.10)
        return CoveLaunchRevealPose(
            time: t,
            phase: tailFade <= 0.01 ? .complete : .portalCutout,
            scale: exitScale,
            scaleX: exitScale,
            scaleY: exitScale,
            rotationDegrees: 0.0,
            opacity: tailFade,
            beaconAperture: 1.0,
            cutoutProgress: 1.0,
            backdropOpacity: tailFade * 0.45
        )
    }
}

public enum CoveLaunchRevealMath {
    public static let totalDuration: Double = 1.32
    public static let reduceMotionHold: Double = 0.50
    public static let reduceMotionFade: Double = 0.30
    public static let reduceMotionTotal: Double = 0.80

    /// Protective crescent cove arc centered at origin with nominal radius `r`.
    public static func coveCrescentPath(radius r: CGFloat) -> Path {
        var path = Path()
        let outerR = r
        let innerR = r * 0.62
        let startAngle = Angle.degrees(42)
        let endAngle = Angle.degrees(318)

        path.addArc(
            center: .zero,
            radius: outerR,
            startAngle: startAngle,
            endAngle: endAngle,
            clockwise: false
        )

        let endRad = CGFloat(endAngle.radians)
        let innerEnd = CGPoint(x: cos(endRad) * innerR, y: sin(endRad) * innerR)
        let outerEnd = CGPoint(x: cos(endRad) * outerR, y: sin(endRad) * outerR)
        let midEnd = CGPoint(x: (outerEnd.x + innerEnd.x) * 0.5, y: (outerEnd.y + innerEnd.y) * 0.5)
        let capRadius = (outerR - innerR) * 0.5

        path.addArc(
            center: midEnd,
            radius: capRadius,
            startAngle: endAngle,
            endAngle: endAngle + .degrees(180),
            clockwise: false
        )

        path.addArc(
            center: .zero,
            radius: innerR,
            startAngle: endAngle,
            endAngle: startAngle,
            clockwise: true
        )

        let startRad = CGFloat(startAngle.radians)
        let innerStart = CGPoint(x: cos(startRad) * innerR, y: sin(startRad) * innerR)
        let outerStart = CGPoint(x: cos(startRad) * outerR, y: sin(startRad) * outerR)
        let midStart = CGPoint(x: (outerStart.x + innerStart.x) * 0.5, y: (outerStart.y + innerStart.y) * 0.5)

        path.addArc(
            center: midStart,
            radius: capRadius,
            startAngle: startAngle + .degrees(180),
            endAngle: startAngle,
            clockwise: false
        )

        path.closeSubpath()
        return path
    }

    /// Subtle outer breakwater halo arc reinforcing the sheltered-harbor silhouette.
    public static func harborShieldArc(radius r: CGFloat) -> Path {
        var path = Path()
        path.addArc(
            center: .zero,
            radius: r * 1.18,
            startAngle: .degrees(115),
            endAngle: .degrees(245),
            clockwise: false
        )
        return path
    }

    /// Portal silhouette punched via `.destinationOut` during Phase 4.
    public static func portalCutoutPath(radius r: CGFloat) -> Path {
        var path = Path()
        path.addEllipse(in: CGRect(x: -r * 0.86, y: -r * 0.86, width: r * 1.72, height: r * 1.72))
        return path
    }
}

public struct CoveHarborEmblem: View {
    private let size: CGFloat
    private let beaconAperture: Double
    private let isDarkSurface: Bool

    public init(size: CGFloat = 72, beaconAperture: Double = 1.0, isDarkSurface: Bool = true) {
        self.size = size
        self.beaconAperture = beaconAperture
        self.isDarkSurface = isDarkSurface
    }

    public var body: some View {
        Canvas(opaque: false, colorMode: .nonLinear) { context, canvasSize in
            let center = CGPoint(x: canvasSize.width * 0.5, y: canvasSize.height * 0.5)
            let radius = min(canvasSize.width, canvasSize.height) * 0.38
            Self.drawEmblem(in: &context, center: center, radius: radius, beaconAperture: beaconAperture, isDarkSurface: isDarkSurface)
        }
        .frame(width: size, height: size)
    }

    public static func drawEmblem(
        in context: inout GraphicsContext,
        center: CGPoint,
        radius: CGFloat,
        beaconAperture: Double,
        isDarkSurface: Bool
    ) {
        let seaGlass = Color(.displayP3, red: 0.318, green: 0.888, blue: 0.765, opacity: 1.0)
        let harborTeal = Color(.displayP3, red: 0.145, green: 0.542, blue: 0.512, opacity: 1.0)
        let deepHarbor = Color(.displayP3, red: 0.068, green: 0.215, blue: 0.310, opacity: 1.0)
        let beaconGlow = Color(.displayP3, red: 0.620, green: 0.965, blue: 0.885, opacity: 1.0)

        var ctx = context
        ctx.translateBy(x: center.x, y: center.y)

        // Soft ambient beacon halo
        let pulseBoost = max(0.0, 1.0 - beaconAperture)
        let haloR = radius * (1.32 + CGFloat(pulseBoost) * 0.26)
        let haloGradient = Gradient(colors: [
            seaGlass.opacity(isDarkSurface ? (0.28 + pulseBoost * 0.24) : (0.18 + pulseBoost * 0.16)),
            seaGlass.opacity(0.0)
        ])
        ctx.fill(
            Path(ellipseIn: CGRect(x: -haloR, y: -haloR, width: haloR * 2, height: haloR * 2)),
            with: .radialGradient(haloGradient, center: .zero, startRadius: radius * 0.1, endRadius: haloR)
        )

        // Outer breakwater arc
        let shieldPath = CoveLaunchRevealMath.harborShieldArc(radius: radius)
        ctx.stroke(
            shieldPath,
            with: .color(seaGlass.opacity(isDarkSurface ? 0.34 : 0.42)),
            style: StrokeStyle(lineWidth: max(1.2, radius * 0.065), lineCap: .round)
        )

        // Protective crescent cove arc
        let crescent = CoveLaunchRevealMath.coveCrescentPath(radius: radius)
        let crescentGrad = Gradient(colors: [seaGlass, harborTeal, deepHarbor])
        ctx.fill(
            crescent,
            with: .linearGradient(
                crescentGrad,
                startPoint: CGPoint(x: -radius, y: -radius),
                endPoint: CGPoint(x: radius, y: radius)
            )
        )
        ctx.stroke(
            crescent,
            with: .color(beaconGlow.opacity(isDarkSurface ? 0.52 : 0.32)),
            style: StrokeStyle(lineWidth: max(0.8, radius * 0.032))
        )

        // Inner sheltered beacon core (aperture modulated in Phase 2)
        let coreR = radius * 0.30
        let coreCenter = CGPoint(x: radius * 0.10, y: 0)
        let apertureY = max(0.14, CGFloat(beaconAperture))
        let apertureX = 1.0 + (1.0 - apertureY) * 0.18

        var coreCtx = ctx
        coreCtx.translateBy(x: coreCenter.x, y: coreCenter.y)
        coreCtx.scaleBy(x: apertureX, y: apertureY)

        let corePath = Path(ellipseIn: CGRect(x: -coreR, y: -coreR, width: coreR * 2, height: coreR * 2))
        let coreGrad = Gradient(colors: [
            Color(.displayP3, red: 0.900, green: 0.995, blue: 0.970, opacity: 1.0),
            seaGlass,
            harborTeal
        ])
        coreCtx.fill(
            corePath,
            with: .radialGradient(coreGrad, center: CGPoint(x: -coreR * 0.25, y: -coreR * 0.25), startRadius: 0, endRadius: coreR * 1.1)
        )

        // Subtle harbor horizon rays inside the crescent opening
        let rayWidth = radius * (0.34 + CGFloat(pulseBoost) * 0.16)
        let rayHeight = max(1.2, radius * 0.055)
        let rayRect = CGRect(x: coreCenter.x + coreR * 1.15, y: -rayHeight * 0.5, width: rayWidth, height: rayHeight)
        ctx.fill(
            Path(roundedRect: rayRect, cornerRadius: rayHeight * 0.5),
            with: .linearGradient(
                Gradient(colors: [beaconGlow.opacity(0.85), seaGlass.opacity(0.0)]),
                startPoint: CGPoint(x: rayRect.minX, y: 0),
                endPoint: CGPoint(x: rayRect.maxX, y: 0)
            )
        )
    }
}

public struct CoveLaunchReveal: View {
    private let time: Double
    private let reduceMotion: Bool
    private let theme: CoveTheme
    private let emblemRadius: CGFloat

    public init(
        time: Double,
        reduceMotion: Bool = false,
        theme: CoveTheme = .deepHarbor,
        emblemRadius: CGFloat = 34
    ) {
        self.time = time
        self.reduceMotion = reduceMotion
        self.theme = theme
        self.emblemRadius = emblemRadius
    }

    public var body: some View {
        let pose = CoveLaunchRevealPose.evaluate(at: time, reduceMotion: reduceMotion)

        Canvas(opaque: false, colorMode: .nonLinear) { context, size in
            guard pose.backdropOpacity > 0.001 else { return }

            let center = CGPoint(x: size.width * 0.5, y: size.height * 0.5)
            let rect = CGRect(origin: .zero, size: size)

            context.drawLayer { layer in
                // Deep Harbor backdrop
                layer.fill(Path(rect), with: .color(theme.canvas.opacity(pose.backdropOpacity)))

                // Ambient radial harbor glow
                let ambientR = max(size.width, size.height) * 0.62
                layer.fill(
                    Path(rect),
                    with: .radialGradient(
                        Gradient(colors: [
                            theme.accent.opacity(0.11 * pose.backdropOpacity),
                            theme.canvas.opacity(0.0)
                        ]),
                        center: center,
                        startRadius: 12,
                        endRadius: ambientR
                    )
                )

                if pose.cutoutProgress > 0.001 {
                    // Phase 4: .destinationOut portal cutout punched through the Deep Harbor backdrop
                    var portalCtx = layer
                    portalCtx.translateBy(x: center.x, y: center.y)
                    portalCtx.rotate(by: .degrees(pose.rotationDegrees))
                    portalCtx.scaleBy(x: pose.scaleX, y: pose.scaleY)
                    portalCtx.blendMode = .destinationOut

                    let cutoutPath = CoveLaunchRevealMath.portalCutoutPath(radius: emblemRadius)
                    portalCtx.fill(cutoutPath, with: .color(.white))

                    // Luminous sea-glass portal rim glow
                    var rimCtx = layer
                    rimCtx.translateBy(x: center.x, y: center.y)
                    rimCtx.rotate(by: .degrees(pose.rotationDegrees))
                    rimCtx.scaleBy(x: pose.scaleX, y: pose.scaleY)
                    let rimFade = max(0.0, 1.0 - pose.cutoutProgress * 1.15)
                    if rimFade > 0.01 {
                        rimCtx.stroke(
                            cutoutPath,
                            with: .color(theme.accent.opacity(0.55 * rimFade)),
                            style: StrokeStyle(lineWidth: max(0.8, 2.4 / max(pose.scale, 1.0)))
                        )
                    }
                } else {
                    // Phases 1–3: animated Sheltered-Harbor Emblem
                    var emblemCtx = layer
                    emblemCtx.opacity = pose.opacity * pose.backdropOpacity
                    emblemCtx.translateBy(x: center.x, y: center.y)
                    emblemCtx.rotate(by: .degrees(pose.rotationDegrees))
                    emblemCtx.scaleBy(x: pose.scaleX, y: pose.scaleY)

                    CoveHarborEmblem.drawEmblem(
                        in: &emblemCtx,
                        center: .zero,
                        radius: emblemRadius,
                        beaconAperture: pose.beaconAperture,
                        isDarkSurface: theme.isDark
                    )
                }
            }
        }
        .allowsHitTesting(false)
    }
}

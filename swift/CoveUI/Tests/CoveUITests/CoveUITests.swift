import Foundation
import SwiftUI
import VZControl
import XCTest
@testable import CoveUI

final class CoveUITests: XCTestCase {

    // MARK: - Display-P3 Themes

    func testAllFiveDisplayP3ThemesPresentAndValid() {
        XCTAssertEqual(CoveTheme.all.count, 5)

        let expectedIDs = [
            "deep-harbor",
            "slate-dock",
            "amber-console",
            "seafoam-light",
            "porcelain-light",
        ]
        XCTAssertEqual(CoveTheme.all.map(\.id), expectedIDs)
        XCTAssertEqual(CoveTheme.defaultTheme.id, "deep-harbor")

        let darkIDs = CoveTheme.all.filter(\.isDark).map(\.id)
        let lightIDs = CoveTheme.all.filter { !$0.isDark }.map(\.id)
        XCTAssertEqual(darkIDs, ["deep-harbor", "slate-dock", "amber-console"])
        XCTAssertEqual(lightIDs, ["seafoam-light", "porcelain-light"])

        for theme in CoveTheme.all {
            XCTAssertFalse(theme.name.isEmpty)
            XCTAssertFalse(theme.subtitle.isEmpty)
            XCTAssertTrue(theme.hexCanvas.hasPrefix("#"))
            XCTAssertTrue(theme.hexAccent.hasPrefix("#"))
            XCTAssertEqual(theme.ansi.count, 16, "theme \(theme.id) must have 16 ANSI colors")
            XCTAssertEqual(CoveTheme.theme(id: theme.id).id, theme.id)
        }

        XCTAssertEqual(CoveTheme.theme(id: "nonexistent-theme").id, "deep-harbor")
    }

    // MARK: - CoveThemeStore Persistence & Defaults

    @MainActor
    func testThemeStoreDefaultsAndPersistence() {
        let suiteName = "com.tmc.cove.tests.\(UUID().uuidString)"
        guard let defaults = UserDefaults(suiteName: suiteName) else {
            XCTFail("failed to create isolated UserDefaults suite")
            return
        }
        defer { defaults.removePersistentDomain(forName: suiteName) }

        let store = CoveThemeStore(defaults: defaults)
        XCTAssertEqual(store.themeID, "deep-harbor")
        XCTAssertEqual(store.theme.id, "deep-harbor")
        XCTAssertEqual(store.materialStyle, .modern)
        XCTAssertEqual(store.density, .comfortable)
        XCTAssertFalse(store.followSystemAppearance)

        store.themeID = "amber-console"
        store.materialStyle = .blendTheme
        store.density = .compact
        store.followSystemAppearance = true

        XCTAssertEqual(defaults.string(forKey: CoveThemeStore.Keys.themeID), "amber-console")
        XCTAssertEqual(defaults.string(forKey: CoveThemeStore.Keys.materialStyle), "blendTheme")
        XCTAssertEqual(defaults.string(forKey: CoveThemeStore.Keys.density), "compact")
        XCTAssertTrue(defaults.bool(forKey: CoveThemeStore.Keys.followSystemAppearance))

        let reloaded = CoveThemeStore(defaults: defaults)
        XCTAssertEqual(reloaded.themeID, "amber-console")
        XCTAssertEqual(reloaded.materialStyle, .blendTheme)
        XCTAssertEqual(reloaded.density, .compact)
        XCTAssertTrue(reloaded.followSystemAppearance)

        reloaded.resetToDefaults()
        XCTAssertEqual(reloaded.themeID, "deep-harbor")
        XCTAssertEqual(reloaded.materialStyle, .modern)
        XCTAssertEqual(reloaded.density, .comfortable)
        XCTAssertFalse(reloaded.followSystemAppearance)
    }

    @MainActor
    func testThemeStoreInvalidPersistedValuesFallbackCleanly() {
        let suiteName = "com.tmc.cove.tests.\(UUID().uuidString)"
        guard let defaults = UserDefaults(suiteName: suiteName) else {
            XCTFail("failed to create isolated UserDefaults suite")
            return
        }
        defer { defaults.removePersistentDomain(forName: suiteName) }

        defaults.set("unknown-theme", forKey: CoveThemeStore.Keys.themeID)
        defaults.set("unknown-material", forKey: CoveThemeStore.Keys.materialStyle)
        defaults.set("unknown-density", forKey: CoveThemeStore.Keys.density)

        let store = CoveThemeStore(defaults: defaults)
        XCTAssertEqual(store.themeID, "deep-harbor")
        XCTAssertEqual(store.materialStyle, .modern)
        XCTAssertEqual(store.density, .comfortable)

        store.themeID = "bogus-id"
        XCTAssertEqual(store.themeID, "deep-harbor")
    }

    @MainActor
    func testFollowSystemAppearancePairing() {
        let suiteName = "com.tmc.cove.tests.\(UUID().uuidString)"
        guard let defaults = UserDefaults(suiteName: suiteName) else {
            XCTFail("failed to create isolated UserDefaults suite")
            return
        }
        defer { defaults.removePersistentDomain(forName: suiteName) }

        XCTAssertEqual(CoveThemeStore.systemTheme(for: .dark).id, "deep-harbor")
        XCTAssertEqual(CoveThemeStore.systemTheme(for: .light).id, "porcelain-light")

        let store = CoveThemeStore(defaults: defaults)
        store.selectTheme(.slateDock)
        XCTAssertEqual(store.resolvedTheme(for: .light).id, "slate-dock")

        store.followSystemAppearance = true
        XCTAssertEqual(store.resolvedTheme(for: .dark).id, "deep-harbor")
        XCTAssertEqual(store.resolvedTheme(for: .light).id, "porcelain-light")

        store.syncWithSystemAppearance(.light)
        XCTAssertEqual(store.themeID, "porcelain-light")
        store.syncWithSystemAppearance(.dark)
        XCTAssertEqual(store.themeID, "deep-harbor")
    }

    // MARK: - Material Styles & Geometry Tokens

    func testMaterialStyleOpacitiesAndCapabilities() {
        XCTAssertEqual(CoveMaterialStyle.allCases.count, 5)
        XCTAssertEqual(CoveMaterialStyle.modern.inactivePaneOpacity, 0.70, accuracy: 0.001)
        XCTAssertEqual(CoveMaterialStyle.blendTheme.inactivePaneOpacity, 0.80, accuracy: 0.001)
        XCTAssertEqual(CoveMaterialStyle.useTheme.inactivePaneOpacity, 0.85, accuracy: 0.001)
        XCTAssertEqual(CoveMaterialStyle.system.inactivePaneOpacity, 0.72, accuracy: 0.001)
        XCTAssertEqual(CoveMaterialStyle.sequoia.inactivePaneOpacity, 0.75, accuracy: 0.001)

        XCTAssertTrue(CoveMaterialStyle.modern.usesLiquidGlass)
        XCTAssertTrue(CoveMaterialStyle.blendTheme.usesLiquidGlass)
        XCTAssertFalse(CoveMaterialStyle.useTheme.usesLiquidGlass)
        XCTAssertFalse(CoveMaterialStyle.system.usesLiquidGlass)
        XCTAssertFalse(CoveMaterialStyle.sequoia.usesLiquidGlass)

        XCTAssertTrue(CoveMaterialStyle.modern.hasWindowInnerShadow)
        XCTAssertTrue(CoveMaterialStyle.blendTheme.hasWindowInnerShadow)
        XCTAssertFalse(CoveMaterialStyle.useTheme.hasWindowInnerShadow)

        XCTAssertEqual(CoveCornerRadius.micro, 5)
        XCTAssertEqual(CoveCornerRadius.compact, 10)
        XCTAssertEqual(CoveCornerRadius.card, 12)
        XCTAssertEqual(CoveCornerRadius.tabSelection, 16.5)
        XCTAssertEqual(CoveCornerRadius.window, 16.5)
        XCTAssertEqual(CoveCornerRadius.capsuleContainer, 40)

        XCTAssertEqual(CoveStrokeWidth.hairline, 0.5)
        XCTAssertEqual(CoveStrokeWidth.subtle, 0.7)
        XCTAssertEqual(CoveStrokeWidth.standard, 1.0)
    }

    // MARK: - CoveControlBridge & Isolation Logic

    @MainActor
    func testControlBridgeDisconnectedStateIsGraceful() async {
        let bridge = CoveControlBridge(vmName: "dev-box", transport: nil)
        XCTAssertEqual(bridge.connectionState, .disconnected)
        XCTAssertEqual(bridge.vmState, .unknown)
        XCTAssertTrue(bridge.isolation.isSandboxed)
        XCTAssertEqual(bridge.isolation.readOnlyShareCount, 0)
        XCTAssertEqual(bridge.isolation.readWriteShareCount, 0)
        XCTAssertFalse(bridge.isolation.agentReachable)

        await bridge.refresh()
        XCTAssertEqual(bridge.connectionState, .disconnected)
        XCTAssertNil(bridge.lastError)

        await bridge.saveCheckpoint(name: "snap-1")
        XCTAssertEqual(bridge.connectionState, .disconnected)
        XCTAssertNotNil(bridge.lastError)
    }

    @MainActor
    func testControlBridgeRefreshPopulatesStateAndIsolation() async {
        let now = Date()
        let fiveMinutesAgo = now.addingTimeInterval(-300)
        let iso = ISO8601DateFormatter()

        var status = VZControl_StatusResponse()
        status.state = "running"
        status.canPause = true
        status.canResume = false
        status.canStop = true
        status.canRequestStop = true

        var caps = VZControl_CapabilitiesResponse()
        caps.protocolVersion = "1.0"
        caps.encoding = "json"
        caps.commands = ["status", "snapshot", "agent-ping"]
        caps.features = ["snapshots": true, "rosetta": true, "agent": true]
        caps.authRequired = true

        var snap = VZControl_SnapshotInfo()
        snap.name = "pre-upgrade"
        snap.created = iso.string(from: fiveMinutesAgo)
        snap.size = 42_000_000
        snap.vmState = "running"

        var snapList = VZControl_SnapshotListResponse()
        snapList.snapshots = [snap]

        var ping = VZControl_AgentPingResponse()
        ping.version = "0.9.1"

        var shot = VZControl_ScreenshotResponse()
        shot.imageData = Data([0xFF, 0xD8, 0xFF])
        shot.format = "jpeg"
        shot.width = 1440
        shot.height = 900

        let mock = MockControlTransport(
            statusResult: .success(status),
            capabilitiesResult: .success(caps),
            snapshotListResult: .success(snapList),
            agentPingResult: .success(ping),
            screenshotResult: .success(shot)
        )

        let shares = [
            CoveSharedFolder(hostPath: "/Users/dev/src", guestTag: "src", readOnly: true),
            CoveSharedFolder(hostPath: "/Users/dev/docs", guestTag: "docs", readOnly: true),
            CoveSharedFolder(hostPath: "/Users/dev/out", guestTag: "out", readOnly: false),
        ]

        let bridge = CoveControlBridge(vmName: "harbor-1", transport: mock, sharedFolders: shares)
        await bridge.refresh()
        await bridge.captureScreenshot()

        XCTAssertEqual(bridge.connectionState, .connected)
        XCTAssertEqual(bridge.vmState, .running)
        XCTAssertTrue(bridge.canPause)
        XCTAssertFalse(bridge.canResume)
        XCTAssertEqual(bridge.capabilities?.supportsRosetta, true)
        XCTAssertEqual(bridge.snapshots.count, 1)
        XCTAssertEqual(bridge.latestScreenshot?.width, 1440)
        XCTAssertEqual(bridge.latestScreenshot?.height, 900)

        XCTAssertTrue(bridge.isolation.isSandboxed)
        XCTAssertEqual(bridge.isolation.readOnlyShareCount, 2)
        XCTAssertEqual(bridge.isolation.readWriteShareCount, 1)
        XCTAssertTrue(bridge.isolation.hasWritableShares)
        XCTAssertTrue(bridge.isolation.agentReachable)
        XCTAssertEqual(bridge.isolation.agentVersion, "0.9.1")
        XCTAssertEqual(bridge.isolation.lastCheckpointName, "pre-upgrade")
        XCTAssertTrue(bridge.isolation.rosettaEnabled)
        XCTAssertEqual(bridge.isolation.checkpointAgeLabel(relativeTo: now), "Checkpoint 5m")
    }

    @MainActor
    func testControlBridgeHandlesTransportAndPartialAgentErrors() async {
        let failing = MockControlTransport(
            statusResult: .failure(VZControlError.connectionFailed("socket refused"))
        )
        let bridge = CoveControlBridge(vmName: "offline-vm", transport: failing)
        await bridge.refresh()

        if case .error(let msg) = bridge.connectionState {
            XCTAssertTrue(msg.contains("socket refused"))
        } else {
            XCTFail("expected error connection state, got \(bridge.connectionState)")
        }
        XCTAssertNotNil(bridge.lastError)

        var runningStatus = VZControl_StatusResponse()
        runningStatus.state = "running"
        let partial = MockControlTransport(
            statusResult: .success(runningStatus),
            agentPingResult: .failure(VZControlError.timeout)
        )
        bridge.setTransport(partial)
        await bridge.refresh()

        XCTAssertEqual(bridge.connectionState, .connected)
        XCTAssertEqual(bridge.vmState, .running)
        XCTAssertFalse(bridge.isolation.agentReachable)
        XCTAssertNil(bridge.isolation.agentVersion)
    }
}

private struct MockControlTransport: CoveControlTransport {
    var statusResult: Result<VZControl_StatusResponse, Error>
    var capabilitiesResult: Result<VZControl_CapabilitiesResponse, Error> = .success(VZControl_CapabilitiesResponse())
    var snapshotListResult: Result<VZControl_SnapshotListResponse, Error> = .success(VZControl_SnapshotListResponse())
    var agentPingResult: Result<VZControl_AgentPingResponse, Error> = .success(VZControl_AgentPingResponse())
    var screenshotResult: Result<VZControl_ScreenshotResponse, Error> = .success(VZControl_ScreenshotResponse())

    func status() async throws -> VZControl_StatusResponse {
        try statusResult.get()
    }

    func capabilities() async throws -> VZControl_CapabilitiesResponse {
        try capabilitiesResult.get()
    }

    func snapshotList() async throws -> VZControl_SnapshotListResponse {
        try snapshotListResult.get()
    }

    func snapshotSave(name: String) async throws -> String {
        "saved \(name)"
    }

    func snapshotRestore(name: String) async throws -> String {
        "restored \(name)"
    }

    func snapshotDelete(name: String) async throws -> String {
        "deleted \(name)"
    }

    func screenshot(scale: Double, quality: Int32, format: String) async throws -> VZControl_ScreenshotResponse {
        try screenshotResult.get()
    }

    func agentPing() async throws -> VZControl_AgentPingResponse {
        try agentPingResult.get()
    }

    func pause() async throws {}
    func resume() async throws {}
    func requestStop() async throws {}
}

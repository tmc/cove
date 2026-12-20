import Foundation
import VZControl

public protocol CoveControlTransport: Sendable {
    func status() async throws -> VZControl_StatusResponse
    func capabilities() async throws -> VZControl_CapabilitiesResponse
    func snapshotList() async throws -> VZControl_SnapshotListResponse
    func snapshotSave(name: String) async throws -> String
    func snapshotRestore(name: String) async throws -> String
    func snapshotDelete(name: String) async throws -> String
    func screenshot(scale: Double, quality: Int32, format: String) async throws -> VZControl_ScreenshotResponse
    func agentPing() async throws -> VZControl_AgentPingResponse
    func pause() async throws
    func resume() async throws
    func requestStop() async throws
}

extension VZControlClient: CoveControlTransport {}

public enum CoveConnectionState: Equatable, Sendable {
    case disconnected
    case connecting
    case connected
    case error(String)

    public var isConnected: Bool {
        if case .connected = self { return true }
        return false
    }

    public var label: String {
        switch self {
        case .disconnected: return "Disconnected"
        case .connecting: return "Connecting…"
        case .connected: return "Connected"
        case .error(let message): return "Error: \(message)"
        }
    }
}

public enum CoveVMState: String, Equatable, Hashable, Sendable {
    case running
    case paused
    case stopped
    case starting
    case stopping
    case unknown

    public init(rawState: String) {
        switch rawState.trimmingCharacters(in: .whitespacesAndNewlines).lowercased() {
        case "running": self = .running
        case "paused": self = .paused
        case "stopped": self = .stopped
        case "starting": self = .starting
        case "stopping": self = .stopping
        default: self = .unknown
        }
    }

    public var displayName: String {
        switch self {
        case .running: return "Running"
        case .paused: return "Paused"
        case .stopped: return "Stopped"
        case .starting: return "Starting"
        case .stopping: return "Stopping"
        case .unknown: return "Unknown"
        }
    }
}

public struct CoveSharedFolder: Identifiable, Hashable, Sendable {
    public let id: String
    public let hostPath: String
    public let guestTag: String
    public let readOnly: Bool

    public init(
        id: String? = nil,
        hostPath: String,
        guestTag: String,
        readOnly: Bool = true
    ) {
        self.id = id ?? "\(guestTag):\(hostPath)"
        self.hostPath = hostPath
        self.guestTag = guestTag
        self.readOnly = readOnly
    }
}

public struct CoveSnapshotItem: Identifiable, Hashable, Sendable {
    public let id: String
    public let name: String
    public let created: String
    public let createdDate: Date?
    public let sizeBytes: Int64
    public let vmState: String
    public let filePath: String

    public init(
        name: String,
        created: String,
        createdDate: Date? = nil,
        sizeBytes: Int64 = 0,
        vmState: String = "",
        filePath: String = ""
    ) {
        self.id = name
        self.name = name
        self.created = created
        self.createdDate = createdDate ?? Self.parseISO8601(created)
        self.sizeBytes = sizeBytes
        self.vmState = vmState
        self.filePath = filePath
    }

    public init(proto: VZControl_SnapshotInfo) {
        self.init(
            name: proto.name,
            created: proto.created,
            sizeBytes: proto.size,
            vmState: proto.vmState,
            filePath: proto.filePath
        )
    }

    private static func parseISO8601(_ value: String) -> Date? {
        guard !value.isEmpty else { return nil }
        let withFractional = ISO8601DateFormatter()
        withFractional.formatOptions = [.withInternetDateTime, .withFractionalSeconds]
        if let date = withFractional.date(from: value) {
            return date
        }
        let standard = ISO8601DateFormatter()
        standard.formatOptions = [.withInternetDateTime]
        return standard.date(from: value)
    }
}

public struct CoveScreenshotFrame: Equatable, Sendable {
    public let imageData: Data
    public let format: String
    public let width: Int
    public let height: Int
    public let capturedAt: Date

    public init(
        imageData: Data,
        format: String,
        width: Int,
        height: Int,
        capturedAt: Date = Date()
    ) {
        self.imageData = imageData
        self.format = format
        self.width = width
        self.height = height
        self.capturedAt = capturedAt
    }

    public init(proto: VZControl_ScreenshotResponse, capturedAt: Date = Date()) {
        self.init(
            imageData: proto.imageData,
            format: proto.format,
            width: Int(proto.width),
            height: Int(proto.height),
            capturedAt: capturedAt
        )
    }
}

public struct CoveCapabilitiesSummary: Equatable, Sendable {
    public let protocolVersion: String
    public let encoding: String
    public let commands: [String]
    public let features: [String: Bool]
    public let authRequired: Bool

    public init(
        protocolVersion: String,
        encoding: String,
        commands: [String],
        features: [String: Bool],
        authRequired: Bool
    ) {
        self.protocolVersion = protocolVersion
        self.encoding = encoding
        self.commands = commands
        self.features = features
        self.authRequired = authRequired
    }

    public init(proto: VZControl_CapabilitiesResponse) {
        self.init(
            protocolVersion: proto.protocolVersion,
            encoding: proto.encoding,
            commands: proto.commands,
            features: proto.features,
            authRequired: proto.authRequired
        )
    }

    public var supportsSnapshots: Bool {
        features["snapshots"] ?? commands.contains("snapshot")
    }

    public var supportsAgent: Bool {
        features["agent"] ?? features["vsock"] ?? commands.contains("agent-ping")
    }

    public var supportsRosetta: Bool {
        features["rosetta"] ?? false
    }
}

public struct CoveIsolationSummary: Equatable, Sendable {
    public let isSandboxed: Bool
    public let readOnlyShareCount: Int
    public let readWriteShareCount: Int
    public let agentReachable: Bool
    public let agentVersion: String?
    public let lastCheckpointName: String?
    public let lastCheckpointDate: Date?
    public let sipDisabled: Bool
    public let rosettaEnabled: Bool

    public init(
        isSandboxed: Bool = true,
        readOnlyShareCount: Int = 0,
        readWriteShareCount: Int = 0,
        agentReachable: Bool = false,
        agentVersion: String? = nil,
        lastCheckpointName: String? = nil,
        lastCheckpointDate: Date? = nil,
        sipDisabled: Bool = false,
        rosettaEnabled: Bool = false
    ) {
        self.isSandboxed = isSandboxed
        self.readOnlyShareCount = readOnlyShareCount
        self.readWriteShareCount = readWriteShareCount
        self.agentReachable = agentReachable
        self.agentVersion = agentVersion
        self.lastCheckpointName = lastCheckpointName
        self.lastCheckpointDate = lastCheckpointDate
        self.sipDisabled = sipDisabled
        self.rosettaEnabled = rosettaEnabled
    }

    public var hasWritableShares: Bool {
        readWriteShareCount > 0
    }

    public func checkpointAge(relativeTo now: Date = Date()) -> TimeInterval? {
        guard let lastCheckpointDate else { return nil }
        return max(0, now.timeIntervalSince(lastCheckpointDate))
    }

    public func checkpointAgeLabel(relativeTo now: Date = Date()) -> String {
        guard let age = checkpointAge(relativeTo: now) else {
            return lastCheckpointName != nil ? "Checkpoint" : "No checkpoint"
        }
        let seconds = Int(age)
        if seconds < 60 {
            return "Checkpoint <1m"
        }
        let minutes = seconds / 60
        if minutes < 60 {
            return "Checkpoint \(minutes)m"
        }
        let hours = minutes / 60
        if hours < 24 {
            return "Checkpoint \(hours)h"
        }
        let days = hours / 24
        return "Checkpoint \(days)d"
    }
}

@MainActor
public final class CoveControlBridge: ObservableObject {
    @Published public var vmName: String
    @Published public private(set) var connectionState: CoveConnectionState = .disconnected
    @Published public private(set) var vmState: CoveVMState = .unknown
    @Published public private(set) var canPause: Bool = false
    @Published public private(set) var canResume: Bool = false
    @Published public private(set) var canStop: Bool = false
    @Published public private(set) var canRequestStop: Bool = false
    @Published public private(set) var capabilities: CoveCapabilitiesSummary?
    @Published public private(set) var snapshots: [CoveSnapshotItem] = []
    @Published public private(set) var latestScreenshot: CoveScreenshotFrame?
    @Published public private(set) var sharedFolders: [CoveSharedFolder]
    @Published public private(set) var isolation: CoveIsolationSummary
    @Published public private(set) var lastError: String?
    @Published public private(set) var lastActionMessage: String?
    @Published public private(set) var isBusy: Bool = false

    private var transport: (any CoveControlTransport)?
    private var agentReachable: Bool = false
    private var agentVersion: String?
    private var isSandboxed: Bool
    private var sipDisabled: Bool

    public init(
        vmName: String = "cove-vm",
        transport: (any CoveControlTransport)? = nil,
        sharedFolders: [CoveSharedFolder] = [],
        isSandboxed: Bool = true,
        sipDisabled: Bool = false
    ) {
        self.vmName = vmName
        self.transport = transport
        self.sharedFolders = sharedFolders
        self.isSandboxed = isSandboxed
        self.sipDisabled = sipDisabled
        self.isolation = Self.buildIsolation(
            isSandboxed: isSandboxed,
            sipDisabled: sipDisabled,
            sharedFolders: sharedFolders,
            snapshots: [],
            agentReachable: false,
            agentVersion: nil,
            capabilities: nil
        )
    }

    public convenience init(
        vmName: String = "cove-vm",
        client: VZControlClient,
        sharedFolders: [CoveSharedFolder] = []
    ) {
        self.init(vmName: vmName, transport: client, sharedFolders: sharedFolders)
    }

    public convenience init(
        vmName: String = "cove-vm",
        vmDir: String,
        sharedFolders: [CoveSharedFolder] = []
    ) {
        self.init(vmName: vmName, client: VZControlClient(vmDir: vmDir), sharedFolders: sharedFolders)
    }

    public convenience init(
        vmName: String = "cove-vm",
        socketPath: String,
        authToken: String? = nil,
        sharedFolders: [CoveSharedFolder] = []
    ) {
        self.init(
            vmName: vmName,
            client: VZControlClient(socketPath: socketPath, authToken: authToken),
            sharedFolders: sharedFolders
        )
    }

    public func setTransport(_ transport: (any CoveControlTransport)?) {
        self.transport = transport
        if transport == nil {
            disconnect()
        }
    }

    public func disconnect() {
        transport = nil
        connectionState = .disconnected
        vmState = .unknown
        canPause = false
        canResume = false
        canStop = false
        canRequestStop = false
        agentReachable = false
        agentVersion = nil
        lastError = nil
        recomputeIsolation()
    }

    public func updateSharedFolders(_ folders: [CoveSharedFolder]) {
        sharedFolders = folders
        recomputeIsolation()
    }

    public func refresh() async {
        guard let transport else {
            connectionState = .disconnected
            lastError = nil
            recomputeIsolation()
            return
        }

        isBusy = true
        defer { isBusy = false }

        if !connectionState.isConnected {
            connectionState = .connecting
        }

        do {
            let statusResp = try await transport.status()
            applyStatus(statusResp)
            connectionState = .connected
            lastError = nil
        } catch {
            recordFailure(error)
            return
        }

        if let capResp = try? await transport.capabilities() {
            capabilities = CoveCapabilitiesSummary(proto: capResp)
        }

        if let snapResp = try? await transport.snapshotList() {
            snapshots = snapResp.snapshots.map(CoveSnapshotItem.init(proto:))
        }

        do {
            let pingResp = try await transport.agentPing()
            agentReachable = true
            agentVersion = pingResp.version.isEmpty ? nil : pingResp.version
        } catch {
            agentReachable = false
            agentVersion = nil
        }

        recomputeIsolation()
    }

    public func refreshStatus() async {
        guard let transport else {
            connectionState = .disconnected
            return
        }
        do {
            let statusResp = try await transport.status()
            applyStatus(statusResp)
            connectionState = .connected
            lastError = nil
        } catch {
            recordFailure(error)
        }
    }

    public func refreshSnapshots() async {
        guard let transport else {
            connectionState = .disconnected
            return
        }
        do {
            let snapResp = try await transport.snapshotList()
            snapshots = snapResp.snapshots.map(CoveSnapshotItem.init(proto:))
            recomputeIsolation()
        } catch {
            lastError = error.localizedDescription
        }
    }

    public func captureScreenshot(
        scale: Double = 0.5,
        quality: Int32 = 60,
        format: String = "jpeg"
    ) async {
        guard let transport else {
            connectionState = .disconnected
            return
        }
        do {
            let shot = try await transport.screenshot(scale: scale, quality: quality, format: format)
            latestScreenshot = CoveScreenshotFrame(proto: shot)
            lastError = nil
        } catch {
            lastError = error.localizedDescription
        }
    }

    public func saveCheckpoint(name: String) async {
        guard let transport else {
            connectionState = .disconnected
            lastError = VZControlError.notConnected.localizedDescription
            return
        }
        isBusy = true
        defer { isBusy = false }
        do {
            let msg = try await transport.snapshotSave(name: name)
            lastActionMessage = msg.isEmpty ? "Saved checkpoint \(name)" : msg
            lastError = nil
            await refreshSnapshots()
        } catch {
            lastError = error.localizedDescription
        }
    }

    public func restoreCheckpoint(name: String) async {
        guard let transport else {
            connectionState = .disconnected
            lastError = VZControlError.notConnected.localizedDescription
            return
        }
        isBusy = true
        defer { isBusy = false }
        do {
            let msg = try await transport.snapshotRestore(name: name)
            lastActionMessage = msg.isEmpty ? "Restored checkpoint \(name)" : msg
            lastError = nil
            await refreshStatus()
        } catch {
            lastError = error.localizedDescription
        }
    }

    public func deleteCheckpoint(name: String) async {
        guard let transport else {
            connectionState = .disconnected
            lastError = VZControlError.notConnected.localizedDescription
            return
        }
        isBusy = true
        defer { isBusy = false }
        do {
            let msg = try await transport.snapshotDelete(name: name)
            lastActionMessage = msg.isEmpty ? "Deleted checkpoint \(name)" : msg
            lastError = nil
            await refreshSnapshots()
        } catch {
            lastError = error.localizedDescription
        }
    }

    public func pauseVM() async {
        guard let transport else {
            connectionState = .disconnected
            return
        }
        isBusy = true
        defer { isBusy = false }
        do {
            try await transport.pause()
            lastActionMessage = "Paused \(vmName)"
            lastError = nil
            await refreshStatus()
        } catch {
            lastError = error.localizedDescription
        }
    }

    public func resumeVM() async {
        guard let transport else {
            connectionState = .disconnected
            return
        }
        isBusy = true
        defer { isBusy = false }
        do {
            try await transport.resume()
            lastActionMessage = "Resumed \(vmName)"
            lastError = nil
            await refreshStatus()
        } catch {
            lastError = error.localizedDescription
        }
    }

    public func requestStopVM() async {
        guard let transport else {
            connectionState = .disconnected
            return
        }
        isBusy = true
        defer { isBusy = false }
        do {
            try await transport.requestStop()
            lastActionMessage = "Requested stop for \(vmName)"
            lastError = nil
            await refreshStatus()
        } catch {
            lastError = error.localizedDescription
        }
    }

    private func applyStatus(_ statusResp: VZControl_StatusResponse) {
        vmState = CoveVMState(rawState: statusResp.state)
        canPause = statusResp.canPause
        canResume = statusResp.canResume
        canStop = statusResp.canStop
        canRequestStop = statusResp.canRequestStop
    }

    private func recordFailure(_ error: Error) {
        let message = error.localizedDescription
        lastError = message
        connectionState = .error(message)
        agentReachable = false
        agentVersion = nil
        recomputeIsolation()
    }

    private func recomputeIsolation() {
        isolation = Self.buildIsolation(
            isSandboxed: isSandboxed,
            sipDisabled: sipDisabled,
            sharedFolders: sharedFolders,
            snapshots: snapshots,
            agentReachable: agentReachable,
            agentVersion: agentVersion,
            capabilities: capabilities
        )
    }

    private static func buildIsolation(
        isSandboxed: Bool,
        sipDisabled: Bool,
        sharedFolders: [CoveSharedFolder],
        snapshots: [CoveSnapshotItem],
        agentReachable: Bool,
        agentVersion: String?,
        capabilities: CoveCapabilitiesSummary?
    ) -> CoveIsolationSummary {
        let roCount = sharedFolders.filter(\.readOnly).count
        let rwCount = sharedFolders.count - roCount
        let newestSnapshot = snapshots.max { lhs, rhs in
            let lDate = lhs.createdDate ?? .distantPast
            let rDate = rhs.createdDate ?? .distantPast
            return lDate < rDate
        }
        return CoveIsolationSummary(
            isSandboxed: isSandboxed,
            readOnlyShareCount: roCount,
            readWriteShareCount: rwCount,
            agentReachable: agentReachable,
            agentVersion: agentVersion,
            lastCheckpointName: newestSnapshot?.name,
            lastCheckpointDate: newestSnapshot?.createdDate,
            sipDisabled: sipDisabled,
            rosettaEnabled: capabilities?.supportsRosetta ?? false
        )
    }
}

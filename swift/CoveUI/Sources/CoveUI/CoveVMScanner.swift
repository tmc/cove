import Foundation

public struct CoveDiscoveredVM: Identifiable, Hashable, Sendable {
    public let id: String
    public let name: String
    public let vmDir: String
    public let cpu: Int
    public let memoryGB: Int
    public let platform: String
    public let parentVM: String?
    public let agentVersion: String?
    public let hasControlSocket: Bool
    public let sharedFolders: [CoveSharedFolder]

    public var workspaceVM: CoveWorkspaceVM {
        let specs = cpu > 0 && memoryGB > 0 ? "\(cpu) vCPU · \(memoryGB) GB" : platform
        let state: CoveVMState = hasControlSocket ? .running : .stopped
        return CoveWorkspaceVM(
            id: id,
            name: name,
            subtitle: "\(platform) · \(specs)",
            state: state,
            isSandboxed: true
        )
    }
}

public enum CoveVMScanner {
    private struct RawConfig: Decodable {
        struct Volume: Decodable {
            let HostPath: String?
            let Tag: String?
            let ReadOnly: Bool?
        }

        struct Agent: Decodable {
            let platform: String?
            let version: String?
        }

        let cpu: Int?
        let memoryGB: Int?
        let volumes: [Volume]?
        let agent: Agent?
        let parentVM: String?
    }

    public static func defaultVMsDirectory() -> URL {
        FileManager.default.homeDirectoryForCurrentUser
            .appendingPathComponent(".vz", isDirectory: true)
            .appendingPathComponent("vms", isDirectory: true)
    }

    public static func scan(directory: URL = defaultVMsDirectory()) -> [CoveDiscoveredVM] {
        let fm = FileManager.default
        guard let entries = try? fm.contentsOfDirectory(
            at: directory,
            includingPropertiesForKeys: [.isDirectoryKey, .isSymbolicLinkKey],
            options: [.skipsHiddenFiles]
        ) else {
            return []
        }

        var seenResolvedPaths = Set<String>()
        var results: [CoveDiscoveredVM] = []

        for entry in entries.sorted(by: { $0.lastPathComponent < $1.lastPathComponent }) {
            let resolved = entry.resolvingSymlinksInPath()
            var isDir: ObjCBool = false
            guard fm.fileExists(atPath: resolved.path, isDirectory: &isDir), isDir.boolValue else {
                continue
            }
            let configURL = resolved.appendingPathComponent("config.json")
            guard fm.fileExists(atPath: configURL.path) else {
                continue
            }
            guard seenResolvedPaths.insert(resolved.path).inserted else {
                continue
            }

            let rawName = resolved.lastPathComponent
            let name = rawName.hasSuffix(".covevm") ? String(rawName.dropLast(7)) : rawName

            let config: RawConfig? = {
                guard let data = try? Data(contentsOf: configURL) else { return nil }
                return try? JSONDecoder().decode(RawConfig.self, from: data)
            }()

            let socketPath = resolved.appendingPathComponent("control.sock").path
            let hasSocket = fm.fileExists(atPath: socketPath)

            let shares: [CoveSharedFolder] = (config?.volumes ?? []).compactMap { vol in
                guard let hostPath = vol.HostPath, !hostPath.isEmpty else { return nil }
                let tag = (vol.Tag?.isEmpty == false) ? vol.Tag! : URL(fileURLWithPath: hostPath).lastPathComponent
                return CoveSharedFolder(hostPath: hostPath, guestTag: tag, readOnly: vol.ReadOnly ?? true)
            }

            let platformRaw = config?.agent?.platform ?? "macOS"
            let platform = platformRaw.lowercased() == "macos" ? "macOS" : platformRaw.capitalized

            results.append(CoveDiscoveredVM(
                id: name,
                name: name,
                vmDir: resolved.path,
                cpu: config?.cpu ?? 0,
                memoryGB: config?.memoryGB ?? 0,
                platform: platform,
                parentVM: config?.parentVM,
                agentVersion: config?.agent?.version,
                hasControlSocket: hasSocket,
                sharedFolders: shares
            ))
        }

        return results.sorted { lhs, rhs in
            if lhs.hasControlSocket != rhs.hasControlSocket {
                return lhs.hasControlSocket
            }
            return lhs.name.localizedCaseInsensitiveCompare(rhs.name) == .orderedAscending
        }
    }
}

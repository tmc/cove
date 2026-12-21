import Foundation
import DiskImageKit
import Virtualization

@_cdecl("cove_overlay")
public func coveOverlay(_ base: UnsafePointer<CChar>, _ layer: UnsafePointer<CChar>) -> UnsafeMutableRawPointer? {
    do {
        let source = URL(fileURLWithPath: String(cString: base))
        let dest = URL(fileURLWithPath: String(cString: layer))
        let disk = try DiskImageKit.DiskImage(opening: .open(url: source, mode: .readOnly))
        let stack = try disk.appending(ASIFCreationConfiguration.layer(url: dest, type: .overlay))
        let attachment = try VZDiskImageStorageDeviceAttachment(diskImage: stack, cachingMode: .automatic, synchronizationMode: .full)
        return Unmanaged.passRetained(attachment).toOpaque()
    } catch {
        FileHandle.standardError.write(Data("ASIF overlay: \(error)\n".utf8))
        return nil
    }
}

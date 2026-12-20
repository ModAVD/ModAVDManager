import CoreGraphics
import Foundation
import ImageIO

func emit(_ object: [String: Any]) {
    let output = try! JSONSerialization.data(withJSONObject: object, options: [.sortedKeys])
    FileHandle.standardOutput.write(output)
    FileHandle.standardOutput.write(Data([10]))
}

func visibleWindows(_ pid: Int) {
    let windows = CGWindowListCopyWindowInfo([.optionOnScreenOnly, .excludeDesktopElements],
                                              kCGNullWindowID) as? [[String: Any]]
    let owned: [[String: Any]] = (windows ?? []).compactMap { info in
        guard (info[kCGWindowOwnerPID as String] as? Int) == pid,
              (info[kCGWindowLayer as String] as? Int) == 0,
              let id = info[kCGWindowNumber as String] as? Int, id > 0,
              let bounds = info[kCGWindowBounds as String] as? [String: Any],
              let w = bounds["Width"] as? Double, w >= 500,
              let h = bounds["Height"] as? Double, h >= 350 else { return nil }
        // Never export unrelated window titles or screen geometry.
        let title = info[kCGWindowName as String] as? String
        return ["id": id, "managerTitle": title == "ModAVD"]
    }
    emit(["windowListAvailable": windows != nil,
          "screenCaptureAuthorized": CGPreflightScreenCaptureAccess(), "owned": owned])
}

func inspect(_ path: String) {
    guard let source = CGImageSourceCreateWithURL(URL(fileURLWithPath: path) as CFURL, nil),
          let image = CGImageSourceCreateImageAtIndex(source, 0, nil),
          image.width >= 500, image.height >= 350,
          image.width <= 5000, image.height <= 4000 else {
        emit(["nonblank": false])
        return
    }
    let side = 96
    var pixels = [UInt8](repeating: 0, count: side * side * 4)
    let drawn = pixels.withUnsafeMutableBytes { buffer -> Bool in
        guard let ctx = CGContext(data: buffer.baseAddress, width: side, height: side,
                                  bitsPerComponent: 8, bytesPerRow: side * 4,
                                  space: CGColorSpaceCreateDeviceRGB(),
                                  bitmapInfo: CGImageAlphaInfo.premultipliedLast.rawValue |
                                              CGBitmapInfo.byteOrder32Big.rawValue) else { return false }
        ctx.interpolationQuality = .medium
        ctx.draw(image, in: CGRect(x: 0, y: 0, width: side, height: side))
        return true
    }
    var opaque = 0
    var palette: [Int: Int] = [:]
    for i in stride(from: 0, to: pixels.count, by: 4) where pixels[i + 3] >= 224 {
        opaque += 1
        let color = (Int(pixels[i]) >> 3) << 10 | (Int(pixels[i + 1]) >> 3) << 5 | (Int(pixels[i + 2]) >> 3)
        palette[color, default: 0] += 1
    }
    let frequentColors = palette.values.filter { $0 >= 4 }.count
    let largest = palette.values.max() ?? 0
    emit(["width": image.width, "height": image.height,
          "nonblank": drawn && opaque >= side * side * 9 / 10 && frequentColors >= 8 &&
                      opaque - largest >= side * side / 50])
}

let arguments = Array(CommandLine.arguments.dropFirst())
switch arguments.first {
case "windows" where arguments.count == 2:
    visibleWindows(Int(arguments[1]) ?? -1)
case "inspect" where arguments.count == 2:
    inspect(arguments[1])
default:
    emit(["error": "invalid window capture helper operation"])
    exit(2)
}

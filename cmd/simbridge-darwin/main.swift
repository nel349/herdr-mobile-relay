import Foundation
import ObjectiveC
import IOSurface
import CoreImage
import CoreGraphics
import CoreMedia
import CoreVideo
import VideoToolbox

// Persistent JSON-lines bridge for booted macOS iOS Simulators.
// Uses Xcode's CoreSimulator IOSurface framebuffer (~2-4ms/frame, zero Screen Recording prompt)
// and SimulatorKit IndigoHID for touch, swipe, hardware button, and keyboard injection.

private typealias SharedCtxFn = @convention(c) (AnyObject, Selector, NSString, AutoreleasingUnsafeMutablePointer<NSError?>?) -> AnyObject?
private typealias DefaultSetFn = @convention(c) (AnyObject, Selector, AutoreleasingUnsafeMutablePointer<NSError?>?) -> AnyObject?
private typealias AllocFn = @convention(c) (AnyClass, Selector) -> AnyObject?
private typealias InitHIDFn = @convention(c) (AnyObject, Selector, AnyObject, AutoreleasingUnsafeMutablePointer<NSError?>?) -> AnyObject?
private typealias SendHIDFn = @convention(c) (AnyObject, Selector, UnsafeMutableRawPointer, Bool, DispatchQueue?, (@convention(block) (NSError?) -> Void)?) -> Void

private typealias MouseEventFn = @convention(c) (
    UnsafePointer<CGPoint>,
    UnsafePointer<CGPoint>?,
    UInt32,
    UInt64,
    UInt64,
    Double,
    Double
) -> UnsafeMutableRawPointer?
private typealias ButtonEventFn = @convention(c) (UInt32, UInt32, UInt32) -> UnsafeMutableRawPointer?
private typealias KeyArbFn = @convention(c) (UInt32, UInt32) -> UnsafeMutableRawPointer?

private final class SimBridge {
    private let ciContext = CIContext(options: [.useSoftwareRenderer: false])
    private let colorSpace = CGColorSpaceCreateDeviceRGB()
    private let sendQueue = DispatchQueue(label: "whistle.simbridge.hid")
    private let mouseFn: MouseEventFn
    private let buttonFn: ButtonEventFn
    private let keyArbFn: KeyArbFn
    private let deviceSet: AnyObject

    // Cached HID clients & framebuffer surfaces keyed by UDID
    private var hidClients: [String: AnyObject] = [:]

    init?() {
        guard dlopen("/Library/Developer/PrivateFrameworks/CoreSimulator.framework/CoreSimulator", RTLD_NOW) != nil else {
            return nil
        }
        let devDir = Self.resolveDeveloperDir()
        let simKitPath = "\(devDir)/Library/PrivateFrameworks/SimulatorKit.framework/SimulatorKit"
        guard let sk = dlopen(simKitPath, RTLD_NOW) else {
            return nil
        }
        guard
            let mSym = dlsym(sk, "IndigoHIDMessageForMouseNSEvent"),
            let bSym = dlsym(sk, "IndigoHIDMessageForButton"),
            let kSym = dlsym(sk, "IndigoHIDMessageForKeyboardArbitrary")
        else {
            return nil
        }
        self.mouseFn = unsafeBitCast(mSym, to: MouseEventFn.self)
        self.buttonFn = unsafeBitCast(bSym, to: ButtonEventFn.self)
        self.keyArbFn = unsafeBitCast(kSym, to: KeyArbFn.self)

        guard let ctxCls: AnyObject = NSClassFromString("SimServiceContext") else { return nil }
        let sharedSel = NSSelectorFromString("sharedServiceContextForDeveloperDir:error:")
        let sharedFn = unsafeBitCast(class_getMethodImplementation(object_getClass(ctxCls), sharedSel), to: SharedCtxFn.self)
        var err: NSError?
        guard let ctx = sharedFn(ctxCls, sharedSel, devDir as NSString, &err) else { return nil }

        let dsSel = NSSelectorFromString("defaultDeviceSetWithError:")
        let dsFn = unsafeBitCast(class_getMethodImplementation(object_getClass(ctx), dsSel), to: DefaultSetFn.self)
        guard let set = dsFn(ctx, dsSel, &err) else { return nil }
        self.deviceSet = set
    }

    private static func resolveDeveloperDir() -> String {
        if let env = ProcessInfo.processInfo.environment["DEVELOPER_DIR"], !env.isEmpty {
            return env
        }
        let proc = Process()
        proc.executableURL = URL(fileURLWithPath: "/usr/bin/xcode-select")
        proc.arguments = ["-p"]
        let pipe = Pipe()
        proc.standardOutput = pipe
        proc.standardError = Pipe()
        if (try? proc.run()) != nil {
            proc.waitUntilExit()
            if proc.terminationStatus == 0 {
                let raw = String(data: pipe.fileHandleForReading.readDataToEndOfFile(), encoding: .utf8)?
                    .trimmingCharacters(in: .whitespacesAndNewlines)
                if let raw, !raw.isEmpty { return raw }
            }
        }
        return "/Applications/Xcode.app/Contents/Developer"
    }

    private func bootedDevices() -> [AnyObject] {
        let all = (deviceSet.perform(NSSelectorFromString("devices"))?.takeUnretainedValue() as? [AnyObject]) ?? []
        return all.filter { (($0.value(forKey: "state") as? Int) ?? 0) == 3 }
    }

    private func findBooted(udid: String) -> AnyObject? {
        bootedDevices().first { (($0.value(forKey: "UDID") as? NSUUID)?.uuidString.caseInsensitiveCompare(udid)) == .orderedSame }
    }

    private func framebufferSurface(for device: AnyObject) -> IOSurfaceRef? {
        guard let io = device.perform(NSSelectorFromString("io"))?.takeUnretainedValue() else { return nil }
        let ports = (io.perform(NSSelectorFromString("ioPorts"))?.takeUnretainedValue() as? [AnyObject]) ?? []
        let fbSel = NSSelectorFromString("framebufferSurface")
        for p in ports {
            if let desc = p.perform(NSSelectorFromString("descriptor"))?.takeUnretainedValue(),
               desc.responds(to: fbSel),
               let raw = desc.perform(fbSel)?.takeUnretainedValue() {
                return (raw as! IOSurfaceRef)
            }
        }
        return nil
    }

    private func hidClient(for udid: String, device: AnyObject) -> AnyObject? {
        if let cached = hidClients[udid] { return cached }
        guard let hidCls: AnyClass = NSClassFromString("SimulatorKit.SimDeviceLegacyHIDClient") else { return nil }
        let allocSel = NSSelectorFromString("alloc")
        let initSel = NSSelectorFromString("initWithDevice:error:")
        let allocFn = unsafeBitCast(class_getMethodImplementation(object_getClass(hidCls), allocSel), to: AllocFn.self)
        let initFn = unsafeBitCast(class_getMethodImplementation(hidCls, initSel), to: InitHIDFn.self)
        guard let raw = allocFn(hidCls, allocSel) else { return nil }
        var err: NSError?
        guard let client = initFn(raw, initSel, device, &err) else { return nil }
        hidClients[udid] = client
        return client
    }

    private func sendHID(_ client: AnyObject, _ msg: UnsafeMutableRawPointer?) {
        guard let msg = msg else { return }
        let sendSel = NSSelectorFromString("sendWithMessage:freeWhenDone:completionQueue:completion:")
        let sendFn = unsafeBitCast(class_getMethodImplementation(object_getClass(client), sendSel), to: SendHIDFn.self)
        let sem = DispatchSemaphore(value: 0)
        sendFn(client, sendSel, msg, true, sendQueue) { _ in sem.signal() }
        _ = sem.wait(timeout: .now() + .milliseconds(400))
    }

    private func fastSurfaceHash(_ surf: IOSurfaceRef) -> String {
        IOSurfaceLock(surf, .readOnly, nil)
        defer { IOSurfaceUnlock(surf, .readOnly, nil) }
        let width = IOSurfaceGetWidth(surf)
        let height = IOSurfaceGetHeight(surf)
        let bpr = IOSurfaceGetBytesPerRow(surf)
        let base = IOSurfaceGetBaseAddress(surf)
        let ptr = base.assumingMemoryBound(to: UInt64.self)
        var hash: UInt64 = 14695981039346656037
        let rowStep = max(1, height / 64)
        let colStep = max(1, (width * 4 / 8) / 32)
        let qwordsPerRow = bpr / 8
        var y = 0
        while y < height {
            var x = 0
            let rowBase = y * qwordsPerRow
            while x < qwordsPerRow {
                hash ^= ptr[rowBase + x]
                hash = hash &* 1099511628211
                x += colStep
            }
            y += rowStep
        }
        return String(format: "%016llx-%dx%d", hash, width, height)
    }

    func handle(_ req: [String: Any]) -> [String: Any] {
        guard let op = req["op"] as? String else {
            return ["ok": false, "error": "missing op"]
        }
        switch op {
        case "list":
            var list: [[String: Any]] = []
            for d in bootedDevices() {
                guard let udid = (d.value(forKey: "UDID") as? NSUUID)?.uuidString else { continue }
                let name = (d.value(forKey: "name") as? String) ?? "iOS Simulator"
                var w = 0
                var h = 0
                if let surf = framebufferSurface(for: d) {
                    w = IOSurfaceGetWidth(surf)
                    h = IOSurfaceGetHeight(surf)
                }
                list.append([
                    "id": udid,
                    "platform": "ios",
                    "name": name,
                    "width": w,
                    "height": h,
                ])
            }
            return ["ok": true, "devices": list]

        case "frame":
            guard let udid = req["id"] as? String, let dev = findBooted(udid: udid) else {
                return ["ok": false, "error": "simulator not found or not booted"]
            }
            guard let surf = framebufferSurface(for: dev) else {
                return ["ok": false, "error": "simulator framebuffer unavailable"]
            }
            let hash = fastSurfaceHash(surf)
            if let lastHash = req["last_hash"] as? String, !lastHash.isEmpty, lastHash == hash {
                return [
                    "ok": true,
                    "unchanged": true,
                    "hash": hash,
                    "native_width": IOSurfaceGetWidth(surf),
                    "native_height": IOSurfaceGetHeight(surf),
                ]
            }
            let maxWidth = (req["max_width"] as? Double) ?? Double((req["max_width"] as? Int) ?? 540)
            let quality = (req["quality"] as? Double) ?? 0.68
            let img = CIImage(ioSurface: surf)
            let scale = img.extent.width > maxWidth ? (maxWidth / img.extent.width) : 1.0
            let outImg = scale < 1.0 ? img.transformed(by: CGAffineTransform(scaleX: scale, y: scale)) : img
            guard let jpeg = ciContext.jpegRepresentation(
                of: outImg,
                colorSpace: colorSpace,
                options: [kCGImageDestinationLossyCompressionQuality as CIImageRepresentationOption: quality]
            ) else {
                return ["ok": false, "error": "jpeg encode failed"]
            }
            return [
                "ok": true,
                "unchanged": false,
                "width": Int(outImg.extent.width.rounded()),
                "height": Int(outImg.extent.height.rounded()),
                "native_width": IOSurfaceGetWidth(surf),
                "native_height": IOSurfaceGetHeight(surf),
                "mime": "image/jpeg",
                "hash": hash,
                "data": jpeg.base64EncodedString(),
            ]

        case "tap":
            guard let udid = req["id"] as? String, let dev = findBooted(udid: udid),
                  let client = hidClient(for: udid, device: dev) else {
                return ["ok": false, "error": "simulator HID unavailable"]
            }
            let x = clamp01(req["x"] as? Double ?? 0.5)
            let y = clamp01(req["y"] as? Double ?? 0.5)
            var p = CGPoint(x: x, y: y)
            sendHID(client, mouseFn(&p, nil, 0x32, 1, 0, 1.0, 1.0))
            usleep(35_000)
            sendHID(client, mouseFn(&p, nil, 0x32, 2, 0, 1.0, 1.0))
            return ["ok": true]

        case "swipe":
            guard let udid = req["id"] as? String, let dev = findBooted(udid: udid),
                  let client = hidClient(for: udid, device: dev) else {
                return ["ok": false, "error": "simulator HID unavailable"]
            }
            let x1 = clamp01(req["x1"] as? Double ?? 0.5)
            let y1 = clamp01(req["y1"] as? Double ?? 0.7)
            let x2 = clamp01(req["x2"] as? Double ?? 0.5)
            let y2 = clamp01(req["y2"] as? Double ?? 0.3)
            let durationMs = max(60, min(1500, (req["duration_ms"] as? Int) ?? 220))
            let steps = max(6, min(24, durationMs / 16))
            let stepUs = useconds_t((durationMs * 1000) / steps)
            var p = CGPoint(x: x1, y: y1)
            sendHID(client, mouseFn(&p, nil, 0x32, 1, 0, 1.0, 1.0))
            for i in 1...steps {
                usleep(stepUs)
                let t = Double(i) / Double(steps)
                p = CGPoint(x: x1 + (x2 - x1) * t, y: y1 + (y2 - y1) * t)
                sendHID(client, mouseFn(&p, nil, 0x32, 6, 0, 1.0, 1.0))
            }
            sendHID(client, mouseFn(&p, nil, 0x32, 2, 0, 1.0, 1.0))
            return ["ok": true]

        case "button":
            guard let udid = req["id"] as? String, let dev = findBooted(udid: udid),
                  let client = hidClient(for: udid, device: dev) else {
                return ["ok": false, "error": "simulator HID unavailable"]
            }
            let button = (req["button"] as? String ?? "home").lowercased()
            switch button {
            case "home":
                sendHID(client, buttonFn(0x0, 1, 0x33))
                usleep(40_000)
                sendHID(client, buttonFn(0x0, 2, 0x33))
            case "lock":
                sendHID(client, buttonFn(0x1, 1, 0x33))
                usleep(40_000)
                sendHID(client, buttonFn(0x1, 2, 0x33))
            case "back":
                // iOS edge-back swipe
                return handle(["op": "swipe", "id": udid, "x1": 0.02, "y1": 0.5, "x2": 0.65, "y2": 0.5, "duration_ms": 200])
            case "recents":
                // iOS swipe-up-and-pause from bottom edge for App Switcher
                var p = CGPoint(x: 0.5, y: 0.99)
                sendHID(client, mouseFn(&p, nil, 0x32, 1, 0, 1.0, 1.0))
                for i in 1...10 {
                    usleep(18_000)
                    let t = Double(i) / 10.0
                    p = CGPoint(x: 0.5, y: 0.99 - 0.35 * t)
                    sendHID(client, mouseFn(&p, nil, 0x32, 6, 0, 1.0, 1.0))
                }
                usleep(180_000)
                sendHID(client, mouseFn(&p, nil, 0x32, 2, 0, 1.0, 1.0))
            case "enter":
                pressKey(client, code: 0x28, shift: false)
            case "backspace":
                pressKey(client, code: 0x2A, shift: false)
            default:
                return ["ok": false, "error": "unknown button: \(button)"]
            }
            return ["ok": true]

        case "text":
            guard let udid = req["id"] as? String, let dev = findBooted(udid: udid),
                  let client = hidClient(for: udid, device: dev) else {
                return ["ok": false, "error": "simulator HID unavailable"]
            }
            let text = (req["text"] as? String) ?? ""
            for ch in text {
                if let (code, shift) = usbHidForChar(ch) {
                    pressKey(client, code: code, shift: shift)
                    usleep(12_000)
                }
            }
            return ["ok": true]

        default:
            return ["ok": false, "error": "unknown op: \(op)"]
        }
    }

    private func pressKey(_ client: AnyObject, code: UInt32, shift: Bool) {
        if shift {
            sendHID(client, keyArbFn(0xE1, 1))
            usleep(6_000)
        }
        sendHID(client, keyArbFn(code, 1))
        usleep(10_000)
        sendHID(client, keyArbFn(code, 2))
        if shift {
            usleep(6_000)
            sendHID(client, keyArbFn(0xE1, 2))
        }
    }

    private func clamp01(_ v: Double) -> Double {
        max(0.0, min(1.0, v))
    }

    /// Streams hardware-encoded Annex-B H.264 NAL units from a booted simulator's IOSurface
    /// directly to stdout using Apple VideoToolbox (zero Screen Recording prompt, ~30 fps active,
    /// ~0% CPU when idle).
    func streamH264(udid: String, maxWidth: Int, fps: Int, bitrate: Int) -> Int32 {
        guard let dev = findBooted(udid: udid), let initialSurf = framebufferSurface(for: dev) else {
            FileHandle.standardError.write(Data("simulator not found or framebuffer unavailable\n".utf8))
            return 2
        }
        let natW = IOSurfaceGetWidth(initialSurf)
        let natH = IOSurfaceGetHeight(initialSurf)
        let targetW = max(160, (min(natW, maxWidth) / 2) * 2)
        let targetH = max(160, (Int((Double(natH) * Double(targetW) / Double(natW)).rounded()) / 2) * 2)

        var sessionOpt: VTCompressionSession?
        let outCallback: VTCompressionOutputCallback = { _, _, status, _, sampleBuffer in
            guard status == noErr, let sb = sampleBuffer else { return }
            SimBridge.emitAnnexB(sampleBuffer: sb)
        }
        let createStatus = VTCompressionSessionCreate(
            allocator: kCFAllocatorDefault,
            width: Int32(targetW),
            height: Int32(targetH),
            codecType: kCMVideoCodecType_H264,
            encoderSpecification: nil,
            imageBufferAttributes: nil,
            compressedDataAllocator: nil,
            outputCallback: outCallback,
            refcon: nil,
            compressionSessionOut: &sessionOpt
        )
        guard createStatus == noErr, let session = sessionOpt else {
            FileHandle.standardError.write(Data("VTCompressionSessionCreate failed: \(createStatus)\n".utf8))
            return 3
        }
        VTSessionSetProperty(session, key: kVTCompressionPropertyKey_RealTime, value: kCFBooleanTrue)
        VTSessionSetProperty(session, key: kVTCompressionPropertyKey_AllowFrameReordering, value: kCFBooleanFalse)
        VTSessionSetProperty(session, key: kVTCompressionPropertyKey_ProfileLevel, value: kVTProfileLevel_H264_Baseline_AutoLevel)
        VTSessionSetProperty(session, key: kVTCompressionPropertyKey_AverageBitRate, value: NSNumber(value: bitrate))
        VTSessionSetProperty(session, key: kVTCompressionPropertyKey_MaxKeyFrameInterval, value: NSNumber(value: max(30, fps * 2)))
        VTSessionSetProperty(session, key: kVTCompressionPropertyKey_ExpectedFrameRate, value: NSNumber(value: fps))
        VTCompressionSessionPrepareToEncodeFrames(session)

        var pbOpt: CVPixelBuffer?
        let pbAttrs: [CFString: Any] = [
            kCVPixelBufferCGImageCompatibilityKey: true,
            kCVPixelBufferCGBitmapContextCompatibilityKey: true,
            kCVPixelBufferIOSurfacePropertiesKey: [:] as [String: Any],
        ]
        CVPixelBufferCreate(kCFAllocatorDefault, targetW, targetH, kCVPixelFormatType_32BGRA, pbAttrs as CFDictionary, &pbOpt)
        guard let pixelBuffer = pbOpt else {
            FileHandle.standardError.write(Data("CVPixelBufferCreate failed\n".utf8))
            return 4
        }

        let clampedFps = max(5, min(60, fps))
        let frameIntervalUs = useconds_t(1_000_000 / clampedFps)
        var lastHash = ""
        var frameIndex: Int64 = 0
        var idleTicks = 0
        let scaleX = Double(targetW) / Double(natW)
        let scaleY = Double(targetH) / Double(natH)
        let transform = CGAffineTransform(scaleX: scaleX, y: scaleY)

        while true {
            let t0 = CFAbsoluteTimeGetCurrent()
            guard let liveDev = findBooted(udid: udid), let surf = framebufferSurface(for: liveDev) else {
                break
            }
            let hash = fastSurfaceHash(surf)
            // Always emit the first 2 frames immediately so decoder displays without waiting,
            // then only encode on pixel change (plus a periodic keepalive every ~4s).
            let shouldEncode = (frameIndex < 2) || (hash != lastHash) || (idleTicks >= clampedFps * 4)
            if shouldEncode {
                lastHash = hash
                idleTicks = 0
                autoreleasepool {
                    let ciImg = CIImage(ioSurface: surf).transformed(by: transform)
                    ciContext.render(ciImg, to: pixelBuffer, bounds: CGRect(x: 0, y: 0, width: targetW, height: targetH), colorSpace: colorSpace)
                    let pts = CMTime(value: frameIndex, timescale: Int32(clampedFps))
                    let dur = CMTime(value: 1, timescale: Int32(clampedFps))
                    var props: [CFString: Any]? = nil
                    if frameIndex == 0 {
                        props = [kVTEncodeFrameOptionKey_ForceKeyFrame: true]
                    }
                    VTCompressionSessionEncodeFrame(
                        session,
                        imageBuffer: pixelBuffer,
                        presentationTimeStamp: pts,
                        duration: dur,
                        frameProperties: props as CFDictionary?,
                        sourceFrameRefcon: nil,
                        infoFlagsOut: nil
                    )
                    frameIndex += 1
                }
            } else {
                idleTicks += 1
            }
            let elapsedUs = useconds_t(max(0.0, (CFAbsoluteTimeGetCurrent() - t0) * 1_000_000.0))
            if elapsedUs < frameIntervalUs {
                usleep(frameIntervalUs - elapsedUs)
            }
        }
        VTCompressionSessionCompleteFrames(session, untilPresentationTimeStamp: .invalid)
        VTCompressionSessionInvalidate(session)
        return 0
    }

    private static let startCode = Data([0x00, 0x00, 0x00, 0x01])

    private static func emitAnnexB(sampleBuffer: CMSampleBuffer) {
        var out = Data()
        let attachments = CMSampleBufferGetSampleAttachmentsArray(sampleBuffer, createIfNecessary: false) as? [[CFString: Any]]
        let isNotSync = (attachments?.first?[kCMSampleAttachmentKey_NotSync] as? Bool) ?? false
        let isKeyframe = !isNotSync

        if isKeyframe, let fmt = CMSampleBufferGetFormatDescription(sampleBuffer) {
            var spsPtr: UnsafePointer<UInt8>?
            var spsLen: Int = 0
            var ppsPtr: UnsafePointer<UInt8>?
            var ppsLen: Int = 0
            if CMVideoFormatDescriptionGetH264ParameterSetAtIndex(fmt, parameterSetIndex: 0, parameterSetPointerOut: &spsPtr, parameterSetSizeOut: &spsLen, parameterSetCountOut: nil, nalUnitHeaderLengthOut: nil) == noErr,
               let spsPtr, spsLen > 0 {
                out.append(startCode)
                out.append(spsPtr, count: spsLen)
            }
            if CMVideoFormatDescriptionGetH264ParameterSetAtIndex(fmt, parameterSetIndex: 1, parameterSetPointerOut: &ppsPtr, parameterSetSizeOut: &ppsLen, parameterSetCountOut: nil, nalUnitHeaderLengthOut: nil) == noErr,
               let ppsPtr, ppsLen > 0 {
                out.append(startCode)
                out.append(ppsPtr, count: ppsLen)
            }
        }

        guard let block = CMSampleBufferGetDataBuffer(sampleBuffer) else { return }
        var totalLen = 0
        var dataPtr: UnsafeMutablePointer<Int8>?
        guard CMBlockBufferGetDataPointer(block, atOffset: 0, lengthAtOffsetOut: nil, totalLengthOut: &totalLen, dataPointerOut: &dataPtr) == kCMBlockBufferNoErr,
              let base = dataPtr else { return }

        var offset = 0
        while offset + 4 <= totalLen {
            var nalLen: UInt32 = 0
            memcpy(&nalLen, base.advanced(by: offset), 4)
            nalLen = CFSwapInt32BigToHost(nalLen)
            offset += 4
            let n = Int(nalLen)
            if n <= 0 || offset + n > totalLen { break }
            out.append(startCode)
            base.advanced(by: offset).withMemoryRebound(to: UInt8.self, capacity: n) { u8 in
                out.append(u8, count: n)
            }
            offset += n
        }
        if !out.isEmpty {
            let written = out.withUnsafeBytes { rawBuf -> Int in
                guard let ptr = rawBuf.baseAddress else { return -1 }
                return Darwin.write(STDOUT_FILENO, ptr, rawBuf.count)
            }
            if written <= 0 { exit(0) }
        }
    }

    private func usbHidForChar(_ ch: Character) -> (UInt32, Bool)? {
        switch ch {
        case "a"..."z":
            return (0x04 + UInt32(ch.asciiValue! - Character("a").asciiValue!), false)
        case "A"..."Z":
            return (0x04 + UInt32(ch.asciiValue! - Character("A").asciiValue!), true)
        case "1"..."9":
            return (0x1E + UInt32(ch.asciiValue! - Character("1").asciiValue!), false)
        case "0": return (0x27, false)
        case "\n", "\r": return (0x28, false)
        case "\t": return (0x2B, false)
        case " ": return (0x2C, false)
        case "-": return (0x2D, false)
        case "_": return (0x2D, true)
        case "=": return (0x2E, false)
        case "+": return (0x2E, true)
        case "[": return (0x2F, false)
        case "{": return (0x2F, true)
        case "]": return (0x30, false)
        case "}": return (0x30, true)
        case "\\": return (0x31, false)
        case "|": return (0x31, true)
        case ";": return (0x33, false)
        case ":": return (0x33, true)
        case "'": return (0x34, false)
        case "\"": return (0x34, true)
        case "`": return (0x35, false)
        case "~": return (0x35, true)
        case ",": return (0x36, false)
        case "<": return (0x36, true)
        case ".": return (0x37, false)
        case ">": return (0x37, true)
        case "/": return (0x38, false)
        case "?": return (0x38, true)
        case "!": return (0x1E, true)
        case "@": return (0x1F, true)
        case "#": return (0x20, true)
        case "$": return (0x21, true)
        case "%": return (0x22, true)
        case "^": return (0x23, true)
        case "&": return (0x24, true)
        case "*": return (0x25, true)
        case "(": return (0x26, true)
        case ")": return (0x27, true)
        default: return nil
        }
    }
}

private func writeJSON(_ dict: [String: Any]) {
    if let data = try? JSONSerialization.data(withJSONObject: dict),
       var line = String(data: data, encoding: .utf8) {
        line.append("\n")
        FileHandle.standardOutput.write(Data(line.utf8))
    }
}

guard let bridge = SimBridge() else {
    writeJSON(["ok": false, "error": "failed to initialize CoreSimulator/SimulatorKit bridge"])
    exit(1)
}

// Optional CLI mode: `herdr-sim-bridge --stream <udid> [--width 540] [--fps 30] [--bitrate 2000000]`
let args = CommandLine.arguments
if let idx = args.firstIndex(of: "--stream"), idx + 1 < args.count {
    signal(SIGPIPE, SIG_IGN)
    let udid = args[idx + 1]
    func intArg(_ flag: String, default def: Int) -> Int {
        if let i = args.firstIndex(of: flag), i + 1 < args.count, let v = Int(args[i + 1]) { return v }
        return def
    }
    let rc = bridge.streamH264(
        udid: udid,
        maxWidth: intArg("--width", default: 540),
        fps: intArg("--fps", default: 30),
        bitrate: intArg("--bitrate", default: 2_000_000)
    )
    exit(rc)
}

while let line = readLine(strippingNewline: true) {
    let trimmed = line.trimmingCharacters(in: .whitespacesAndNewlines)
    if trimmed.isEmpty { continue }
    guard let data = trimmed.data(using: .utf8),
          let obj = (try? JSONSerialization.jsonObject(with: data)) as? [String: Any] else {
        writeJSON(["ok": false, "error": "invalid json"])
        continue
    }
    let resp = bridge.handle(obj)
    writeJSON(resp)
}

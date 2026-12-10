import CryptoKit
import Darwin
import Foundation

/// Minimal loopback HTTP/1.1 + RFC 6455 WebSocket server implementing the exact
/// `agent_go/pkg/voicestt` helper contract on `127.0.0.1:0` with zero external dependencies.
public final class LocalHTTPServer: @unchecked Sendable {
    public static let tokenHeader = "x-voice-token"
    public static let maxTranscribeBodyBytes = 256 * 1024 * 1024 // 256 MiB
    private static let wsMagicGUID = "258EAFA5-E914-47DA-95CA-C5AB0DC85B11"

    private let service: any VoiceHelperService
    private let token: String
    private let listenFD: Int32
    public let port: Int
    private let stoppedLock = NSLock()
    private var stopped = false

    public init(service: any VoiceHelperService, token: String) throws {
        self.service = service
        self.token = token

        // Ignore SIGPIPE process-wide so peer disconnects return EPIPE instead of terminating.
        signal(SIGPIPE, SIG_IGN)

        let fd = Darwin.socket(AF_INET, SOCK_STREAM, 0)
        guard fd >= 0 else {
            throw POSIXError(POSIXErrorCode(rawValue: errno) ?? .EIO)
        }

        var reuse: Int32 = 1
        setsockopt(fd, SOL_SOCKET, SO_REUSEADDR, &reuse, socklen_t(MemoryLayout<Int32>.size))

        var addr = sockaddr_in()
        addr.sin_len = UInt8(MemoryLayout<sockaddr_in>.size)
        addr.sin_family = sa_family_t(AF_INET)
        addr.sin_port = 0
        addr.sin_addr = in_addr(s_addr: inet_addr("127.0.0.1"))

        let bindRes = withUnsafePointer(to: &addr) { ptr in
            ptr.withMemoryRebound(to: sockaddr.self, capacity: 1) { sockPtr in
                Darwin.bind(fd, sockPtr, socklen_t(MemoryLayout<sockaddr_in>.size))
            }
        }
        guard bindRes == 0 else {
            let err = errno
            Darwin.close(fd)
            throw POSIXError(POSIXErrorCode(rawValue: err) ?? .EADDRINUSE)
        }

        guard Darwin.listen(fd, 64) == 0 else {
            let err = errno
            Darwin.close(fd)
            throw POSIXError(POSIXErrorCode(rawValue: err) ?? .EIO)
        }

        var boundAddr = sockaddr_in()
        var boundLen = socklen_t(MemoryLayout<sockaddr_in>.size)
        let nameRes = withUnsafeMutablePointer(to: &boundAddr) { ptr in
            ptr.withMemoryRebound(to: sockaddr.self, capacity: 1) { sockPtr in
                Darwin.getsockname(fd, sockPtr, &boundLen)
            }
        }
        guard nameRes == 0 else {
            let err = errno
            Darwin.close(fd)
            throw POSIXError(POSIXErrorCode(rawValue: err) ?? .EIO)
        }

        self.listenFD = fd
        self.port = Int(UInt16(bigEndian: boundAddr.sin_port))
    }

    public func stop() {
        stoppedLock.lock()
        let already = stopped
        stopped = true
        stoppedLock.unlock()
        if !already {
            Darwin.shutdown(listenFD, SHUT_RDWR)
            Darwin.close(listenFD)
        }
    }

    private func isStopped() -> Bool {
        stoppedLock.lock()
        defer { stoppedLock.unlock() }
        return stopped
    }

    /// Runs the accept loop until `stop()` is called.
    public func run() {
        while !isStopped() {
            var clientAddr = sockaddr_in()
            var clientLen = socklen_t(MemoryLayout<sockaddr_in>.size)
            let clientFD = withUnsafeMutablePointer(to: &clientAddr) { ptr in
                ptr.withMemoryRebound(to: sockaddr.self, capacity: 1) { sockPtr in
                    Darwin.accept(listenFD, sockPtr, &clientLen)
                }
            }
            if clientFD < 0 {
                if errno == EINTR { continue }
                if isStopped() { break }
                continue
            }

            var noSigPipe: Int32 = 1
            setsockopt(clientFD, SOL_SOCKET, SO_NOSIGPIPE, &noSigPipe, socklen_t(MemoryLayout<Int32>.size))

            Task.detached { [service, token] in
                await Self.handleConnection(fd: clientFD, service: service, token: token)
            }
        }
    }

    public static func webSocketAcceptKey(for clientKey: String) -> String {
        let combined = Data((clientKey.trimmingCharacters(in: .whitespacesAndNewlines) + wsMagicGUID).utf8)
        let digest = Insecure.SHA1.hash(data: combined)
        return Data(digest).base64EncodedString()
    }

    private struct HTTPRequestHead {
        let method: String
        let path: String
        let headers: [String: String]
        let leftover: Data
    }

    private static func handleConnection(fd: Int32, service: any VoiceHelperService, token: String) async {
        defer { Darwin.close(fd) }

        guard let head = readHTTPRequestHead(fd: fd) else {
            return
        }

        if !token.isEmpty {
            let provided = head.headers[tokenHeader] ?? ""
            if !constantTimeEqual(provided, token) {
                writeJSON(fd: fd, status: 401, reason: "Unauthorized", payload: ["error": "unauthorized"])
                return
            }
        }

        let cleanPath = head.path.split(separator: "?", maxSplits: 1).first.map(String.init) ?? head.path

        switch cleanPath {
        case "/status":
            guard head.method == "GET" else {
                writeJSON(fd: fd, status: 405, reason: "Method Not Allowed", payload: ["error": "method not allowed"])
                return
            }
            let st = await service.status()
            writeJSON(fd: fd, status: 200, reason: "OK", payload: st)

        case "/warm":
            guard head.method == "POST" else {
                writeJSON(fd: fd, status: 405, reason: "Method Not Allowed", payload: ["error": "method not allowed"])
                return
            }
            await service.warm()
            let st = await service.status()
            writeJSON(fd: fd, status: 202, reason: "Accepted", payload: st)

        case "/unload":
            guard head.method == "POST" else {
                writeJSON(fd: fd, status: 405, reason: "Method Not Allowed", payload: ["error": "method not allowed"])
                return
            }
            let out = await service.unload()
            writeJSON(fd: fd, status: 200, reason: "OK", payload: out)

        case "/transcribe":
            guard head.method == "POST" else {
                writeJSON(fd: fd, status: 405, reason: "Method Not Allowed", payload: HelperTranscribeResponse(error: "method not allowed"))
                return
            }
            let bodyResult = readHTTPBody(fd: fd, headers: head.headers, leftover: head.leftover, maxBytes: maxTranscribeBodyBytes)
            switch bodyResult {
            case .tooLarge:
                writeJSON(fd: fd, status: 413, reason: "Payload Too Large", payload: HelperTranscribeResponse(error: "audio payload too large"))
                return
            case .badRequest(let msg):
                writeJSON(fd: fd, status: 400, reason: "Bad Request", payload: HelperTranscribeResponse(error: msg))
                return
            case .ok(let body):
                guard body.count % 4 == 0 else {
                    writeJSON(fd: fd, status: 400, reason: "Bad Request", payload: HelperTranscribeResponse(error: "invalid float32 PCM length"))
                    return
                }
                let samples = AudioPCM.decodeFloat32LE(body)
                do {
                    let text = try await service.transcribe(samples: samples)
                    writeJSON(fd: fd, status: 200, reason: "OK", payload: HelperTranscribeResponse(text: text))
                } catch {
                    writeJSON(fd: fd, status: 500, reason: "Internal Server Error", payload: HelperTranscribeResponse(error: error.localizedDescription))
                }
            }

        case "/stream":
            guard head.method == "GET",
                  let wsKey = head.headers["sec-websocket-key"],
                  (head.headers["upgrade"] ?? "").lowercased() == "websocket"
            else {
                writeJSON(fd: fd, status: 400, reason: "Bad Request", payload: ["error": "websocket upgrade required"])
                return
            }
            let streamOptions = parseStreamOptions(from: head.path)
            await handleWebSocketStream(fd: fd, clientKey: wsKey, initialBytes: head.leftover, options: streamOptions, service: service)

        default:
            writeJSON(fd: fd, status: 404, reason: "Not Found", payload: ["error": "not found"])
        }
    }

    // MARK: - HTTP Reading & Writing

    private static func readHTTPRequestHead(fd: Int32) -> HTTPRequestHead? {
        var buffer = Data()
        let delimiter = Data([13, 10, 13, 10]) // \r\n\r\n
        var chunk = [UInt8](repeating: 0, count: 4096)

        while buffer.range(of: delimiter) == nil {
            if buffer.count > 64 * 1024 { return nil }
            let n = Darwin.recv(fd, &chunk, chunk.count, 0)
            if n <= 0 { return nil }
            buffer.append(contentsOf: chunk[0..<n])
        }

        guard let range = buffer.range(of: delimiter) else { return nil }
        let headerData = buffer.subdata(in: 0..<range.lowerBound)
        let leftover = buffer.subdata(in: range.upperBound..<buffer.count)

        guard let headerString = String(data: headerData, encoding: .utf8) else { return nil }
        let lines = headerString.components(separatedBy: "\r\n")
        guard let requestLine = lines.first else { return nil }
        let parts = requestLine.split(separator: " ")
        guard parts.count >= 2 else { return nil }

        let method = String(parts[0]).uppercased()
        let path = String(parts[1])
        var headers: [String: String] = [:]
        for line in lines.dropFirst() {
            guard let colon = line.firstIndex(of: ":") else { continue }
            let name = line[..<colon].trimmingCharacters(in: .whitespaces).lowercased()
            let value = line[line.index(after: colon)...].trimmingCharacters(in: .whitespaces)
            headers[name] = value
        }

        return HTTPRequestHead(method: method, path: path, headers: headers, leftover: leftover)
    }

    private enum BodyReadResult {
        case ok(Data)
        case tooLarge
        case badRequest(String)
    }

    private static func readHTTPBody(fd: Int32, headers: [String: String], leftover: Data, maxBytes: Int) -> BodyReadResult {
        if let te = headers["transfer-encoding"], te.lowercased().contains("chunked") {
            return readChunkedBody(fd: fd, initial: leftover, maxBytes: maxBytes)
        }
        guard let clStr = headers["content-length"], let contentLength = Int(clStr), contentLength >= 0 else {
            return .ok(leftover)
        }
        if contentLength > maxBytes {
            return .tooLarge
        }
        var body = Data()
        body.reserveCapacity(min(contentLength, 4 * 1024 * 1024))
        if !leftover.isEmpty {
            body.append(leftover.prefix(contentLength))
        }
        var buf = [UInt8](repeating: 0, count: 64 * 1024)
        while body.count < contentLength {
            let need = min(buf.count, contentLength - body.count)
            let n = Darwin.recv(fd, &buf, need, 0)
            if n <= 0 {
                return .badRequest("unexpected EOF reading request body")
            }
            body.append(contentsOf: buf[0..<n])
        }
        return .ok(body)
    }

    private static func readChunkedBody(fd: Int32, initial: Data, maxBytes: Int) -> BodyReadResult {
        var raw = initial
        var out = Data()
        let crlf = Data([13, 10])
        var buf = [UInt8](repeating: 0, count: 16 * 1024)

        func fillUntil(_ minCount: Int) -> Bool {
            while raw.count < minCount {
                let n = Darwin.recv(fd, &buf, buf.count, 0)
                if n <= 0 { return false }
                raw.append(contentsOf: buf[0..<n])
            }
            return true
        }

        while true {
            while raw.range(of: crlf) == nil {
                let n = Darwin.recv(fd, &buf, buf.count, 0)
                if n <= 0 { return .badRequest("unexpected EOF in chunked body") }
                raw.append(contentsOf: buf[0..<n])
            }
            guard let lineEnd = raw.range(of: crlf),
                  let line = String(data: raw.subdata(in: 0..<lineEnd.lowerBound), encoding: .utf8)
            else {
                return .badRequest("invalid chunk header")
            }
            raw.removeSubrange(0..<lineEnd.upperBound)
            let sizeHex = line.split(separator: ";", maxSplits: 1).first?.trimmingCharacters(in: .whitespaces) ?? ""
            guard let chunkSize = Int(sizeHex, radix: 16), chunkSize >= 0 else {
                return .badRequest("invalid chunk size")
            }
            if chunkSize == 0 {
                return .ok(out)
            }
            if out.count + chunkSize > maxBytes {
                return .tooLarge
            }
            guard fillUntil(chunkSize + 2) else {
                return .badRequest("truncated chunk payload")
            }
            out.append(raw.subdata(in: 0..<chunkSize))
            raw.removeSubrange(0..<(chunkSize + 2))
        }
    }

    private static func writeJSON<T: Encodable>(fd: Int32, status: Int, reason: String, payload: T) {
        let body = (try? JSONEncoder().encode(payload)) ?? Data("{}".utf8)
        let header = "HTTP/1.1 \(status) \(reason)\r\nContent-Type: application/json\r\nContent-Length: \(body.count)\r\nConnection: close\r\n\r\n"
        var response = Data(header.utf8)
        response.append(body)
        _ = writeAll(fd: fd, data: response)
    }

    @discardableResult
    private static func writeAll(fd: Int32, data: Data) -> Bool {
        data.withUnsafeBytes { raw in
            guard let base = raw.baseAddress else { return true }
            var sent = 0
            while sent < data.count {
                let n = Darwin.send(fd, base.advanced(by: sent), data.count - sent, 0)
                if n <= 0 {
                    if errno == EINTR { continue }
                    return false
                }
                sent += n
            }
            return true
        }
    }

    // MARK: - RFC 6455 WebSocket

    private final class WebSocketWriter: @unchecked Sendable {
        private let fd: Int32
        private let lock = NSLock()
        private var closed = false

        init(fd: Int32) {
            self.fd = fd
        }

        func sendText(_ data: Data) {
            sendFrame(opcode: 0x1, payload: data)
        }

        func sendJSON(_ message: StreamMessage) {
            guard let data = try? JSONEncoder().encode(message) else { return }
            sendText(data)
        }

        func sendPong(_ payload: Data) {
            sendFrame(opcode: 0xA, payload: payload)
        }

        func sendClose() {
            lock.lock()
            let shouldSend = !closed
            closed = true
            lock.unlock()
            if shouldSend {
                let frame = encodeServerFrame(opcode: 0x8, payload: Data())
                _ = LocalHTTPServer.writeAll(fd: fd, data: frame)
            }
        }

        private func sendFrame(opcode: UInt8, payload: Data) {
            lock.lock()
            defer { lock.unlock() }
            if closed { return }
            let frame = encodeServerFrame(opcode: opcode, payload: payload)
            if !LocalHTTPServer.writeAll(fd: fd, data: frame) {
                closed = true
            }
        }
    }

    public static func encodeServerFrame(opcode: UInt8, payload: Data) -> Data {
        var frame = Data()
        frame.append(0x80 | (opcode & 0x0F))
        let count = payload.count
        if count < 126 {
            frame.append(UInt8(count))
        } else if count <= 65_535 {
            frame.append(126)
            frame.append(UInt8((count >> 8) & 0xFF))
            frame.append(UInt8(count & 0xFF))
        } else {
            frame.append(127)
            let u64 = UInt64(count)
            for shift in stride(from: 56, through: 0, by: -8) {
                frame.append(UInt8((u64 >> shift) & 0xFF))
            }
        }
        frame.append(payload)
        return frame
    }

    public struct DecodedWSFrame: Equatable, Sendable {
        public let fin: Bool
        public let opcode: UInt8
        public let payload: Data
    }

    public static func decodeNextFrame(from buffer: inout Data) -> DecodedWSFrame? {
        guard buffer.count >= 2 else { return nil }
        let b0 = buffer[0]
        let b1 = buffer[1]
        let fin = (b0 & 0x80) != 0
        let opcode = b0 & 0x0F
        let masked = (b1 & 0x80) != 0
        var payloadLen = Int(b1 & 0x7F)
        var offset = 2

        if payloadLen == 126 {
            guard buffer.count >= offset + 2 else { return nil }
            payloadLen = (Int(buffer[offset]) << 8) | Int(buffer[offset + 1])
            offset += 2
        } else if payloadLen == 127 {
            guard buffer.count >= offset + 8 else { return nil }
            var u64: UInt64 = 0
            for i in 0..<8 {
                u64 = (u64 << 8) | UInt64(buffer[offset + i])
            }
            guard u64 <= UInt64(Int.max) else { return nil }
            payloadLen = Int(u64)
            offset += 8
        }

        var maskKey: [UInt8] = []
        if masked {
            guard buffer.count >= offset + 4 else { return nil }
            maskKey = Array(buffer[offset..<(offset + 4)])
            offset += 4
        }

        guard buffer.count >= offset + payloadLen else { return nil }
        var payload = Data(buffer[offset..<(offset + payloadLen)])
        buffer.removeSubrange(0..<(offset + payloadLen))

        if masked && payloadLen > 0 {
            payload.withUnsafeMutableBytes { (raw: UnsafeMutableRawBufferPointer) in
                for i in 0..<payloadLen {
                    raw[i] ^= maskKey[i & 3]
                }
            }
        }

        return DecodedWSFrame(fin: fin, opcode: opcode, payload: payload)
    }

    private struct StreamControl: Decodable {
        let action: String?
    }

    public static func parseStreamOptions(from rawPath: String) -> StreamOptions {
        guard let components = URLComponents(string: "http://127.0.0.1" + rawPath),
              let items = components.queryItems
        else {
            return StreamOptions()
        }
        var language: String?
        var mode: String?
        for item in items {
            switch item.name {
            case "language":
                language = item.value
            case "mode":
                mode = item.value
            default:
                break
            }
        }
        return StreamOptions(language: language, mode: mode)
    }

    private static func handleWebSocketStream(
        fd: Int32,
        clientKey: String,
        initialBytes: Data,
        options: StreamOptions,
        service: any VoiceHelperService
    ) async {
        let acceptKey = webSocketAcceptKey(for: clientKey)
        let handshake = "HTTP/1.1 101 Switching Protocols\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Accept: \(acceptKey)\r\n\r\n"
        guard writeAll(fd: fd, data: Data(handshake.utf8)) else {
            return
        }

        let session = await service.beginStreamSession(options: options)
        let writer = WebSocketWriter(fd: fd)
        let emit: @Sendable (StreamMessage) -> Void = { msg in
            writer.sendJSON(msg)
        }

        var readBuffer = initialBytes
        var recvChunk = [UInt8](repeating: 0, count: 16 * 1024)
        var fragmentedOpcode: UInt8?
        var fragmentedPayload = Data()
        var finishSent = false

        outer: while true {
            while let frame = decodeNextFrame(from: &readBuffer) {
                switch frame.opcode {
                case 0x8: // Close
                    if !finishSent {
                        let finalMsg = await session.finish()
                        if !finalMsg.text.isEmpty {
                            writer.sendJSON(finalMsg)
                        }
                        finishSent = true
                    }
                    writer.sendClose()
                    break outer

                case 0x9: // Ping
                    writer.sendPong(frame.payload)

                case 0xA: // Pong
                    break

                case 0x0, 0x1, 0x2:
                    let effectiveOpcode: UInt8
                    let fullPayload: Data
                    if frame.opcode == 0x0 {
                        guard let op = fragmentedOpcode else { continue }
                        fragmentedPayload.append(frame.payload)
                        if !frame.fin { continue }
                        effectiveOpcode = op
                        fullPayload = fragmentedPayload
                        fragmentedOpcode = nil
                        fragmentedPayload = Data()
                    } else if !frame.fin {
                        fragmentedOpcode = frame.opcode
                        fragmentedPayload = frame.payload
                        continue
                    } else {
                        effectiveOpcode = frame.opcode
                        fullPayload = frame.payload
                    }

                    if effectiveOpcode == 0x2 {
                        await session.accept(pcm16: fullPayload, emit: emit)
                    } else if effectiveOpcode == 0x1 {
                        if let ctrl = try? JSONDecoder().decode(StreamControl.self, from: fullPayload),
                           ctrl.action == "finish"
                        {
                            let finalMsg = await session.finish()
                            writer.sendJSON(finalMsg)
                            finishSent = true
                        }
                    }

                default:
                    break
                }
            }

            let n = Darwin.recv(fd, &recvChunk, recvChunk.count, 0)
            if n <= 0 {
                if n < 0 && errno == EINTR { continue }
                if !finishSent {
                    let finalMsg = await session.finish()
                    if !finalMsg.text.isEmpty {
                        writer.sendJSON(finalMsg)
                    }
                }
                break
            }
            readBuffer.append(contentsOf: recvChunk[0..<n])
        }

        await session.close()
    }
}

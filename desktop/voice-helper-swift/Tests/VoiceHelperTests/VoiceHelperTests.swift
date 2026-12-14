import Foundation
import XCTest
@testable import VoiceHelperCore

private actor MockStreamHandler: VoiceStreamHandler {
    private var receivedBytes = 0

    func accept(pcm16: Data, emit: @escaping @Sendable (StreamMessage) -> Void) async {
        receivedBytes += pcm16.count
        emit(StreamMessage(type: "partial", text: "hello"))
    }

    func finish() async -> StreamMessage {
        StreamMessage(type: "final", text: "hello world (\(receivedBytes)b)", endOfUtterance: true)
    }

    func close() async {}
}

private actor MockVoiceService: VoiceHelperService {
    var warmed = false
    var ready = true
    var lastStreamOptions: StreamOptions?

    func status() async -> VoiceStatus {
        VoiceStatus(
            available: true,
            installed: true,
            downloading: false,
            gotBytes: 0,
            totalBytes: 0,
            loading: false,
            ready: ready,
            activeStreams: 0,
            modelDir: "/tmp/test-models",
            sizeMB: 505,
            engine: CohereModelManager.engineID,
            modelName: CohereModelManager.modelDisplayName,
            languages: CohereModelManager.supportedLanguageCodes,
            supportsTranscriptMode: true
        )
    }

    func warm() async {
        warmed = true
    }

    func unload() async -> HelperUnloadResponse {
        ready = false
        return HelperUnloadResponse(released: true, status: await status())
    }

    func transcribe(samples: [Float]) async throws -> String {
        "samples=\(samples.count)"
    }

    func beginStreamSession(options: StreamOptions) async -> any VoiceStreamHandler {
        lastStreamOptions = options
        return MockStreamHandler()
    }
}

final class VoiceHelperTests: XCTestCase {
    func testPCM16AndFloat32Decoding() {
        // PCM16 LE: 0, 16384 (0.5), -32768 (-1.0)
        var pcm16 = Data()
        for v in [Int16(0), Int16(16384), Int16.min] {
            var le = v.littleEndian
            pcm16.append(Data(bytes: &le, count: 2))
        }
        let f16 = AudioPCM.decodePCM16LE(pcm16)
        XCTAssertEqual(f16.count, 3)
        XCTAssertEqual(f16[0], 0.0, accuracy: 1e-6)
        XCTAssertEqual(f16[1], 0.5, accuracy: 1e-4)
        XCTAssertEqual(f16[2], -1.0, accuracy: 1e-6)

        // Float32 LE round-trip
        var f32Bytes = Data()
        for v in [Float(0.25), Float(-0.75)] {
            var bits = v.bitPattern.littleEndian
            f32Bytes.append(Data(bytes: &bits, count: 4))
        }
        let decoded = AudioPCM.decodeFloat32LE(f32Bytes)
        XCTAssertEqual(decoded.count, 2)
        XCTAssertEqual(decoded[0], 0.25, accuracy: 1e-6)
        XCTAssertEqual(decoded[1], -0.75, accuracy: 1e-6)
    }

    func testQuietestSplitFindsSilenceValley() {
        var samples = [Float](repeating: 0.4, count: 16_000 * 6)
        // Put a quiet valley at 4.0s .. 4.3s
        for i in (16_000 * 4)..<(16_000 * 4 + 4_800) {
            samples[i] = 0.0001
        }
        let split = AudioPCM.quietestSplitIndex(in: samples)
        XCTAssertGreaterThanOrEqual(split, 16_000 * 4)
        XCTAssertLessThanOrEqual(split, 16_000 * 4 + 4_800)
    }

    func testWebSocketAcceptKeyMatchesRFC6455Example() {
        let key = "dGhlIHNhbXBsZSBub25jZQ=="
        XCTAssertEqual(LocalHTTPServer.webSocketAcceptKey(for: key), "s3pPLMBiTxaQ9kYGzzhZRbK+xOo=")
    }

    func testWebSocketFrameDecodeUnmasksPayload() {
        let mask: [UInt8] = [0x37, 0xFA, 0x21, 0x3D]
        let plain = Array("Hello".utf8)
        var frame = Data([0x81, 0x80 | UInt8(plain.count)])
        frame.append(contentsOf: mask)
        for (idx, b) in plain.enumerated() {
            frame.append(b ^ mask[idx & 3])
        }
        var buf = frame
        let decoded = LocalHTTPServer.decodeNextFrame(from: &buf)
        XCTAssertEqual(decoded?.fin, true)
        XCTAssertEqual(decoded?.opcode, 0x1)
        XCTAssertEqual(decoded?.payload, Data(plain))
        XCTAssertTrue(buf.isEmpty)
    }

    func testHTTPAndWebSocketLoopbackContract() async throws {
        let service = MockVoiceService()
        let token = "test-secret-token"
        let server = try LocalHTTPServer(service: service, token: token)
        let serverThread = Thread {
            server.run()
        }
        serverThread.start()
        defer { server.stop() }

        let base = URL(string: "http://127.0.0.1:\(server.port)")!

        // 1. Unauthorized request gets 401.
        let (_, unauthResp) = try await URLSession.shared.data(from: base.appendingPathComponent("status"))
        XCTAssertEqual((unauthResp as? HTTPURLResponse)?.statusCode, 401)

        // 2. Authorized /status returns wire-compatible JSON.
        var statusReq = URLRequest(url: base.appendingPathComponent("status"))
        statusReq.setValue(token, forHTTPHeaderField: "X-Voice-Token")
        let (statusData, statusResp) = try await URLSession.shared.data(for: statusReq)
        XCTAssertEqual((statusResp as? HTTPURLResponse)?.statusCode, 200)
        let st = try JSONDecoder().decode(VoiceStatus.self, from: statusData)
        XCTAssertTrue(st.available)
        XCTAssertTrue(st.installed)
        XCTAssertEqual(st.sizeMB, 505)
        XCTAssertEqual(st.engine, CohereModelManager.engineID)
        XCTAssertEqual(st.modelName, CohereModelManager.modelDisplayName)
        XCTAssertEqual(st.languages?.count, 14)
        XCTAssertEqual(st.supportsTranscriptMode, true)

        // 3. Authorized /transcribe decodes float32 LE PCM.
        var f32 = Data()
        for _ in 0..<8 {
            var bits = Float(0.1).bitPattern.littleEndian
            f32.append(Data(bytes: &bits, count: 4))
        }
        var txReq = URLRequest(url: base.appendingPathComponent("transcribe"))
        txReq.httpMethod = "POST"
        txReq.httpBody = f32
        txReq.setValue(token, forHTTPHeaderField: "X-Voice-Token")
        let (txData, txResp) = try await URLSession.shared.data(for: txReq)
        XCTAssertEqual((txResp as? HTTPURLResponse)?.statusCode, 200)
        let txOut = try JSONDecoder().decode(HelperTranscribeResponse.self, from: txData)
        XCTAssertEqual(txOut.text, "samples=8")

        // 4. Authorized WebSocket /stream forwards language/mode query options and delivers partial + final.
        var wsReq = URLRequest(url: URL(string: "ws://127.0.0.1:\(server.port)/stream?language=fr&mode=verbatim")!)
        wsReq.setValue(token, forHTTPHeaderField: "X-Voice-Token")
        let wsTask = URLSession.shared.webSocketTask(with: wsReq)
        wsTask.resume()
        try await wsTask.send(.data(Data(repeating: 0, count: 64)))
        let msg1 = try await wsTask.receive()
        if case .string(let s1) = msg1 {
            let m1 = try JSONDecoder().decode(StreamMessage.self, from: Data(s1.utf8))
            XCTAssertEqual(m1.type, "partial")
            XCTAssertEqual(m1.text, "hello")
        } else {
            XCTFail("expected text partial frame")
        }
        let receivedOptions = await service.lastStreamOptions
        XCTAssertEqual(receivedOptions, StreamOptions(language: "fr", mode: "verbatim"))
        try await wsTask.send(.string(#"{"action":"finish"}"#))
        let msg2 = try await wsTask.receive()
        if case .string(let s2) = msg2 {
            let m2 = try JSONDecoder().decode(StreamMessage.self, from: Data(s2.utf8))
            XCTAssertEqual(m2.type, "final")
            XCTAssertEqual(m2.endOfUtterance, true)
            XCTAssertEqual(m2.text, "hello world (64b)")
        } else {
            XCTFail("expected text final frame")
        }
        wsTask.cancel(with: .normalClosure, reason: nil)
    }

    private static func makeConstantPCM16(amplitude: Float, sampleCount: Int) -> Data {
        let clamped = max(-1.0, min(1.0, amplitude))
        let int16Val = Int16(clamped * 32767.0).littleEndian
        var out = Data(capacity: sampleCount * 2)
        withUnsafeBytes(of: int16Val) { bytes in
            for _ in 0..<sampleCount {
                out.append(contentsOf: bytes)
            }
        }
        return out
    }

    func testRollingStreamPreservesSoftStartAndOneSecondPreRoll() async {
        actor SampleRecorder {
            var lastCount = 0
            func record(_ count: Int) { lastCount = count }
        }
        let recorder = SampleRecorder()
        let session = RollingStreamSession(
            transcribeWindow: { samples, _, _ in
                await recorder.record(samples.count)
                return "ok(\(samples.count))"
            }
        )

        // 0.7 s of quiet leading audio (rms=0.002, below 0.004 threshold) — previously
        // truncated at 0.35 s, now kept intact inside the 1.0 s pre-roll.
        let quietLeadSamples = Int(0.7 * Double(AudioPCM.sampleRate))
        let quietChunk = Self.makeConstantPCM16(amplitude: 0.002, sampleCount: quietLeadSamples)
        await session.accept(pcm16: quietChunk, emit: { _ in })

        // 0.3 s of soft opening speech (rms=0.005) — previously below 0.008 threshold,
        // now triggers speech detection immediately.
        let softSpeechSamples = Int(0.3 * Double(AudioPCM.sampleRate))
        let softChunk = Self.makeConstantPCM16(amplitude: 0.005, sampleCount: softSpeechSamples)
        await session.accept(pcm16: softChunk, emit: { _ in })

        let finalMsg = await session.finish()
        let transcribedCount = await recorder.lastCount
        XCTAssertEqual(transcribedCount, quietLeadSamples + softSpeechSamples)
        XCTAssertEqual(finalMsg.text, "ok(\(quietLeadSamples + softSpeechSamples))")
        await session.close()
    }
}

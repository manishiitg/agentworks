import Foundation

/// Wire-compatible snapshot matching Go's `voicestt.Status`.
public struct VoiceStatus: Codable, Sendable, Equatable {
    public var available: Bool
    public var installed: Bool
    public var downloading: Bool
    public var gotBytes: Int64
    public var totalBytes: Int64
    public var loading: Bool
    public var ready: Bool
    public var activeStreams: Int
    public var error: String?
    public var modelDir: String
    public var sizeMB: Int
    public var engine: String?
    public var modelName: String?
    public var languages: [String]?
    public var supportsTranscriptMode: Bool?

    enum CodingKeys: String, CodingKey {
        case available
        case installed
        case downloading
        case gotBytes = "got_bytes"
        case totalBytes = "total_bytes"
        case loading
        case ready
        case activeStreams = "active_streams"
        case error
        case modelDir = "model_dir"
        case sizeMB = "size_mb"
        case engine
        case modelName = "model_name"
        case languages
        case supportsTranscriptMode = "supports_transcript_mode"
    }

    public init(
        available: Bool,
        installed: Bool,
        downloading: Bool,
        gotBytes: Int64,
        totalBytes: Int64,
        loading: Bool,
        ready: Bool,
        activeStreams: Int,
        error: String? = nil,
        modelDir: String,
        sizeMB: Int,
        engine: String? = nil,
        modelName: String? = nil,
        languages: [String]? = nil,
        supportsTranscriptMode: Bool? = nil
    ) {
        self.available = available
        self.installed = installed
        self.downloading = downloading
        self.gotBytes = gotBytes
        self.totalBytes = totalBytes
        self.loading = loading
        self.ready = ready
        self.activeStreams = activeStreams
        self.error = (error?.isEmpty == true) ? nil : error
        self.modelDir = modelDir
        self.sizeMB = sizeMB
        self.engine = engine
        self.modelName = modelName
        self.languages = languages
        self.supportsTranscriptMode = supportsTranscriptMode
    }
}

public struct HelperReadyMessage: Codable, Sendable {
    public let port: Int

    public init(port: Int) {
        self.port = port
    }
}

public struct HelperUnloadResponse: Codable, Sendable {
    public let released: Bool
    public let status: VoiceStatus

    public init(released: Bool, status: VoiceStatus) {
        self.released = released
        self.status = status
    }
}

public struct HelperTranscribeResponse: Codable, Sendable {
    public let text: String?
    public let error: String?

    public init(text: String? = nil, error: String? = nil) {
        self.text = (text?.isEmpty == true) ? nil : text
        self.error = (error?.isEmpty == true) ? nil : error
    }
}

/// Wire-compatible WebSocket message matching Go's `voicestt.StreamMessage`.
public struct StreamMessage: Codable, Sendable, Equatable {
    public let type: String // "partial" | "final" | "error"
    public let text: String
    public let endOfUtterance: Bool?
    public let error: String?

    enum CodingKeys: String, CodingKey {
        case type
        case text
        case endOfUtterance = "end_of_utterance"
        case error
    }

    public init(type: String, text: String, endOfUtterance: Bool? = nil, error: String? = nil) {
        self.type = type
        self.text = text
        self.endOfUtterance = (endOfUtterance == true) ? true : nil
        self.error = (error?.isEmpty == true) ? nil : error
    }
}

/// Per-stream dictation preferences forwarded via `/stream?language=...&mode=...`.
public struct StreamOptions: Sendable, Equatable {
    public let language: String?
    public let mode: String?

    public init(language: String? = nil, mode: String? = nil) {
        let trimmedLang = language?.trimmingCharacters(in: .whitespacesAndNewlines).lowercased()
        self.language = (trimmedLang?.isEmpty == false) ? trimmedLang : nil
        let trimmedMode = mode?.trimmingCharacters(in: .whitespacesAndNewlines).lowercased()
        self.mode = (trimmedMode?.isEmpty == false) ? trimmedMode : nil
    }
}

/// Abstract service interface implemented by `CohereModelManager` and unit-test mocks.
public protocol VoiceHelperService: Sendable {
    func status() async -> VoiceStatus
    func warm() async
    func unload() async -> HelperUnloadResponse
    func transcribe(samples: [Float]) async throws -> String
    func beginStreamSession(options: StreamOptions) async -> any VoiceStreamHandler
}

public extension VoiceHelperService {
    func beginStreamSession() async -> any VoiceStreamHandler {
        await beginStreamSession(options: StreamOptions())
    }
}

/// One live dictation session behind `/stream`.
public protocol VoiceStreamHandler: Sendable {
    func accept(pcm16: Data, emit: @escaping @Sendable (StreamMessage) -> Void) async
    func finish() async -> StreamMessage
    func close() async
}

public enum AudioPCM {
    public static let sampleRate: Int = 16_000

    /// Converts little-endian signed 16-bit PCM bytes into normalized [-1, 1] float samples.
    public static func decodePCM16LE(_ data: Data) -> [Float] {
        let count = data.count / 2
        if count == 0 { return [] }
        var out = [Float](repeating: 0, count: count)
        data.withUnsafeBytes { raw in
            for i in 0..<count {
                let lo = UInt16(raw[i * 2])
                let hi = UInt16(raw[i * 2 + 1]) << 8
                let sample = Int16(bitPattern: lo | hi)
                out[i] = Float(sample) / 32768.0
            }
        }
        return out
    }

    /// Converts little-endian IEEE 754 float32 PCM bytes into `[Float]`.
    public static func decodeFloat32LE(_ data: Data) -> [Float] {
        let count = data.count / 4
        if count == 0 { return [] }
        var out = [Float](repeating: 0, count: count)
        data.withUnsafeBytes { raw in
            for i in 0..<count {
                let b0 = UInt32(raw[i * 4])
                let b1 = UInt32(raw[i * 4 + 1]) << 8
                let b2 = UInt32(raw[i * 4 + 2]) << 16
                let b3 = UInt32(raw[i * 4 + 3]) << 24
                out[i] = Float(bitPattern: b0 | b1 | b2 | b3)
            }
        }
        return out
    }

    public static func rms(_ samples: [Float]) -> Float {
        if samples.isEmpty { return 0 }
        var sum: Double = 0
        for s in samples {
            let d = Double(s)
            sum += d * d
        }
        return Float(sqrt(sum / Double(samples.count)))
    }

    /// Finds the center sample index of the quietest `windowSamples` stretch inside
    /// the last `searchTailSamples` of `samples` so long utterances split between words.
    public static func quietestSplitIndex(
        in samples: [Float],
        searchTailSamples: Int = 5 * sampleRate,
        windowSamples: Int = sampleRate / 10
    ) -> Int {
        guard samples.count > windowSamples else { return samples.count }
        let start = max(0, samples.count - max(searchTailSamples, windowSamples))
        let end = samples.count - windowSamples
        if end <= start { return samples.count }

        let step = max(1, windowSamples / 4)
        var bestIndex = samples.count
        var bestEnergy = Double.greatestFiniteMagnitude
        var idx = start
        while idx <= end {
            var energy: Double = 0
            for j in idx..<(idx + windowSamples) {
                let v = Double(samples[j])
                energy += v * v
            }
            if energy < bestEnergy {
                bestEnergy = energy
                bestIndex = idx + windowSamples / 2
            }
            idx += step
        }
        return bestIndex
    }
}

public func constantTimeEqual(_ a: String, _ b: String) -> Bool {
    let ab = Array(a.utf8)
    let bb = Array(b.utf8)
    if ab.count != bb.count { return false }
    var diff: UInt8 = 0
    for i in 0..<ab.count {
        diff |= ab[i] ^ bb[i]
    }
    return diff == 0
}

public func logVoice(_ message: String) {
    let line = "[VOICE] \(message)\n"
    if let data = line.data(using: .utf8) {
        FileHandle.standardError.write(data)
    }
}

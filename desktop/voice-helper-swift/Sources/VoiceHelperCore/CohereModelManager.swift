import CoreML
import FluidAudio
import Foundation

/// Manages downloading, loading, warming, unloading, and running Cohere Transcribe 2.0 Nano
/// via FluidAudio's Core ML pipeline (`FluidInference/cohere-transcribe-2.0-nano-coreml`, q8).
public actor CohereModelManager: VoiceHelperService {
    public static let modelSubdir = "cohere-transcribe-2.0-nano-coreml/q8"
    public static let modelSizeMB = 505
    public static let engineID = "cohere_v2_nano_coreml"
    public static let modelDisplayName = "Cohere Transcribe 2 Nano"
    public static let supportedLanguageCodes: [String] = [
        "en", "fr", "de", "es", "it", "pt", "nl", "pl", "el", "zh", "ja", "ko", "vi", "ar",
    ]
    private static let baseDownloadURL = "https://huggingface.co/FluidInference/cohere-transcribe-2.0-nano-coreml/resolve/main/q8/"

    /// Exact Core ML `q8` files required by `CoherePipeline.loadModels` with `model: .transcribe2Nano`,
    /// `wordTimestamps: false` (v3 encoder + v4 decoder carry the ANE fp16 square fix).
    public struct ModelFileSpec: Sendable {
        public let relativePath: String
        public let expectedBytes: Int64
    }

    public static let requiredFiles: [ModelFileSpec] = [
        ModelFileSpec(relativePath: "vocab.json", expectedBytes: 322_131),
        ModelFileSpec(relativePath: "cohere_encoder_v3.mlmodelc/analytics/coremldata.bin", expectedBytes: 243),
        ModelFileSpec(relativePath: "cohere_encoder_v3.mlmodelc/coremldata.bin", expectedBytes: 758),
        ModelFileSpec(relativePath: "cohere_encoder_v3.mlmodelc/metadata.json", expectedBytes: 3_600),
        ModelFileSpec(relativePath: "cohere_encoder_v3.mlmodelc/model.mil", expectedBytes: 1_276_775),
        ModelFileSpec(relativePath: "cohere_encoder_v3.mlmodelc/weights/weight.bin", expectedBytes: 359_977_728),
        ModelFileSpec(relativePath: "cohere_decoder_cache_external_v4.mlmodelc/analytics/coremldata.bin", expectedBytes: 243),
        ModelFileSpec(relativePath: "cohere_decoder_cache_external_v4.mlmodelc/coremldata.bin", expectedBytes: 1_127),
        ModelFileSpec(relativePath: "cohere_decoder_cache_external_v4.mlmodelc/metadata.json", expectedBytes: 8_703),
        ModelFileSpec(relativePath: "cohere_decoder_cache_external_v4.mlmodelc/model.mil", expectedBytes: 193_766),
        ModelFileSpec(relativePath: "cohere_decoder_cache_external_v4.mlmodelc/weights/weight.bin", expectedBytes: 167_981_120),
    ]

    public let rootModelDir: URL
    public let cohereModelDir: URL
    public let language: CohereAsrConfig.Language?
    public let transcriptMode: CohereAsrConfig.TranscriptMode

    private let pipeline = CoherePipeline()
    private var loadedModels: CoherePipeline.LoadedModels?
    private var loadingTask: Task<CoherePipeline.LoadedModels, Error>?
    private var downloading = false
    private var loading = false
    private var gotBytes: Int64 = 0
    private var totalBytes: Int64 = 0
    private var lastError: String?
    private var activeStreams = 0

    public init(
        modelDir: String,
        language: CohereAsrConfig.Language? = nil,
        transcriptMode: CohereAsrConfig.TranscriptMode = .clean
    ) {
        self.rootModelDir = URL(fileURLWithPath: modelDir, isDirectory: true)
        self.cohereModelDir = self.rootModelDir.appendingPathComponent(Self.modelSubdir, isDirectory: true)
        self.language = language
        self.transcriptMode = transcriptMode
    }

    public static func isInstalled(in rootDir: URL) -> Bool {
        let dir = rootDir.appendingPathComponent(Self.modelSubdir, isDirectory: true)
        let fm = FileManager.default
        for spec in Self.requiredFiles {
            let path = dir.appendingPathComponent(spec.relativePath).path
            guard let attrs = try? fm.attributesOfItem(atPath: path),
                  let size = attrs[.size] as? NSNumber,
                  size.int64Value > 0
            else {
                return false
            }
        }
        return true
    }

    public func status() async -> VoiceStatus {
        let installed = Self.isInstalled(in: rootModelDir)
        return VoiceStatus(
            available: true,
            installed: installed,
            downloading: downloading,
            gotBytes: gotBytes,
            totalBytes: totalBytes,
            loading: loading && !downloading,
            ready: loadedModels != nil,
            activeStreams: activeStreams,
            error: lastError,
            modelDir: rootModelDir.path,
            sizeMB: Self.modelSizeMB,
            engine: Self.engineID,
            modelName: Self.modelDisplayName,
            languages: Self.supportedLanguageCodes,
            supportsTranscriptMode: true
        )
    }

    public func warm() async {
        if loadedModels != nil || loadingTask != nil {
            return
        }
        let task = makeLoadTask()
        loadingTask = task
        Task {
            do {
                _ = try await task.value
            } catch {
                logVoice("event=warm_failed err=\(error.localizedDescription)")
            }
        }
    }

    public func unload() async -> HelperUnloadResponse {
        if activeStreams > 0 || loadingTask != nil {
            let st = await status()
            return HelperUnloadResponse(released: false, status: st)
        }
        let hadModels = loadedModels != nil
        loadedModels = nil
        if hadModels {
            logVoice("event=model_unloaded engine=cohere_v2_nano_coreml")
        }
        let st = await status()
        return HelperUnloadResponse(released: hadModels, status: st)
    }

    public func ensureModels() async throws -> CoherePipeline.LoadedModels {
        if let models = loadedModels {
            return models
        }
        if let existing = loadingTask {
            return try await existing.value
        }
        let task = makeLoadTask()
        loadingTask = task
        return try await task.value
    }

    public func transcribe(samples: [Float]) async throws -> String {
        if samples.isEmpty { return "" }
        activeStreams += 1
        defer { activeStreams -= 1 }
        let models = try await ensureModels()
        let started = ContinuousClock.now
        let result = try await pipeline.transcribeLong(
            audio: samples,
            models: models,
            language: language,
            transcriptMode: transcriptMode
        )
        let elapsedMs = Int(started.duration(to: .now).components.seconds * 1000)
            + Int(started.duration(to: .now).components.attoseconds / 1_000_000_000_000_000)
        logVoice(
            "event=transcribe engine=cohere_v2_nano_coreml audio_s=\(String(format: "%.1f", Double(samples.count) / Double(AudioPCM.sampleRate))) decode_ms=\(elapsedMs) mode=\(transcriptMode.rawValue) lang=\(language?.rawValue ?? "auto")"
        )
        return result.text.trimmingCharacters(in: .whitespacesAndNewlines)
    }

    /// Single-window decode (<= 35 s) used for rolling live partials and short utterances.
    public func transcribeWindow(
        samples: [Float],
        language overrideLanguage: CohereAsrConfig.Language?? = nil,
        transcriptMode overrideMode: CohereAsrConfig.TranscriptMode? = nil
    ) async throws -> String {
        if samples.isEmpty { return "" }
        let models = try await ensureModels()
        let effectiveLanguage = overrideLanguage ?? self.language
        let effectiveMode = overrideMode ?? self.transcriptMode
        let result: CoherePipeline.TranscriptionResult
        if samples.count <= CohereAsrConfig.maxSamples {
            result = try await pipeline.transcribe(
                audio: samples,
                models: models,
                language: effectiveLanguage,
                transcriptMode: effectiveMode
            )
        } else {
            result = try await pipeline.transcribeLong(
                audio: samples,
                models: models,
                language: effectiveLanguage,
                transcriptMode: effectiveMode
            )
        }
        return result.text.trimmingCharacters(in: .whitespacesAndNewlines)
    }

    public func beginStreamSession(options: StreamOptions) async -> any VoiceStreamHandler {
        activeStreams += 1
        let active = activeStreams
        let resolvedLanguage = resolveLanguage(options.language)
        let resolvedMode = resolveTranscriptMode(options.mode)
        logVoice(
            "event=stream_opened engine=\(Self.engineID) active=\(active) mode=\(resolvedMode.rawValue) lang=\(resolvedLanguage?.rawValue ?? "auto")"
        )
        return RollingStreamSession(manager: self, language: resolvedLanguage, transcriptMode: resolvedMode)
    }

    private func resolveLanguage(_ raw: String?) -> CohereAsrConfig.Language? {
        guard let raw, !raw.isEmpty, raw != "auto" else {
            return nil
        }
        if let parsed = CohereAsrConfig.Language(rawValue: raw) {
            return parsed
        }
        logVoice("event=stream_option_fallback field=language raw=\(raw) reason=unsupported_language")
        return language
    }

    private func resolveTranscriptMode(_ raw: String?) -> CohereAsrConfig.TranscriptMode {
        guard let raw, !raw.isEmpty else {
            return transcriptMode
        }
        if let parsed = CohereAsrConfig.TranscriptMode(rawValue: raw) {
            return parsed
        }
        logVoice("event=stream_option_fallback field=mode raw=\(raw) reason=unsupported_mode")
        return transcriptMode
    }

    internal func finishStreamSession() {
        activeStreams = max(0, activeStreams - 1)
    }

    private func makeLoadTask() -> Task<CoherePipeline.LoadedModels, Error> {
        loading = true
        lastError = nil
        return Task { [weak self] in
            guard let self else { throw CancellationError() }
            do {
                try await self.downloadMissingFiles()
                let loadStart = ContinuousClock.now
                let models = try await CoherePipeline.loadModels(
                    encoderDir: self.cohereModelDir,
                    decoderDir: self.cohereModelDir,
                    vocabDir: self.cohereModelDir,
                    model: .transcribe2Nano,
                    wordTimestamps: false
                )
                let elapsed = loadStart.duration(to: .now)
                let loadMs = Int(elapsed.components.seconds * 1000)
                    + Int(elapsed.components.attoseconds / 1_000_000_000_000_000)
                await self.finishLoad(models: models, error: nil)
                logVoice("event=model_loaded engine=cohere_v2_nano_coreml load_ms=\(loadMs) mode=\(self.transcriptMode.rawValue) lang=\(self.language?.rawValue ?? "auto")")
                return models
            } catch {
                await self.finishLoad(models: nil, error: error)
                throw error
            }
        }
    }

    private func finishLoad(models: CoherePipeline.LoadedModels?, error: Error?) {
        loading = false
        downloading = false
        loadingTask = nil
        if let models {
            loadedModels = models
            lastError = nil
        } else if let error {
            lastError = error.localizedDescription
        }
    }

    private func updateDownloadProgress(got: Int64, total: Int64, active: Bool) {
        downloading = active
        gotBytes = got
        totalBytes = total
    }

    private static func missingFiles(in dir: URL) -> [ModelFileSpec] {
        let fm = FileManager.default
        return Self.requiredFiles.filter { spec in
            let path = dir.appendingPathComponent(spec.relativePath).path
            guard let attrs = try? fm.attributesOfItem(atPath: path),
                  let size = attrs[.size] as? NSNumber,
                  size.int64Value > 0
            else {
                return true
            }
            return false
        }
    }

    private func downloadMissingFiles() async throws {
        let missing = Self.missingFiles(in: cohereModelDir)
        if missing.isEmpty {
            updateDownloadProgress(got: 0, total: 0, active: false)
            return
        }

        let totalExpected = missing.reduce(Int64(0)) { $0 + $1.expectedBytes }
        updateDownloadProgress(got: 0, total: totalExpected, active: true)
        logVoice("event=model_download_start engine=cohere_v2_nano_coreml files=\(missing.count) bytes=\(totalExpected)")

        let sessionConfig = URLSessionConfiguration.ephemeral
        sessionConfig.timeoutIntervalForRequest = 60
        sessionConfig.timeoutIntervalForResource = 1800
        let session = URLSession(configuration: sessionConfig)
        defer { session.invalidateAndCancel() }

        var completedBytes: Int64 = 0
        for spec in missing {
            let destURL = cohereModelDir.appendingPathComponent(spec.relativePath)
            try FileManager.default.createDirectory(at: destURL.deletingLastPathComponent(), withIntermediateDirectories: true)

            guard let remoteURL = URL(string: Self.baseDownloadURL + spec.relativePath) else {
                throw NSError(domain: "VoiceHelper", code: 1, userInfo: [NSLocalizedDescriptionKey: "Invalid model URL for \(spec.relativePath)"])
            }

            let partURL = destURL.appendingPathExtension("part.\(UUID().uuidString)")
            defer { try? FileManager.default.removeItem(at: partURL) }

            var request = URLRequest(url: remoteURL)
            request.setValue("AgentWorks-VoiceHelper/1.0", forHTTPHeaderField: "User-Agent")

            let (bytesStream, response) = try await session.bytes(for: request)
            guard let http = response as? HTTPURLResponse, (200...299).contains(http.statusCode) else {
                let status = (response as? HTTPURLResponse)?.statusCode ?? -1
                throw NSError(domain: "VoiceHelper", code: status, userInfo: [NSLocalizedDescriptionKey: "Download failed for \(spec.relativePath) (HTTP \(status))"])
            }

            FileManager.default.createFile(atPath: partURL.path, contents: nil)
            let handle = try FileHandle(forWritingTo: partURL)
            defer { try? handle.close() }

            var fileBytes: Int64 = 0
            var buffer = Data()
            buffer.reserveCapacity(256 * 1024)
            var lastReported = completedBytes

            for try await byte in bytesStream {
                buffer.append(byte)
                if buffer.count >= 256 * 1024 {
                    try handle.write(contentsOf: buffer)
                    fileBytes += Int64(buffer.count)
                    buffer.removeAll(keepingCapacity: true)
                    let currentGot = completedBytes + fileBytes
                    if currentGot - lastReported >= 512 * 1024 {
                        lastReported = currentGot
                        updateDownloadProgress(got: currentGot, total: max(totalExpected, currentGot), active: true)
                    }
                }
            }
            if !buffer.isEmpty {
                try handle.write(contentsOf: buffer)
                fileBytes += Int64(buffer.count)
            }
            try handle.close()

            guard fileBytes > 0 else {
                throw NSError(domain: "VoiceHelper", code: 2, userInfo: [NSLocalizedDescriptionKey: "Downloaded empty file for \(spec.relativePath)"])
            }

            if FileManager.default.fileExists(atPath: destURL.path) {
                try FileManager.default.removeItem(at: destURL)
            }
            try FileManager.default.moveItem(at: partURL, to: destURL)
            completedBytes += fileBytes
            updateDownloadProgress(got: completedBytes, total: max(totalExpected, completedBytes), active: true)
        }

        updateDownloadProgress(got: completedBytes, total: completedBytes, active: false)
        logVoice("event=model_download_done engine=cohere_v2_nano_coreml bytes=\(completedBytes)")
    }
}

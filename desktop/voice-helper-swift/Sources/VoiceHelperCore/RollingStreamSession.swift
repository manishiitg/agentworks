import FluidAudio
import Foundation

/// Runs one live WebSocket dictation session against `CohereModelManager` using
/// rolling-window re-decoding, pause-based utterance endpointing, and quiet-point
/// splitting past 30 s so every final segment matches offline accuracy.
public actor RollingStreamSession: VoiceStreamHandler {
    internal static let speechRMSThreshold: Float = 0.004
    internal static let maxPreRollSamples: Int = AudioPCM.sampleRate // 1.0 s
    private static let partialIntervalSamples: Int = Int(0.9 * Double(AudioPCM.sampleRate))
    private static let minPartialAudioSamples: Int = Int(0.45 * Double(AudioPCM.sampleRate))
    private static let pauseCommitSamples: Int = Int(1.2 * Double(AudioPCM.sampleRate))
    private static let maxUtteranceSamples: Int = 30 * AudioPCM.sampleRate

    internal typealias WindowTranscriber = @Sendable (
        [Float],
        CohereAsrConfig.Language?,
        CohereAsrConfig.TranscriptMode
    ) async throws -> String

    private let transcribeWindowFn: WindowTranscriber
    private let onCloseFn: @Sendable () async -> Void
    private let language: CohereAsrConfig.Language?
    private let transcriptMode: CohereAsrConfig.TranscriptMode
    private let openedAt = ContinuousClock.now

    private var openSamples: [Float] = []
    private var hasSpeechInOpen = false
    private var trailingSilenceSamples = 0
    private var samplesSinceLastPartial = 0
    private var audioChunks = 0
    private var totalSamples = 0
    private var droppedPreRollSamples = 0
    private var loggedFirstSpeech = false
    private var lastPartialText = ""
    private var closed = false

    private var inFlightPartial: Task<Void, Never>?

    public init(
        manager: CohereModelManager,
        language: CohereAsrConfig.Language? = nil,
        transcriptMode: CohereAsrConfig.TranscriptMode = .clean
    ) {
        self.transcribeWindowFn = { samples, lang, mode in
            try await manager.transcribeWindow(
                samples: samples,
                language: .some(lang),
                transcriptMode: mode
            )
        }
        self.onCloseFn = {
            await manager.finishStreamSession()
        }
        self.language = language
        self.transcriptMode = transcriptMode
    }

    internal init(
        transcribeWindow: @escaping WindowTranscriber,
        onClose: @escaping @Sendable () async -> Void = {},
        language: CohereAsrConfig.Language? = nil,
        transcriptMode: CohereAsrConfig.TranscriptMode = .clean
    ) {
        self.transcribeWindowFn = transcribeWindow
        self.onCloseFn = onClose
        self.language = language
        self.transcriptMode = transcriptMode
    }

    private func elapsedMsSinceOpen() -> Int {
        let elapsed = openedAt.duration(to: .now)
        return Int(elapsed.components.seconds * 1000)
            + Int(elapsed.components.attoseconds / 1_000_000_000_000_000)
    }

    public func accept(pcm16: Data, emit: @escaping @Sendable (StreamMessage) -> Void) async {
        if closed { return }
        let samples = AudioPCM.decodePCM16LE(pcm16)
        if samples.isEmpty { return }

        audioChunks += 1
        totalSamples += samples.count
        let chunkRMS = AudioPCM.rms(samples)

        if audioChunks == 1 {
            logVoice("event=first_audio_chunk samples=\(samples.count) rms=\(String(format: "%.4f", chunkRMS)) first_chunk_ms=\(elapsedMsSinceOpen())")
        } else if audioChunks % 50 == 0 {
            let audioSec = Double(totalSamples) / Double(AudioPCM.sampleRate)
            logVoice("event=audio_progress chunks=\(audioChunks) audio_s=\(String(format: "%.1f", audioSec)) rms=\(String(format: "%.4f", chunkRMS))")
        }

        let isSpeech = chunkRMS >= Self.speechRMSThreshold
        if isSpeech {
            if !hasSpeechInOpen && !loggedFirstSpeech {
                loggedFirstSpeech = true
                let preRollSec = Double(openSamples.count) / Double(AudioPCM.sampleRate)
                let droppedSec = Double(droppedPreRollSamples) / Double(AudioPCM.sampleRate)
                logVoice(
                    "event=speech_started chunk=\(audioChunks) speech_ms=\(elapsedMsSinceOpen()) rms=\(String(format: "%.4f", chunkRMS)) preroll_s=\(String(format: "%.2f", preRollSec)) dropped_preroll_s=\(String(format: "%.2f", droppedSec))"
                )
            }
            hasSpeechInOpen = true
            trailingSilenceSamples = 0
        } else if hasSpeechInOpen {
            trailingSilenceSamples += samples.count
        }

        if hasSpeechInOpen {
            openSamples.append(contentsOf: samples)
            samplesSinceLastPartial += samples.count
        } else {
            // Keep up to 1.0 s of pre-roll so soft opening words aren't clipped
            // while CoreAudio AGC or quiet consonants ramp up.
            openSamples.append(contentsOf: samples)
            if openSamples.count > Self.maxPreRollSamples {
                let overflow = openSamples.count - Self.maxPreRollSamples
                openSamples.removeFirst(overflow)
                droppedPreRollSamples += overflow
            }
            return
        }

        // Case 1: Speaker paused long enough to commit the utterance.
        if trailingSilenceSamples >= Self.pauseCommitSamples {
            await commitOpenUtterance(splitAtQuietPoint: false, emit: emit)
            return
        }

        // Case 2: Utterance reached 30 s — split at the quietest 100 ms in the last 5 s
        // so we stay safely inside Cohere's 35 s window without chopping a word.
        if openSamples.count >= Self.maxUtteranceSamples {
            await commitOpenUtterance(splitAtQuietPoint: true, emit: emit)
            return
        }

        // Case 3: Rolling partial update while speaking (never overlapping decodes).
        if inFlightPartial == nil,
           openSamples.count >= Self.minPartialAudioSamples,
           samplesSinceLastPartial >= Self.partialIntervalSamples
        {
            samplesSinceLastPartial = 0
            let snapshot = openSamples
            inFlightPartial = Task { [weak self] in
                guard let self else { return }
                await self.runPartialDecode(snapshot: snapshot, emit: emit)
            }
        }
    }

    public func finish() async -> StreamMessage {
        if let partialTask = inFlightPartial {
            await partialTask.value
            inFlightPartial = nil
        }

        guard hasSpeechInOpen, !openSamples.isEmpty else {
            resetOpenUtterance(keeping: [])
            return StreamMessage(type: "final", text: "", endOfUtterance: true)
        }

        let audio = openSamples
        resetOpenUtterance(keeping: [])

        do {
            let started = ContinuousClock.now
            let text = try await transcribeWindowFn(audio, language, transcriptMode)
            let elapsed = started.duration(to: .now)
            let ms = Int(elapsed.components.seconds * 1000)
                + Int(elapsed.components.attoseconds / 1_000_000_000_000_000)
            logVoice("event=stream_finish audio_s=\(String(format: "%.1f", Double(audio.count) / Double(AudioPCM.sampleRate))) decode_ms=\(ms) empty=\(text.isEmpty)")
            return StreamMessage(type: "final", text: text, endOfUtterance: true)
        } catch {
            logVoice("event=stream_finish_error err=\(error.localizedDescription)")
            return StreamMessage(type: "error", text: "", error: error.localizedDescription)
        }
    }

    public func close() async {
        if closed { return }
        closed = true
        inFlightPartial?.cancel()
        inFlightPartial = nil
        let wall = openedAt.duration(to: .now)
        let wallSec = Double(wall.components.seconds) + Double(wall.components.attoseconds) / 1e18
        let audioSec = Double(totalSamples) / Double(AudioPCM.sampleRate)
        logVoice("event=stream_closed chunks=\(audioChunks) audio_s=\(String(format: "%.1f", audioSec)) wall_s=\(String(format: "%.1f", wallSec))")
        await onCloseFn()
    }

    private func runPartialDecode(snapshot: [Float], emit: @escaping @Sendable (StreamMessage) -> Void) async {
        defer { inFlightPartial = nil }
        if closed || Task.isCancelled { return }
        do {
            let text = try await transcribeWindowFn(snapshot, language, transcriptMode)
            if closed || Task.isCancelled { return }
            if !text.isEmpty && text != lastPartialText {
                lastPartialText = text
                emit(StreamMessage(type: "partial", text: text))
            }
        } catch {
            if !Task.isCancelled {
                logVoice("event=partial_decode_error err=\(error.localizedDescription)")
            }
        }
    }

    private func commitOpenUtterance(splitAtQuietPoint: Bool, emit: @escaping @Sendable (StreamMessage) -> Void) async {
        if let partialTask = inFlightPartial {
            await partialTask.value
            inFlightPartial = nil
        }

        let head: [Float]
        let tail: [Float]
        if splitAtQuietPoint {
            let splitIdx = AudioPCM.quietestSplitIndex(in: openSamples)
            head = Array(openSamples.prefix(splitIdx))
            tail = Array(openSamples.suffix(from: splitIdx))
        } else {
            head = openSamples
            tail = []
        }

        resetOpenUtterance(keeping: tail)
        if !tail.isEmpty && AudioPCM.rms(tail) >= Self.speechRMSThreshold {
            hasSpeechInOpen = true
        }

        guard !head.isEmpty else { return }
        do {
            let text = try await transcribeWindowFn(head, language, transcriptMode)
            if !text.isEmpty {
                emit(StreamMessage(type: "final", text: text, endOfUtterance: true))
            }
        } catch {
            logVoice("event=utterance_commit_error err=\(error.localizedDescription)")
            emit(StreamMessage(type: "error", text: "", error: error.localizedDescription))
        }
    }

    private func resetOpenUtterance(keeping tail: [Float]) {
        openSamples = tail
        hasSpeechInOpen = false
        trailingSilenceSamples = 0
        samplesSinceLastPartial = 0
        lastPartialText = ""
    }
}

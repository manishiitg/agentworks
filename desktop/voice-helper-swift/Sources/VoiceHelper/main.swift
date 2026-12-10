import Darwin
import FluidAudio
import Foundation
import VoiceHelperCore

struct CLIConfig {
    var modelDir: String
    var stdinAuth: Bool = false
    var showHelp: Bool = false
    var language: CohereAsrConfig.Language? = nil
    var transcriptMode: CohereAsrConfig.TranscriptMode = .clean
}

func defaultModelDir() -> String {
    if let env = ProcessInfo.processInfo.environment["AGENTWORKS_VOICE_MODEL_DIR"],
       !env.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty
    {
        return env.trimmingCharacters(in: .whitespacesAndNewlines)
    }
    let cacheBase = FileManager.default.urls(for: .cachesDirectory, in: .userDomainMask).first
        ?? URL(fileURLWithPath: NSTemporaryDirectory(), isDirectory: true)
    return cacheBase
        .appendingPathComponent("agentworks", isDirectory: true)
        .appendingPathComponent("voice-models", isDirectory: true)
        .path
}

func parseArgs(_ args: [String]) throws -> CLIConfig {
    var cfg = CLIConfig(modelDir: defaultModelDir())

    if let envLang = ProcessInfo.processInfo.environment["AGENTWORKS_VOICE_LANGUAGE"]?.trimmingCharacters(in: .whitespacesAndNewlines).lowercased(),
       !envLang.isEmpty, envLang != "auto"
    {
        cfg.language = CohereAsrConfig.Language(rawValue: envLang)
    }
    if let envMode = ProcessInfo.processInfo.environment["AGENTWORKS_VOICE_TRANSCRIPT_MODE"]?.trimmingCharacters(in: .whitespacesAndNewlines).lowercased(),
       let mode = CohereAsrConfig.TranscriptMode(rawValue: envMode)
    {
        cfg.transcriptMode = mode
    }

    var i = 1
    while i < args.count {
        let arg = args[i]
        switch arg {
        case "--help", "-h":
            cfg.showHelp = true
        case "--stdin-auth":
            cfg.stdinAuth = true
        case "--model-dir":
            i += 1
            guard i < args.count else {
                throw NSError(domain: "VoiceHelper", code: 2, userInfo: [NSLocalizedDescriptionKey: "missing value for --model-dir"])
            }
            cfg.modelDir = args[i]
        case "--language":
            i += 1
            guard i < args.count else {
                throw NSError(domain: "VoiceHelper", code: 2, userInfo: [NSLocalizedDescriptionKey: "missing value for --language"])
            }
            let val = args[i].trimmingCharacters(in: .whitespacesAndNewlines).lowercased()
            if val == "auto" {
                cfg.language = nil
            } else if let lang = CohereAsrConfig.Language(rawValue: val) {
                cfg.language = lang
            } else {
                throw NSError(domain: "VoiceHelper", code: 2, userInfo: [NSLocalizedDescriptionKey: "unsupported language: \(val)"])
            }
        case "--transcript-mode":
            i += 1
            guard i < args.count else {
                throw NSError(domain: "VoiceHelper", code: 2, userInfo: [NSLocalizedDescriptionKey: "missing value for --transcript-mode"])
            }
            let val = args[i].trimmingCharacters(in: .whitespacesAndNewlines).lowercased()
            guard let mode = CohereAsrConfig.TranscriptMode(rawValue: val) else {
                throw NSError(domain: "VoiceHelper", code: 2, userInfo: [NSLocalizedDescriptionKey: "unsupported transcript mode: \(val) (want clean or verbatim)"])
            }
            cfg.transcriptMode = mode
        default:
            if arg.hasPrefix("--model-dir=") {
                cfg.modelDir = String(arg.dropFirst("--model-dir=".count))
            } else if arg.hasPrefix("--language=") {
                let val = String(arg.dropFirst("--language=".count)).lowercased()
                cfg.language = (val == "auto") ? nil : CohereAsrConfig.Language(rawValue: val)
            } else if arg.hasPrefix("--transcript-mode=") {
                let val = String(arg.dropFirst("--transcript-mode=".count)).lowercased()
                if let mode = CohereAsrConfig.TranscriptMode(rawValue: val) {
                    cfg.transcriptMode = mode
                }
            } else {
                throw NSError(domain: "VoiceHelper", code: 2, userInfo: [NSLocalizedDescriptionKey: "unknown argument: \(arg)"])
            }
        }
        i += 1
    }
    return cfg
}

let usage = "Usage: voice-helper [--model-dir DIR] [--stdin-auth] [--language auto|en|...] [--transcript-mode clean|verbatim]\n"

let config: CLIConfig
do {
    config = try parseArgs(CommandLine.arguments)
} catch {
    if let data = ("\(error.localizedDescription)\n" + usage).data(using: .utf8) {
        FileHandle.standardError.write(data)
    }
    exit(2)
}

if config.showHelp {
    if let data = usage.data(using: .utf8) {
        FileHandle.standardError.write(data)
    }
    exit(0)
}

var authToken = ""
if config.stdinAuth {
    guard let line = readLine(strippingNewline: true) else {
        logVoice("event=startup_failed reason=empty_stdin_auth")
        exit(1)
    }
    authToken = line.trimmingCharacters(in: .whitespacesAndNewlines)
    if authToken.isEmpty {
        logVoice("event=startup_failed reason=empty_stdin_auth")
        exit(1)
    }
}

let manager = CohereModelManager(
    modelDir: config.modelDir,
    language: config.language,
    transcriptMode: config.transcriptMode
)

let server: LocalHTTPServer
do {
    server = try LocalHTTPServer(service: manager, token: authToken)
} catch {
    logVoice("event=startup_failed reason=listen_error err=\(error.localizedDescription)")
    exit(1)
}

let shutdownHandler: @Sendable () -> Void = {
    server.stop()
}

// Exit cleanly on SIGINT / SIGTERM.
signal(SIGINT, SIG_IGN)
signal(SIGTERM, SIG_IGN)
let sigintSource = DispatchSource.makeSignalSource(signal: SIGINT, queue: .global())
sigintSource.setEventHandler(handler: shutdownHandler)
sigintSource.resume()
let sigtermSource = DispatchSource.makeSignalSource(signal: SIGTERM, queue: .global())
sigtermSource.setEventHandler(handler: shutdownHandler)
sigtermSource.resume()

// Exit as soon as parent closes stdin (including parent crash).
if config.stdinAuth {
    DispatchQueue.global(qos: .utility).async {
        var buf = [UInt8](repeating: 0, count: 256)
        while Darwin.read(STDIN_FILENO, &buf, buf.count) > 0 {}
        shutdownHandler()
    }
}

logVoice("event=helper_started engine=cohere_v2_nano_coreml port=\(server.port) mode=\(config.transcriptMode.rawValue) lang=\(config.language?.rawValue ?? "auto")")

// Announce {"port":N} on stdout for HelperClient.
if let readyData = try? JSONEncoder().encode(HelperReadyMessage(port: server.port)),
   let readyLine = String(data: readyData, encoding: .utf8)
{
    fputs(readyLine + "\n", stdout)
    fflush(stdout)
}

server.run()
exit(0)

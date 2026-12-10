# Apple Silicon Core ML `voice-helper`

Standalone macOS (`arm64`, macOS 15+) speech-to-text helper implementing the
same authenticated localhost HTTP + WebSocket contract as
`agent_go/cmd/voice-helper` (`/status`, `/warm`, `/unload`, `/transcribe`,
`/stream`).

## Model & Engine

- **Engine:** [FluidInference/FluidAudio](https://github.com/FluidInference/FluidAudio) (Apache-2.0), running Core ML on Apple Neural Engine / CPU.
- **Model:** [FluidInference/cohere-transcribe-2.0-nano-coreml](https://huggingface.co/FluidInference/cohere-transcribe-2.0-nano-coreml) (`q8`: INT8 v3 encoder + FP16 v4 decoder, ~505 MB, Apache-2.0).
- **Modes:** `clean` transcript mode by default (strips filler words and disfluencies), automatic language detection across 14 languages (`en`, `fr`, `de`, `es`, `it`, `pt`, `nl`, `pl`, `el`, `zh`, `ja`, `ko`, `vi`, `ar`). Override with `--language` / `AGENTWORKS_VOICE_LANGUAGE` and `--transcript-mode` / `AGENTWORKS_VOICE_TRANSCRIPT_MODE`.

## Live Streaming

Because Cohere Transcribe 2.0 Nano is an offline encoder-decoder model,
`RollingStreamSession` re-decodes the active utterance every ~0.9 s for live
partials, commits utterances on ~1.2 s trailing silence (or at a quiet 100 ms
boundary near 30 s), and finalizes on `{"action":"finish"}`.

## Build & Fallback

Built automatically for macOS `arm64` by `scripts/build-darwin-voice-binary.sh`.
Set `AGENTWORKS_DARWIN_VOICE_BACKEND=sherpa` to build the Go `sherpa-onnx`
helper instead. Intel Macs (`amd64`) and Linux servers continue using
`sherpa-onnx`.

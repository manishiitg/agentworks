// swift-tools-version: 6.2
import PackageDescription

// Tools 6.2+ manifest opts out of FluidAudio's TTS, Diarizer, and
// NemoTextProcessing traits so the helper only compiles Core ML ASR.
let package = Package(
    name: "VoiceHelper",
    platforms: [
        .macOS(.v15),
    ],
    products: [
        .executable(name: "voice-helper", targets: ["VoiceHelper"]),
    ],
    dependencies: [
        .package(
            url: "https://github.com/FluidInference/FluidAudio.git",
            revision: "21da845be254c736aa7f02e68e0b5e129f8deb6f",
            traits: []
        ),
    ],
    targets: [
        .target(
            name: "VoiceHelperCore",
            dependencies: [
                .product(name: "FluidAudio", package: "FluidAudio"),
            ],
            path: "Sources/VoiceHelperCore"
        ),
        .executableTarget(
            name: "VoiceHelper",
            dependencies: [
                "VoiceHelperCore",
                .product(name: "FluidAudio", package: "FluidAudio"),
            ],
            path: "Sources/VoiceHelper"
        ),
        .testTarget(
            name: "VoiceHelperTests",
            dependencies: ["VoiceHelperCore"],
            path: "Tests/VoiceHelperTests"
        ),
    ]
)

type RuntimeCapabilityWindow = Window & {
  __APP_RUNTIME_CONFIG__?: {
    cdpEnabled?: boolean | string
    voiceVocabulary?: boolean
  }
}

// The backend bootstrap advertises installation capabilities.
export function isBrowserCDPEnabled(): boolean {
  if (typeof window === 'undefined') return false
  const value = (window as RuntimeCapabilityWindow).__APP_RUNTIME_CONFIG__?.cdpEnabled
  return value === true || value === 'true'
}

// Voice Vocabulary (#7978) is a local-only alpha: the backend sets this only
// when AGENTWORKS_VOICE_VOCABULARY=1 on a local installation.
export function isVoiceVocabularyEnabled(): boolean {
  if (typeof window === 'undefined') return false
  return (window as RuntimeCapabilityWindow).__APP_RUNTIME_CONFIG__?.voiceVocabulary === true
}

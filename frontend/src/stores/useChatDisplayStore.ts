import { create } from 'zustand'

const KEY = 'agentworks-show-thinking'
const VOICE_LANG_KEY = 'agentworks-voice-language'
const VOICE_MODE_KEY = 'agentworks-voice-transcript-mode'
const VOICE_TIP_DISMISSED_KEY = 'agentworks-voice-shortcut-tip-dismissed'
const VOICE_HOLD_SPACE_KEY = 'agentworks-voice-hold-space-empty'
const VOICE_AUTO_SEND_HOLD_KEY = 'agentworks-voice-auto-send-hold'
const VOICE_AUTO_SEND_PHONE_KEY = 'agentworks-voice-auto-send-phone'
const VOICE_BUSY_DELIVERY_KEY = 'agentworks-voice-busy-delivery'
const initial = () => { try { return localStorage.getItem(KEY) === 'true' } catch { return false } }

export type VoiceTranscriptMode = 'clean' | 'verbatim'
export type VoiceBusyDelivery = 'steer' | 'queue'

const initialVoiceLanguage = (): string => {
  try {
    const raw = localStorage.getItem(VOICE_LANG_KEY)?.trim().toLowerCase()
    return raw || 'auto'
  } catch {
    return 'auto'
  }
}

const initialVoiceTranscriptMode = (): VoiceTranscriptMode => {
  try {
    return localStorage.getItem(VOICE_MODE_KEY) === 'verbatim' ? 'verbatim' : 'clean'
  } catch {
    return 'clean'
  }
}

/** Device display preference only; never changes model effort or provider output. */
export const useChatDisplayStore = create<{
  showMicrophone: boolean
  setShowMicrophone: (show: boolean) => void
  voiceLanguage: string
  setVoiceLanguage: (language: string) => void
  voiceTranscriptMode: VoiceTranscriptMode
  setVoiceTranscriptMode: (mode: VoiceTranscriptMode) => void
  voiceShortcutTipDismissed: boolean
  dismissVoiceShortcutTip: () => void
  voiceHoldSpaceEmpty: boolean
  setVoiceHoldSpaceEmpty: (enabled: boolean) => void
  voiceAutoSendHold: boolean
  setVoiceAutoSendHold: (enabled: boolean) => void
  voiceAutoSendPhone: boolean
  setVoiceAutoSendPhone: (enabled: boolean) => void
  voiceBusyDelivery: VoiceBusyDelivery
  setVoiceBusyDelivery: (mode: VoiceBusyDelivery) => void
  showTools: boolean
  setShowTools: (show: boolean) => void
  showThinking: boolean
  setShowThinking: (show: boolean) => void
  showTurnRail: boolean
  setShowTurnRail: (show: boolean) => void
}>(set => ({
  showThinking: initial(),
  showMicrophone: (() => { try { return localStorage.getItem('agentworks-show-microphone') !== 'false' } catch { return true } })(),
  setShowMicrophone: showMicrophone => {
    try { localStorage.setItem('agentworks-show-microphone', String(showMicrophone)) } catch { /* Device display preference only. */ }
    set({ showMicrophone })
  },
  voiceLanguage: initialVoiceLanguage(),
  setVoiceLanguage: voiceLanguage => {
    const normalized = voiceLanguage.trim().toLowerCase() || 'auto'
    try { localStorage.setItem(VOICE_LANG_KEY, normalized) } catch { /* Device preference only. */ }
    set({ voiceLanguage: normalized })
  },
  voiceTranscriptMode: initialVoiceTranscriptMode(),
  setVoiceTranscriptMode: voiceTranscriptMode => {
    const normalized: VoiceTranscriptMode = voiceTranscriptMode === 'verbatim' ? 'verbatim' : 'clean'
    try { localStorage.setItem(VOICE_MODE_KEY, normalized) } catch { /* Device preference only. */ }
    set({ voiceTranscriptMode: normalized })
  },
  voiceShortcutTipDismissed: (() => { try { return localStorage.getItem(VOICE_TIP_DISMISSED_KEY) === 'true' } catch { return false } })(),
  dismissVoiceShortcutTip: () => {
    try { localStorage.setItem(VOICE_TIP_DISMISSED_KEY, 'true') } catch { /* Device preference only. */ }
    set({ voiceShortcutTipDismissed: true })
  },
  voiceHoldSpaceEmpty: (() => { try { return localStorage.getItem(VOICE_HOLD_SPACE_KEY) === 'true' } catch { return false } })(),
  setVoiceHoldSpaceEmpty: voiceHoldSpaceEmpty => {
    try { localStorage.setItem(VOICE_HOLD_SPACE_KEY, String(voiceHoldSpaceEmpty)) } catch { /* Device preference only. */ }
    set({ voiceHoldSpaceEmpty })
  },
  voiceAutoSendHold: (() => { try { return localStorage.getItem(VOICE_AUTO_SEND_HOLD_KEY) !== 'false' } catch { return true } })(),
  setVoiceAutoSendHold: voiceAutoSendHold => {
    try { localStorage.setItem(VOICE_AUTO_SEND_HOLD_KEY, String(voiceAutoSendHold)) } catch { /* Device preference only. */ }
    set({ voiceAutoSendHold })
  },
  voiceAutoSendPhone: (() => { try { return localStorage.getItem(VOICE_AUTO_SEND_PHONE_KEY) !== 'false' } catch { return true } })(),
  setVoiceAutoSendPhone: voiceAutoSendPhone => {
    try { localStorage.setItem(VOICE_AUTO_SEND_PHONE_KEY, String(voiceAutoSendPhone)) } catch { /* Device preference only. */ }
    set({ voiceAutoSendPhone })
  },
  voiceBusyDelivery: (() => { try { return localStorage.getItem(VOICE_BUSY_DELIVERY_KEY) === 'queue' ? 'queue' : 'steer' } catch { return 'steer' } })(),
  setVoiceBusyDelivery: voiceBusyDelivery => {
    const normalized: VoiceBusyDelivery = voiceBusyDelivery === 'queue' ? 'queue' : 'steer'
    try { localStorage.setItem(VOICE_BUSY_DELIVERY_KEY, normalized) } catch { /* Device preference only. */ }
    set({ voiceBusyDelivery: normalized })
  },
  showTools: (() => { try { return localStorage.getItem('agentworks-show-tools') === 'true' } catch { return false } })(),
  setShowTools: showTools => {
    try { localStorage.setItem('agentworks-show-tools', String(showTools)) } catch { /* Device preference only. */ }
    set({ showTools })
  },
  setShowThinking: showThinking => {
    try { localStorage.setItem(KEY, String(showThinking)) } catch { /* The current chat can still change. */ }
    set({ showThinking })
  },
  showTurnRail: (() => { try { return localStorage.getItem('agentworks-show-turn-rail') !== 'false' } catch { return true } })(),
  setShowTurnRail: showTurnRail => {
    try { localStorage.setItem('agentworks-show-turn-rail', String(showTurnRail)) } catch { /* Device preference only. */ }
    set({ showTurnRail })
  },
}))

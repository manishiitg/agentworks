import { getLocalApiBaseUrl, getAuthToken } from '../services/api'
import { useChatDisplayStore, type VoiceTranscriptMode } from '../stores/useChatDisplayStore'

export type VoiceStreamUrlOptions = {
  profileId?: string
  language?: string
  mode?: VoiceTranscriptMode
}

/** Builds the authenticated `/api/voice/stream` WebSocket URL with the user's
 *  current spoken-language and transcript-cleanup preferences attached. */
export function buildVoiceStreamUrl(options: VoiceStreamUrlOptions = {}): string {
  const store = useChatDisplayStore.getState()
  const language = (options.language ?? store.voiceLanguage).trim().toLowerCase()
  const mode = options.mode ?? store.voiceTranscriptMode
  const params = new URLSearchParams()
  if (options.profileId) params.set('profile_id', options.profileId)
  if (language && language !== 'auto') params.set('language', language)
  if (mode === 'clean' || mode === 'verbatim') params.set('mode', mode)
  const token = getAuthToken()
  if (token) params.set('token', token)
  // Dictation belongs to this device, never the project connection proxy.
  const httpBase = getLocalApiBaseUrl() || (typeof window !== 'undefined' ? window.location.origin : '')
  const query = params.toString()
  return `${httpBase.replace(/^http/i, 'ws')}/api/voice/stream${query ? `?${query}` : ''}`
}

import { getApiBaseUrl, getAuthToken } from '../services/api'
import { useChatDisplayStore, type VoiceTranscriptMode } from '../stores/useChatDisplayStore'
import { isVoiceVocabularyEnabled } from '../utils/runtimeCapabilities'

export type VoiceStreamUrlOptions = {
  profileId?: string
  language?: string
  mode?: VoiceTranscriptMode
  /** The open project ("Crew/<project>") whose Voice Vocabulary applies. */
  workspace?: string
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
  if (options.workspace && isVoiceVocabularyEnabled()) params.set('workspace', options.workspace)
  const token = getAuthToken()
  if (token) params.set('token', token)
  const httpBase = getApiBaseUrl() || (typeof window !== 'undefined' ? window.location.origin : '')
  const query = params.toString()
  return `${httpBase.replace(/^http/i, 'ws')}/api/voice/stream${query ? `?${query}` : ''}`
}

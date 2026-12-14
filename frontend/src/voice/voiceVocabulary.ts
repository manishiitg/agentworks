import { getApiBaseUrl, getAuthToken } from '../services/api'

// Voice Vocabulary (#7978, behind the voice_vocabulary feature flag): the app's calls to
// /api/voice/vocabulary. The server decides whether the feature is on (it
// suggests nothing and refuses changes while it is off), matches words in the
// voice stream, and judges which hand fixes are worth saving; the app only
// shows what it says and sends the person's clicks.

export type VoiceWordList = 'personal' | 'project'
export type VoiceWordSuggestion = { heard: string; term: string }
export type VoiceWordSuggestions = {
  suggestions: VoiceWordSuggestion[]
  project_workspace?: string
  can_save_project?: boolean
}
export type VoiceWordSource = 'chip' | 'sent_edit' | 'undo'

function headers(): HeadersInit {
  const token = getAuthToken()
  return { 'Content-Type': 'application/json', ...(token ? { Authorization: `Bearer ${token}` } : {}) }
}

async function change(body: Record<string, unknown>): Promise<{ ok: boolean; error?: string }> {
  try {
    const res = await fetch(`${getApiBaseUrl()}/api/voice/vocabulary`, { method: 'POST', headers: headers(), body: JSON.stringify(body) })
    const out = await res.json().catch(() => ({}))
    return res.ok ? { ok: true } : { ok: false, error: out?.error || "Couldn't save that. Try again." }
  } catch {
    return { ok: false, error: "Couldn't save that. Try again." }
  }
}

/** Saves "heard → term" so dictation spells it that way next time. */
export function saveVoiceWord(input: { list: VoiceWordList; workspace?: string; heard: string; term: string; source: VoiceWordSource }) {
  const soundsLike = input.heard.trim().toLowerCase() === input.term.trim().toLowerCase() ? [] : [input.heard.trim()]
  return change({ op: 'add', scope: input.list, workspace: input.workspace, words: [{ text: input.term.trim(), sounds_like: soundsLike }], source: input.source })
}

/** "Never change this": the heard words stay as heard from now on. */
export function keepVoicePhrase(phrase: string) {
  return change({ op: 'keep', phrase, source: 'undo' })
}

export function unkeepVoicePhrase(phrase: string) {
  return change({ op: 'unkeep', phrase, source: 'manual' })
}

/** The person closed a save prompt without saving (logged, nothing stored). */
export function dismissVoiceWordSuggestion(source: VoiceWordSource) {
  void change({ op: 'dismiss', source })
}

/** Spelling fixes in the person's edit of dictated text worth offering to save. */
export async function suggestVoiceWords(input: { before: string; after: string; workspace?: string; source: VoiceWordSource }): Promise<VoiceWordSuggestions> {
  try {
    const res = await fetch(`${getApiBaseUrl()}/api/voice/vocabulary/suggest`, { method: 'POST', headers: headers(), body: JSON.stringify(input) })
    if (!res.ok) return { suggestions: [] }
    const body = (await res.json()) as VoiceWordSuggestions
    return { ...body, suggestions: body?.suggestions ?? [] }
  } catch {
    return { suggestions: [] }
  }
}

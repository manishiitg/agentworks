import type { ChatTab } from '../stores/useChatStore'

const DRAFT_ONLY_CONFIG_KEYS = new Set(['inputText', 'composerRevision'])

/**
 * Returns true when two ChatTab snapshots are identical except for composer draft
 * fields (`config.inputText` and `config.composerRevision`). Used by ChatArea so
 * typing in ChatInput does not re-render the transcript on every keystroke (#7023).
 */
export function sameTabOutsideDraft(a: ChatTab | undefined, b: ChatTab | undefined): boolean {
  if (Object.is(a, b)) return true
  if (!a || !b) return false
  const aKeys = Object.keys(a) as Array<keyof ChatTab>
  const bKeys = Object.keys(b) as Array<keyof ChatTab>
  if (aKeys.length !== bKeys.length) return false
  for (const key of aKeys) {
    if (key === 'config') continue
    if (!Object.prototype.hasOwnProperty.call(b, key) || !Object.is(a[key], b[key])) return false
  }
  const aCfg = a.config
  const bCfg = b.config
  if (Object.is(aCfg, bCfg)) return true
  const aRecord = aCfg as unknown as Record<string, unknown>
  const bRecord = bCfg as unknown as Record<string, unknown>
  for (const key of Object.keys(aRecord)) {
    if (DRAFT_ONLY_CONFIG_KEYS.has(key)) continue
    if (!Object.is(aRecord[key], bRecord[key])) return false
  }
  for (const key of Object.keys(bRecord)) {
    if (DRAFT_ONLY_CONFIG_KEYS.has(key)) continue
    if (!Object.prototype.hasOwnProperty.call(aRecord, key) && bRecord[key] !== undefined) return false
  }
  return true
}

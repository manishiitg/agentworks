import { captureChatIdentity } from './chatIdentity'

// A draft isn't an installation or a dismissal. Keep this hint across composer
// remounts, but allow another attempt if the draft was abandoned.
const pending = new Map<string, number>()
const key = (project: string, id: string, digest: string) =>
  JSON.stringify([captureChatIdentity(), project, id, digest])

export function rememberPluginDraft(project: string, id: string, digest: string) {
  const now = Date.now()
  for (const [k, until] of pending) if (until <= now) pending.delete(k)
  pending.set(key(project, id, digest), now + 15 * 60_000)
  window.dispatchEvent(new Event('agentworks:plugin-drafted'))
}

export function hasPluginDraft(project: string, id: string, digest: string) {
  return (pending.get(key(project, id, digest)) ?? 0) > Date.now()
}

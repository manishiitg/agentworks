/** A specific work session requested from another project (e.g. mobile cross-project Needs you / Recently finished):
 * the target project opens first, and WorkChatTabs activates the exact session tab once its list is loaded. */
export type QueuedWorkSession = { projectId: string; sessionId: string; message?: string }

let queued: QueuedWorkSession | undefined

export function queueWorkSession(detail: QueuedWorkSession) {
  if (!detail.projectId || !detail.sessionId) return
  queued = detail
}

export function hasQueuedWorkSession(projectId?: string) {
  return Boolean(queued && (!projectId || queued.projectId === projectId))
}

export function takeQueuedWorkSession(projectId: string) {
  if (queued?.projectId !== projectId) return undefined
  const detail = queued
  queued = undefined
  return detail
}

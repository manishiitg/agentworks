/** A teammate's agent asked for from another project or top-bar pill: the project opens first, and its strip takes
 * this request once its list is read, so one click opens the agent without restoreWorkspaceChat snapping back. */
export type QueuedTeammateAgent = { projectId: string; key: string; owner?: string }

let queued: QueuedTeammateAgent | undefined

export function queueTeammateAgent(detail: QueuedTeammateAgent) {
  queued = detail
}

export function hasQueuedTeammateAgent(projectId?: string) {
  return Boolean(queued && (!projectId || queued.projectId === projectId))
}

export function retargetQueuedTeammateAgent(fromProjectId: string, toProjectId: string) {
  if (queued?.projectId === fromProjectId) queued = { ...queued, projectId: toProjectId }
}

export function queuedTeammateAgent(projectId: string) {
  return queued?.projectId === projectId ? queued : undefined
}

export function doneQueuedTeammateAgent(detail: QueuedTeammateAgent) {
  if (queued === detail) queued = undefined
}

import { useEffect, useRef, type MutableRefObject } from 'react'
import { liveFeed } from '../services/liveFeed'

/**
 * Whether a failed read is the server refusing this project (HTTP 403): the person can no longer open it, or is not
 * allowed to read this part of it. That answer does not change on its own, so a poller should stop asking.
 */
export function isProjectRefusal(cause: unknown): boolean {
  const status = (cause as { status?: number })?.status ?? (cause as { response?: { status?: number } })?.response?.status
  return status === 403
}

/**
 * Stops a project poller after a 403 until that project's access or Team changes (team health 15 Dec: watcher lists,
 * Team setups and workflows kept re-asking about projects the person had lost, one read a minute per project).
 *
 * Set `stopped.current = true` (or call `noteRefusal`) when a read is refused, and skip timer and focus reads while it
 * is true. A `crew_panel` live notice for the project, or `agentworks:team-updated` for it (or for every project), clears
 * it and calls `onResume` once. Nothing is cached: the next read after a resume goes to the server.
 */
export function useProjectRefusalStop(projectId: string | null | undefined, onResume: () => void, poller = 'poll'): {
  stopped: MutableRefObject<boolean>
  noteRefusal: (cause: unknown) => boolean
} {
  const stopped = useRef(false)
  const resume = useRef(onResume)
  resume.current = onResume
  const where = useRef({ projectId, poller })
  where.current = { projectId, poller }
  useEffect(() => {
    stopped.current = false
    if (!projectId) return
    const wake = (reason: string) => {
      if (!stopped.current) return
      stopped.current = false
      console.info('[PROJECT_POLL] event=resumed', { project: projectId, poller: where.current.poller, reason })
      resume.current()
    }
    const onTeamUpdated = (event: Event) => {
      const project = (event as CustomEvent<{ project?: string } | undefined>).detail?.project
      if (!project || project === projectId) wake('team_updated')
    }
    window.addEventListener('agentworks:team-updated', onTeamUpdated)
    const feed = liveFeed.forProject?.(projectId) ?? liveFeed
    const unsubscribe = feed.subscribe(['crew_panel'], null, () => wake('crew_panel'), projectId)
    return () => {
      window.removeEventListener('agentworks:team-updated', onTeamUpdated)
      unsubscribe()
    }
  }, [projectId])
  const noteRefusal = (cause: unknown) => {
    if (!isProjectRefusal(cause)) return false
    if (!stopped.current) console.info('[PROJECT_POLL] event=stopped_on_refusal', { project: where.current.projectId, poller: where.current.poller, status: 403 })
    stopped.current = true
    return true
  }
  return { stopped, noteRefusal }
}

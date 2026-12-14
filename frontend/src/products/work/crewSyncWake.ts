import { liveFeed } from '../../services/liveFeed'

/** A crew-sync reply changes only when the project's pair, asks or shared agents change; the server sends a
 * crew_panel notice for those (#8001). The fallback read only covers a live feed that missed a notice. */
export const CREW_SYNC_FALLBACK_MS = 60_000
const NOTICE_DEBOUNCE_MS = 1_000

/** Calls `reload` after a project-scoped crew_panel notice (one call per burst), when the live feed comes back,
 * when a hidden tab that missed a wake is shown again, and once a minute as a fallback. Replaces 5 s polling. */
export function wakeOnCrewSyncChange(projectId: string, reload: () => void, fallbackMs = CREW_SYNC_FALLBACK_MS): () => void {
  let debounce: number | undefined
  let missed = false
  const run = () => {
    if (document.hidden) {
      missed = true
      return
    }
    missed = false
    reload()
  }
  const wake = () => {
    if (debounce !== undefined) return
    debounce = window.setTimeout(() => { debounce = undefined; run() }, NOTICE_DEBOUNCE_MS)
  }
  const stopNotices = liveFeed.subscribe(['crew_panel'], null, wake, projectId)
  const feed = liveFeed.forProject(projectId)
  let status = feed.getStatus()
  const stopStatus = feed.onStatus(next => {
    if (next === 'live' && status !== 'live') wake()
    status = next
  })
  const onVisible = () => { if (!document.hidden && missed) run() }
  document.addEventListener('visibilitychange', onVisible)
  const timer = window.setInterval(run, fallbackMs)
  return () => {
    stopNotices()
    stopStatus()
    document.removeEventListener('visibilitychange', onVisible)
    window.clearInterval(timer)
    if (debounce !== undefined) window.clearTimeout(debounce)
  }
}

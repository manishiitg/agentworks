import { useCallback, useEffect, useState } from 'react'
import { useLiveRefetch } from '../../../hooks/useLiveRefetch'
import { BOTS_CHANGED_EVENT, readMadeBots, type MadeBot } from './botsApi'

/** The bots made from a project's own agents (#4545), read again whenever bots change: here, or anywhere else (an
 * agent's `bots set`, another tab), which the server announces as a project change. */
export function useProjectBots(projectId: string | null | undefined): MadeBot[] | null {
  const [state, setState] = useState<{ projectId: string; value: MadeBot[] } | null>(null)
  const [reads, setReads] = useState(0)
  const reload = useCallback(() => setReads(n => n + 1), [])
  useEffect(() => {
    if (!projectId) return
    let cancelled = false
    void readMadeBots(projectId).then(value => { if (!cancelled) setState({ projectId, value }) }).catch(() => { if (!cancelled) setState({ projectId, value: [] }) })
    return () => { cancelled = true }
  }, [projectId, reads])
  useEffect(() => {
    window.addEventListener(BOTS_CHANGED_EVENT, reload)
    return () => window.removeEventListener(BOTS_CHANGED_EVENT, reload)
  }, [reload])
  useLiveRefetch(reload, { kinds: ['crew_panel'], project: projectId, enabled: !!projectId, refreshOnFocus: true, fallbackMs: 0, safetyMs: 0, minIntervalMs: 3_000 })
  return state && state.projectId === projectId ? state.value : null
}

import { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import { WORKTREE_JOBS_CHANGED_EVENT, gitActionError, workspaceGitApi, type ProjectWorktreeJob } from '../../services/workspaceGit'

export type DevPreviewIndicator = 'running' | 'booting' | 'failed' | null

/**
 * Tracks active and recent repo-script jobs for a project so the Code pane can show a live
 * status dot on the Preview tab and surface loading/API errors honestly inside Preview (#4926).
 */
export function useDevPreviewJobs(workspacePath: string | undefined, enabled: boolean, previewActive: boolean) {
  const [jobs, setJobs] = useState<ProjectWorktreeJob[]>([])
  const [loading, setLoading] = useState(false)
  const [error, setError] = useState('')
  const loadedOnceRef = useRef(false)

  const refresh = useCallback(async () => {
    if (!enabled || !workspacePath) {
      setJobs([])
      setError('')
      setLoading(false)
      loadedOnceRef.current = false
      return
    }
    if (!loadedOnceRef.current) setLoading(true)
    try {
      const next = await workspaceGitApi.worktreeJobs(workspacePath)
      setJobs(next)
      setError('')
    } catch (err) {
      setJobs([])
      const message = gitActionError(err)
      setError(message && message !== 'Git could not do that.'
        ? message
        : err instanceof Error && err.message
          ? err.message
          : 'Could not check running dev servers.')
    } finally {
      setLoading(false)
      loadedOnceRef.current = true
    }
  }, [enabled, workspacePath])

  useEffect(() => {
    loadedOnceRef.current = false
    void refresh()
  }, [refresh])

  useEffect(() => {
    if (!enabled || !workspacePath) return
    const onChanged = () => { void refresh() }
    window.addEventListener(WORKTREE_JOBS_CHANGED_EVENT, onChanged)
    window.addEventListener('focus', onChanged)
    return () => {
      window.removeEventListener(WORKTREE_JOBS_CHANGED_EVENT, onChanged)
      window.removeEventListener('focus', onChanged)
    }
  }, [enabled, workspacePath, refresh])

  const serverJobs = useMemo(
    () => jobs.filter(j => j.background || Boolean(j.port)),
    [jobs],
  )
  const hasRunning = serverJobs.some(j => j.state === 'running')
  const hasBooting = serverJobs.some(j => j.state === 'running' && j.ready === false)
  const hasFailed = !hasRunning && serverJobs.some(j => j.state === 'failed')

  // Fast poll while booting or viewing Preview; gentle poll otherwise so agent-started servers appear.
  useEffect(() => {
    if (!enabled || !workspacePath) return
    const intervalMs = hasBooting || (previewActive && hasRunning) ? 2000 : hasRunning ? 8000 : 15000
    const timer = window.setInterval(() => {
      if (document.visibilityState !== 'hidden') void refresh()
    }, intervalMs)
    return () => window.clearInterval(timer)
  }, [enabled, workspacePath, hasBooting, hasRunning, previewActive, refresh])

  const indicator: DevPreviewIndicator = hasBooting
    ? 'booting'
    : hasRunning
      ? 'running'
      : hasFailed
        ? 'failed'
        : null

  return {
    jobs,
    serverJobs,
    loading,
    error,
    indicator,
    showPreviewTab: enabled,
    refresh,
  }
}

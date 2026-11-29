import { useCallback, useEffect, useMemo, useState } from 'react'
import { WORKTREE_JOBS_CHANGED_EVENT, workspaceGitApi, type ProjectWorktreeJob } from '../../services/workspaceGit'

export type DevPreviewIndicator = 'running' | 'booting' | 'failed' | null

/**
 * Tracks active and recent repo-script jobs for a local project so the Code pane can show the
 * Preview tab on-demand (hidden at rest, visible as soon as a dev server starts or crashes).
 */
export function useDevPreviewJobs(workspacePath: string | undefined, enabled: boolean, previewActive: boolean) {
  const [jobs, setJobs] = useState<ProjectWorktreeJob[]>([])

  const refresh = useCallback(async () => {
    if (!enabled || !workspacePath) {
      setJobs([])
      return
    }
    try {
      const next = await workspaceGitApi.worktreeJobs(workspacePath)
      setJobs(next)
    } catch {
      // Remote project or no access: stay quiet and keep Preview hidden.
      setJobs([])
    }
  }, [enabled, workspacePath])

  useEffect(() => {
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
    indicator,
    showPreviewTab: indicator !== null || previewActive,
    refresh,
  }
}

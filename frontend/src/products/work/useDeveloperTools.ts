import { useCallback, useEffect, useRef, useState } from 'react'
import type { DeveloperToolsMode } from '../../services/api-types'
import {
  DEVELOPER_TOOLS_CHANGED_EVENT,
  OPEN_DEV_PREVIEW_EVENT,
  VERSION_HISTORY_CHANGED_EVENT,
  WORKTREE_JOBS_CHANGED_EVENT,
  workspaceGitApi,
  type DeveloperToolsStatus,
} from '../../services/workspaceGit'

export interface DeveloperToolsState {
  mode: DeveloperToolsMode
  active: boolean
  loading: boolean
  status: DeveloperToolsStatus | null
  refresh: () => Promise<void>
}

export function resolveDeveloperToolsActive(
  mode: DeveloperToolsMode,
  detected: boolean | undefined,
): boolean {
  if (mode === 'on') return true
  if (mode === 'off') return false
  return detected === true
}

/**
 * Resolves per-project Developer tools visibility (Terminal, Preview, Repositories settings).
 * In "auto" mode, asks the backend whether the workspace has a full Git repo, code markers,
 * or a running dev server (#4970).
 */
export function useDeveloperTools(
  workspacePath: string | undefined,
  setting: DeveloperToolsMode | undefined,
  enabled: boolean,
): DeveloperToolsState {
  const mode: DeveloperToolsMode = setting === 'on' || setting === 'off' ? setting : 'auto'
  const [status, setStatus] = useState<DeveloperToolsStatus | null>(null)
  const [loading, setLoading] = useState(false)
  const abortRef = useRef<AbortController | null>(null)

  const refresh = useCallback(async () => {
    abortRef.current?.abort()
    if (!enabled || !workspacePath) {
      setStatus(null)
      setLoading(false)
      return
    }
    const controller = new AbortController()
    abortRef.current = controller
    setLoading(true)
    try {
      const next = await workspaceGitApi.developerToolsStatus(workspacePath, controller.signal)
      if (!controller.signal.aborted) {
        setStatus(next)
      }
    } catch {
      if (!controller.signal.aborted) {
        setStatus(prev => prev)
      }
    } finally {
      if (!controller.signal.aborted) {
        setLoading(false)
      }
    }
  }, [enabled, workspacePath])

  useEffect(() => {
    setStatus(null)
    void refresh()
    return () => {
      abortRef.current?.abort()
    }
  }, [refresh])

  useEffect(() => {
    if (!enabled || !workspacePath) return
    const onRefresh = () => { void refresh() }
    window.addEventListener(VERSION_HISTORY_CHANGED_EVENT, onRefresh)
    window.addEventListener(WORKTREE_JOBS_CHANGED_EVENT, onRefresh)
    window.addEventListener(OPEN_DEV_PREVIEW_EVENT, onRefresh)
    window.addEventListener(DEVELOPER_TOOLS_CHANGED_EVENT, onRefresh)
    return () => {
      window.removeEventListener(VERSION_HISTORY_CHANGED_EVENT, onRefresh)
      window.removeEventListener(WORKTREE_JOBS_CHANGED_EVENT, onRefresh)
      window.removeEventListener(OPEN_DEV_PREVIEW_EVENT, onRefresh)
      window.removeEventListener(DEVELOPER_TOOLS_CHANGED_EVENT, onRefresh)
    }
  }, [enabled, workspacePath, refresh])

  return {
    mode,
    active: resolveDeveloperToolsActive(mode, status?.detected),
    loading: mode === 'auto' && loading && status === null,
    status,
    refresh,
  }
}

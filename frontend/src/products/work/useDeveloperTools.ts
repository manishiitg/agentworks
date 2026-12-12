import { createContext, useCallback, useContext, useEffect, useRef, useState } from 'react'
import type { DeveloperToolsMode, UserExperienceMode } from '../../services/api-types'
import { useAuthStore } from '../../stores/useAuthStore'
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
  profileMode: UserExperienceMode
  active: boolean
  loading: boolean
  status: DeveloperToolsStatus | null
  refresh: () => Promise<void>
}

/**
 * Provides the active project's resolved Developer mode to descendant chat, header,
 * sidebar, and right-pane components (#6607). Null outside WorkSurface so global
 * chrome falls back to the signed-in user's profile preference (defaulting to true
 * when unset for backwards compatibility).
 */
export const DeveloperModeContext = createContext<boolean | null>(null)

export function normalizeUserExperienceMode(value: unknown): UserExperienceMode {
  return value === 'standard' || value === 'developer' ? value : ''
}

export function useProfileExperienceMode(): UserExperienceMode {
  return useAuthStore(state => normalizeUserExperienceMode(state.user?.experience_mode || state.experienceMode))
}

export function useDeveloperMode(): boolean {
  const fromProject = useContext(DeveloperModeContext)
  const profileMode = useProfileExperienceMode()
  if (fromProject !== null) return fromProject
  return profileMode !== 'standard'
}

export function resolveDeveloperToolsActive(
  mode: DeveloperToolsMode,
  detected: boolean | undefined,
  profileMode: UserExperienceMode = '',
): boolean {
  // User profile mode "standard" keeps a non-developer in Standard mode across all projects,
  // including shared Git repositories (#6607). They can switch anytime in Profile settings.
  if (profileMode === 'standard') return false
  // User profile mode "developer" defaults to Developer mode everywhere unless a specific
  // project was explicitly marked Standard ("off").
  if (profileMode === 'developer') return mode !== 'off'
  if (mode === 'on') return true
  if (mode === 'off') return false
  return detected === true
}

/**
 * Resolves Developer vs Standard mode visibility, combining the user's own Profile mode
 * (`user.experience_mode`) with the per-project override (`capabilities.developer_tools`)
 * and automatic Git / code-marker detection (#4970, #6607).
 */
export function useDeveloperTools(
  workspacePath: string | undefined,
  setting: DeveloperToolsMode | undefined,
  enabled: boolean,
): DeveloperToolsState {
  const mode: DeveloperToolsMode = setting === 'on' || setting === 'off' ? setting : 'auto'
  const profileMode = useProfileExperienceMode()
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
    profileMode,
    active: resolveDeveloperToolsActive(mode, status?.detected, profileMode),
    loading: profileMode === '' && mode === 'auto' && loading && status === null,
    status,
    refresh,
  }
}

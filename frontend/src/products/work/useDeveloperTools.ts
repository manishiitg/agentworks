import { createContext, useCallback, useContext, useEffect, useMemo, useRef, useState } from 'react'
import type { DeveloperToolsMode, EffectiveExperienceMode, UserExperienceMode } from '../../services/api-types'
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
  profileMode: EffectiveExperienceMode
  active: boolean
  loading: boolean
  status: DeveloperToolsStatus | null
  refresh: () => Promise<void>
}

/**
 * Provides the active project's resolved Expert vs Basic mode to descendant chat, header,
 * sidebar, and right-pane components (#6607). Null outside WorkSurface so global chrome
 * falls back to the signed-in user's profile preference (defaulting to Expert).
 */
export const DeveloperModeContext = createContext<boolean | null>(null)

export function normalizeUserExperienceMode(value: unknown): UserExperienceMode {
  if (value === 'basic' || value === 'standard') return 'basic'
  if (value === 'expert' || value === 'developer') return 'expert'
  return ''
}

export function effectiveExperienceMode(value: unknown): EffectiveExperienceMode {
  return normalizeUserExperienceMode(value) === 'basic' ? 'basic' : 'expert'
}

export function useProfileExperienceMode(): EffectiveExperienceMode {
  return useAuthStore(state => effectiveExperienceMode(state.user?.experience_mode || state.experienceMode))
}

export function useDeveloperMode(): boolean {
  const fromProject = useContext(DeveloperModeContext)
  const profileMode = useProfileExperienceMode()
  if (fromProject !== null) return fromProject
  return profileMode === 'expert'
}

export function resolveDeveloperToolsActive(
  mode: DeveloperToolsMode,
  _detected?: boolean,
  profileMode: UserExperienceMode | EffectiveExperienceMode = '',
): boolean {
  // Per-project override takes precedence for that project; otherwise follow the user's
  // global Basic / Expert profile (defaulting to Expert when unset) (#6607).
  if (mode === 'on') return true
  if (mode === 'off') return false
  return effectiveExperienceMode(profileMode) === 'expert'
}

/**
 * Resolves Expert vs Basic mode visibility, combining the user's global profile mode
 * (`basic` | `expert`, defaulting to `expert`) with the per-project override
 * (`capabilities.developer_tools`: `auto` = follow profile, `off` = Basic, `on` = Expert) (#6607).
 */
export function useDeveloperTools(
  workspacePath: string | undefined,
  setting: DeveloperToolsMode | undefined,
  enabled: boolean,
): DeveloperToolsState {
  const mode: DeveloperToolsMode = setting === 'on' || setting === 'off' ? setting : 'auto'
  const profileMode = useProfileExperienceMode()
  const [status, setStatus] = useState<DeveloperToolsStatus | null>(null)
  const [, setLoading] = useState(false)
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

  const active = resolveDeveloperToolsActive(mode, status?.detected, profileMode)
  return useMemo(() => ({
    mode,
    profileMode,
    active,
    loading: false,
    status,
    refresh,
  }), [mode, profileMode, active, status, refresh])
}

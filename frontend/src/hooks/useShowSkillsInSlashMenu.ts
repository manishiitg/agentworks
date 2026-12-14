import { useEffect, useMemo, useReducer } from 'react'
import { useAuthStore } from '../stores/useAuthStore'
import { useWorkspaceConnectionStore } from '../stores/useWorkspaceConnectionStore'

const changed = 'agentworks:slash-skills-changed'

// A display choice for this account on this device, not a project skill selection.
function usePreferenceKey() {
  const workspace = useWorkspaceConnectionStore(state => state.activeWorkspaceId)
  const actor = useAuthStore(state => state.user?.id)
  return 'agentworks:slash-skills:' + JSON.stringify([workspace, actor])
}

export function useShowSkillsInSlashMenu(): boolean {
  const key = usePreferenceKey()
  // Do not read storage on each composer keystroke.
  const [revision, refresh] = useReducer((n: number) => n + 1, 0)
  useEffect(() => {
    const onStorage = (event: StorageEvent) => {
      if (event.key === key || event.key === null) refresh()
    }
    window.addEventListener(changed, refresh)
    window.addEventListener('storage', onStorage)
    return () => {
      window.removeEventListener(changed, refresh)
      window.removeEventListener('storage', onStorage)
    }
  }, [key])
  return useMemo(() => {
    try { return localStorage.getItem(key) !== 'false' } catch { return true }
  }, [key, revision])
}

export function useSetShowSkillsInSlashMenu() {
  const key = usePreferenceKey()
  return (show: boolean) => {
    try { localStorage.setItem(key, String(show)) } catch { return false }
    window.dispatchEvent(new Event(changed))
    return true
  }
}

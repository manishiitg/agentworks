import { useState } from 'react'
import { useAuthStore } from '../../stores/useAuthStore'

// Missing differs from explicitly closed: only the default workflow section
// may surface active rows before the person chooses to fold it.
export function useProjectDisclosure(section: 'apps' | 'workflows', project: string, connection?: string) {
  const user = useAuthStore(state => state.user?.id)
  const key = 'agentworks.sidebar.section.' + JSON.stringify([user, connection || '', project, section])
  const read = () => {
    try { return window.localStorage.getItem(key) } catch { return null }
  }
  const [choice, setChoice] = useState(() => ({ key, value: read() }))
  const value = choice.key === key ? choice.value : read()
  if (choice.key !== key) setChoice({ key, value })
  const open = value === 'open'
  function toggle() {
    const next = open ? 'closed' : 'open'
    setChoice({ key, value: next })
    try { window.localStorage.setItem(key, next) } catch { /* retain for this mount */ }
    console.info('[SIDEBAR] event=disclosure_changed', { project, section, open: !open })
  }
  return { open, toggle, explicitlyClosed: value === 'closed' }
}

import { useEffect, useRef, useState, useSyncExternalStore } from 'react'
import { captureChatIdentity, isChatIdentityCurrent, onChatIdentityInvalidate } from '../../utils/chatIdentity'
import { sidebarRefused, sidebarStatus, sidebarTransient } from '../../products/work/sidebarRead'
import { reportClientEvent } from '../../services/clientEvents'
import type { SidebarPreferenceScope } from './useProjectDisclosure'

export type SidebarList<T> = {
  state: 'loading' | 'refreshing' | 'ready' | 'empty' | 'failed' | 'revoked'
  rows: T[]
  reason?: number
}

export function useSidebarIdentity() {
  return useSyncExternalStore(onChatIdentityInvalidate, captureChatIdentity, captureChatIdentity)
}

export type SidebarSectionProps = { projectId: string; connection?: string; preferences: SidebarPreferenceScope }

// Scope the entire section, including advisory run details and in-flight reads.
export function useSidebarSectionKey({ projectId, connection, preferences }: SidebarSectionProps) {
  return JSON.stringify([useSidebarIdentity(), preferences.account, preferences.connection, connection, projectId])
}

export function reading<T>(previous?: SidebarList<T>): SidebarList<T> {
  if (previous?.state === 'revoked') return previous
  const rows = previous?.rows ?? []
  return { rows, state: rows.length ? 'refreshing' : 'loading' }
}

export function admitted<T>(rows: T[]): SidebarList<T> {
  return { rows, state: rows.length ? 'ready' : 'empty' }
}

export function unavailable<T>(previous: SidebarList<T>, error: unknown): SidebarList<T> {
  const reason = sidebarStatus(error)
  if (sidebarRefused(error)) return { rows: [], state: 'revoked', reason }
  if (previous.state === 'revoked') return previous
  return { rows: sidebarTransient(error) ? previous.rows : [], state: 'failed', reason }
}

// Keep independent results for sources with different admission decisions.
// An unavailable linked server must not hide the local project's rows.
export function useSidebarList<T>(
  project: string, section: string, refresh: number | null,
  read: (bind: (connection: string, project: string) => boolean) => Promise<T[]>, equal?: (a: T[], b: T[]) => boolean,
) {
  const [list, setList] = useState<SidebarList<T>>(() => reading<T>())
  const binding = useRef('')
  useEffect(() => {
    if (refresh === null) return
    const identity = captureChatIdentity()
    let current = true
    setList(previous => reading(previous))
    // A local project's online binding can change without a menu remount.
    // Once a different target is known its predecessor cannot be a fallback.
    const bind = (connection: string, target: string) => {
      if (!current || !isChatIdentityCurrent(identity)) return false
      const key = JSON.stringify([connection, target])
      if (binding.current && binding.current !== key) setList(reading<T>())
      binding.current = key
      return true
    }
    void read(bind).then(rows => {
      if (!current || !isChatIdentityCurrent(identity)) return
      setList(previous => admitted(equal?.(previous.rows, rows) ? previous.rows : rows))
    }, error => {
      if (current && isChatIdentityCurrent(identity)) setList(previous => unavailable(previous, error))
    })
    return () => { current = false }
  }, [refresh]) // eslint-disable-line react-hooks/exhaustive-deps -- keyed section owns the read target
  useSidebarFailureLog(project, section, list)
  return list
}

export function useSidebarFailureLog(project: string, section: string, list: SidebarList<unknown>) {
  const last = useRef('')
  useEffect(() => {
    if (list.state === 'loading' || list.state === 'refreshing') return
    const issue = list.state === 'failed' || list.state === 'revoked'
      ? `${list.state},reason=${list.reason || 'network'},n=${list.rows.length}` : ''
    if (last.current === issue) return
    last.current = issue
    reportClientEvent('project_menu_listed', { project, detail: `${section}=${issue || 'recovered'}` })
  }, [project, section, list])
}

export function SidebarListNotice({ lists, retry }: { lists: SidebarList<unknown>[]; retry: () => void }) {
  const revoked = lists.some(list => list.state === 'revoked')
  if (revoked || lists.some(list => list.state === 'failed')) {
    return <div role="alert" className="px-2 py-1 text-xs text-muted-foreground">
      {revoked ? 'Access unavailable.' : 'Couldn’t load everything.'}{' '}
      <button type="button" className="font-medium underline" onClick={retry}>Try again</button>
    </div>
  }
  if (lists.some(list => list.state === 'loading') && !lists.some(list => list.rows.length)) {
    return <div role="status" className="px-2 py-1 text-xs text-muted-foreground">Loading…</div>
  }
  return null
}

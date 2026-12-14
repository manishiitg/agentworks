import { sidebarCode, sidebarEvent } from './sidebarEvent'
import { useMemo, useState } from 'react'
import { getRawActiveWorkspaceId } from '../../utils/desktopConnection'
import { connectedWorkOwner } from '../../stores/useProjectMenuHistoryStore'

// The local sidebar account owns preferences even when a remote workspace is active.
// An API connection override, by contrast, disappears when its workspace is activated.
export type SidebarPreferenceScope = { account: string; connection: string }
type Section = 'apps' | 'workflows' | 'archive' | 'closed' | 'folds'

export function sidebarPreferenceScope(connection = getRawActiveWorkspaceId()): SidebarPreferenceScope {
  return { account: connectedWorkOwner(), connection }
}

function useSectionPreference(section: Section, project: string, { account, connection }: SidebarPreferenceScope) {
  // Keep the existing Apps/Workflows tuple for explicit connections. Never
  // infer an owner or reuse '' (any formerly active workspace) for a named one.
  const key = 'agentworks.sidebar.section.' + JSON.stringify([account, connection, project, section])
  const read = () => {
    try { return account && connection ? window.localStorage.getItem(key) : null } catch { return null }
  }
  const [choice, setChoice] = useState(() => ({ key, value: read() }))
  const value = choice.key === key ? choice.value : read()
  if (choice.key !== key) setChoice({ key, value })
  function save(next: string) {
    setChoice({ key, value: next })
    try { if (account && connection) window.localStorage.setItem(key, next) } catch { /* retain for this mount */ }
  }
  return { value, save, connection }
}

// Missing differs from explicitly closed: only the default workflow section
// may surface active rows before the person chooses to fold it.
export function useProjectDisclosure(section: Exclude<Section, 'folds'>, project: string, scope: SidebarPreferenceScope) {
  const { value, save, connection } = useSectionPreference(section, project, scope)
  const open = value === 'open'
  function toggle() {
    save(open ? 'closed' : 'open')
    sidebarEvent(`disclosure=${section},open=${!open}`, project, connection)
  }
  return { open, toggle, explicitlyClosed: value === 'closed' }
}

function readFolds(raw: string | null): Set<string> {
  if (raw) {
    try {
      const keys: unknown = JSON.parse(raw)
      if (Array.isArray(keys)) return new Set(keys.filter(key => typeof key === 'string'))
    } catch { /* Invalid preferences leave groups and workers open. */ }
  }
  return new Set()
}

// Both group: and agent: rows start open (#7297). Old project-only folds
// have no trustworthy owner or connection, so don't apply them across accounts.
export function useFolds(project: string, scope: SidebarPreferenceScope) {
  const { value, save, connection } = useSectionPreference('folds', project, scope)
  const folded = useMemo(() => readFolds(value), [value])
  const toggle = (key: string) => {
    const next = new Set(folded)
    if (!next.delete(key)) next.add(key)
    save(JSON.stringify([...next]))
    const group = key.startsWith('group:')
    const id = group ? sidebarCode(key) : key.slice('agent:'.length)
    sidebarEvent(`fold=${group ? 'group' : 'agent'},folded=${next.has(key)}`, project, connection, id)
  }
  return { isFolded: (key: string) => folded.has(key), toggleFold: toggle, unfold: (key: string) => { if (folded.has(key)) toggle(key) } }
}

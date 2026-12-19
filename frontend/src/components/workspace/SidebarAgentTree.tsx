import { type ReactNode } from 'react'
import { ChevronRight } from 'lucide-react'
import { type CrewAgentRow } from '../chat/AgentCard'
import { type SessionPendingDrafts } from './SidebarWatchMarks'
import { FoldedMarks } from './SidebarAgentRow'

// Fold arrows sit at the right end of the row, like the project heading's, so rows keep the usual left edge and
// nothing hangs outside the menu (owner, 19 Nov).
const chevronCell = 'grid h-[30px] w-5 shrink-0 place-items-center rounded text-muted-foreground hover:bg-muted hover:text-foreground max-md:min-h-10'
const nestedChevronCell = 'grid h-[26px] w-5 shrink-0 place-items-center rounded text-muted-foreground/80 hover:bg-muted hover:text-foreground max-md:min-h-9'
export const foldArrow = (open: boolean) => <ChevronRight aria-hidden="true" className={`h-3 w-3 shrink-0 transition-transform ${open ? 'rotate-90' : ''}`} />

export function buildAgentTree(shown: CrewAgentRow[]) {
  // A fork hangs under its parent when the parent is in this list; a chain that never ends at a root stays flat.
  const byKey = new Map(shown.filter(agent => agent.key).map(agent => [agent.key!, agent]))
  const parentOf = (agent: CrewAgentRow) => {
    const parent = agent.forkedFrom && agent.forkedFrom !== agent.key ? byKey.get(agent.forkedFrom) : undefined
    if (!parent) return undefined
    const seen = new Set([agent.key])
    for (let up: CrewAgentRow | undefined = parent; up; up = up.forkedFrom ? byKey.get(up.forkedFrom) : undefined) {
      if (seen.has(up.key)) return undefined
      seen.add(up.key)
    }
    return parent.key
  }
  const forks = new Map<string, CrewAgentRow[]>()
  const roots: CrewAgentRow[] = []
  for (const agent of shown) {
    const parent = parentOf(agent)
    if (parent) forks.set(parent, [...(forks.get(parent) || []), agent])
    else roots.push(agent)
  }
  const below = (agent: CrewAgentRow): CrewAgentRow[] => (forks.get(agent.key || '') || []).flatMap(child => [child, ...below(child)])
  // The agent a listed fork hangs under, when it is drawn under it.
  const nestedParent = (key?: string | null) => { const agent = key ? byKey.get(key) : undefined; const parent = agent && parentOf(agent); return parent ? byKey.get(parent) : undefined }
  return { byKey, forks, roots, below, nestedParent }
}

type AgentTreeProps = {
  root: CrewAgentRow
  projectId: string
  model: ReturnType<typeof buildAgentTree>
  isFolded: (key: string) => boolean
  toggleFold: (key: string) => void
  isActive?: (agent: CrewAgentRow) => boolean
  pendingDraftsFor: (agent: CrewAgentRow) => SessionPendingDrafts | undefined
  row: (agent: CrewAgentRow, root: boolean, nested: boolean, containsActive: boolean, trailing: ReactNode, expanded: boolean) => ReactNode
}

export function SidebarAgentTree({ root, projectId, model, isFolded, toggleFold, isActive, pendingDraftsFor, row }: AgentTreeProps) {
  const { forks, below } = model
  // An agent and its workers/forks under it; stay open by default unless explicitly folded by the user (#7297).
  const tree = (agent: CrewAgentRow, depth = 0): ReactNode => {
    const children = forks.get(agent.key || '') || []
    const foldKey = `agent:${agent.key}`
    const folded = isFolded(foldKey)
    const descendants = folded ? below(agent) : []
    const hasActiveDescendant = isActive && descendants.some(isActive)
    const hasExpandedChildren = !folded && children.length > 0
    const forkControl = children.length > 0 ? <span className="flex shrink-0 items-center gap-0.5 pr-0.5">
      {folded && <span title={`${descendants.length} fork${descendants.length > 1 ? 's' : ''}`} className="flex shrink-0 items-center gap-1 pl-1 text-[11px] tabular-nums text-muted-foreground">{descendants.length}<FoldedMarks projectId={projectId} agents={descendants} pendingDraftsFor={pendingDraftsFor} /></span>}
      <button type="button" aria-label={`${folded ? 'Show' : 'Hide'} forks of ${agent.name}`} aria-expanded={!folded} onClick={() => toggleFold(foldKey)} className={depth > 0 ? nestedChevronCell : chevronCell}>{foldArrow(!folded)}</button>
    </span> : undefined
    return <div key={agent.tabId} role="group" aria-label={children.length ? `${agent.name} and its forks` : undefined}>
      {row(agent, depth === 0, depth > 0, Boolean(hasActiveDescendant), forkControl, hasExpandedChildren)}
      {hasExpandedChildren && <div data-theme-tree-guide="" className="ml-2.5 mb-1 border-l border-border/55 pl-1.5">{children.map(child => tree(child, depth + 1))}</div>}
    </div>
  }
  return tree(root)
}

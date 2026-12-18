import { lazy, Suspense, useEffect, useMemo, useState } from 'react'
import { AgentCardOnHover } from './AgentCardPreview'
import { Bot, Pin } from 'lucide-react'
import type { TeamPanelAgent } from './TeamPanel'
import { TeamPanelRow } from './TeamPanelRow'
import { pairedPeer } from './teamRoster'
import type { TeamTarget } from './teamApi'
import { isPairExpired, launchDirectAskAgent, useSharedAgentPins, type PinnedAskAgent, type SharedPinScope } from './sharedAgentPins'

const Thread = lazy(() => import('./TeamAgentAsk').then(module => ({default: module.AgentAskThread})))

export function teamPanelAgentToPinned(row: TeamPanelAgent, projectId: string, connection?: string): PinnedAskAgent {
  return {
    id: row.id,
    address: row.address || '',
    name: row.name,
    ownerId: row.person_id,
    ownerName: row.person,
    avatarUrl: row.avatar_url,
    avatarColor: row.avatar_color,
    avatarIcon: row.avatar_icon,
    purpose: row.purpose,
    examples: row.examples,
    questionsOnly: row.questions_only,
    online: row.online,
    place: row.place,
    projectId,
    connection: connection ?? row.connection,
    source: 'team',
  }
}

export function TeamRoutes({
  agents, target, scope, openOwn, onHide, defaultExpanded = false,
  unifiedShare = false, pinScope, projectId, hasNoOwnChats,
}: {
  agents: TeamPanelAgent[]; target: TeamTarget; scope: string; openOwn: (row: TeamPanelAgent) => void; onHide?: () => void; defaultExpanded?: boolean
  unifiedShare?: boolean; pinScope?: SharedPinScope; projectId?: string; hasNoOwnChats?: boolean
}) {
  const [userChoice, setUserChoice] = useState<{ scope: string; expanded: boolean } | null>(null)
  const [question, setQuestion] = useState('')
  const { isPinned, togglePin, reconcile } = useSharedAgentPins(unifiedShare ? pinScope : undefined)

  // Shared means everyone can ask. A personal Ask grant also belongs here,
  // but Pairing alone already puts the conversation in the left sidebar.
  // Under unifiedShare (#8903), full-chat shares (even when also Ask-enabled) stay strictly
  // in Left -> Shared with you so Right -> Team Agents lists Ask-only teammates without duplication.
  const specialists = agents.filter(row => {
    if (row.worker || !row.id) return false
    if (row.mine) return row.shared
    if (!row.can_message || !row.address) return false
    if (unifiedShare && !isPairExpired(row.pair_expires_at) && (pairedPeer(row) || row.chat_readable)) return false
    return row.shared || (!pairedPeer(row) && !row.chat_readable && !!row.chat_private_line)
  })

  // Keep pinned Ask-only agents reconciled with live server access & metadata (removes revoked/deleted agents).
  const liveProjectId = projectId || target.project
  const reconcileSummary = useMemo(() => {
    if (!unifiedShare || !pinScope) return ''
    return agents
      .filter(row => !row.mine && !row.worker && row.id && row.can_message && row.address && (row.shared || !!row.chat_private_line))
      .map(row => `${row.id}|${row.address}|${row.name}|${row.person}|${row.online ? 1 : 0}|${row.purpose || ''}|${row.questions_only ? 1 : 0}`)
      .sort()
      .join('\n')
  }, [unifiedShare, pinScope, agents])

  useEffect(() => {
    if (!unifiedShare || !pinScope) return
    const liveIds = new Set<string>()
    const updates = new Map<string, Partial<PinnedAskAgent>>()
    for (const row of agents) {
      if (row.mine || row.worker || !row.id || !row.can_message || !row.address) continue
      if (!row.shared && !row.chat_private_line) continue
      liveIds.add(row.id)
      liveIds.add(row.address)
      updates.set(row.id, teamPanelAgentToPinned(row, liveProjectId, target.connection))
    }
    reconcile(liveIds, { updates, source: 'team' })
  // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [unifiedShare, pinScope?.viewer, pinScope?.server, pinScope?.project, liveProjectId, target.connection, reconcileSummary, reconcile])

  // Day-one newcomer default (#8903): auto-expand Team Agents only when the viewer has 0 own chats yet,
  // then collapse automatically with count once active (while respecting any explicit click).
  const ownChatsEmpty = hasNoOwnChats ?? !agents.some(row => row.mine && !row.worker)
  const dayOneAutoExpand = unifiedShare && ownChatsEmpty && specialists.some(row => !row.mine)
  const manual = userChoice?.scope === scope ? userChoice.expanded : undefined
  const expanded = manual ?? (defaultExpanded || dayOneAutoExpand)

  if (!specialists.length) return null
  return <section>
    <TeamPanelRow icon={Bot} label="Team Agents" count={specialists.length}
      expanded={expanded} onClick={() => setUserChoice({ scope, expanded: !expanded })}
      action={onHide && <button type="button" aria-label="Hide Team Agents" title="Hide Team Agents into ⚙" onClick={onHide}
        className="shrink-0 rounded px-1.5 py-0.5 text-[11px] text-muted-foreground hover:bg-muted hover:text-foreground">Hide</button>} />
    {/* Preserve an open Ask draft on collapse without mounting the list on first load. */}
    {(expanded || question) && <div hidden={!expanded} className="mx-1.5 divide-y divide-border">
      {specialists.map(row => {
        const pinned = unifiedShare && !row.mine ? isPinned(row.id) : false
        const pinPayload = !row.mine ? teamPanelAgentToPinned(row, liveProjectId, target.connection) : undefined
        return <div key={row.id}>
        <AgentCardOnHover agent={row} disabled={!expanded}>
          {({visible, toggle, hide}) => <div className="flex items-start gap-1.5 py-2">
            <button type="button" aria-label={'View profile for ' + row.name} aria-expanded={visible}
              onClick={toggle} className="min-w-0 flex-1 rounded text-left hover:text-primary focus-visible:ring-2 focus-visible:ring-ring">
              <span className="block font-medium leading-4 [overflow-wrap:anywhere]">{row.name}</span>
              <span className="block truncate text-[11px] text-muted-foreground">{row.mine ? 'You' : row.person}</span>
            </button>
            {unifiedShare && !row.mine && pinScope && pinPayload && (
              <button
                type="button"
                aria-pressed={pinned}
                aria-label={(pinned ? 'Unpin ' : 'Pin ') + row.name}
                title={pinned ? 'Unpin from Shared with you' : 'Pin to Shared with you'}
                onClick={() => { togglePin(pinPayload) }}
                className={`inline-flex h-6 w-6 shrink-0 items-center justify-center rounded-md transition-colors hover:bg-muted focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring ${pinned ? 'text-primary' : 'text-muted-foreground hover:text-foreground'}`}
              >
                <Pin aria-hidden="true" className={`h-3.5 w-3.5 ${pinned ? 'fill-current' : ''}`} />
              </button>
            )}
            <button type="button" className="shrink-0 rounded-md px-2 py-1 text-xs font-medium text-primary hover:bg-muted focus-visible:ring-2 focus-visible:ring-ring"
              aria-expanded={row.mine || unifiedShare ? undefined : question === row.id} aria-label={(row.mine ? 'Open ' : 'Ask ') + row.name} aria-description={row.purpose}
              onClick={() => {
                hide()
                if (row.mine) openOwn(row)
                else if (unifiedShare && pinPayload) launchDirectAskAgent(liveProjectId, target, pinPayload)
                else setQuestion(question === row.id ? '' : row.id)
              }}>{row.mine ? 'Open' : 'Ask'}</button>
          </div>}
        </AgentCardOnHover>
        {!unifiedShare && !row.mine && question === row.id && <Suspense fallback={<p>Opening…</p>}>
          <div className="mt-2 flex max-h-80 min-h-32 flex-col overflow-auto">
            <Thread target={target} address={row.address} enabled={expanded} label={'Ask ' + row.name}
              sender={row.name} scope={scope + ':' + row.id} thread="agent" placeholder="Ask a question…" questions={row.examples} />
          </div>
        </Suspense>}
      </div>})}
    </div>}
  </section>
}

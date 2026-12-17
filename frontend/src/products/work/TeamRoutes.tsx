import { lazy, Suspense, useState } from 'react'
import { AgentCardOnHover } from './AgentCardPreview'
import { Bot } from 'lucide-react'
import type { TeamPanelAgent } from './TeamPanel'
import { TeamPanelRow } from './TeamPanelRow'
import { pairedPeer } from './teamRoster'
import type { TeamTarget } from './teamApi'

const Thread = lazy(() => import('./TeamAgentAsk').then(module => ({default: module.AgentAskThread})))

export function TeamRoutes({ agents, target, scope, openOwn, onHide, defaultExpanded = false }: {
  agents: TeamPanelAgent[]; target: TeamTarget; scope: string; openOwn: (row: TeamPanelAgent) => void; onHide?: () => void; defaultExpanded?: boolean
}) {
  const [expanded, setExpanded] = useState(defaultExpanded)
  const [question, setQuestion] = useState('')
  // Shared means everyone can ask. A personal Ask grant also belongs here,
  // but Pairing alone already puts the conversation in the left sidebar.
  const specialists = agents.filter(row => {
    if (row.worker || !row.id) return false
    if (row.mine) return row.shared
    if (!row.can_message || !row.address) return false
    return row.shared || (!pairedPeer(row) && !row.chat_readable && !!row.chat_private_line)
  })
  if (!specialists.length) return null
  return <section>
    <TeamPanelRow icon={Bot} label="Team Agents" count={specialists.length}
      expanded={expanded} onClick={() => setExpanded(!expanded)}
      action={onHide && <button type="button" aria-label="Hide Team Agents" title="Hide Team Agents into ⚙" onClick={onHide}
        className="shrink-0 rounded px-1.5 py-0.5 text-[11px] text-muted-foreground hover:bg-muted hover:text-foreground">Hide</button>} />
    {/* Preserve an open Ask draft on collapse without mounting the list on first load. */}
    {(expanded || question) && <div hidden={!expanded} className="mx-1.5 divide-y divide-border">
      {specialists.map(row => <div key={row.id}>
        <AgentCardOnHover agent={row} disabled={!expanded}>
          {({visible, toggle, hide}) => <div className="flex items-start gap-2 py-2">
            <button type="button" aria-label={'View profile for ' + row.name} aria-expanded={visible}
              onClick={toggle} className="min-w-0 flex-1 rounded text-left hover:text-primary focus-visible:ring-2 focus-visible:ring-ring">
              <span className="block font-medium leading-4 [overflow-wrap:anywhere]">{row.name}</span>
              <span className="block truncate text-[11px] text-muted-foreground">{row.mine ? 'You' : row.person}</span>
            </button>
            <button type="button" className="shrink-0 rounded-md px-2 py-1 text-xs font-medium text-primary hover:bg-muted focus-visible:ring-2 focus-visible:ring-ring"
              aria-expanded={row.mine ? undefined : question === row.id} aria-label={(row.mine ? 'Open ' : 'Ask ') + row.name} aria-description={row.purpose}
              onClick={() => {
                hide()
                if (row.mine) openOwn(row)
                else setQuestion(question === row.id ? '' : row.id)
              }}>{row.mine ? 'Open' : 'Ask'}</button>
          </div>}
        </AgentCardOnHover>
        {!row.mine && question === row.id && <Suspense fallback={<p>Opening…</p>}>
          <div className="mt-2 flex max-h-80 min-h-32 flex-col overflow-auto">
            <Thread target={target} address={row.address} enabled={expanded} label={'Ask ' + row.name}
              sender={row.name} scope={scope + ':' + row.id} thread="agent" placeholder="Ask a question…" questions={row.examples} />
          </div>
        </Suspense>}
      </div>)}
    </div>}
  </section>
}

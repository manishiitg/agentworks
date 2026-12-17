import { lazy, Suspense, useState } from 'react'
import { AgentCardOnHover } from './AgentCardPreview'
import { Bot } from 'lucide-react'
import type { TeamPanelAgent } from './TeamPanel'
import { TeamPanelRow } from './TeamPanelRow'
import type { TeamTarget } from './teamApi'

const Thread = lazy(() => import('./TeamAgentAsk').then(module => ({default: module.AgentAskThread})))

export function TeamRoutes({ agents, target, scope }: {
  agents: TeamPanelAgent[]; target: TeamTarget; scope: string
}) {
  const [expanded, setExpanded] = useState(false)
  const [question, setQuestion] = useState('')
  // Pairing adds a chat to the left sidebar. Only an independent Share adds Ask here.
  const specialists = agents.filter(row =>
    !row.mine && !row.worker && row.id && row.shared && row.can_message && row.address)
  if (!specialists.length) return null
  return <section>
    <TeamPanelRow icon={Bot} label="Team Agents" count={specialists.length}
      expanded={expanded} onClick={() => setExpanded(!expanded)} />
    {/* Preserve an open Ask draft on collapse without mounting the list on first load. */}
    {(expanded || question) && <div hidden={!expanded} className="mx-1.5 divide-y divide-border">
      {specialists.map(row => <div key={row.id} className="py-2">
        <AgentCardOnHover agent={row} disabled={!expanded}>
          <div className="grid grid-cols-[minmax(0,1fr)_auto] items-start gap-x-2">
            <p className="self-center font-medium leading-4 [overflow-wrap:anywhere]">{row.name}</p>
            <button type="button" className="rounded-md px-2 py-1 text-xs font-medium text-primary hover:bg-muted focus-visible:ring-2 focus-visible:ring-ring"
              aria-expanded={question === row.id} aria-label={'Ask ' + row.name} aria-description={row.purpose}
              onClick={() => setQuestion(question === row.id ? '' : row.id)}>Ask</button>
            <p className="col-span-2 truncate text-[11px] text-muted-foreground">{row.person}</p>
          </div>
        </AgentCardOnHover>
        {question === row.id && <Suspense fallback={<p>Opening…</p>}>
          <div className="mt-2 flex max-h-80 min-h-32 flex-col overflow-auto">
            <Thread target={target} address={row.address} enabled={expanded} label={'Ask ' + row.name}
              sender={row.name} scope={scope + ':' + row.id} thread="agent" placeholder="Ask a question…" questions={row.examples} />
          </div>
        </Suspense>}
      </div>)}
    </div>}
  </section>
}

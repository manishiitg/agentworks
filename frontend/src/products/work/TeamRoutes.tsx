import { lazy, Suspense, useState } from 'react'
import type { TeamPanelAgent } from './TeamPanel'
import type { TeamTarget } from './teamApi'

const Thread = lazy(() => import('./TeamAgentAsk').then(module => ({default: module.AgentAskThread})))

export function TeamRoutes({ agents, target, scope }: {
  agents: TeamPanelAgent[]; target: TeamTarget; scope: string
}) {
  const [question, setQuestion] = useState('')
  // Pairing adds a chat to the left sidebar. Only an independent Share adds Ask here.
  const specialists = agents.filter(row =>
    !row.mine && !row.worker && row.id && row.shared && row.can_message && row.address)
  if (!specialists.length) return null
  return <section aria-label="Team Agents" className="space-y-1 border-b border-border pb-2">
    <h3 className="font-medium">Team Agents</h3>
    {specialists.map(row => <div key={row.id}>
      <div className="flex items-center gap-2 py-1">
        <div className="min-w-0 flex-1">
          <p className="truncate">{row.name} <span className="text-muted-foreground">· {row.person}</span></p>
          {row.purpose && <p className="line-clamp-2 text-muted-foreground">{row.purpose}</p>}
        </div>
        <button type="button" className="rounded-md border border-border px-2 py-1 text-primary hover:bg-muted"
          aria-expanded={question === row.id} aria-label={'Ask ' + row.name} onClick={() => setQuestion(question === row.id ? '' : row.id)}>Ask</button>
      </div>
      {question === row.id && <Suspense fallback={<p>Opening…</p>}>
        <div className="flex max-h-80 min-h-32 flex-col overflow-auto">
          <Thread target={target} address={row.address} enabled label={'Ask ' + row.name}
            sender={row.name} scope={scope + ':' + row.id} thread="agent" placeholder="Ask a question…" questions={row.examples} />
        </div>
      </Suspense>}
    </div>)}
  </section>
}

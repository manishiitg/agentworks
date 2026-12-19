import { useState } from 'react'
import { ChevronRight, Zap } from 'lucide-react'
import { useChatStore } from '../../stores/useChatStore'
import { AgentCardPreview } from './AgentCardPreview'
import { AgentRunsList } from './AgentRunsList'
import { useAgentRuns, useRunsPanelHidden } from './agentRuns'
import type { TeamTabAgent } from './teamApi'

/** Opens Share at the open agent's card, to change what others see. */
export const EDIT_AGENT_CARD_EVENT = 'agentworks:edit-agent-card'

const FOLDED_KEY = 'agentworks:what-it-runs-folded'

/** The right panel's "What it runs" for the open agent (#9057), with "What others see" beside it on an online agent.
 * The agent's card in the chat header always has the same list, so this copy can be hidden. */
export function AgentRunsSection({ session, projectId, agents, onlineAgents, onAsk }: {
  session: string
  projectId: string
  agents?: TeamTabAgent[]
  /** The installation has online agents. */
  onlineAgents: boolean
  onAsk?: (prompt: string) => void
}) {
  const { list } = useAgentRuns(session, projectId)
  const key = useChatStore(state => Object.values(state.chatTabs).find(tab => tab.sessionId === session)?.metadata?.agentProfileConversationKey)
  const [folded, setFolded] = useState(() => { try { return localStorage.getItem(FOLDED_KEY) === '1' } catch { return false } })
  const [tab, setTab] = useState<'runs' | 'seen'>('runs')
  const { hidden, setHidden } = useRunsPanelHidden()
  if (!list?.on || hidden) return null
  const row = key && onlineAgents ? agents?.find(agent => agent.mine && agent.watch_key === key && agent.place !== 'mac') : undefined
  const failed = list.runs.filter(run => run.enabled && run.status === 'failed').length
  const on = list.runs.filter(run => run.enabled).length
  const fold = () => {
    setFolded(!folded)
    try { localStorage.setItem(FOLDED_KEY, folded ? '0' : '1') } catch { /* this screen only */ }
  }
  return <section aria-label="What it runs" data-testid="agent-runs-section" className="text-xs">
    <div className="flex min-w-0 items-center gap-1">
    <button type="button" aria-expanded={!folded} onClick={fold} className="flex min-h-7 min-w-0 flex-1 items-center gap-2 rounded-md px-1.5 py-1 text-left text-foreground/85 hover:bg-background/40 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring max-md:min-h-10">
      <Zap aria-hidden="true" className="h-3.5 w-3.5 shrink-0 text-muted-foreground" />
      <span className="min-w-0 flex-1 truncate">What it runs</span>
      <span className={`shrink-0 text-[11px] ${failed ? 'text-destructive' : 'text-muted-foreground'}`}>{failed ? `${failed} failed` : on || ''}</span>
      <ChevronRight aria-hidden="true" className={`h-3 w-3 shrink-0 text-muted-foreground/75 transition-transform ${folded ? '' : 'rotate-90'}`} />
    </button>
    <button type="button" aria-label="Hide What it runs" title="Hide here. It stays in the agent's card at the top of the chat." className="shrink-0 rounded px-1.5 py-0.5 text-[11px] text-muted-foreground hover:bg-muted hover:text-foreground focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring max-md:min-h-10"
      onClick={() => { setHidden(true); useChatStore.getState().addToast("What it runs is now only in the agent's card at the top of the chat.", 'info') }}>Hide</button>
    </div>
    {!folded && <div className="px-1.5 pb-1">
      {row && <div role="group" aria-label="About this agent" className="mb-2 flex gap-4 border-b border-border">
        {([['runs', 'What it runs'], ['seen', 'What others see']] as const).map(([id, label]) => <button key={id} type="button" aria-pressed={tab === id} onClick={() => setTab(id)}
          className="border-b-2 border-transparent pb-1.5 font-medium text-muted-foreground aria-pressed:border-primary aria-pressed:text-foreground focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring max-md:min-h-10">{label}</button>)}
      </div>}
      {row && tab === 'seen' ? <div>
        <AgentCardPreview teammate card={{ name: row.name, icon: row.icon, purpose: row.purpose, features: row.features, responsibilities: row.responsibilities, limits: row.when_others_ask, examples: row.examples, workContext: row.work_context, watching: row.watching, runs: row.runs }} />
        <button type="button" className="mt-2 rounded font-medium text-primary hover:underline focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring max-md:min-h-10"
          onClick={() => window.dispatchEvent(new CustomEvent(EDIT_AGENT_CARD_EVENT, { detail: { session } }))}>Edit</button>
      </div> : <AgentRunsList session={session} projectId={projectId} onAsk={onAsk} />}
    </div>}
  </section>
}

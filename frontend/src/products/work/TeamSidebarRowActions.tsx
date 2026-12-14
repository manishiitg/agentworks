import { MessageSquare, Sparkles, Users } from 'lucide-react'
import { useChatStore } from '../../stores/useChatStore'
import { fillLastAgentDraft, sendToOpenChat } from '../../utils/agentPurposeDraft'
import { ForkTeammateAgent } from './ForkTeammateAgent'
import { AskToPairButton } from './PairButton'
import { teamAgentPerson } from '../../components/chat/chatTabName'
import type { TeamPairRequest, TeamTarget } from './teamApi'

export type SidebarActionRow = {
  id: string
  name: string
  person: string
  online_project?: string
  address?: string
  in_team?: boolean
  terminal?: boolean
  purpose?: string
  can_pair_write?: boolean
  pair_active?: boolean
  pair_joined?: boolean
  in_chat?: boolean
  can_fork?: boolean
  pair_request?: TeamPairRequest
}

/** Compact per-row Ask / Pair / Fork actions shown under teammate agents in the Team sidebar (#5930, #5991). */
export function TeamSidebarRowActions({
  target,
  row,
  onAsk,
  icons = false,
}: {
  target: TeamTarget
  row: SidebarActionRow
  onAsk: () => void
  /** Single non-wrapping row of icons with full labels on hover. */
  icons?: boolean
}) {
  const person = teamAgentPerson(row.person, row.online_project)
  const showAsk = Boolean(row.address)
  const showCatchUp = Boolean(row.address)
  // Shared agents take teammates' messages with no Pair (#7998), so Join pair only shows during a live Pair.
  const showPair = Boolean(
    row.in_team &&
    !row.terminal &&
    (!row.can_pair_write || row.in_chat || row.pair_joined || row.pair_active),
  )
  const showFork = Boolean(row.can_fork)
  if (!showAsk && !showCatchUp && !showPair && !showFork) return null

  const draftToOwnAgent = (prompt: string) => {
    const localProject = target.localProject || target.project
    if (!fillLastAgentDraft(localProject, prompt) && !fillLastAgentDraft('', prompt)) {
      useChatStore.getState().addToast('Open one of your own agents first.', 'info')
    }
  }

  const askThroughOwnAgent = () => {
    draftToOwnAgent(`Ask ${person}’s ${row.name}: `)
  }

  // Summarize is sent at once to the agent the person has open here, which answers in that chat (owner, 12 Dec).
  const summarizeThroughOwnAgent = () => {
    const localProject = target.localProject || target.project
    const prompt = `Summarize what ${person}’s ${row.name} is working on, what’s done so far, and any blockers. Read its chat without disturbing it${row.address ? ` (${row.address})` : ''}.`
    if (!sendToOpenChat(localProject, prompt)) useChatStore.getState().addToast('Open one of your own agents first.', 'info')
  }

  return (
    <div
      className={icons
        ? 'flex flex-nowrap items-center gap-1 pl-3 pt-0.5 [&_button>span]:hidden [&_span>span]:hidden'
        : 'flex flex-wrap items-center gap-0.5 pl-3 pt-0.5'}
      aria-label={`Actions for ${row.name}`}
    >
      {showAsk && (
        <button
          type="button"
          onClick={askThroughOwnAgent}
          aria-label={`Ask ${row.name}`}
          title={`Ask — draft in your own agent to ask ${person}'s ${row.name}`}
          className="inline-flex shrink-0 items-center gap-1 rounded px-1.5 py-0.5 text-[10.5px] font-medium text-muted-foreground transition-colors hover:bg-muted hover:text-foreground focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"
        >
          <MessageSquare aria-hidden="true" className="h-3 w-3 shrink-0" />
          <span>Ask</span>
        </button>
      )}
      {showCatchUp && (
        <button
          type="button"
          onClick={summarizeThroughOwnAgent}
          aria-label={`Summarize ${row.name}`}
          title={`Summarize — your open agent summarizes ${person}'s ${row.name} without disturbing it`}
          className="inline-flex shrink-0 items-center gap-1 rounded px-1.5 py-0.5 text-[10.5px] font-medium text-muted-foreground transition-colors hover:bg-muted hover:text-primary focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"
        >
          <Sparkles aria-hidden="true" className="h-3 w-3 shrink-0" />
          <span>Summarize</span>
        </button>
      )}
      {showPair && (
        row.can_pair_write ? (
          row.in_chat ? (
            <span
              aria-label={`In chat with ${row.name}`}
              title={`In chat — you are already pairing in ${row.name}`}
              className="inline-flex shrink-0 items-center gap-1 rounded px-1.5 py-0.5 text-[10.5px] font-medium text-primary"
            >
              <Users aria-hidden="true" className="h-3 w-3 shrink-0" />
              <span>In chat</span>
            </span>
          ) : row.pair_joined ? (
            <button
              type="button"
              onClick={onAsk}
              aria-label={`Open paired chat ${row.name}`}
              title={`Paired — click to open ${row.name}`}
              className="inline-flex shrink-0 items-center gap-1 rounded px-1.5 py-0.5 text-[10.5px] font-medium text-muted-foreground transition-colors hover:bg-muted hover:text-foreground focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"
            >
              <Users aria-hidden="true" className="h-3 w-3 shrink-0" />
              <span>Paired</span>
            </button>
          ) : (
            <button
              type="button"
              onClick={onAsk}
              aria-label={`Join pair in ${row.name}`}
              title={`Join pair — join live Pair session in ${row.name}`}
              className="inline-flex shrink-0 items-center gap-1 rounded px-1.5 py-0.5 text-[10.5px] font-medium text-emerald-700 transition-colors hover:bg-emerald-500/15 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring dark:text-emerald-400"
            >
              <Users aria-hidden="true" className="h-3 w-3 shrink-0" />
              <span>Join pair</span>
            </button>
          )
        ) : (
          <AskToPairButton
            compact
            target={target}
            agentId={row.id}
            ownerName={person}
            request={row.pair_request}
          />
        )
      )}
      {showFork && (
        <ForkTeammateAgent
          size="xs"
          target={target}
          agent={row.id}
          name={row.name}
          label="Fork"
        />
      )}
    </div>
  )
}

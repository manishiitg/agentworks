import { useMemo } from 'react'
import { Globe, MessageSquareLock } from 'lucide-react'
import { Avatar } from '../../components/ui/Avatar'
import { CodingCliIcon } from '../../components/chat/CodingCliIcon'
import { AgentPlaceMark } from '../../components/chat/AgentIcon'
import { formatRelativeIso } from '../../utils/relativeTime'
import { openProjectInPlace } from '../../utils/openProjectInPlace'
import { useChatStore } from '../../stores/useChatStore'
import { type CrewTeamSection } from './MacSharedAgents'
import { openTeammateAgent } from './openTeammateAgent'
import { openTerminalConversation } from './terminalConversationSelection'
import { WorkContextChip } from './WorkContextChip'
import { OverlapChip } from './OverlapChip'
import type { TeamTabState, TeamTabView, TeamTarget } from './teamApi'

export function TeamHubLiveBoard({
  target,
  projectId,
  teamState,
  view,
  onSelectTab,
  onRefusalNote,
}: {
  target: TeamTarget
  projectId: string
  teamState: TeamTabState
  view: TeamTabView
  onSelectTab: (tab: CrewTeamSection) => void
  onRefusalNote: (note: string) => void
}) {
  const activeTab = useChatStore(state => state.activeTabId ? state.chatTabs[state.activeTabId] : undefined)
  const liveRows = useMemo(() => {
    return (view.reachable || []).map(row => {
      const match = view.agents.find(a => a.id === row.agent_id)
      const watchKey = match?.watch_key || match?.key
      const inChat = Boolean(
        match?.can_pair_write &&
        watchKey &&
        activeTab?.metadata?.agentProfileTabCanWrite === false &&
        (!match.owner_id || activeTab.metadata.agentProfileTabOwnerID === match.owner_id) &&
        (activeTab.metadata.agentProfileConversationKey === watchKey || activeTab.metadata.agentProfileConversationKey?.endsWith(`:team:${watchKey}`)),
      )
      return {
        ...row,
        id: row.agent_id,
        person: row.person || 'Team',
        cli: row.cli || match?.cli,
        engine: row.engine || match?.engine,
        chat_share: row.chat_share || match?.chat_share,
        can_pair_write: Boolean(match?.can_pair_write),
        in_chat: inChat,
        work_context: row.work_context || match?.work_context,
        overlaps: row.overlaps || match?.overlaps,
        match,
      }
    })
  }, [view.reachable, view.agents, activeTab])

  const workingRows = useMemo(
    () => liveRows.filter(r => r.activity === 'running' || r.activity === 'waiting'),
    [liveRows],
  )
  // Keep idle 24/7 online-project agents in Team › Today's Online agents card (#6041);
  // Live shows every actively working agent (including online ones) plus recently active laptop agents.
  const idleRows = useMemo(
    () =>
      liveRows
        .filter(r => r.activity !== 'running' && r.activity !== 'waiting' && !r.online_project)
        .sort((a, b) => Number(b.online) - Number(a.online) || (b.last_message_at || '').localeCompare(a.last_message_at || ''))
        .slice(0, 8),
    [liveRows],
  )

  const hasOwnAgent = view.agents.some(a => a.mine && Boolean(a.address))

  const openLiveAgent = (row: (typeof liveRows)[number], preferAsk = false) => {
    onRefusalNote('')
    const isSummaries = row.chat_share === 'summaries'
    const isPrivate = row.chat_share === 'agent' || Boolean(row.match?.chat_private_line)
    if (!preferAsk && !row.can_pair_write && (isSummaries || isPrivate)) {
      onRefusalNote(
        isSummaries
          ? `${row.person} shares "${row.name}" as Summaries only. Full chat reading is off — ask ${row.name} directly or read its high-level updates in Today’s Team summary.`
          : `${row.person} keeps "${row.name}"’s chat private (no server copy). You can still ask ${row.name} directly or request a live Pair session.`,
      )
      if (row.address) {
        openTerminalConversation(projectId, target, { id: row.id, name: row.name, address: row.address }, false, 'app')
      }
      return
    }
    if (row.match?.kind === 'terminal' && row.id) {
      openTerminalConversation(projectId, target, { id: row.id, name: row.name }, false)
      return
    }
    if (preferAsk && row.address) {
      openTerminalConversation(projectId, target, { id: row.id, name: row.name, address: row.address }, false, 'app')
      return
    }
    if (row.match) {
      openTeammateAgent(projectId, row.match.watch_key || row.match.key, row.match.owner_id)
    }
  }

  return (
    <section aria-label="Live team board" className="space-y-2.5 rounded-xl border border-border bg-card p-4">
      <div className="flex flex-wrap items-center gap-2">
        <h3 className="flex-1 text-sm font-semibold text-foreground">Live team board</h3>
        {workingRows.length > 0 && (
          <span className="rounded-full border border-emerald-500/35 bg-emerald-500/10 px-2 py-0.5 text-[11px] font-medium text-emerald-700 dark:text-emerald-400">
            {workingRows.length} working
          </span>
        )}
        <button
          type="button"
          onClick={() => onSelectTab('agents')}
          className="rounded-md border border-border px-2 py-0.5 text-[11px] text-muted-foreground hover:bg-muted hover:text-foreground"
        >
          All agents
        </button>
      </div>

      {workingRows.length === 0 && idleRows.length === 0 ? (
        <div className="space-y-2 rounded-lg border border-dashed border-border p-3 text-xs text-muted-foreground">
          <p>No teammate agents are shared yet. Invite teammates from <strong>People</strong> or share one of your agents from <strong>Agents</strong>.</p>
          <button
            type="button"
            onClick={() => onSelectTab('people')}
            className="rounded-md bg-primary px-2.5 py-1 text-xs font-medium text-primary-foreground hover:opacity-90"
          >
            Open People
          </button>
        </div>
      ) : (
        <div className="space-y-2">
          {workingRows.map(row => (
            <div key={row.id} className="flex items-start gap-2.5 rounded-lg border border-border bg-muted/20 p-2.5">
              {row.online_project ? (
                <span className="mt-0.5 inline-flex h-6 w-6 shrink-0 items-center justify-center rounded-full bg-emerald-500/15 text-emerald-700 dark:text-emerald-300">
                  <Globe className="h-3.5 w-3.5" aria-hidden="true" />
                </span>
              ) : (
                <Avatar {...row} name={row.person} connection={target.connection} className="mt-0.5 h-6 w-6 shrink-0 text-[10px]" />
              )}
              <div className="min-w-0 flex-1 space-y-1">
                <div className="flex flex-wrap items-center gap-1.5">
                  <span className="h-1.5 w-1.5 shrink-0 rounded-full bg-emerald-500" />
                  <span className="truncate text-xs font-semibold text-foreground">{row.person} · {row.name}</span>
                  {row.can_pair_write && (
                    <span className="rounded-full border border-emerald-500/35 bg-emerald-500/10 px-1.5 py-0.5 text-[10px] font-medium leading-none text-emerald-700 dark:text-emerald-400">
                      Pairing
                    </span>
                  )}
                  {!row.can_pair_write && row.chat_share === 'summaries' && (
                    <span className="rounded-full bg-muted px-1.5 py-0.5 text-[10px] text-muted-foreground">Summaries only</span>
                  )}
                  {!row.can_pair_write && row.chat_share === 'agent' && (
                    <span className="inline-flex items-center gap-0.5 rounded-full bg-muted px-1.5 py-0.5 text-[10px] text-muted-foreground">
                      <MessageSquareLock className="h-2.5 w-2.5" aria-hidden="true" /> Private chat
                    </span>
                  )}
                  <CodingCliIcon provider={row.cli || row.engine || 'terminal'} className="inline-flex h-3.5 w-3.5 shrink-0 opacity-80" />
                  <AgentPlaceMark place={row.place === 'server' ? 'server' : 'mac'} />
                </div>
                {(row.work_context || !!row.overlaps?.length) && (
                  <div className="flex flex-wrap items-center gap-1">
                    {row.work_context && <WorkContextChip workContext={row.work_context} interactive />}
                    {!!row.overlaps?.length && (
                      <OverlapChip
                        overlaps={row.overlaps}
                        interactive
                        target={target}
                        team={teamState}
                        projectId={projectId}
                        myBranch={row.work_context?.branch}
                        hasOwnAgent={hasOwnAgent}
                      />
                    )}
                  </div>
                )}
                {row.last_message && <p className="truncate text-[11px] text-muted-foreground">{row.last_message}</p>}
              </div>
              <div className="flex shrink-0 items-center gap-1">
                {row.online_project && (
                  <button
                    type="button"
                    onClick={() => {
                      const pid = row.online_project!.replace(/^project:/, '')
                      if (target.connection) openProjectInPlace(target.connection, { surface: 'work', id: pid })
                      else window.open(`/projects/${encodeURIComponent(pid)}`, '_blank', 'noopener')
                    }}
                    className="rounded-md border border-border bg-background px-2 py-1 text-[11px] text-muted-foreground hover:bg-muted hover:text-foreground"
                  >
                    Project
                  </button>
                )}
                <button
                  type="button"
                  onClick={() => openLiveAgent(row)}
                  className={row.in_chat
                    ? 'rounded-md border border-primary/40 bg-primary/10 px-2.5 py-1 text-[11px] font-medium text-primary hover:bg-primary/15'
                    : 'rounded-md bg-primary px-2.5 py-1 text-[11px] font-medium text-primary-foreground hover:opacity-90'}
                >
                  {row.in_chat ? 'In chat' : row.can_pair_write ? 'Join pair' : row.chat_share === 'summaries' || row.chat_share === 'agent' ? 'Ask' : 'Open'}
                </button>
              </div>
            </div>
          ))}

          {idleRows.length > 0 && (
            <div className="space-y-1.5 pt-1">
              <p className="text-[11px] font-medium text-muted-foreground">Recently active</p>
              {idleRows.map(row => (
                <div key={row.id} className="flex items-center gap-2 rounded-lg border border-border/70 px-2.5 py-1.5 text-xs">
                  <Avatar {...row} name={row.person} connection={target.connection} className="h-5 w-5 shrink-0 text-[9px]" />
                  <div className="min-w-0 flex-1">
                    <div className="flex flex-wrap items-center gap-1.5">
                      <span className="truncate font-medium text-foreground">{row.person} · {row.name}</span>
                      {row.chat_share === 'summaries' && (
                        <span className="rounded-full bg-muted px-1.5 py-0.5 text-[10px] text-muted-foreground">Summaries only</span>
                      )}
                      {row.chat_share === 'agent' && (
                        <span className="rounded-full bg-muted px-1.5 py-0.5 text-[10px] text-muted-foreground">Private chat</span>
                      )}
                      {row.last_message_at && (
                        <span className="text-[10.5px] text-muted-foreground">{formatRelativeIso(row.last_message_at)}</span>
                      )}
                    </div>
                    {row.work_context && <div className="mt-0.5"><WorkContextChip workContext={row.work_context} compact /></div>}
                  </div>
                  <button
                    type="button"
                    onClick={() => openLiveAgent(row)}
                    className="shrink-0 rounded-md border border-border bg-background px-2 py-0.5 text-[11px] text-muted-foreground hover:bg-muted hover:text-foreground"
                  >
                    {row.chat_share === 'summaries' || row.chat_share === 'agent' ? 'Ask' : 'Read'}
                  </button>
                </div>
              ))}
            </div>
          )}
        </div>
      )}
    </section>
  )
}

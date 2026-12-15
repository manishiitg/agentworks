import { AgentMark } from '../../components/chat/AgentIcon'
import { AgentInTeamMark, agentTeamShareFromRow, describeAgentShare } from '../../components/chat/AgentInTeamMark'
import { useEffect, useRef, useState } from 'react'
import { CodingCliIcon } from '../../components/chat/CodingCliIcon'
import { crewTerminalTarget, isSteadyTeamRefusal, teamRequest, teamUpdateMatchesProject, type TeamTarget } from './teamApi'
import { openTerminalConversation, useShownTerminalConversation } from './terminalConversationSelection'
import { useAuthStore } from '../../stores/useAuthStore'
import { useLiveRefetch } from '../../hooks/useLiveRefetch'
import { getRawActiveWorkspaceId } from '../../utils/desktopConnection'
import { captureChatIdentity, isChatIdentityCurrent } from '../../utils/chatIdentity'
import { sidebarAgentListClass, sidebarAgentRowClass, sidebarSelectedRowClass } from '../../components/workspace/sidebarAgentLayout'

export type OwnTerminalAgent = { activity?:'Working'|'Waiting for you'|'Idle'|'Offline'; audience?: string; shared?: boolean; id: string; name: string; provider: string; provider_name: string; app?: 'desktop'; address: string; online: boolean; presence: string }

type CachedTerminalAgents = { identity: number; key: string; target: TeamTarget; agents: OwnTerminalAgent[] }
const terminalAgentsCache = new Map<string, CachedTerminalAgents>()

function readCachedTerminalAgents(key: string): CachedTerminalAgents | undefined {
  const cached = terminalAgentsCache.get(key)
  if (!cached) return undefined
  if (!isChatIdentityCurrent(cached.identity)) {
    terminalAgentsCache.delete(key)
    return undefined
  }
  return cached
}

export function clearOwnTerminalAgentsCache() {
  terminalAgentsCache.clear()
}

const isOfflineTerminalAgent = (item: OwnTerminalAgent) => !item.online && (!item.activity || item.activity === 'Offline')

/** Same owner-only server rows on Mac/web; never insert a native session into
 * the writable app-chat store. Identity changes or a failed read drop private data,
 * while same-identity remounts (switching projects) reuse the last list to avoid sidebar jumps. */
export function OwnTerminalAgents({ projectId, connection = getRawActiveWorkspaceId(), nested = false }: { projectId: string; connection?: string; nested?: boolean }) {
  const selected=useShownTerminalConversation(projectId, connection)?.agent.id
  const account = useAuthStore(state => state.user?.id)
  const key = JSON.stringify([account, connection, projectId])
  const [state, setState] = useState<CachedTerminalAgents | undefined>(() => readCachedTerminalAgents(key))
  const [pollStopped, setPollStopped] = useState(false)
  const targetProjectRef = useRef<string | undefined>(undefined)
  const refresh = useRef(() => {})
  useEffect(() => {
    let active = true, reading = false
    const identity = captureChatIdentity()
    let resolvedTarget: TeamTarget | undefined
    targetProjectRef.current = undefined
    setPollStopped(false)
    const read = async () => {
      if (reading || !active || document.hidden) return
      reading = true
      try {
        // Reuse this effect's already-resolved target across live/focus refreshes so SSH/Mac
        // sidebar rows do not re-fetch GET /api/crew-sync/{project} every tick; clear on
        // team-updated or error (#7913).
        const target = resolvedTarget ?? await crewTerminalTarget(projectId, connection)
        resolvedTarget = target
        targetProjectRef.current = target.project
        const data = await teamRequest<{ agents: OwnTerminalAgent[] }>(target, '/terminal-agents')
        if (active && isChatIdentityCurrent(identity)) {
          setPollStopped(false)
          const next: CachedTerminalAgents = { identity, key, target, agents: data.agents }
          terminalAgentsCache.set(key, next)
          setState(next)
        }
      } catch (cause) {
        resolvedTarget = undefined
        terminalAgentsCache.delete(key)
        if (active) {
          setState(undefined)
          if (isChatIdentityCurrent(identity) && isSteadyTeamRefusal(cause)) {
            setPollStopped(true)
          }
        }
      }
      finally { reading = false }
    }
    refresh.current = () => { void read() }
    const onTeamUpdated = (event: Event) => {
      if (!teamUpdateMatchesProject(event, projectId, targetProjectRef.current)) return
      resolvedTarget = undefined
      setPollStopped(false)
      void read()
    }
    window.addEventListener('agentworks:team-updated', onTeamUpdated)
    void read()
    return () => { active = false; refresh.current = () => {}; window.removeEventListener('agentworks:team-updated', onTeamUpdated) }
  }, [key, projectId, connection])
  useLiveRefetch(() => refresh.current(), { kinds: ['sessions', 'crew_panel'], project: projectId, connection, ignoreUnscopedSessions: true, scopeKey: key, fallbackMs: 60_000, safetyMs: 0, minIntervalMs: 15_000, refreshOnFocus: true, wakeDelayMs: 260, enabled: !pollStopped })
  const current = state?.key === key && isChatIdentityCurrent(state.identity) ? state : readCachedTerminalAgents(key)
  if (!current?.agents.length) return null
  const onlineAgents = current.agents.filter(item => !isOfflineTerminalAgent(item))
  if (!onlineAgents.length) return null
  // A calm row like the app agents' (owner, 7 Dec mockup): the app's icon, the name, then only the running or
  // needs-you mark, or the people icon when shared. App, place, state and sharing are in the row's hover text.
  const renderAgent = (item: OwnTerminalAgent) => {
    const mark = item.activity === 'Working' ? 'running' : item.activity === 'Waiting for you' ? 'waiting' : null
    const title = [
      `${item.name} · ${item.provider_name}${item.app === 'desktop' ? ' desktop app' : ''} chat on this Mac`,
      item.activity || 'Status unavailable',
      item.presence === 'Terminal closed' ? 'Terminal closed' : '',
      describeAgentShare(agentTeamShareFromRow({ mine: true, audience: item.audience, shared: item.shared }))?.tooltip || '',
    ].filter(Boolean).join(' · ')
    return <button key={item.id} type="button" role="listitem" data-theme-row="agent" data-theme-agent-state={mark || 'quiet'} data-theme-agent-selected={selected === item.id ? 'true' : 'false'} aria-current={selected===item.id?'page':undefined} title={title} onClick={() => openTerminalConversation(projectId, current.target, item, true)} className={`group relative ${sidebarAgentRowClass} gap-2 ${selected===item.id?sidebarSelectedRowClass:'text-muted-foreground hover:bg-muted hover:text-foreground'}`}>
      <CodingCliIcon provider={item.provider} label={item.app === 'desktop' ? `${item.provider_name} desktop app` : item.provider_name} />
      <span className="min-w-0 flex-1 truncate">{item.name}</span>
      {mark ? <AgentMark state={mark} dot /> : <AgentInTeamMark share={agentTeamShareFromRow({ mine: true, audience: item.audience, shared: item.shared })} connection={connection} />}
    </button>
  }
  return <div className={nested ? '' : sidebarAgentListClass} role="group" aria-label="Your terminal agents">
    {onlineAgents.map(renderAgent)}
  </div>
}

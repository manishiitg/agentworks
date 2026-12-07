import { AgentMark } from '../../components/chat/AgentIcon'
import { AgentInTeamMark } from '../../components/chat/AgentInTeamMark'
import { useEffect, useRef, useState } from 'react'
import { ChevronRight } from 'lucide-react'
import { CodingCliIcon } from '../../components/chat/CodingCliIcon'
import { crewTerminalTarget, isSteadyTeamRefusal, teamRequest, teamUpdateMatchesProject, type TeamTarget } from './teamApi'
import { openTerminalConversation, useTerminalConversationSelection } from './terminalConversationSelection'
import { useAuthStore } from '../../stores/useAuthStore'
import { useLiveRefetch } from '../../hooks/useLiveRefetch'
import { getRawActiveWorkspaceId } from '../../utils/desktopConnection'
import { captureChatIdentity, isChatIdentityCurrent } from '../../utils/chatIdentity'
import { sidebarAgentDisclosureClass, sidebarAgentListClass, sidebarAgentRowClass, sidebarSelectedRowClass } from '../../components/workspace/sidebarAgentLayout'

export type OwnTerminalAgent = { activity?:'Working'|'Waiting for you'|'Idle'|'Offline'; in_team?:boolean; id: string; name: string; provider: string; provider_name: string; app?: 'desktop'; address: string; online: boolean; presence: string }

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
  const selection=useTerminalConversationSelection(state=>state.selection)
  const selected=selection&&isChatIdentityCurrent(selection.identity)&&selection.workspace===connection&&selection.projectId===projectId?selection.agent.id:undefined
  const account = useAuthStore(state => state.user?.id)
  const key = JSON.stringify([account, connection, projectId])
  const [state, setState] = useState<CachedTerminalAgents | undefined>(() => readCachedTerminalAgents(key))
  const [showOffline, setShowOffline] = useState(false)
  const [pollStopped, setPollStopped] = useState(false)
  const targetProjectRef = useRef<string | undefined>(undefined)
  const refresh = useRef(() => {})
  useEffect(() => {
    let active = true, reading = false
    const identity = captureChatIdentity()
    targetProjectRef.current = undefined
    setPollStopped(false)
    const read = async () => {
      if (reading || !active || document.hidden) return
      reading = true
      try {
        const target = await crewTerminalTarget(projectId, connection)
        targetProjectRef.current = target.project
        const data = await teamRequest<{ agents: OwnTerminalAgent[] }>(target, '/terminal-agents')
        if (active && isChatIdentityCurrent(identity)) {
          setPollStopped(false)
          const next: CachedTerminalAgents = { identity, key, target, agents: data.agents }
          terminalAgentsCache.set(key, next)
          setState(next)
        }
      } catch (cause) {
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
      setPollStopped(false)
      void read()
    }
    window.addEventListener('agentworks:team-updated', onTeamUpdated)
    void read()
    return () => { active = false; refresh.current = () => {}; window.removeEventListener('agentworks:team-updated', onTeamUpdated) }
  }, [key, projectId, connection])
  useLiveRefetch(() => refresh.current(), { kinds: ['sessions', 'crew_panel'], project: projectId, scopeKey: key, fallbackMs: 60_000, safetyMs: 0, minIntervalMs: 15_000, refreshOnFocus: true, enabled: !pollStopped })
  const current = state?.key === key && isChatIdentityCurrent(state.identity) ? state : readCachedTerminalAgents(key)
  if (!current?.agents.length) return null
  const onlineAgents = current.agents.filter(item => !isOfflineTerminalAgent(item))
  const offlineAgents = current.agents.filter(isOfflineTerminalAgent)
  const offlineOpen = showOffline || offlineAgents.some(item => item.id === selected)
  // A calm row like the app agents' (owner, 7 Dec mockup): the app's icon, the name, then only the running or
  // needs-you mark, or the people icon when shared. App, place, state and sharing are in the row's hover text.
  const renderAgent = (item: OwnTerminalAgent) => {
    const mark = item.activity === 'Working' ? 'running' : item.activity === 'Waiting for you' ? 'waiting' : null
    const title = [
      `${item.name} · ${item.provider_name}${item.app === 'desktop' ? ' desktop app' : ''} chat on this Mac`,
      item.activity || 'Status unavailable',
      item.presence === 'Terminal closed' ? 'Terminal closed' : '',
      item.in_team ? 'shared with the Team' : '',
    ].filter(Boolean).join(' · ')
    return <button key={item.id} type="button" role="listitem" data-theme-row="agent" data-theme-agent-state={mark || 'quiet'} data-theme-agent-selected={selected === item.id ? 'true' : 'false'} aria-current={selected===item.id?'page':undefined} title={title} onClick={() => openTerminalConversation(projectId, current.target, item, true)} className={`group ${sidebarAgentRowClass} gap-2 ${selected===item.id?sidebarSelectedRowClass:'text-muted-foreground hover:bg-muted hover:text-foreground'}`}>
      <CodingCliIcon provider={item.provider} label={item.app === 'desktop' ? `${item.provider_name} desktop app` : item.provider_name} />
      <span className="min-w-0 flex-1 truncate">{item.name}</span>
      {mark ? <AgentMark state={mark} dot /> : <AgentInTeamMark on={item.in_team} />}
    </button>
  }
  return <div className={nested ? '' : sidebarAgentListClass} role="group" aria-label="Your terminal agents">
    {onlineAgents.map(renderAgent)}
    {offlineAgents.length > 0 && <>
      <button type="button" aria-expanded={offlineOpen} onClick={() => setShowOffline(value => !value)} className={sidebarAgentDisclosureClass}>
        <ChevronRight aria-hidden="true" className={`h-3 w-3 transition-transform ${offlineOpen ? 'rotate-90' : ''}`} />Offline · {offlineAgents.length}
      </button>
      {offlineOpen && <div role="group" aria-label="Offline terminal agents">{offlineAgents.map(renderAgent)}</div>}
    </>}
  </div>
}

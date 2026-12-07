import { AgentMark } from '../../components/chat/AgentIcon'
import { AgentInTeamMark } from '../../components/chat/AgentInTeamMark'
import { useEffect, useRef, useState } from 'react'
import { ChevronRight, Monitor, Terminal } from 'lucide-react'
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
  const renderAgent = (item: OwnTerminalAgent) => <button key={item.id} type="button" role="listitem" data-theme-row="agent" data-theme-agent-state={item.activity === 'Working' ? 'running' : item.activity === 'Waiting for you' ? 'waiting' : 'quiet'} data-theme-agent-selected={selected === item.id ? 'true' : 'false'} aria-current={selected===item.id?'page':undefined} title={`${item.name} · ${item.provider_name}${item.app === 'desktop' ? ' (desktop app)' : ''} · ${item.activity || 'Status unavailable'}${item.presence === 'Terminal closed' ? ' · Terminal closed' : ''}`} onClick={() => openTerminalConversation(projectId, current.target, item, true)} className={`group ${sidebarAgentRowClass} gap-1.5 ${selected===item.id?sidebarSelectedRowClass:'text-muted-foreground hover:bg-muted hover:text-foreground'}`}>
    {selected===item.id&&<span aria-hidden="true" data-sidebar-active-bar="active" className="pointer-events-none absolute inset-y-1.5 left-[1px] w-[2.5px] rounded-full bg-primary" />}
    {item.app === 'desktop' ? <Monitor aria-label="Claude desktop app" className="h-3.5 w-3.5 shrink-0" /> : <Terminal aria-hidden="true" className="h-3.5 w-3.5 shrink-0" />}<span className="min-w-0 flex-1 truncate">{item.name}</span><AgentInTeamMark on={item.in_team} /><AgentMark state={item.activity==='Working'?'running':item.activity==='Waiting for you'?'waiting':null} dot/>
    <img src={`/provider-icons/${item.provider === 'codex-cli' ? 'codex.png' : 'claude.ico'}`} alt={item.provider_name} title={item.provider_name} className="h-3.5 w-3.5 shrink-0 object-contain" />
    <span className="shrink-0 text-[11px]">{item.activity || 'Status unavailable'}</span>
  </button>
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

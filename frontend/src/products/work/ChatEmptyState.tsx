import { hasTeamPanel } from './teamPanelKind'
import { useEffect, useState } from 'react'
import api from '../../services/api'
import { useAuthStore } from '../../stores/useAuthStore'
import { useChatStore } from '../../stores/useChatStore'
import { teamAgentFor, teamAgentForTab, useTeamTab } from './teamApi'
import { isOnlineProjectBuilderRead } from './teamRoster'
import { ProjectWelcome, useProjectWelcome } from './ProjectWelcome'
import { CHAT_INSERT_QUOTE_EVENT, type InsertQuoteDetail } from '../../components/chat/ReplyQuote'
import { GitFork, Pencil, Sparkles } from 'lucide-react'
import { useProjectSetupImport } from './FolderSetup'
import { AGENT_START_OPTION_EVENT, FOLDER_CHAT_IMPORTED_EVENT, type AgentStartOption, type ImportedFolderChat } from './agentStartOption'
import { useYourComputerSummary } from './YourComputerPanel'
import { TID } from '../../testids'
import { TeamOnboardingPlan } from './TeamOnboardingPlan'
import { AgentPlaces } from './AgentPlaces'
import { ContinueClaudeSessionSheet, useClaudeSessions } from './ContinueClaudeSession'

/** Puts a starter's request in this chat's message box, ready to finish and send. */
export function startInChat(tabId: string, text: string): boolean {
  const detail: InsertQuoteDetail = { tabId, text, plain: true }
  window.dispatchEvent(new CustomEvent(CHAT_INSERT_QUOTE_EVENT, { detail }))
  return Boolean(detail.handled)
}

/** The server's lines for a teammate's chat: private replaces it; "" for the viewer's own tabs. */
export function useChatShareLines(tabId?: string | null) {
  const tab = useChatStore(state => (tabId ? state.chatTabs[tabId] : undefined))
  const viewer = useAuthStore(state => state.user?.id)
  // Own schedule/run history is non-writable too; it is not a teammate chat.
  const watching = tab?.metadata?.agentProfileTabCanWrite === false && (!viewer || tab.metadata.agentProfileTabOwnerID !== viewer)
  const team = useTeamTab(watching ? tab?.metadata?.agentProfileProjectId : undefined)
  const agent = watching ? teamAgentFor(team.view?.agents, tab?.metadata?.agentProfileConversationKey) : undefined
  const builderRead = watching && isOnlineProjectBuilderRead({
    view: team.view,
    projectId: tab?.metadata?.agentProfileProjectId,
    key: tab?.metadata?.agentProfileConversationKey,
    ownerId: tab?.metadata?.agentProfileTabOwnerID,
    place: agent?.place,
    chatLocation: tab?.metadata?.agentProfileChatLocation,
    onlineProject: tab?.metadata?.agentProfileOnlineProject,
    rowCoOwnerRead: tab?.metadata?.agentProfileCoOwnerRead === true,
  })
  // A chat its owner is pairing with you, or a fellow builder's online project chat (#8491), shows in full.
  if (watching && !team.error && (agent?.chat_invited || agent?.can_pair_write || builderRead)) return { private: '' }
  return { private: !watching ? '' : team.error ? 'Could not check access to this chat. Refresh the Team and try again.' : !team.view ? 'Checking access to this chat…' : !agent?.in_team ? 'This agent’s chat is not available to you now.' : agent.chat_private_line || '' }
}

/** Whether chats can be brought into the project a chat elsewhere runs in (#6764, #8767); its own server or machine answers. */
function usePlaceChatImport(projectId?: string, connection?: string) {
  const [found, setFound] = useState<{ projectId: string; connection?: string; chats: boolean; other: boolean }>()
  useEffect(() => {
    if (!projectId) return
    const abort = new AbortController()
    void api.get('/api/agent-profiles/work/local-project', {
      params: { project_id: projectId, availability: true },
      ...(connection ? { connection } : {}),
      signal: abort.signal,
    })
      .then(({ data }) => { if (!abort.signal.aborted) setFound({ projectId, connection, chats: !!data.can_import_local_chats, other: !!data.can_import_other_chats }) })
      .catch(() => {})
    return () => abort.abort()
  }, [projectId, connection])
  return found && found.projectId === projectId && found.connection === connection ? found : undefined
}

/** A new chat's light empty state (owner, 3 Nov): the tab's name and one line, plus, for your own agent In team, one
 * line saying the Team sees it (from the Team tab's server reading, the same words in the Mac app and on the website).
 * Your own new agent also lists the other ways to start (owner, 7 Dec, #6198: they left the header's New agent arrow):
 * give it a name, fork an agent, import a chat, bring in the folder's setup. The first message replaces it all. */
export function ChatEmptyState({ tabId, canImportChat = false, projectName = '' }: { tabId?: string | null; canImportChat?: boolean; projectName?: string }) {
  const tab = useChatStore(state => (tabId ? state.chatTabs[tabId] : undefined))
  const isDefault = tab?.metadata?.agentProfileIsDefaultAgent === true
  const own = tab?.metadata?.agentProfileTabCanWrite !== false
  const projectId = tab?.metadata?.agentProfileProjectId
  const macOff = useYourComputerSummary(tab?.metadata?.agentProfileChatLocation === 'mac', projectId) === 'mac_off'
  const team = useTeamTab(projectId)
  const agent = own ? teamAgentForTab(team, tab?.metadata?.agentProfileConversationKey, isDefault, own) : undefined
  const shared = Boolean(hasTeamPanel(team.view) && agent?.in_team)
  // The project's welcome page, when it has one, replaces the line in your own new chats (owner, 25 Nov).
  const welcome = useProjectWelcome(own && !macOff ? projectId : undefined)
  const starting = own && !isDefault && !macOff && Boolean(projectId && tabId)
  // A chat on a machine or online starts there: its own project's folder and chats, not this Mac's (#6764).
  const place = tab?.metadata?.agentProfileOnlineProject
  const placeImport = usePlaceChatImport(starting ? place?.id : undefined, starting ? place?.connection || undefined : undefined)
  const importsChat = place ? Boolean(placeImport?.chats || placeImport?.other) : canImportChat
  // The project's own folder, or another folder the person picks (#6205).
  // One step for a folder's chats and setup (#7241): each chat brought in opens as an agent here.
  const setup = useProjectSetupImport(starting ? place?.id || projectId : undefined, 'this folder', importsChat && projectId ? {
    connection: place?.connection || undefined,
    onImported: chat => { window.dispatchEvent(new CustomEvent<ImportedFolderChat>(FOLDER_CHAT_IMPORTED_EVENT, { detail: { projectId, place, chat } })) },
  } : undefined)
  // Continue a Claude Code session here too (owner, 15 Dec; SSH machine projects added #8767): on this Mac or an SSH machine.
  const isSSHPlace = place?.kind === 'ssh' && Boolean(place.connection)
  const claudeSessions = useClaudeSessions(starting && (!place || isSSHPlace))
  const [claudeOpen, setClaudeOpen] = useState(false)
  // Team onboarding's first day (#8644): a teammate's own empty chat shows the first task and who to ask, even before
  // they have any other chat. Hidden for the Team's owner and while the feature is off (the server decides).
  const firstDay = own && projectId && team.target ? <TeamOnboardingPlan compact target={team.target} projectId={projectId} onStart={tabId ? text => startInChat(tabId, text) : undefined} /> : null
  if (macOff) return <div data-theme-surface="empty" data-testid="mac-chat-offline-empty" className="flex flex-1 flex-col items-center justify-center gap-1.5 p-6 text-center text-sm text-muted-foreground">
    {tab?.name && <p className="font-medium text-foreground/80">{tab.name}</p>}
    <p>Your Mac is offline. Earlier messages will appear when it reconnects.</p>
  </div>
  // Where it runs, changed here until the first message (#6841); its folder and name come from this Mac's project.
  const places = starting && projectId && tabId ? <AgentPlaces key={tabId} tabId={tabId} projectId={projectId} projectName={projectName} current={place} /> : null
  if (welcome && tabId) return <div className="flex flex-1 flex-col overflow-y-auto">
    <ProjectWelcome page={welcome} onStart={text => startInChat(tabId, text)} />
    {firstDay && <div className="mx-auto w-full max-w-3xl px-6 pb-4">{firstDay}</div>}
    {places && <div className="mx-auto w-full max-w-xl px-6 pb-4">{places}</div>}
    {shared && <p className="pb-4 text-center text-xs text-muted-foreground">Shared with team · people in this project's Team can watch this agent</p>}
  </div>
  const ask = (option: AgentStartOption['option']) => {
    if (projectId && tabId) window.dispatchEvent(new CustomEvent<AgentStartOption>(AGENT_START_OPTION_EVENT, { detail: { projectId, tabId, option } }))
  }
  const options = starting ? [
    { key: 'name', testId: TID.AGENT_START_NAME, icon: Pencil, label: 'Give it a name…', line: 'Otherwise it is named from your first message', run: () => ask('name') },
    { key: 'fork', testId: TID.AGENT_START_FORK, icon: GitFork, label: 'Fork an existing agent…', line: 'Start from a copy of one of this project’s agents', run: () => ask('fork') },
    // Its own folder when it has chats or setup; else another folder the person picks.
    setup.hasOwn || (importsChat && (!place || placeImport?.chats)) ? { key: 'bring', testId: TID.AGENT_START_SETUP, icon: Sparkles, label: 'Bring in this folder…', line: setup.own?.summary ? `Chats and ${setup.own.summary}` : 'Its Claude Code, Codex and Cursor chats and setup', run: setup.open }
      : setup.canPickOther && setup.pickOther && { key: 'bring', testId: TID.AGENT_START_SETUP, icon: Sparkles, label: 'Bring in a folder…', line: 'Chats and setup from Claude Code, Codex or Cursor', run: () => void setup.pickOther?.() },
    (!place || isSSHPlace) && claudeSessions.length > 0 && { key: 'claude', icon: Sparkles, label: 'Continue a Claude Code session…', line: `${claudeSessions.length} recent from Claude Code and the Claude app`, run: () => setClaudeOpen(true) },
  ].filter(Boolean) as { key: string; testId?: string; icon: typeof Pencil; label: string; line: string; run: () => void }[] : []
  if (options.length === 0) return <div data-theme-surface="empty" className="flex flex-1 flex-col items-center justify-center gap-1 p-6 text-center text-sm text-muted-foreground">
    {!isDefault && tab?.name && <p className="font-medium text-foreground/70">{tab.name}</p>}
    <p>{own ? 'Send a message to start.' : 'No messages yet.'}</p>
    {firstDay}
    {shared && <p className="text-xs">Shared with team · people in this project's Team can watch this agent</p>}
  </div>
  return <div data-theme-surface="empty" className="flex flex-1 flex-col items-center justify-center gap-3 overflow-y-auto p-6 text-sm">
    {setup.sheet}
    {claudeOpen && (place?.id || projectId) && (
      <ContinueClaudeSessionSheet
        sessions={claudeSessions}
        project={{
          id: (isSSHPlace && place?.id) ? place.id : (projectId || ''),
          name: (isSSHPlace && place?.name) ? place.name : (projectName || 'this project'),
          connectionId: isSSHPlace ? place?.connection : undefined,
          machineName: isSSHPlace ? (place?.machineName || place?.name) : undefined,
        }}
        onClose={() => setClaudeOpen(false)}
      />
    )}
    {firstDay}
    <h2 className="text-center text-xl font-medium text-foreground">What should this agent do?</h2>
    {places}
    <div className="w-full max-w-sm rounded-xl border border-border bg-background p-1.5 text-left shadow-sm" aria-label="Other ways to start">
      {options.map(entry => <button key={entry.key} type="button" data-testid={entry.testId} onClick={entry.run} className="flex w-full items-center gap-2.5 rounded-lg px-3 py-2 text-left text-sm text-foreground hover:bg-muted focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring">
        <entry.icon className="h-4 w-4 shrink-0 text-muted-foreground" /><span className="min-w-0">{entry.label}<span className="block text-xs text-muted-foreground">{entry.line}</span></span></button>)}
    </div>
    {shared && <p className="text-xs text-muted-foreground">Shared with team · people in this project's Team can watch this agent</p>}
  </div>
}

import { useState } from 'react'
import { ChevronDown, Cloud, Server } from 'lucide-react'
import type { ChatTab } from '../../stores/useChatStore'
import { hasDesktopConnections, useConnectedWorkStore } from '../../stores/useConnectedWorkStore'
import { HeaderAgentSharing } from './ShareCrew'
import { homeFolder } from './FolderChoice'
import { teamAgentFor, type TeamTabState } from './teamApi'

/**
 * The header line of the person's own agent running in another place (#4121, #6730):
 * - Online: '☁ Online · <project> · Runs with your Mac closed' (+ Continue on this Mac + Share).
 * - SSH machine: '<machine icon> <machine> · <folder>' (+ Share: the Mac project's Team reaches it through this Mac, #6758).
 * The right pane follows this chat's remote project directly, so Open ↗ is not needed here.
 */
export function OnlineAgentLine({ tab, name, team }: { tab: ChatTab; name: string; team: TeamTabState }) {
  const online = tab.metadata?.agentProfileOnlineProject
  const key = tab.metadata?.agentProfileConversationKey
  const projectId = tab.metadata?.agentProfileProjectId
  const [open, setOpen] = useState(false)
  const sshConn = useConnectedWorkStore(state =>
    online?.kind === 'ssh' ? state.connections.find(item => item.id === online.connection && item.kind === 'ssh') : undefined,
  )
  if (!online) return null

  const row = teamAgentFor(team.view?.agents, key)
  const word = !row?.in_team ? 'Only me' : row.audience === 'chosen' ? 'Chosen people' : 'Whole Team'
  const share = row && projectId && <span className="relative shrink-0">
    <button type="button" aria-haspopup="dialog" aria-expanded={open} onClick={() => setOpen(!open)} className="inline-flex items-center gap-1 rounded-md border border-border px-2 py-0.5 text-xs hover:bg-muted">Share: {word}<ChevronDown aria-hidden="true" className="h-3 w-3" /></button>
    {open && <div role="dialog" aria-label={`Sharing for ${name}`} className="absolute right-0 top-8 z-50 max-h-[70vh] w-96 overflow-y-auto rounded-lg border border-border bg-surface-panel p-3 text-sm shadow-lg">
      <HeaderAgentSharing projectId={projectId} agentKey={row.id || row.key} />
    </div>}
  </span>

  if (online.kind === 'ssh') {
    const machine = online.machineName || sshConn?.name || online.connection
    const where = online.folder ? homeFolder(online.folder) : online.name
    const placeText = where && where !== machine ? `${machine} · ${where}` : machine
    const offline = sshConn?.ssh_state === 'offline' || sshConn?.ssh_state === 'reconnecting' || sshConn?.ssh_state === 'connecting'
    return <div className="flex min-w-0 flex-1 items-center gap-2 text-sm" data-chat-place="ssh">
      <span className="min-w-0 truncate font-medium">{name}</span>
      <span
        className={`inline-flex min-w-0 shrink items-center gap-1 rounded-full px-2 py-0.5 text-[11px] ${offline ? 'bg-amber-100 text-amber-900 dark:bg-amber-950/60 dark:text-amber-200' : 'bg-muted text-muted-foreground'}`}
        title={`Runs on ${online.folder ? `${machine} · ${online.folder}` : placeText}`}
      >
        <Server aria-hidden="true" className="h-3 w-3 shrink-0" />
        <span className="truncate">{placeText}</span>
        {offline && <span className="shrink-0">· {sshConn?.ssh_state === 'offline' ? 'Offline' : 'Connecting…'}</span>}
      </span>
      {offline && (
        <button
          type="button"
          onClick={() => { void useConnectedWorkStore.getState().refresh(true) }}
          className="shrink-0 rounded-md border border-border px-2 py-0.5 text-xs hover:bg-muted"
        >
          Try again
        </button>
      )}
      {share}
    </div>
  }

  return <div className="flex min-w-0 flex-1 items-center gap-2 text-sm" data-chat-place="online">
    <span className="min-w-0 truncate font-medium">{name}</span>
    <span
      className="inline-flex min-w-0 shrink items-center gap-1 rounded-full bg-emerald-100 px-2 py-0.5 text-[11px] text-emerald-800 dark:bg-emerald-900 dark:text-emerald-200"
      title={`Online · ${online.name} · Runs with your Mac closed`}
    >
      <Cloud aria-hidden="true" className="h-3 w-3 shrink-0" />
      <span className="truncate">Online · {online.name} · Runs with your Mac closed</span>
    </span>
    {projectId && key && hasDesktopConnections() && <button type="button" onClick={() => window.dispatchEvent(new CustomEvent('agentworks:continue-on-mac', { detail: { project: projectId, onlineProject: online.id, chatKey: key } }))} className="shrink-0 rounded-md border border-border px-2 py-0.5 text-xs hover:bg-muted">Continue on this Mac</button>}
    {share}
  </div>
}

import { useState } from 'react'
import { ChevronDown, Cloud } from 'lucide-react'
import type { ChatTab } from '../../stores/useChatStore'
import { HeaderAgentSharing } from './ShareCrew'
import { teamAgentFor, type TeamTabState } from './teamApi'

/**
 * The header line of the person's own agent in an online project (#4121, #6730):
 * shows where it runs ('☁ Online · <project> · Runs with your Mac closed') and
 * its Sharing card. The right pane follows this chat's online project directly,
 * so Open ↗ to the online project is no longer needed here.
 */
export function OnlineAgentLine({ tab, name, team }: { tab: ChatTab; name: string; team: TeamTabState }) {
  const online = tab.metadata?.agentProfileOnlineProject
  const key = tab.metadata?.agentProfileConversationKey
  const projectId = tab.metadata?.agentProfileProjectId
  const [open, setOpen] = useState(false)
  if (!online) return null
  const row = teamAgentFor(team.view?.agents, key)
  const word = !row?.in_team ? 'Only me' : row.audience === 'chosen' ? 'Chosen people' : 'Whole Team'
  return <div className="flex min-w-0 flex-1 items-center gap-2 text-sm" data-chat-place="online">
    <span className="min-w-0 truncate font-medium">{name}</span>
    <span
      className="inline-flex min-w-0 shrink items-center gap-1 rounded-full bg-emerald-100 px-2 py-0.5 text-[11px] text-emerald-800 dark:bg-emerald-900 dark:text-emerald-200"
      title={`Online · ${online.name} · Runs with your Mac closed`}
    >
      <Cloud aria-hidden="true" className="h-3 w-3 shrink-0" />
      <span className="truncate">Online · {online.name} · Runs with your Mac closed</span>
    </span>
    {projectId && key && <button type="button" onClick={() => window.dispatchEvent(new CustomEvent('agentworks:continue-on-mac', { detail: { project: projectId, onlineProject: online.id, chatKey: key } }))} className="shrink-0 rounded-md border border-border px-2 py-0.5 text-xs hover:bg-muted">Continue on this Mac</button>}
    {row && projectId && <span className="relative shrink-0">
      <button type="button" aria-haspopup="dialog" aria-expanded={open} onClick={() => setOpen(!open)} className="inline-flex items-center gap-1 rounded-md border border-border px-2 py-0.5 text-xs hover:bg-muted">Share: {word}<ChevronDown aria-hidden="true" className="h-3 w-3" /></button>
      {open && <div role="dialog" aria-label={`Sharing for ${name}`} className="absolute right-0 top-8 z-50 max-h-[70vh] w-96 overflow-y-auto rounded-lg border border-border bg-surface-panel p-3 text-sm shadow-lg">
        <HeaderAgentSharing projectId={projectId} agentKey={row.id || row.key} />
      </div>}
    </span>}
  </div>
}

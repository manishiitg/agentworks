import { useEffect, useState } from 'react'
import { PinOff } from 'lucide-react'
import { Avatar } from '../../components/ui/Avatar'
import { sidebarAgentDisclosureClass, sidebarAgentRowClass, sidebarHoverRowClass, sidebarRowRadiusClass, sidebarSelectedRowClass } from '../../components/workspace/sidebarAgentLayout'
import { SidebarPinnedOrgAgents } from '../../components/workspace/SidebarPinnedOrgAgents'
import { orgAgentsApi, type OrgSharedBot } from '../../api/orgAgents'
import { useChatStore } from '../../stores/useChatStore'
import { useProductSurfaceStore } from '../../stores/useProductSurfaceStore'
import { openProjectInPlace } from '../../utils/openProjectInPlace'
import { AgentFace } from './AgentFace'
import { AgentPlaceIcon } from './AgentPlaceIcon'
import { useCompanyPageStore } from './company/companyPageStore'
import { onlineAgentRow, onlineAskTarget, ownOnlineAgentGroups, useOnlineAgents, type MenuProjects, type OwnOnlineGroup } from './onlineAgents'
import { openListedOwnAgent } from './openOwnOnlineAgent'
import { useProjectDashboardPage } from './projectDashboardOpen'
import { useProjectWorkflowPage } from './projectWorkflowOpen'
import { isDirectAskAgentShown, launchDirectAskAgent } from './sharedAgentPins'
import { closeSidebarToolTab } from './sidebarToolTabs'
import { TeamRoutes } from './TeamRoutes'
import type { TeamPanelAgent } from './TeamPanel'
import { useShownTerminalConversation } from './terminalConversationSelection'

const NO_AGENTS: TeamPanelAgent[] = []

/** The right panel's AI Teammates where there is no Team on screen. */
export function OnlineAgentsSection() {
  const projectId = useProductSurfaceStore(store => store?.selectedWorkProjectId) || ''
  return <div className="min-w-0 text-xs">
    <TeamRoutes agents={NO_AGENTS} target={{ project: projectId }} scope={'online:' + projectId} unifiedShare projectId={projectId} />
  </div>
}

const OWN_FIRST_ROWS = 8

/** The left menu's online agents: the pinned ones (owner, 19 Dec: one pin, the same for every agent), then in the Mac app
 * the person's own that no project in the menu lists, under their own project. On the website every project is an online
 * one, so its own agents are already in the project list. Pins are saved on the server; where Online Agents v1 is off,
 * the older list saved on this device stays. */
export function SidebarOnlineAgents({ activeServer, menu }: { activeServer: string; menu?: MenuProjects }) {
  const { v1, loaded, bots } = useOnlineAgents()
  const [showAll, setShowAll] = useState(false)
  const selectedProjectId = useProductSurfaceStore(store => store?.selectedWorkProjectId) || ''
  const shown = useShownTerminalConversation(selectedProjectId || undefined)
  const groups = v1 && menu ? ownOnlineAgentGroups(bots, menu) : []
  const ownShown = groups.reduce((count, group) => count + group.agents.length, 0)
  const own = bots.filter(bot => bot.mine && !bot.worker_for).length
  useEffect(() => {
    if (loaded && v1 && menu) console.info('[LEFT_MENU] event=own_online_agents', { own, shown_here: ownShown, projects: groups.length })
  }, [loaded, v1, !!menu, own, ownShown, groups.length]) // eslint-disable-line react-hooks/exhaustive-deps
  if (!loaded) return null
  if (!v1) return <SidebarPinnedOrgAgents activeServer={activeServer} />
  const pinned = bots.filter(bot => bot.pinned)
  if (!pinned.length && !groups.length) return null

  const leavePages = () => {
    useCompanyPageStore.getState().setOpen(false)
    closeSidebarToolTab()
    if (useProjectDashboardPage.getState().page) useProjectDashboardPage.getState().close()
    if (useProjectWorkflowPage.getState().page) useProjectWorkflowPage.getState().close()
  }
  const open = (bot: OrgSharedBot) => {
    leavePages()
    if (!openListedOwnAgent(bot)) {
      launchDirectAskAgent(selectedProjectId || bot.project_id, { project: bot.project_id, connection: bot.connection_id }, onlineAskTarget(bot))
    }
    window.dispatchEvent(new Event('close-app-sidebar'))
  }
  const openProject = (group: OwnOnlineGroup) => {
    leavePages()
    openProjectInPlace(group.connection, { surface: 'work', id: group.id }, 'left_menu')
    window.dispatchEvent(new Event('close-app-sidebar'))
  }
  const unpin = (bot: OrgSharedBot) => {
    orgAgentsApi.pin(bot.project_id, bot.chat_key, false, bot.connection_id)
      .catch(() => useChatStore.getState().addToast('Could not save the pin. Try again.', 'error'))
  }
  const agentRow = (bot: OrgSharedBot) => {
    const active = isDirectAskAgentShown(shown, bot.id)
    return <div key={`${bot.connection_id || 'local'}:${bot.id}`} role="listitem" data-testid={bot.pinned ? 'sidebar-pinned-online-agent' : 'sidebar-own-online-agent'} className={`group relative flex min-w-0 items-center ${sidebarRowRadiusClass} ${active ? sidebarSelectedRowClass : sidebarHoverRowClass}`}>
      <button type="button" aria-current={active ? 'page' : undefined} onClick={() => open(bot)}
        title={[bot.mine ? bot.name : `${bot.name} · ${bot.maker_name}`, bot.project_name ? `In ${bot.project_name}` : '', bot.purpose].filter(Boolean).join('\n')}
        className={`min-w-0 flex-1 ${sidebarAgentRowClass} gap-2 pr-7 focus:outline-none focus-visible:ring-2 focus-visible:ring-ring ${active ? 'font-medium text-foreground' : 'text-foreground/90 group-hover:text-foreground'}`}>
        <AgentFace icon={bot.icon} className="h-4 w-4 text-xs"><Avatar name={bot.maker_name || bot.name} connection={bot.connection_id} className="h-4 w-4 shrink-0 rounded-full text-[8px]" /></AgentFace>
        <span className="block min-w-0 truncate">{bot.name}</span>
        <span className="flex-1" />
        <AgentPlaceIcon agent={onlineAgentRow(bot)} className="h-3 w-3" />
      </button>
      {bot.pinned && <button type="button" aria-label={`Unpin ${bot.name}`} title="Unpin from left menu" onClick={() => unpin(bot)}
        className="absolute right-1 top-1/2 hidden h-6 w-6 -translate-y-1/2 place-items-center rounded bg-muted text-muted-foreground hover:text-foreground focus-visible:grid focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring group-hover:grid group-focus-within:grid max-md:grid">
        <PinOff aria-hidden="true" className="h-3 w-3" />
      </button>}
    </div>
  }
  let left = showAll ? Infinity : OWN_FIRST_ROWS
  const visibleGroups = groups.flatMap(group => {
    const agents = group.agents.slice(0, left)
    left -= agents.length
    return agents.length ? [{ group, agents }] : []
  })

  return <>
    {pinned.length > 0 && <section aria-label="Pinned AI Teammates" data-testid="sidebar-pinned-agents" className="mb-2.5 shrink-0 space-y-0.5">
      <h2 className="px-2 pb-0.5 pt-1 text-xs font-medium text-muted-foreground">Pinned AI Teammates</h2>
      <div role="list" aria-label="Pinned AI Teammates" className="space-y-0.5">{pinned.map(agentRow)}</div>
    </section>}
    {groups.length > 0 && <section aria-label="Your online agents" data-testid="sidebar-own-online-agents" className="mb-2.5 shrink-0 space-y-0.5">
      <h2 className="px-2 pb-0.5 pt-1 text-xs font-medium text-muted-foreground">Your online agents</h2>
      {visibleGroups.map(({ group, agents }) => <div key={group.id}>
        <button type="button" title={`Open ${group.name}`} onClick={() => openProject(group)}
          className="flex h-6 w-full min-w-0 items-center rounded-md px-2 text-left text-xs text-muted-foreground hover:bg-muted hover:text-foreground focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring max-md:min-h-11"><span className="truncate">{group.name}</span></button>
        <div role="list" aria-label={`Your online agents in ${group.name}`} className="space-y-0.5">{agents.map(agentRow)}</div>
      </div>)}
      {ownShown > OWN_FIRST_ROWS && <button type="button" aria-expanded={showAll} onClick={() => setShowAll(value => !value)} className={sidebarAgentDisclosureClass}>
        {showAll ? 'Show fewer' : `Show all ${ownShown}`}
      </button>}
    </section>}
  </>
}

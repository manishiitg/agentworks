import { PinOff } from 'lucide-react'
import { Avatar } from '../../components/ui/Avatar'
import { sidebarAgentRowClass, sidebarHoverRowClass, sidebarRowRadiusClass, sidebarSelectedRowClass } from '../../components/workspace/sidebarAgentLayout'
import { SidebarPinnedOrgAgents } from '../../components/workspace/SidebarPinnedOrgAgents'
import { orgAgentsApi, type OrgSharedBot } from '../../api/orgAgents'
import { useChatStore } from '../../stores/useChatStore'
import { useProductSurfaceStore } from '../../stores/useProductSurfaceStore'
import { AgentFace } from './AgentFace'
import { AgentPlaceIcon } from './AgentPlaceIcon'
import { useCompanyPageStore } from './company/companyPageStore'
import { onlineAgentRow, onlineAskTarget, useOnlineAgents } from './onlineAgents'
import { openListedOwnAgent } from './openOwnOnlineAgent'
import { useProjectDashboardPage } from './projectDashboardOpen'
import { useProjectWorkflowPage } from './projectWorkflowOpen'
import { isDirectAskAgentShown, launchDirectAskAgent } from './sharedAgentPins'
import { closeSidebarToolTab } from './sidebarToolTabs'
import { TeamRoutes } from './TeamRoutes'
import type { TeamPanelAgent } from './TeamPanel'
import { useShownTerminalConversation } from './terminalConversationSelection'

const NO_AGENTS: TeamPanelAgent[] = []

/** The right panel's Agents list where there is no Team on screen: the person's own online agents and the ones they pinned. */
export function OnlineAgentsSection() {
  const projectId = useProductSurfaceStore(store => store?.selectedWorkProjectId) || ''
  return <div className="min-w-0 text-xs">
    <TeamRoutes agents={NO_AGENTS} target={{ project: projectId }} scope={'online:' + projectId} openOwn={() => undefined} unifiedShare projectId={projectId} />
  </div>
}

/** The left menu's pinned online agents (owner, 19 Dec: one pin, the same for every agent). Pins are saved on the server;
 * where Online Agents v1 is off, the older list saved on this device stays. */
export function SidebarPinnedAgents({ activeServer }: { activeServer: string }) {
  const { v1, loaded, bots } = useOnlineAgents()
  const selectedProjectId = useProductSurfaceStore(store => store?.selectedWorkProjectId) || ''
  const shown = useShownTerminalConversation(selectedProjectId || undefined)
  if (!loaded) return null
  if (!v1) return <SidebarPinnedOrgAgents activeServer={activeServer} />
  const pinned = bots.filter(bot => bot.pinned)
  if (!pinned.length) return null

  const open = (bot: OrgSharedBot) => {
    useCompanyPageStore.getState().setOpen(false)
    closeSidebarToolTab()
    if (useProjectDashboardPage.getState().page) useProjectDashboardPage.getState().close()
    if (useProjectWorkflowPage.getState().page) useProjectWorkflowPage.getState().close()
    if (!openListedOwnAgent(bot)) {
      launchDirectAskAgent(selectedProjectId || bot.project_id, { project: bot.project_id, connection: bot.connection_id }, onlineAskTarget(bot))
    }
    window.dispatchEvent(new Event('close-app-sidebar'))
  }
  const unpin = (bot: OrgSharedBot) => {
    orgAgentsApi.pin(bot.project_id, bot.chat_key, false, bot.connection_id)
      .catch(() => useChatStore.getState().addToast('Could not save the pin. Try again.', 'error'))
  }

  return <section aria-label="Pinned agents" data-testid="sidebar-pinned-agents" className="mb-2.5 shrink-0 space-y-0.5">
    <h2 className="px-2 pb-0.5 pt-1 text-xs font-medium text-muted-foreground">Pinned agents</h2>
    <div role="list" aria-label="Pinned agents" className="space-y-0.5">
      {pinned.map(bot => {
        const active = isDirectAskAgentShown(shown, bot.id)
        return <div key={`${bot.connection_id || 'local'}:${bot.id}`} role="listitem" data-testid="sidebar-pinned-online-agent" className={`group relative flex min-w-0 items-center ${sidebarRowRadiusClass} ${active ? sidebarSelectedRowClass : sidebarHoverRowClass}`}>
          <button type="button" aria-current={active ? 'page' : undefined} onClick={() => open(bot)}
            title={[bot.mine ? bot.name : `${bot.name} · ${bot.maker_name}`, bot.project_name ? `In ${bot.project_name}` : '', bot.purpose].filter(Boolean).join('\n')}
            className={`min-w-0 flex-1 ${sidebarAgentRowClass} gap-2 pr-7 focus:outline-none focus-visible:ring-2 focus-visible:ring-ring ${active ? 'font-medium text-foreground' : 'text-foreground/90 group-hover:text-foreground'}`}>
            <AgentFace icon={bot.icon} className="h-4 w-4 text-xs"><Avatar name={bot.maker_name || bot.name} connection={bot.connection_id} className="h-4 w-4 shrink-0 rounded-full text-[8px]" /></AgentFace>
            <span className="block min-w-0 truncate">{bot.name}</span>
            <span className="flex-1" />
            <AgentPlaceIcon agent={onlineAgentRow(bot)} className="h-3 w-3" />
          </button>
          <button type="button" aria-label={`Unpin ${bot.name}`} title="Unpin from left menu" onClick={() => unpin(bot)}
            className="absolute right-1 top-1/2 hidden h-6 w-6 -translate-y-1/2 place-items-center rounded bg-muted text-muted-foreground hover:text-foreground focus-visible:grid focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring group-hover:grid group-focus-within:grid max-md:grid">
            <PinOff aria-hidden="true" className="h-3 w-3" />
          </button>
        </div>
      })}
    </div>
  </section>
}

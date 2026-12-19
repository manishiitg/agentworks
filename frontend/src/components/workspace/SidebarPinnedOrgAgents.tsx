import { useEffect, useMemo } from 'react'
import { PinOff } from 'lucide-react'
import { Avatar } from '../ui/Avatar'
import { useAuthStore } from '../../stores/useAuthStore'
import { useConnectedWorkStore } from '../../stores/useConnectedWorkStore'
import { useProductSurfaceStore } from '../../stores/useProductSurfaceStore'
import { useCompanyPageStore } from '../../products/work/company/companyPageStore'
import { closeSidebarToolTab } from '../../products/work/sidebarToolTabs'
import { useProjectDashboardPage } from '../../products/work/projectDashboardOpen'
import { useProjectWorkflowPage } from '../../products/work/projectWorkflowOpen'
import { useShownTerminalConversation } from '../../products/work/terminalConversationSelection'
import {
  isDirectAskAgentShown,
  launchDirectAskAgent,
  ORG_SHARED_PIN_PROJECT,
  resolveSharedPinScope,
  sharedPinScopeKey,
  useSharedAgentPinsStore,
  type PinnedAskAgent,
  type SharedPinScope,
} from '../../products/work/sharedAgentPins'
import { sidebarAgentRowClass, sidebarHoverRowClass, sidebarRowRadiusClass, sidebarSelectedRowClass } from './sidebarAgentLayout'

/**
 * Renders user-pinned Organization › AI Teammates in the left sidebar (`Shared with you`), hidden when empty (#8903).
 * Scoped strictly by `(viewer, server, 'org')` so cross-project org agents are reachable even without project membership.
 */
export function SidebarPinnedOrgAgents({ activeServer }: { activeServer: string }) {
  const authUserId = useAuthStore(state => state?.user?.id) || ''
  const connections = useConnectedWorkStore(state => state?.connections)
  const selectedProjectId = useProductSurfaceStore(state => state?.selectedWorkProjectId) || ''
  const shownTerminal = useShownTerminalConversation(selectedProjectId || undefined)
  const byScope = useSharedAgentPinsStore(state => state.byScope)

  const scopes = useMemo<SharedPinScope[]>(() => {
    const out: SharedPinScope[] = []
    const seen = new Set<string>()
    const add = (viewer: string, server: string) => {
      const scope = resolveSharedPinScope({ viewer, server, project: ORG_SHARED_PIN_PROJECT })
      const key = sharedPinScopeKey(scope)
      if (!key || seen.has(key)) return
      seen.add(key)
      out.push(scope)
    }
    if (authUserId && activeServer) add(authUserId, activeServer)
    for (const conn of Array.isArray(connections) ? connections : []) {
      if (conn.kind === 'ssh' || !conn.id) continue
      const viewer = conn.user?.id || authUserId
      if (viewer) add(viewer, conn.id)
    }
    return out
  }, [authUserId, activeServer, connections])

  useEffect(() => {
    const store = useSharedAgentPinsStore.getState()
    for (const scope of scopes) store.hydrate(scope)
  }, [scopes])

  const entries = useMemo<{ scope: SharedPinScope; pin: PinnedAskAgent }[]>(() => {
    const store = useSharedAgentPinsStore.getState()
    const out: { scope: SharedPinScope; pin: PinnedAskAgent }[] = []
    const seen = new Set<string>()
    for (const scope of scopes) {
      const key = sharedPinScopeKey(scope)
      const list = key && byScope[key] !== undefined ? byScope[key] : store.pinsFor(scope)
      for (const pin of list) {
        const dedupeKey = `${pin.connection || scope.server}:${pin.id}`
        if (seen.has(dedupeKey)) continue
        seen.add(dedupeKey)
        out.push({ scope, pin })
      }
    }
    return out
  }, [scopes, byScope])

  if (entries.length === 0) return null

  return (
    <section aria-label="Pinned organization agents" data-testid="sidebar-pinned-org-agents" className="mb-2.5 shrink-0 space-y-0.5">
      <div className="flex items-center justify-between px-2 pb-0.5 pt-1">
        <h2 className="text-xs font-medium text-muted-foreground">Pinned AI Teammates</h2>
        <span className="text-[11px] tabular-nums text-muted-foreground">{entries.length}</span>
      </div>
      <div role="list" aria-label="Pinned organization agents" className="space-y-0.5">
        {entries.map(({ scope, pin }) => {
          const active = isDirectAskAgentShown(shownTerminal, pin.id)
          const ownerLabel = pin.ownerName || 'Organization'
          const targetProject = pin.projectId || selectedProjectId
          return (
            <div
              key={`${scope.server}:${pin.id}`}
              data-testid="sidebar-pinned-org-ask"
              data-id={pin.id}
              className={`group relative flex min-w-0 items-center ${sidebarRowRadiusClass} ${active ? sidebarSelectedRowClass : sidebarHoverRowClass}`}
            >
              <button
                type="button"
                role="listitem"
                aria-current={active ? 'page' : undefined}
                title={[`${pin.name} · ${ownerLabel}`, pin.projectName ? `From ${pin.projectName}` : '', 'Ask only · Chat history is private', pin.purpose].filter(Boolean).join('\n')}
                onClick={() => {
                  useCompanyPageStore.getState().setOpen(false)
                  closeSidebarToolTab()
                  if (useProjectDashboardPage.getState().page) useProjectDashboardPage.getState().close()
                  if (useProjectWorkflowPage.getState().page) useProjectWorkflowPage.getState().close()
                  launchDirectAskAgent(
                    selectedProjectId || targetProject,
                    { project: targetProject, connection: pin.connection || (scope.server !== 'local' ? scope.server : undefined) },
                    pin,
                  )
                  window.dispatchEvent(new Event('close-app-sidebar'))
                }}
                className={`min-w-0 flex-1 ${sidebarAgentRowClass} gap-2 pr-7 focus:outline-none focus-visible:ring-2 focus-visible:ring-ring ${active ? 'font-medium text-foreground' : 'text-foreground/90 group-hover:text-foreground'}`}
              >
                <Avatar name={ownerLabel} avatar_url={pin.avatarUrl} avatar_color={pin.avatarColor} avatar_icon={pin.avatarIcon} connection={pin.connection} className="h-4 w-4 shrink-0 rounded-full text-[8px]" />
                <span className="block min-w-0 truncate">{pin.name}</span>
                <span className="flex-1" />
                <span className="shrink-0 rounded-full border border-border/80 bg-muted/40 px-1.5 py-0.5 text-[10px] font-medium leading-none text-muted-foreground">Ask</span>
                {pin.online && <span aria-label="Online" className="h-1.5 w-1.5 shrink-0 rounded-full bg-success" />}
              </button>
              <button
                type="button"
                aria-label={`Unpin ${pin.name}`}
                title="Unpin from left menu"
                onClick={event => {
                  event.stopPropagation()
                  useSharedAgentPinsStore.getState().unpin(scope, pin.id)
                }}
                className="absolute right-1 top-1/2 hidden h-6 w-6 -translate-y-1/2 place-items-center rounded text-muted-foreground hover:bg-muted hover:text-foreground focus-visible:grid focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring group-hover:grid group-focus-within:grid max-md:grid"
              >
                <PinOff aria-hidden="true" className="h-3 w-3" />
              </button>
            </div>
          )
        })}
      </div>
    </section>
  )
}

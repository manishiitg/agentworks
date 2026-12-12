import { setWindowProjectList } from '../../utils/remoteSessions'
import { createContext, useContext, useEffect, useRef, useState, type ReactNode } from 'react'
import { useAuthStore } from '../../stores/useAuthStore'
import { useProductSurfaceStore } from '../../stores/useProductSurfaceStore'
import { useWorkspaceConnectionStore } from '../../stores/useWorkspaceConnectionStore'
import { agentApi } from '../../services/api'
import { enabledProductSurfaces, intersectAllowedProductSurfaces } from '../../products/productSurfaceConfig'
import { useLiveRefetch } from '../../hooks/useLiveRefetch'
import { captureChatIdentity, isChatIdentityCurrent } from '../../utils/chatIdentity'
import { connectedWorkHistoryScope, useProjectMenuHistoryStore } from '../../stores/useProjectMenuHistoryStore'
import { connectedProjectKey } from '../../utils/connectedWorkPresentation'
import { getRawActiveWorkspaceId } from '../../utils/desktopConnection'
import { useAppPath } from '../../utils/appNavigation'
import { parseProductRoute } from '../../utils/productRoutes'

type Crew = Awaited<ReturnType<typeof agentApi.listWorkspaceNavigation>>['workspaces'][number]
type Project = Pick<Crew, 'id' | 'name' | 'icon' | 'mode' | 'role' | 'owned_by_caller' | 'owner_name' | 'shared_line' | 'location' | 'mac' | 'state' | 'where'> & { kind: 'crew' }

export type WorkspaceProjectPatch =
  | { op: 'upsert'; project: { id: string; name: string; workspacePath?: string } }
  | { op: 'rename'; id: string; name: string }
  | { op: 'remove'; id: string }

export const WORKSPACE_PROJECTS_CHANGED_EVENT = 'agentworks:workspace-projects-changed'

/** Immediately notify the sidebar directory when a local project is created, renamed, or removed (#7242). */
export function notifyWorkspaceProjectsChanged(patch: WorkspaceProjectPatch) {
  window.dispatchEvent(new CustomEvent<WorkspaceProjectPatch>(WORKSPACE_PROJECTS_CHANGED_EVENT, { detail: patch }))
}

const pendingCreatedProjects = new Map<string, { place: string; at: number }>()

/** Tracks a newly created project until the left menu renders it so create -> menu_listed is logged (#7242). */
export function trackCreatedProjectForMenu(projectId: string, place: string) {
  if (!projectId) return
  pendingCreatedProjects.set(projectId, { place, at: Date.now() })
}

export function consumeTrackedCreatedProject(projectId: string): { place: string; at: number } | undefined {
  const entry = pendingCreatedProjects.get(projectId)
  if (entry) pendingCreatedProjects.delete(projectId)
  return entry
}

export function hasPendingTrackedCreatedProjects(): boolean {
  return pendingCreatedProjects.size > 0
}

const Inventory = createContext<{ projects: Project[]; canBrowse: boolean; loading: boolean; error: boolean; retry: () => void; provided?: boolean }>({
  projects: [], canBrowse: false, loading: false, error: false, retry: () => {}, provided: false,
})
export const useWorkspaceProjects = () => useContext(Inventory)

/** One authorized inventory read for the sidebar and the full directory. */
export function WorkspaceProjectsProvider({ children }: { children: ReactNode }) {
  const user = useAuthStore(state => state.user)
  const workspace = useWorkspaceConnectionStore(state => state.activeWorkspaceId)
  const scope = `${workspace}:${user?.id || ''}`
  const crewId = useProductSurfaceStore(state => state.selectedWorkProjectId)
  const product = useProductSurfaceStore(state => state.productSurface)
  const path = useAppPath()
  const allowed = intersectAllowedProductSurfaces(enabledProductSurfaces(), user?.allowed_products)
  const canBrowse = allowed.includes('work')
  const [directory, setDirectory] = useState<{ scope: string; crews: Crew[]; error: boolean } | null>(null)
  const [refresh, setRefresh] = useState(0)
  const mutationRev = useRef(0)
  useLiveRefetch(() => setRefresh(value => value + 1), {
    kinds: ['sessions'], fallbackMs: 60000, safetyMs: 60000, minIntervalMs: 5000,
    enabled: canBrowse,
  })
  useEffect(() => {
    if (!canBrowse) return
    const onChanged = (event: Event) => {
      const patch = (event as CustomEvent<WorkspaceProjectPatch>).detail
      if (!patch) return
      mutationRev.current += 1
      setDirectory(current => {
        const base = current && current.scope === scope ? current.crews : []
        let next = base
        if (patch.op === 'upsert') {
          const idx = base.findIndex(crew => crew.id === patch.project.id)
          if (idx >= 0) {
            next = base.map((crew, i) => i === idx ? { ...crew, name: patch.project.name || crew.name } : crew)
          } else {
            const added: Crew = {
              id: patch.project.id,
              name: patch.project.name || 'New project',
              profile_id: 'work',
              mode: 'builder',
              role: 'owner',
              owned_by_caller: true,
              workspace_id: workspace || 'local',
              workspace_path: patch.project.workspacePath || '',
            }
            next = [added, ...base]
          }
        } else if (patch.op === 'rename') {
          next = base.map(crew => crew.id === patch.id ? { ...crew, name: patch.name } : crew)
        } else if (patch.op === 'remove') {
          next = base.filter(crew => crew.id !== patch.id)
        }
        setWindowProjectList(next.map(crew => crew.id))
        return { scope, crews: next, error: false }
      })
      setRefresh(value => value + 1)
    }
    window.addEventListener(WORKSPACE_PROJECTS_CHANGED_EVENT, onChanged)
    return () => window.removeEventListener(WORKSPACE_PROJECTS_CHANGED_EVENT, onChanged)
  }, [canBrowse, scope, workspace])
  useEffect(() => {
    let disposed = false
    const identity = captureChatIdentity()
    const revAtStart = mutationRev.current
    if (!canBrowse) {
      setDirectory({ scope, crews: [], error: false })
      return
    }
    void agentApi.listWorkspaceNavigation().then(result => {
      if (!disposed && isChatIdentityCurrent(identity) && mutationRev.current === revAtStart) {
        setWindowProjectList(result.workspaces.map(crew => crew.id))
        setDirectory({ scope, crews: result.workspaces, error: false })
      }
    }).catch(() => {
      if (!disposed && isChatIdentityCurrent(identity) && mutationRev.current === revAtStart) {
        setDirectory(current => current?.scope === scope && current.crews.length > 0 ? current : { scope, crews: [], error: true })
      }
    })
    return () => { disposed = true }
  }, [scope, refresh, canBrowse])
  // Refresh once if the selected project is missing from the loaded directory
  // (e.g. just created), not on every switch between known projects. Once only:
  // a project that no longer exists reloaded the list many times a second.
  const retriedMissing = useRef('')
  useEffect(() => {
    if (canBrowse && crewId && directory?.scope === scope && !directory.error && !directory.crews.some(crew => crew.id === crewId)
      && retriedMissing.current !== `${scope}|${crewId}`) {
      retriedMissing.current = `${scope}|${crewId}`
      setRefresh(value => value + 1)
    }
  }, [canBrowse, crewId, directory, scope])
  const current = directory?.scope === scope ? directory : null
  const projects = [
    ...(canBrowse ? (current?.crews || []).filter(crew => crew.profile_id === 'work').map(crew => ({ id: crew.id, name: crew.name, icon: crew.icon, mode: crew.mode, role: crew.role, owned_by_caller: crew.owned_by_caller, owner_name: crew.owner_name, shared_line: crew.shared_line, location: crew.location, mac: crew.mac, state: crew.state, where: crew.where, kind: 'crew' as const })) : []),
  ].sort((a, b) => a.name.localeCompare(b.name) || a.kind.localeCompare(b.kind) || a.id.localeCompare(b.id))

  const route = parseProductRoute(path)
  const admittedProject = canBrowse && route?.surface === 'work' && product === 'work' && route.id === crewId
    ? current?.crews.find(crew => crew.id === crewId && !(crew.owned_by_caller === false && crew.mode === 'run'))?.id
    : undefined
  // The shared shell records an admitted visit even with the phone drawer closed.
  useEffect(() => {
    if (admittedProject) useProjectMenuHistoryStore.getState().visit(connectedWorkHistoryScope(), connectedProjectKey(getRawActiveWorkspaceId(), 'crew', admittedProject))
  }, [admittedProject, scope])

  return <Inventory.Provider value={{ projects, canBrowse, loading: !current, error: Boolean(current?.error), retry: () => setRefresh(value => value + 1), provided: true }}>{children}</Inventory.Provider>
}

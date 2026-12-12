import { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import { Check, Laptop, Link2, Loader2, Plus, Search, SlidersHorizontal, Terminal, Trash2 } from 'lucide-react'
import api from '../../services/api'
import { SettingsCard } from '../../components/ui/SettingsCard'
import { Button } from '../../components/ui/Button'
import { Input } from '../../components/ui/Input'
import { StatusBanner } from '../../components/workflow/bots/StatusBanner'
import { EntityIdentityIcon } from '../../components/ui/EntityIdentityIcon'
import { normalizeWorkspacePath } from '../../utils/workspacePathUtils'
import { remoteProjectConnection } from '../../utils/remoteSessions'
import { useConnectedWorkStore } from '../../stores/useConnectedWorkStore'
import { useAuthStore } from '../../stores/useAuthStore'
import { isLocalDeployment } from '../productSurfaceConfig'
import { fetchSiblingSshMachines, type SiblingSshMachine, type SshMachineIdentity } from './siblingSshMachines'
import {
  deleteUnifiedLink,
  parseUnifiedNodeFromWorkspacePath,
  resolveUnifiedHubRoute,
  unifiedNodeKey,
  unifiedProjectWorkspacePath,
  upsertUnifiedLink,
  useUnifiedDirectory,
  type UnifiedLinkNode,
} from './unifiedDirectory'

export interface CrewLinkedProjectItem {
  id: string
  name: string
  workspace_path: string
  owner: string
  access: string
  shared?: boolean
  icon?: string
  agent_mode?: 'all' | 'specific'
  selected_agents?: string[]
  selected_agent_names?: string[]
  agent_count?: number
  can_link_back?: boolean
  linked_back?: boolean
  connection_id?: string
  device_id?: string
  machine_name?: string
  machine_offline?: boolean
  company_server?: string
  remote_workspace_path?: string
  folder?: string
  /** An SSH machine project: what its chats' Team tab ids start with. */
  team_tab_prefix?: string
}

export interface CrewLinkedProjectsResponse {
  project_id: string
  project_name?: string
  workspace_path: string
  device_id?: string
  machine_name?: string
  can_edit: boolean
  linked_projects: CrewLinkedProjectItem[]
  available_projects: CrewLinkedProjectItem[]
  /** With ?ssh_machines=1: the SSH machines a new agent here may run on (the server decides: same company only). */
  ssh_machines?: { connection_id: string; unreachable?: boolean }[]
}

interface SelectableProjectAgent {
  id: string
  name: string
  purpose?: string
  online?: boolean
}

interface DirectoryAgentRow {
  id?: string
  target?: string
  kind?: string
  name?: string
  label?: string
  agent_name?: string
  crew_id?: string
  team_project_id?: string
  chat_id?: string
  purpose?: string
  description?: string
  online?: boolean
  hidden?: boolean
}

export const LINKED_PROJECTS_CHANGED_EVENT = 'agentworks:linked-projects-changed'

type LinkedScopeEntry = { mode: 'all' | 'specific'; agents: Set<string> }
type LinkedSummary = { canEdit: boolean; linkedByPath: Map<string, LinkedScopeEntry> }
const linkedSummaryCache = new Map<string, LinkedSummary>()

export function notifyLinkedProjectsChanged(projectId: string, data?: CrewLinkedProjectsResponse) {
  if (data) {
    linkedSummaryCache.set(projectId, { canEdit: data.can_edit !== false, linkedByPath: linkedMapFromResponse(data) })
  } else {
    linkedSummaryCache.delete(projectId)
  }
  window.dispatchEvent(new CustomEvent(LINKED_PROJECTS_CHANGED_EVENT, { detail: { projectId, data } }))
}

function linkedMapFromResponse(resp: CrewLinkedProjectsResponse): Map<string, LinkedScopeEntry> {
  const map = new Map<string, LinkedScopeEntry>()
  for (const item of resp.linked_projects || []) {
    const key = normalizeWorkspacePath(item.workspace_path)
    const agents = new Set((item.selected_agents || []).map(a => a.trim().toLowerCase()).filter(Boolean))
    map.set(key, {
      mode: item.agent_mode === 'specific' && agents.size > 0 ? 'specific' : 'all',
      agents,
    })
  }
  return map
}

function extractSelectableProjectAgents(rows: DirectoryAgentRow[], projectId: string): SelectableProjectAgent[] {
  const out: SelectableProjectAgent[] = []
  const seen = new Set<string>()
  for (const row of rows) {
    const kind = (row.kind || '').trim()
    if (kind === 'crew' || kind === 'goal' || kind === 'crew_agent') continue
    if (row.hidden === true) continue
    if (row.crew_id !== projectId && row.team_project_id !== projectId) continue
    const target = (row.target || row.id || '').trim()
    if (!target) continue
    const stableId = (row.chat_id || target).trim()
    const dedupeKey = stableId.toLowerCase()
    if (seen.has(dedupeKey)) continue
    seen.add(dedupeKey)
    out.push({
      id: stableId,
      name: (row.name || row.label || row.agent_name || 'Agent').trim(),
      purpose: (row.purpose || row.description || '').trim() || undefined,
      online: row.online === true,
    })
  }
  out.sort((a, b) => {
    if (Boolean(a.online) !== Boolean(b.online)) return a.online ? -1 : 1
    return a.name.localeCompare(b.name)
  })
  return out
}

export function ComposerProjectLinkButton({ projectId, targetWorkspacePath, targetLabel, targetAgentId, onLinked }: {
  projectId: string
  targetWorkspacePath: string
  targetLabel: string
  targetAgentId?: string
  onLinked?: (label: string) => void
}) {
  const targetNormalized = normalizeWorkspacePath(targetWorkspacePath)
  const normalizedAgentId = (targetAgentId || '').trim().toLowerCase()
  const [summary, setSummary] = useState<LinkedSummary | null>(() => linkedSummaryCache.get(projectId) ?? null)
  const [saving, setSaving] = useState(false)

  useEffect(() => {
    let cancelled = false
    const load = async () => {
      try {
        const { data } = await api.get<CrewLinkedProjectsResponse>(
          `/api/crews/${encodeURIComponent(projectId)}/linked-projects`,
          { skipSessionContext: true },
        )
        if (cancelled) return
        const next: LinkedSummary = { canEdit: data.can_edit !== false, linkedByPath: linkedMapFromResponse(data) }
        linkedSummaryCache.set(projectId, next)
        setSummary(next)
      } catch {
        // Quiet fallback: hide shortcut if linked-projects cannot be checked.
      }
    }
    if (!linkedSummaryCache.has(projectId)) void load()
    else setSummary(linkedSummaryCache.get(projectId) ?? null)
    const onChanged = (event: Event) => {
      const detail = (event as CustomEvent<{ projectId?: string; data?: CrewLinkedProjectsResponse }>).detail
      if (detail?.projectId && detail.projectId !== projectId) return
      if (detail?.data) {
        const next: LinkedSummary = { canEdit: detail.data.can_edit !== false, linkedByPath: linkedMapFromResponse(detail.data) }
        linkedSummaryCache.set(projectId, next)
        setSummary(next)
        return
      }
      void load()
    }
    window.addEventListener(LINKED_PROJECTS_CHANGED_EVENT, onChanged)
    return () => {
      cancelled = true
      window.removeEventListener(LINKED_PROJECTS_CHANGED_EVENT, onChanged)
    }
  }, [projectId])

  if (!summary?.canEdit) return null
  const scope = summary.linkedByPath.get(targetNormalized)
  const isLinked = scope
    ? (scope.mode === 'all' || !normalizedAgentId || scope.agents.has(normalizedAgentId))
    : false

  if (isLinked) {
    return (
      <span
        className="inline-flex items-center gap-0.5 rounded px-1 text-[11px] text-primary"
        title={normalizedAgentId
          ? 'Saved link: agents here can reach this agent without # next time'
          : "Saved link: agents here can reach this project's agents without # next time"}
      >
        <Check aria-hidden="true" className="h-2.5 w-2.5" />
        Linked
      </span>
    )
  }

  const save = async () => {
    if (saving) return
    setSaving(true)
    try {
      const payload = normalizedAgentId
        ? { workspace_path: targetWorkspacePath, agents: [targetAgentId!.trim()], merge_agents: true }
        : { workspace_path: targetWorkspacePath }
      const { data } = await api.post<CrewLinkedProjectsResponse>(
        `/api/crews/${encodeURIComponent(projectId)}/linked-projects`,
        payload,
        { skipSessionContext: true },
      )
      notifyLinkedProjectsChanged(projectId, data)
      onLinked?.(targetLabel)
    } catch {
      // Quiet failure; user can manage from Linked projects panel.
    } finally {
      setSaving(false)
    }
  }

  return (
    <button
      type="button"
      disabled={saving}
      onClick={() => void save()}
      className="inline-flex items-center gap-0.5 rounded px-1 py-0.5 text-[11px] text-muted-foreground hover:bg-accent hover:text-foreground disabled:opacity-50"
      title={normalizedAgentId
        ? 'Save link so agents here can reach this specific agent without # next time'
        : "Save link so agents here can reach this project's agents without # next time"}
    >
      {saving ? <Loader2 className="h-2.5 w-2.5 animate-spin" /> : <Link2 aria-hidden="true" className="h-2.5 w-2.5" />}
      Link
    </button>
  )
}

function errorMessage(cause: unknown, fallback: string): string {
  const err = cause as { response?: { data?: { message?: string; error?: string } }; message?: string }
  return err?.response?.data?.message || err?.response?.data?.error || err?.message || fallback
}

function formatLinkedSummary(item: CrewLinkedProjectItem): string {
  if (item.agent_mode === 'specific') {
    const count = item.selected_agents?.length ?? 0
    const names = (item.selected_agent_names || []).filter(Boolean)
    const totalPart = item.agent_count && item.agent_count > 0
      ? `${count} of ${item.agent_count} agents`
      : `${count} ${count === 1 ? 'agent' : 'agents'}`
    return names.length > 0 ? `${totalPart} · ${names.join(', ')}` : totalPart
  }
  if (item.agent_count && item.agent_count > 0) {
    return `All agents (${item.agent_count})`
  }
  return `All agents in ${item.name}`
}

export function WorkLinkedProjectsPanel({ projectId, canEdit = false }: {
  projectId: string
  canEdit?: boolean
}) {
  const remoteConnId = remoteProjectConnection(projectId)
  const connections = useConnectedWorkStore(state => state.connections)
  const userId = useAuthStore(state => state.user?.id)
  const remoteConn = useMemo(
    () => (remoteConnId ? connections?.find(c => c.id === remoteConnId) : undefined),
    [connections, remoteConnId],
  )
  const sshConnId = isLocalDeployment() && remoteConn?.kind === 'ssh' ? remoteConn.id : ''
  const hubRoute = useMemo(
    () => resolveUnifiedHubRoute(connections, remoteConnId),
    [connections, remoteConnId],
  )
  const unifiedDir = useUnifiedDirectory({
    enabled: Boolean(projectId),
    route: hubRoute,
  })

  const [data, setData] = useState<CrewLinkedProjectsResponse | null>(null)
  const [localMacAvailable, setLocalMacAvailable] = useState<CrewLinkedProjectItem[]>([])
  const [localMacDeviceId, setLocalMacDeviceId] = useState('')
  const [currentSshIdentity, setCurrentSshIdentity] = useState<SshMachineIdentity | null>(null)
  const [siblingSshMachines, setSiblingSshMachines] = useState<SiblingSshMachine[]>([])
  const [pendingPeerSync, setPendingPeerSync] = useState<Array<{
    key: string
    kind: 'link' | 'unlink'
    item: CrewLinkedProjectItem
    error: string
  }>>([])
  const [retryingSync, setRetryingSync] = useState(false)
  const [loading, setLoading] = useState(true)
  const [error, setError] = useState<string | null>(null)
  const [busyPath, setBusyPath] = useState<string | null>(null)
  const [query, setQuery] = useState('')

  // Inline per-agent chooser state (shared between editing a linked project and adding a new one).
  const [chooserTarget, setChooserTarget] = useState<{ item: CrewLinkedProjectItem; isAdding: boolean } | null>(null)
  const [chooserMode, setChooserMode] = useState<'specific' | 'all'>('specific')
  const [chooserSelected, setChooserSelected] = useState<Set<string>>(new Set())
  const [chooserSearch, setChooserSearch] = useState('')
  const [chooserAgents, setChooserAgents] = useState<SelectableProjectAgent[]>([])
  const [chooserLoading, setChooserLoading] = useState(false)
  const [chooserError, setChooserError] = useState<string | null>(null)

  const load = useCallback(async () => {
    if (!projectId) return
    setLoading(true)
    setError(null)
    try {
      const { data: resp } = await api.get<CrewLinkedProjectsResponse>(
        `/api/crews/${encodeURIComponent(projectId)}/linked-projects`,
        { skipSessionContext: true },
      )
      setData(resp)
      // When the company-server unified directory is active, skip the Mac-only parallel SSH fan-out (#7456).
      if (sshConnId && !unifiedDir.data) {
        const extraItems: CrewLinkedProjectItem[] = []
        const [macResult, siblingResult] = await Promise.all([
          Promise.all([
            api.get<{ device_id?: string; machine_name?: string }>('/api/desktop-connections', {
              connection: '',
              skipSessionContext: true,
            }),
            api.post<{ workspaces?: Array<{ id?: string; name?: string; workspace_path?: string; icon?: string; owner_name?: string }> }>(
              '/api/workspaces',
              { action: 'list' },
              { connection: '', skipSessionContext: true },
            ),
          ]).catch(() => null),
          fetchSiblingSshMachines(sshConnId, connections).catch(() => ({ current: null, siblings: [] as SiblingSshMachine[] })),
        ])
        setCurrentSshIdentity(siblingResult.current)
        setSiblingSshMachines(siblingResult.siblings)
        if (macResult) {
          const [connRes, wsRes] = macResult
          const macDeviceId = (connRes.data?.device_id || '').trim()
          const macName = (connRes.data?.machine_name || '').trim() || 'This Mac'
          setLocalMacDeviceId(macDeviceId)
          if (macDeviceId) {
            for (const w of wsRes.data?.workspaces || []) {
              const id = (w.id || '').trim()
              if (!id) continue
              extraItems.push({
                id,
                name: (w.name || id).trim(),
                workspace_path: `machine:device:${macDeviceId}:${id}`,
                owner: (w.owner_name || macName).trim(),
                access: 'owner',
                icon: (w.icon || '').trim() || undefined,
                device_id: macDeviceId,
                machine_name: macName,
                remote_workspace_path: (w.workspace_path || '').trim() || undefined,
                can_link_back: true,
              })
            }
          }
        } else {
          setLocalMacDeviceId('')
        }
        if (siblingResult.siblings.length > 0) {
          const siblingWorkspaces = await Promise.all(
            siblingResult.siblings.map(async sibling => {
              try {
                const wsRes = await api.post<{ workspaces?: Array<{ id?: string; name?: string; workspace_path?: string; icon?: string; owner_name?: string }> }>(
                  '/api/workspaces',
                  { action: 'list' },
                  { connection: sibling.connectionId, skipSessionContext: true },
                )
                return { sibling, workspaces: wsRes.data?.workspaces || [] }
              } catch {
                return { sibling, workspaces: [] }
              }
            }),
          )
          for (const { sibling, workspaces } of siblingWorkspaces) {
            for (const w of workspaces) {
              const id = (w.id || '').trim()
              if (!id) continue
              extraItems.push({
                id,
                name: (w.name || id).trim(),
                workspace_path: `machine:device:${sibling.deviceId}:${id}`,
                owner: (w.owner_name || sibling.machineName).trim(),
                access: 'owner',
                icon: (w.icon || '').trim() || undefined,
                connection_id: sibling.connectionId,
                device_id: sibling.deviceId,
                machine_name: sibling.machineName,
                company_server: sibling.companyServer,
                remote_workspace_path: (w.workspace_path || '').trim() || undefined,
                can_link_back: true,
              })
            }
          }
        }
        setLocalMacAvailable(extraItems)
      } else {
        setLocalMacDeviceId('')
        setCurrentSshIdentity(null)
        setSiblingSshMachines([])
        setLocalMacAvailable([])
      }
    } catch (cause) {
      setError(errorMessage(cause, 'Could not load linked projects.'))
    } finally {
      setLoading(false)
    }
  }, [projectId, sshConnId, connections, unifiedDir.data])

  useEffect(() => {
    void load()
  }, [load])

  useEffect(() => {
    const onChanged = (event: Event) => {
      const detail = (event as CustomEvent<{ projectId?: string; data?: CrewLinkedProjectsResponse }>).detail
      if (detail?.projectId && detail.projectId !== projectId) return
      if (detail?.data) {
        setData(detail.data)
        return
      }
      void load()
    }
    window.addEventListener(LINKED_PROJECTS_CHANGED_EVENT, onChanged)
    return () => window.removeEventListener(LINKED_PROJECTS_CHANGED_EVENT, onChanged)
  }, [projectId, load])

  const effectiveCanEdit = canEdit && data?.can_edit !== false

  const currentNode = useMemo<UnifiedLinkNode | null>(() => {
    if (!projectId) return null
    if (!isLocalDeployment() || (remoteConnId && !sshConnId)) {
      return { host_kind: 'server', project_id: projectId }
    }
    const devId = (data?.device_id || currentSshIdentity?.deviceId || localMacDeviceId || '').trim()
    if (devId) {
      return { host_kind: 'device', device_id: devId, project_id: projectId }
    }
    return null
  }, [projectId, remoteConnId, sshConnId, data?.device_id, currentSshIdentity?.deviceId, localMacDeviceId])

  const { linked, allAvailable } = useMemo(() => {
    const baseLinked = data?.linked_projects || []
    const baseAvailable = data?.available_projects || []
    if (!unifiedDir.data) {
      if (!sshConnId || localMacAvailable.length === 0) {
        return { linked: baseLinked, allAvailable: baseAvailable }
      }
      const linkedPaths = new Set(baseLinked.map(item => item.workspace_path))
      const existingPaths = new Set(baseAvailable.map(item => item.workspace_path))
      const extras = localMacAvailable.filter(item => !linkedPaths.has(item.workspace_path) && !existingPaths.has(item.workspace_path))
      return { linked: baseLinked, allAvailable: [...baseAvailable, ...extras] }
    }

    const devicesById = new Map(unifiedDir.data.devices.map(d => [d.device_id, d]))
    const projectsByKey = new Map(unifiedDir.data.projects.map(p => [unifiedNodeKey(p), p]))
    const agentNameByKey = new Map<string, Map<string, string>>()
    for (const ag of unifiedDir.data.agents) {
      const pKey = unifiedNodeKey({ host_kind: ag.host_kind, device_id: ag.device_id, project_id: ag.project_id })
      let map = agentNameByKey.get(pKey)
      if (!map) {
        map = new Map()
        agentNameByKey.set(pKey, map)
      }
      if (ag.agent_id) map.set(ag.agent_id, ag.name)
      if (ag.conversation_id) map.set(ag.conversation_id, ag.name)
      if (ag.target) map.set(ag.target, ag.name)
    }

    const currentKey = currentNode ? unifiedNodeKey(currentNode) : ''
    const mergedLinkedMap = new Map<string, CrewLinkedProjectItem>()
    for (const item of baseLinked) {
      mergedLinkedMap.set(item.workspace_path, item)
    }

    if (currentKey) {
      for (const edge of unifiedDir.data.links) {
        const fromKey = unifiedNodeKey(edge.from)
        const toKey = unifiedNodeKey(edge.to)
        if (fromKey !== currentKey && toKey !== currentKey) continue
        const peerNode = fromKey === currentKey ? edge.to : edge.from
        const peerKey = unifiedNodeKey(peerNode)
        const peerProj = projectsByKey.get(peerKey)
        const peerDevice = peerNode.device_id ? devicesById.get(peerNode.device_id) : undefined
        const wsPath = unifiedProjectWorkspacePath({
          host_kind: peerNode.host_kind,
          device_id: peerNode.device_id,
          project_id: peerNode.project_id,
          workspace_path: peerProj?.workspace_path,
        })
        const existing = mergedLinkedMap.get(wsPath)
        const selectedAgents = edge.agents && edge.agents.length > 0 ? edge.agents : undefined
        const nameMap = agentNameByKey.get(peerKey)
        const selectedNames = selectedAgents
          ? selectedAgents.map(id => nameMap?.get(id) || id)
          : undefined
        const machineName = peerProj?.machine_name || peerDevice?.machine_name || existing?.machine_name
        mergedLinkedMap.set(wsPath, {
          ...existing,
          id: peerNode.project_id,
          name: peerProj?.name || existing?.name || peerNode.project_id,
          workspace_path: wsPath,
          owner: machineName || existing?.owner || 'Online',
          access: existing?.access || 'owner',
          agent_mode: selectedAgents ? 'specific' : 'all',
          selected_agents: selectedAgents,
          selected_agent_names: selectedNames,
          agent_count: peerProj?.agent_count ?? existing?.agent_count,
          device_id: peerNode.device_id || existing?.device_id,
          machine_name: machineName,
          machine_offline: peerNode.host_kind === 'device' && peerDevice ? !peerDevice.online : existing?.machine_offline,
          company_server: edge.company_server || peerProj?.company_server || existing?.company_server,
          linked_back: true,
          can_link_back: true,
        })
      }
    }

    const linkedList = Array.from(mergedLinkedMap.values())
    const linkedPaths = new Set(linkedList.map(item => item.workspace_path))
    const availableMap = new Map<string, CrewLinkedProjectItem>()
    for (const item of baseAvailable) {
      if (!linkedPaths.has(item.workspace_path)) {
        availableMap.set(item.workspace_path, item)
      }
    }
    for (const proj of unifiedDir.data.projects) {
      const pKey = unifiedNodeKey(proj)
      if (currentKey && pKey === currentKey) continue
      const wsPath = unifiedProjectWorkspacePath(proj)
      if (linkedPaths.has(wsPath) || availableMap.has(wsPath)) continue
      const peerDevice = proj.device_id ? devicesById.get(proj.device_id) : undefined
      availableMap.set(wsPath, {
        id: proj.project_id,
        name: proj.name || proj.project_id,
        workspace_path: wsPath,
        owner: proj.machine_name || peerDevice?.machine_name || 'Online',
        access: 'owner',
        device_id: proj.device_id,
        machine_name: proj.machine_name || peerDevice?.machine_name,
        machine_offline: proj.host_kind === 'device' && peerDevice ? !peerDevice.online : false,
        company_server: proj.company_server,
        agent_count: proj.agent_count,
        can_link_back: true,
      })
    }
    return { linked: linkedList, allAvailable: Array.from(availableMap.values()) }
  }, [data?.linked_projects, data?.available_projects, unifiedDir.data, currentNode, sshConnId, localMacAvailable])
  const available = useMemo(() => {
    const q = query.trim().toLowerCase()
    if (!q) return allAvailable
    return allAvailable.filter(item =>
      item.name.toLowerCase().includes(q) ||
      item.workspace_path.toLowerCase().includes(q) ||
      item.owner.toLowerCase().includes(q) ||
      (item.machine_name || '').toLowerCase().includes(q),
    )
  }, [allAvailable, query])

  const chooserRequestSeq = useRef(0)

  const closeChooser = useCallback(() => {
    chooserRequestSeq.current += 1
    setChooserTarget(null)
    setChooserSearch('')
    setChooserError(null)
    setChooserAgents([])
  }, [])

  const resolveDevicePeerRoute = useCallback(
    (item: CrewLinkedProjectItem): { kind: 'ssh'; connectionId: string; companyServer?: string } | { kind: 'mac' } | { kind: 'unavailable' } => {
      const sibling = item.device_id
        ? siblingSshMachines.find(s => s.deviceId === item.device_id)
        : undefined
      const peerConnId = item.connection_id || sibling?.connectionId || ''
      if (peerConnId) {
        return { kind: 'ssh', connectionId: peerConnId, companyServer: item.company_server || sibling?.companyServer }
      }
      if (localMacDeviceId && item.device_id && item.device_id === localMacDeviceId) {
        return { kind: 'mac' }
      }
      return { kind: 'unavailable' }
    },
    [siblingSshMachines, localMacDeviceId],
  )

  const syncPeerLinkSide = useCallback(
    async (kind: 'link' | 'unlink', item: CrewLinkedProjectItem, sourceResp?: CrewLinkedProjectsResponse | null): Promise<string | null> => {
      if (!sshConnId || !item.device_id) return null
      const route = resolveDevicePeerRoute(item)
      const peerLabel = item.machine_name || item.name || 'the other machine'
      if (route.kind === 'unavailable') {
        return `${peerLabel} is unavailable right now — reconnect it and retry to finish ${kind === 'link' ? 'linking' : 'unlinking'} both sides.`
      }
      try {
        if (route.kind === 'ssh') {
          const currentDeviceId = currentSshIdentity?.deviceId || sourceResp?.device_id || data?.device_id || ''
          if (!currentDeviceId) {
            return `Could not determine this machine's ID to update ${peerLabel}.`
          }
          if (kind === 'link') {
            const backPayload: Record<string, unknown> = {
              workspace_path: `machine:device:${currentDeviceId}:${projectId}`,
              machine_name: currentSshIdentity?.machineName || sourceResp?.machine_name || data?.machine_name || remoteConn?.name || 'SSH machine',
              project_name: sourceResp?.project_name || data?.project_name || projectId,
              merge_agents: true,
              skip_link_back: true,
            }
            if (route.companyServer) backPayload.company_server = route.companyServer
            await api.post(
              `/api/crews/${encodeURIComponent(item.id)}/linked-projects`,
              backPayload,
              { connection: route.connectionId, skipSessionContext: true },
            )
          } else {
            await api.delete(
              `/api/crews/${encodeURIComponent(item.id)}/linked-projects`,
              {
                connection: route.connectionId,
                params: { workspace_path: `machine:device:${currentDeviceId}:${projectId}`, skip_link_back: '1' },
                skipSessionContext: true,
              },
            )
          }
        } else {
          if (kind === 'link') {
            await api.post(
              `/api/crews/${encodeURIComponent(item.id)}/linked-projects`,
              {
                workspace_path: `machine:ssh:${sshConnId}:${projectId}`,
                merge_agents: true,
                skip_link_back: true,
              },
              { connection: '', skipSessionContext: true },
            )
          } else {
            await api.delete(
              `/api/crews/${encodeURIComponent(item.id)}/linked-projects`,
              {
                connection: '',
                params: { workspace_path: `machine:ssh:${sshConnId}:${projectId}`, skip_link_back: '1' },
                skipSessionContext: true,
              },
            )
          }
        }
        return null
      } catch (cause) {
        return `${peerLabel}: ${errorMessage(cause, `could not ${kind} the reverse link`)}`
      }
    },
    [sshConnId, resolveDevicePeerRoute, currentSshIdentity, data, projectId, remoteConn?.name],
  )

  const retryPendingPeerSync = async () => {
    if (retryingSync || pendingPeerSync.length === 0) return
    setRetryingSync(true)
    setError(null)
    const remaining: typeof pendingPeerSync = []
    for (const entry of pendingPeerSync) {
      const syncErr = await syncPeerLinkSide(entry.kind, entry.item, data)
      if (syncErr) {
        remaining.push({ ...entry, error: syncErr })
      } else if (entry.item.id) {
        notifyLinkedProjectsChanged(entry.item.id)
      }
    }
    setPendingPeerSync(remaining)
    if (remaining.length > 0) {
      setError(`Could not finish syncing ${remaining.length === 1 ? remaining[0].item.name : `${remaining.length} links`}: ${remaining[0].error}`)
    }
    setRetryingSync(false)
  }

  const openChooser = useCallback(async (item: CrewLinkedProjectItem, isAdding: boolean) => {
    if (chooserTarget?.item.workspace_path === item.workspace_path && chooserTarget.isAdding === isAdding) {
      closeChooser()
      return
    }
    const reqSeq = chooserRequestSeq.current + 1
    chooserRequestSeq.current = reqSeq
    setChooserTarget({ item, isAdding })
    setChooserSearch('')
    setChooserError(null)
    const initialMode: 'specific' | 'all' = isAdding
      ? 'specific'
      : (item.agent_mode === 'specific' ? 'specific' : 'all')
    setChooserMode(initialMode)
    const initialSelected = new Set((item.selected_agents || []).map(a => a.trim()).filter(Boolean))
    setChooserSelected(initialSelected)
    setChooserAgents([])
    setChooserLoading(true)
    try {
      // Serve agents directly from the versioned unified directory when available (0ms, works with Mac/peer asleep, #7456).
      const targetNode = parseUnifiedNodeFromWorkspacePath(item.workspace_path, item.id, item.device_id)
      if (unifiedDir.data && targetNode) {
        const targetKey = unifiedNodeKey(targetNode)
        const unifiedAgents: SelectableProjectAgent[] = unifiedDir.data.agents
          .filter(ag => unifiedNodeKey({ host_kind: ag.host_kind, device_id: ag.device_id, project_id: ag.project_id }) === targetKey)
          .map(ag => ({
            id: (ag.conversation_id || ag.agent_id || ag.target).trim(),
            name: (ag.name || ag.agent_id).trim(),
            purpose: ag.purpose,
            online: ag.online,
          }))
          .filter(ag => Boolean(ag.id))
        const projectInUnified = unifiedDir.data.projects.some(p => unifiedNodeKey(p) === targetKey)
        if (unifiedAgents.length > 0 || (projectInUnified && targetNode.host_kind === 'device')) {
          unifiedAgents.sort((a, b) => {
            if (Boolean(a.online) !== Boolean(b.online)) return a.online ? -1 : 1
            return a.name.localeCompare(b.name)
          })
          setChooserAgents(unifiedAgents)
          if (isAdding && unifiedAgents.length > 0) {
            setChooserSelected(new Set([unifiedAgents[0].id]))
          } else if (!isAdding && initialMode === 'all') {
            setChooserSelected(new Set(unifiedAgents.map(a => a.id)))
          }
          return
        }
      }
      const dirConfig: { skipSessionContext: true; params: { view: string; crew: string; scope: string }; connection?: string } = {
        skipSessionContext: true,
        params: { view: 'message', crew: item.id, scope: 'local' },
      }
      if (item.connection_id) {
        dirConfig.connection = item.connection_id
      } else if (item.device_id && sshConnId) {
        const route = resolveDevicePeerRoute(item)
        if (route.kind === 'unavailable') {
          setChooserError(`${item.machine_name || 'This peer machine'} is unavailable right now — reconnect it to browse or edit agents.`)
          return
        }
        dirConfig.connection = route.kind === 'ssh' ? route.connectionId : ''
      }
      const { data: dir } = await api.get<{ agents?: DirectoryAgentRow[]; has_remote?: boolean }>('/api/agent-directory', dirConfig)
      if (chooserRequestSeq.current !== reqSeq) return
      const localRaw = dir?.agents || []
      const agents = extractSelectableProjectAgents(localRaw, item.id)
      setChooserAgents(agents)
      if (isAdding && agents.length > 0) {
        setChooserSelected(new Set([agents[0].id]))
      } else if (!isAdding && initialMode === 'all') {
        setChooserSelected(new Set(agents.map(a => a.id)))
      }
      if (!item.connection_id && !item.device_id && dir?.has_remote === true) {
        void api
          .get<{ agents?: DirectoryAgentRow[] }>('/api/agent-directory/remote', {
            skipSessionContext: true,
            params: { view: 'message', crew: item.id },
          })
          .then(({ data: remoteDir }) => {
            if (chooserRequestSeq.current !== reqSeq) return
            const remoteRaw = remoteDir?.agents || []
            if (remoteRaw.length === 0) return
            const merged = extractSelectableProjectAgents([...localRaw, ...remoteRaw], item.id)
            setChooserAgents(merged)
            if (isAdding && agents.length === 0 && merged.length > 0) {
              setChooserSelected(new Set([merged[0].id]))
            } else if (!isAdding && initialMode === 'all') {
              setChooserSelected(new Set(merged.map(a => a.id)))
            }
          })
          .catch(() => undefined)
      }
    } catch (cause) {
      if (chooserRequestSeq.current !== reqSeq) return
      setChooserError(errorMessage(cause, `Could not load agents in ${item.name}.`))
    } finally {
      if (chooserRequestSeq.current === reqSeq) {
        setChooserLoading(false)
      }
    }
  }, [chooserTarget, closeChooser, sshConnId, resolveDevicePeerRoute, unifiedDir.data])

  const saveChooser = async () => {
    if (!effectiveCanEdit || !chooserTarget || busyPath) return
    const { item } = chooserTarget
    if (chooserMode === 'specific' && chooserSelected.size === 0) return
    setBusyPath(item.workspace_path)
    setError(null)
    try {
      const agentsList = chooserMode === 'specific' ? Array.from(chooserSelected) : []
      const targetNode = parseUnifiedNodeFromWorkspacePath(item.workspace_path, item.id, item.device_id)
      const useCanonicalUnified = Boolean(
        hubRoute &&
        unifiedDir.data &&
        currentNode &&
        targetNode &&
        (currentNode.host_kind === 'device' || targetNode.host_kind === 'device'),
      )
      if (useCanonicalUnified && hubRoute && currentNode && targetNode) {
        await upsertUnifiedLink({
          userId,
          connectionId: hubRoute.connectionId,
          from: currentNode,
          to: targetNode,
          agents: agentsList,
        })
        notifyLinkedProjectsChanged(projectId)
        if (item.id) {
          notifyLinkedProjectsChanged(item.id)
        }
        setPendingPeerSync(prev => prev.filter(e => e.item.workspace_path !== item.workspace_path))
        closeChooser()
        return
      }
      const payload: Record<string, unknown> = {
        workspace_path: item.workspace_path,
        agents: agentsList,
      }
      if (item.device_id) {
        if (item.machine_name) payload.machine_name = item.machine_name
        if (item.name) payload.project_name = item.name
        if (item.remote_workspace_path) payload.remote_workspace_path = item.remote_workspace_path
        if (item.company_server) payload.company_server = item.company_server
      }
      const { data: resp } = await api.post<CrewLinkedProjectsResponse>(
        `/api/crews/${encodeURIComponent(projectId)}/linked-projects`,
        payload,
        { skipSessionContext: true },
      )
      const syncErr = await syncPeerLinkSide('link', item, resp)
      setData(resp)
      notifyLinkedProjectsChanged(projectId, resp)
      if (!syncErr && item.id) {
        notifyLinkedProjectsChanged(item.id)
      }
      if (syncErr) {
        const syncKey = `link:${item.workspace_path}`
        setPendingPeerSync(prev => [...prev.filter(e => e.key !== syncKey), { key: syncKey, kind: 'link', item, error: syncErr }])
        setError(`Saved on this machine, but the other side did not update (${syncErr}).`)
      } else {
        setPendingPeerSync(prev => prev.filter(e => e.item.workspace_path !== item.workspace_path))
      }
      closeChooser()
    } catch (cause) {
      setError(errorMessage(cause, `Could not save ${item.name}.`))
    } finally {
      setBusyPath(null)
    }
  }

  const unlinkProject = async (item: CrewLinkedProjectItem) => {
    if (!effectiveCanEdit || busyPath) return
    setBusyPath(item.workspace_path)
    setError(null)
    try {
      const targetNode = parseUnifiedNodeFromWorkspacePath(item.workspace_path, item.id, item.device_id)
      const useCanonicalUnified = Boolean(
        hubRoute &&
        unifiedDir.data &&
        currentNode &&
        targetNode &&
        (currentNode.host_kind === 'device' || targetNode.host_kind === 'device'),
      )
      if (useCanonicalUnified && hubRoute && currentNode && targetNode) {
        await deleteUnifiedLink({
          userId,
          connectionId: hubRoute.connectionId,
          from: currentNode,
          to: targetNode,
        })
        // Best-effort cleanup if a legacy local linked-projects entry also existed for this workspace_path.
        if (data?.linked_projects?.some(l => l.workspace_path === item.workspace_path)) {
          await api
            .delete(`/api/crews/${encodeURIComponent(projectId)}/linked-projects`, {
              params: { workspace_path: item.workspace_path, skip_link_back: '1' },
              skipSessionContext: true,
            })
            .catch(() => undefined)
        }
        notifyLinkedProjectsChanged(projectId)
        if (item.id) {
          notifyLinkedProjectsChanged(item.id)
        }
        setPendingPeerSync(prev => prev.filter(e => e.item.workspace_path !== item.workspace_path))
        if (chooserTarget?.item.workspace_path === item.workspace_path) {
          closeChooser()
        }
        return
      }
      const { data: resp } = await api.delete<CrewLinkedProjectsResponse>(
        `/api/crews/${encodeURIComponent(projectId)}/linked-projects`,
        { params: { workspace_path: item.workspace_path }, skipSessionContext: true },
      )
      const syncErr = await syncPeerLinkSide('unlink', item, resp)
      setData(resp)
      notifyLinkedProjectsChanged(projectId, resp)
      if (!syncErr && item.id) {
        notifyLinkedProjectsChanged(item.id)
      }
      if (syncErr) {
        const syncKey = `unlink:${item.workspace_path}`
        setPendingPeerSync(prev => [...prev.filter(e => e.key !== syncKey), { key: syncKey, kind: 'unlink', item, error: syncErr }])
        setError(`Removed on this machine, but the other side may still have access (${syncErr}).`)
      } else {
        setPendingPeerSync(prev => prev.filter(e => e.item.workspace_path !== item.workspace_path))
      }
      if (chooserTarget?.item.workspace_path === item.workspace_path) {
        closeChooser()
      }
    } catch (cause) {
      setError(errorMessage(cause, `Could not remove ${item.name}.`))
    } finally {
      setBusyPath(null)
    }
  }

  const renderInlineChooser = (item: CrewLinkedProjectItem, isAdding: boolean) => {
    const q = chooserSearch.trim().toLowerCase()
    const filtered = chooserAgents.filter(a =>
      !q || a.name.toLowerCase().includes(q) || (a.purpose || '').toLowerCase().includes(q),
    )
    const canSave = !chooserLoading && (chooserMode === 'all' || chooserSelected.size > 0)
    const isBusy = busyPath === item.workspace_path

    return (
      <div className="mt-2.5 space-y-2.5 rounded-lg border border-border bg-muted/40 p-3">
        <div className="flex flex-wrap items-center justify-between gap-2">
          <div className="inline-flex rounded-md border border-border bg-background p-0.5 text-xs">
            <button
              type="button"
              onClick={() => setChooserMode('specific')}
              className={`rounded px-2.5 py-1 font-medium transition-colors ${
                chooserMode === 'specific'
                  ? 'bg-accent text-foreground'
                  : 'text-muted-foreground hover:text-foreground'
              }`}
            >
              Specific agents
            </button>
            <button
              type="button"
              onClick={() => setChooserMode('all')}
              className={`rounded px-2.5 py-1 font-medium transition-colors ${
                chooserMode === 'all'
                  ? 'bg-accent text-foreground'
                  : 'text-muted-foreground hover:text-foreground'
              }`}
            >
              All agents{chooserAgents.length > 0 ? ` (${chooserAgents.length})` : ''}
            </button>
          </div>
          {chooserMode === 'specific' && chooserAgents.length > 0 && (
            <div className="flex items-center gap-1">
              <button
                type="button"
                onClick={() => setChooserSelected(new Set(chooserAgents.map(a => a.id)))}
                className="rounded px-2 py-0.5 text-[11px] text-muted-foreground hover:bg-accent hover:text-foreground"
              >
                Select all
              </button>
              <button
                type="button"
                onClick={() => setChooserSelected(new Set())}
                className="rounded px-2 py-0.5 text-[11px] text-muted-foreground hover:bg-accent hover:text-foreground"
              >
                Clear
              </button>
            </div>
          )}
        </div>

        {chooserError && <StatusBanner tone="error">{chooserError}</StatusBanner>}

        {chooserMode === 'all' ? (
          <p className="text-xs text-muted-foreground">
            Agents in this project can reach all current and future agents in <span className="font-medium text-foreground">{item.name}</span>. Project files and databases stay separate.
          </p>
        ) : chooserLoading ? (
          <div className="flex items-center gap-2 py-2 text-xs text-muted-foreground">
            <Loader2 className="h-3.5 w-3.5 animate-spin" />
            <span>Loading agents in {item.name}…</span>
          </div>
        ) : chooserAgents.length === 0 ? (
          <p className="text-xs text-muted-foreground">
            No selectable agents found in {item.name}. Switch to All agents to link the project.
          </p>
        ) : (
          <div className="space-y-2">
            {chooserAgents.length > 5 && (
              <div className="relative">
                <Search aria-hidden="true" className="pointer-events-none absolute left-2.5 top-1/2 h-3.5 w-3.5 -translate-y-1/2 text-muted-foreground" />
                <Input
                  value={chooserSearch}
                  onChange={e => setChooserSearch(e.target.value)}
                  placeholder={`Filter agents in ${item.name}…`}
                  className="h-8 pl-8 text-xs"
                />
              </div>
            )}
            <div className="max-h-48 overflow-y-auto rounded-md border border-border bg-background p-1">
              {filtered.length === 0 ? (
                <p className="px-2 py-2 text-xs text-muted-foreground">No matching agents.</p>
              ) : (
                filtered.map(agent => {
                  const checked = chooserSelected.has(agent.id)
                  return (
                    <label
                      key={agent.id}
                      className="flex cursor-pointer items-center gap-2 rounded px-2 py-1.5 text-xs hover:bg-accent/60"
                    >
                      <input
                        type="checkbox"
                        checked={checked}
                        onChange={() => {
                          setChooserSelected(prev => {
                            const next = new Set(prev)
                            if (next.has(agent.id)) next.delete(agent.id)
                            else next.add(agent.id)
                            return next
                          })
                        }}
                        className="h-3.5 w-3.5 rounded border-border accent-primary"
                      />
                      <span
                        className={`h-1.5 w-1.5 shrink-0 rounded-full ${
                          agent.online ? 'bg-[hsl(var(--success))]' : 'bg-muted-foreground/35'
                        }`}
                      />
                      <span className="truncate font-medium text-foreground">{agent.name}</span>
                      {agent.purpose && (
                        <span className="ml-auto max-w-[50%] truncate text-[11px] text-muted-foreground">
                          {agent.purpose}
                        </span>
                      )}
                    </label>
                  )
                })
              )}
            </div>
          </div>
        )}

        <div className="flex flex-wrap items-center justify-between gap-2 pt-0.5">
          <span className={`text-[11px] ${chooserMode === 'specific' && chooserSelected.size === 0 ? 'text-amber-500' : 'text-muted-foreground'}`}>
            {chooserMode === 'all'
              ? `All agents in ${item.name} will be reachable`
              : chooserSelected.size > 0
                ? `${chooserSelected.size} of ${chooserAgents.length} agents selected`
                : 'Pick at least one agent, or remove this link'}
          </span>
          <div className="flex items-center gap-1.5">
            <Button type="button" variant="outline" size="sm" onClick={closeChooser} disabled={isBusy}>
              Cancel
            </Button>
            <Button type="button" size="sm" onClick={() => void saveChooser()} disabled={!canSave || isBusy}>
              {isBusy ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : (isAdding ? 'Link' : 'Save')}
            </Button>
          </div>
        </div>
      </div>
    )
  }

  return (
    <div className="space-y-4">
      {error && (
        <StatusBanner tone="error">
          <div className="flex flex-wrap items-center justify-between gap-2">
            <span>{error}</span>
            {pendingPeerSync.length > 0 && (
              <Button
                type="button"
                variant="outline"
                size="sm"
                className="h-7 px-2.5 text-xs"
                disabled={retryingSync}
                onClick={() => void retryPendingPeerSync()}
              >
                {retryingSync ? 'Retrying…' : 'Retry sync'}
              </Button>
            )}
          </div>
        </StatusBanner>
      )}

      <SettingsCard
        icon={<Link2 aria-hidden="true" className="h-4 w-4 text-primary" />}
        title="Linked projects"
        count={loading ? undefined : `${linked.length} linked`}
        description="Agents in linked projects can discover, message, and call each other's functions on every turn without typing #. Projects you own link both ways automatically; project files and databases stay separate."
      >
        {loading ? (
          <div className="flex items-center gap-2 py-2 text-sm text-muted-foreground">
            <Loader2 className="h-4 w-4 animate-spin" />
            <span>Loading linked projects…</span>
          </div>
        ) : linked.length === 0 ? (
          <p className="py-1 text-sm text-muted-foreground">
            No linked projects yet. Link one below, or click Link on any #project or #agent tag in chat.
          </p>
        ) : (
          <div className="divide-y divide-border">
            {linked.map(item => {
              const isEditing = chooserTarget?.item.workspace_path === item.workspace_path && !chooserTarget.isAdding
              return (
                <div key={item.workspace_path} className="py-2.5">
                  <div className="flex items-center gap-2.5">
                    <EntityIdentityIcon icon={item.icon} label={item.name} />
                    <div className="min-w-0 flex-1">
                      <div className="flex items-center gap-2">
                        <span className="truncate text-sm font-medium text-foreground">{item.name}</span>
                        {item.machine_name && (
                          <span
                            className="inline-flex shrink-0 items-center gap-1 rounded bg-muted px-1.5 py-0.5 text-[10px] text-muted-foreground"
                            title={item.connection_id ? `SSH machine: ${item.machine_name}` : `Computer: ${item.machine_name}`}
                          >
                            {item.connection_id
                              ? <Terminal aria-hidden="true" className="h-2.5 w-2.5" />
                              : <Laptop aria-hidden="true" className="h-2.5 w-2.5" />}
                            {item.machine_name}
                          </span>
                        )}
                        {item.machine_offline && (
                          <span
                            className="shrink-0 rounded bg-muted px-1.5 py-0.5 text-[10px] text-muted-foreground"
                            title="This machine is currently offline; you can still remove the link"
                          >
                            Offline
                          </span>
                        )}
                        {!item.linked_back && (
                          <span
                            className="shrink-0 rounded bg-muted px-1.5 py-0.5 text-[10px] text-muted-foreground"
                            title="Only this project links to the target"
                          >
                            One-way
                          </span>
                        )}
                        {item.shared && <span className="shrink-0 rounded bg-muted px-1.5 py-0.5 text-[10px] text-muted-foreground">Shared</span>}
                      </div>
                      <p className="truncate text-xs text-muted-foreground">
                        {formatLinkedSummary(item)}
                      </p>
                    </div>
                    {effectiveCanEdit && (
                      <div className="flex shrink-0 items-center gap-1.5">
                        <Button
                          type="button"
                          variant="outline"
                          size="sm"
                          disabled={busyPath !== null || item.machine_offline === true}
                          onClick={() => void openChooser(item, false)}
                        >
                          <SlidersHorizontal aria-hidden="true" className="mr-1 h-3.5 w-3.5" />
                          {isEditing ? 'Close' : 'Choose agents'}
                        </Button>
                        <Button
                          type="button"
                          variant="outline"
                          size="sm"
                          disabled={busyPath !== null}
                          onClick={() => void unlinkProject(item)}
                          aria-label={`Remove ${item.name}`}
                        >
                          {busyPath === item.workspace_path
                            ? <Loader2 className="h-3.5 w-3.5 animate-spin" />
                            : <><Trash2 className="mr-1 h-3.5 w-3.5" />Remove</>}
                        </Button>
                      </div>
                    )}
                  </div>
                  {effectiveCanEdit && isEditing && renderInlineChooser(item, false)}
                </div>
              )
            })}
          </div>
        )}
      </SettingsCard>

      {effectiveCanEdit && !loading && (
        <SettingsCard
          icon={<Plus aria-hidden="true" className="h-4 w-4 text-primary" />}
          title="Add a project"
          description={sshConnId
            ? 'Choose a project on this machine or your computer, then pick specific agents or all agents.'
            : 'Choose a project here or on a connected SSH machine, then pick specific agents or all agents.'}
        >
          {allAvailable.length === 0 ? (
            <p className="py-1 text-sm text-muted-foreground">
              All accessible projects are already linked.
            </p>
          ) : (
            <div className="space-y-2.5">
              {allAvailable.length > 4 && (
                <div className="relative">
                  <Search aria-hidden="true" className="pointer-events-none absolute left-2.5 top-1/2 h-3.5 w-3.5 -translate-y-1/2 text-muted-foreground" />
                  <Input
                    value={query}
                    onChange={event => setQuery(event.target.value)}
                    placeholder="Search projects…"
                    className="pl-8"
                  />
                </div>
              )}
              {available.length === 0 ? (
                <p className="py-1 text-sm text-muted-foreground">No matching projects.</p>
              ) : (
                <div className="divide-y divide-border">
                  {available.map(item => {
                    const isAdding = chooserTarget?.item.workspace_path === item.workspace_path && chooserTarget.isAdding
                    return (
                      <div key={item.workspace_path} className="py-2.5">
                        <div className="flex items-center gap-2.5">
                          <EntityIdentityIcon icon={item.icon} label={item.name} />
                          <div className="min-w-0 flex-1">
                            <div className="flex items-center gap-2">
                              <span className="truncate text-sm font-medium text-foreground">{item.name}</span>
                              {item.machine_name && (
                                <span
                                  className="inline-flex shrink-0 items-center gap-1 rounded bg-muted px-1.5 py-0.5 text-[10px] text-muted-foreground"
                                  title={item.connection_id ? `SSH machine: ${item.machine_name}` : `Computer: ${item.machine_name}`}
                                >
                                  {item.connection_id
                                    ? <Terminal aria-hidden="true" className="h-2.5 w-2.5" />
                                    : <Laptop aria-hidden="true" className="h-2.5 w-2.5" />}
                                  {item.machine_name}
                                </span>
                              )}
                              {item.shared && <span className="shrink-0 rounded bg-muted px-1.5 py-0.5 text-[10px] text-muted-foreground">Shared</span>}
                            </div>
                            {item.shared && item.owner && (
                              <p className="truncate text-xs text-muted-foreground">Owner: {item.owner}</p>
                            )}
                          </div>
                          <Button
                            type="button"
                            variant="outline"
                            size="sm"
                            disabled={busyPath !== null}
                            onClick={() => void openChooser(item, true)}
                          >
                            {isAdding ? 'Close' : 'Link'}
                          </Button>
                        </div>
                        {isAdding && renderInlineChooser(item, true)}
                      </div>
                    )
                  })}
                </div>
              )}
            </div>
          )}
        </SettingsCard>
      )}
    </div>
  )
}

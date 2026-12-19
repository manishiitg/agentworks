import { sidebarTransient } from './sidebarRead'
import type { AvatarFields } from '../../components/ui/Avatar'
import { useCapabilitiesStore } from '../../stores/useCapabilitiesStore'
import { isLocalDeployment } from '../productSurfaceConfig'
import { useCallback, useEffect, useState } from 'react'
import api, { getAuthToken, getDesktopApiBaseUrl, getLocalApiBaseUrl } from '../../services/api'
import type { AgentProfileSideChat, SessionBackgroundWorkItem } from '../../services/api-types'
import { desktopMachineRequest } from '../../services/desktopConnections'
import { liveFeed } from '../../services/liveFeed'
import { getRawActiveWorkspaceId } from '../../utils/desktopConnection'
import { registerRemoteProject, registerRemoteSession, remoteProjectConnection } from '../../utils/remoteSessions'
import { hasDesktopConnections, useConnectedWorkStore } from '../../stores/useConnectedWorkStore'
import { useAuthStore } from '../../stores/useAuthStore'
import { useWorkspaceConnectionStore } from '../../stores/useWorkspaceConnectionStore'
import { captureChatIdentity, isChatIdentityCurrent, onChatIdentityInvalidate } from '../../utils/chatIdentity'
import type { AgentContextRef, WorkflowContextRef } from '../../utils/referenceTags'
import type { NativeSkillCatalog } from '../../api/skills'
import type { CrewReferenceSourceData } from '../../components/CrewReferencePicker'
import type {
  ChatPresencePayload,
  ChatPresencePerson,
  CrewDashboardsTab,
  CrewDashboardsTabEmpty,
  CrewDashboardsTabFilter,
  CrewDashboardsTabItem,
  CrewDashboardsTabKind,
  CrewShareAgent,
  CrewShareAsk,
  CrewShareChatLevelOption,
  CrewShareChatOption,
  CrewShareOption,
  CrewSharePage,
  CrewShareShared,
  CrewShareSharedEntry,
  CrewShareSlack,
  CrewShareSlackRule,
  PairAttachment,
  PairQueuedMessage,
  SidebarWorkContext,
  Team,
  TeamAgentRulePatch,
  TeamAgentRuleResponse,
  TeamAudiencePerson,
  TeamFolder,
  TeamOnlineProject,
  TeamOrgAudienceTeam,
  TeamOverlap,
  TeamPairAccess,
  TeamPairState,
  TeamPanelReachableAgent,
  TeamPendingFork,
  TeamShareAccessChange,
  TeamShareAccessLevel,
  TeamShareTargetKind,
  TeamSharedPath,
  TeamTabAgent,
  TeamTabPerson,
  TeamTabPresence,
  TeamTabSetup,
  TeamTabSync,
  TeamTabView,
} from '../../generated/team'

import type {
  CrewPeopleAction,
  CrewPeopleChange,
  CrewPeopleMoveLevel,
  CrewPeoplePerson,
  CrewPeopleTeam,
  TeamConfirm,
  CrewPeopleReply,
  CrewPeopleView,
  TeamDigestBriefing,
  TeamDigestCadence,
  TeamDigestConfig,
  TeamDigestCounts,
  TeamDigestEntry,
  TeamDigestHighlightItem,
  TeamDigestInstructionsFile,
  TeamDigestLink,
  TeamDigestPersonItem,
  TeamDigestPersonSection,
  TeamDigestPlacement,
  TeamDigestView,
  TeamFolderListing,
  TeamKitHas,
  TeamKitItem,
  TeamKitPerson,
  TeamKitView,
  TeamOnlineSchedule,
  TeamOnlineScheduleRunReply,
  TeamOnlineSchedulesView,
  TeamSearchAllReply,
  TeamSearchAllTeam,
  TeamSearchChatHit,
  TeamSearchDocHit,
  TeamSearchLiveAgent,
  TeamSearchReply,
  TeamSearchVisibility,
  TeamWayItem,
  TeamWayView,
  TeamWizardAgent,
  TeamWizardChoice,
  TeamWizardFolders,
  TeamWizardPerson,
  TeamWizardView,
} from '../../generated/team-subdomains'

export type {
  ChatPresencePayload,
  ChatPresencePerson,
  CrewDashboardsTab,
  CrewDashboardsTabEmpty,
  CrewDashboardsTabFilter,
  CrewDashboardsTabItem,
  CrewDashboardsTabKind,
  CrewPeopleAction,
  CrewPeopleChange,
  CrewPeopleMoveLevel,
  CrewPeoplePerson,
  CrewPeopleTeam,
  TeamConfirm,
  CrewPeopleReply,
  CrewPeopleView,
  CrewShareAgent,
  CrewShareAsk,
  CrewShareChatLevelOption,
  CrewShareChatOption,
  CrewShareOption,
  CrewSharePage,
  CrewShareShared,
  CrewShareSharedEntry,
  CrewShareSlack,
  CrewShareSlackRule,
  PairAttachment,
  PairQueuedMessage,
  Team,
  TeamAgentRulePatch,
  TeamAgentRuleResponse,
  TeamAudiencePerson,
  TeamDigestBriefing,
  TeamDigestCadence,
  TeamDigestConfig,
  TeamDigestCounts,
  TeamDigestEntry,
  TeamDigestHighlightItem,
  TeamDigestInstructionsFile,
  TeamDigestLink,
  TeamDigestPersonItem,
  TeamDigestPersonSection,
  TeamDigestPlacement,
  TeamDigestView,
  TeamFolder,
  TeamFolderListing,
  TeamKitHas,
  TeamKitItem,
  TeamKitPerson,
  TeamKitView,
  TeamOnlineProject,
  TeamOrgAudienceTeam,
  TeamOnlineSchedule,
  TeamOnlineScheduleRunReply,
  TeamOnlineSchedulesView,
  TeamOverlap,
  TeamPairAccess,
  TeamPairState,
  TeamShareAccessChange,
  TeamShareAccessLevel,
  TeamShareTargetKind,
  TeamSearchAllReply,
  TeamSearchAllTeam,
  TeamSearchChatHit,
  TeamSearchDocHit,
  TeamSearchLiveAgent,
  TeamSearchReply,
  TeamSearchVisibility,
  TeamSharedPath,
  TeamTabAgent,
  TeamTabPerson,
  TeamTabPresence,
  TeamTabSetup,
  TeamTabSync,
  TeamTabView,
  TeamWayItem,
  TeamWayView,
  TeamWizardAgent,
  TeamWizardChoice,
  TeamWizardFolders,
  TeamWizardPerson,
  TeamWizardView,
}
export type WorkContext = SidebarWorkContext
export type TeamReachableAgent = TeamPanelReachableAgent
export type TeamTarget = {
  project: string; connection?: string; sshConnection?: string; localProject?: string; folderId?: string
  // The Team and the machine have independent agent registries. Never send this map to the Team.
  localShareKeys?: Record<string, string>
}

export function isSSHConnectionId(connectionId?: string): boolean {
  if (!connectionId || connectionId === 'local') return false
  return Boolean(useConnectedWorkStore.getState?.()?.connections?.some(c => c.id === connectionId && c.kind === 'ssh'))
}

function teamBaseTarget(target: TeamTarget, project = target.project): TeamTarget {
  return {
    project,
    ...(target.connection ? { connection: target.connection } : {}),
    ...(target.sshConnection ? { sshConnection: target.sshConnection } : {}),
  }
}
export type TeamClash = { path: string; source: string; winning_revision: number; losing_revision: number; winning_author: string; losing_author: string }
export type TeamEvent = { path: string; kind: string; revision: number; author: string; time: string }
export const teamError = (e: unknown) => e instanceof Error ? e.message : 'Could not open the shared folder. Try again.'

// Server-decided steady 403 refusal reasons (#5871): stop polling that endpoint for that
// project instead of re-asking on a timer. Transient 403s (such as team_read_failed) stay
// retryable and never stop polling.
export const STEADY_TEAM_REFUSAL_REASONS = new Set([
  'not_team_project',
  'not_online_project',
  'not_team_member',
  'owner_inactive',
  'owner_mismatch',
  'account_mismatch',
  'team_forbidden',
  'chat_private',
  'chat_signin_required',
])

export type TeamUpdatedDetail = { own?: boolean; project?: string }

export function teamUpdateMatchesProject(event: Event, ...projects: Array<string | undefined>): boolean {
  const detail = (event as CustomEvent<TeamUpdatedDetail | undefined>).detail
  if (!detail?.project) return true
  return projects.some(project => Boolean(project) && project === detail.project)
}

export function isSteadyTeamRefusal(cause: unknown): boolean {
  const { status, reason, code } = teamFailure(cause)
  return status === 403 && STEADY_TEAM_REFUSAL_REASONS.has(reason || code)
}

// Endpoints whose server already returned a steady 403 refusal for this identity + project
// (#5871). No TTL cache: stays stopped until a matching/unscoped team-updated event, an
// explicit retry(), or chat identity invalidation.
const stoppedTeamReads = new Map<string, { project: string; localProject?: string; error: unknown }>()
const stoppedOnlineProjects = new Map<string, { project: string; peer: string }>()
const stoppedMacBindings = new Map<string, { project: string; error: unknown }>()

function clearStoppedForProjects(...projects: Array<string | undefined>) {
  const wanted = new Set(projects.filter((project): project is string => Boolean(project)))
  if (!wanted.size) {
    stoppedTeamReads.clear()
    stoppedOnlineProjects.clear()
    stoppedMacBindings.clear()
    dropMacBindingReads()
    return
  }
  dropMacBindingReads(wanted)
  for (const [key, entry] of stoppedTeamReads) {
    if (wanted.has(entry.project) || (entry.localProject && wanted.has(entry.localProject))) {
      stoppedTeamReads.delete(key)
    }
  }
  for (const [key, entry] of stoppedOnlineProjects) {
    if (wanted.has(entry.project) || wanted.has(entry.peer)) {
      stoppedOnlineProjects.delete(key)
    }
  }
  for (const [key, entry] of stoppedMacBindings) {
    if (wanted.has(entry.project)) {
      stoppedMacBindings.delete(key)
    }
  }
}

if (typeof window !== 'undefined') {
  window.addEventListener('agentworks:team-updated', event => {
    const detail = (event as CustomEvent<TeamUpdatedDetail | undefined>).detail
    const project = detail?.project
    if (project) clearStoppedForProjects(project)
    else if (detail?.own) clearStoppedForProjects()
  })
}
onChatIdentityInvalidate(() => {
  stoppedTeamReads.clear()
  stoppedOnlineProjects.clear()
  stoppedMacBindings.clear()
  dropMacBindingReads()
  onlineProjectsSeen.clear()
  teamSideChatsRefusedUntil.clear()
})

export async function teamRequest<T>(target: TeamTarget, suffix = '', method = 'GET', body?: unknown, raw: boolean | 'blob' = false, signal?: AbortSignal): Promise<T> {
  const identity = captureChatIdentity()
  const route = `/api/crew-teams/${encodeURIComponent(target.project)}${suffix}${suffix && target.folderId ? `${suffix.includes('?') ? '&' : '?'}folder_id=${encodeURIComponent(target.folderId)}` : ''}`
  const read = method === 'GET' ? `${identity}\x00${target.sshConnection || ''}\x00${target.connection || ''}\x00${route.split('?')[0]}` : ''
  const stopped = read ? stoppedTeamReads.get(read) : undefined
  if (stopped) throw stopped.error
  try {
    const data = await teamFetch<T>(target, route, method, body, raw, signal)
    if (read) stoppedTeamReads.delete(read)
    return data
  } catch (error) {
    if (read && isChatIdentityCurrent(identity) && isSteadyTeamRefusal(error)) {
      stoppedTeamReads.set(read, { project: target.project, localProject: target.localProject, error })
    }
    throw error
  }
}

async function teamFetch<T>(target: TeamTarget, route: string, method: string, body: unknown, raw: boolean | 'blob', signal?: AbortSignal): Promise<T> {
  if (!target.connection && !target.sshConnection) {
    const { data } = await api.request<T>({ url: route, method, data: body, skipSessionContext: true, ...(signal ? { signal, timeout: 0 } : {}), ...(raw ? { responseType: raw === 'blob' ? 'blob' : 'text', headers: { 'Content-Type': 'application/octet-stream' } } : {}) })
    return data
  }
  const proxyPrefix = target.sshConnection && target.connection
    ? `/api/connections/${encodeURIComponent(target.sshConnection)}/api/connections/${encodeURIComponent(target.connection)}`
    : target.sshConnection
      ? `/api/connections/${encodeURIComponent(target.sshConnection)}`
      : `/api/connections/${encodeURIComponent(target.connection!)}`
  const response = await fetch(`${getDesktopApiBaseUrl()}${proxyPrefix}${route}`, {
    signal, method, headers: { Authorization: `Bearer ${getAuthToken() || ''}`, 'Content-Type': raw ? 'application/octet-stream' : 'application/json' },
    ...(body === undefined ? {} : { body: typeof body === 'string' || body instanceof Blob ? body : JSON.stringify(body) }),
  })
  if (!response.ok) {
    const data = await response.json().catch(() => null)
    const errObj = typeof data?.error === 'object' && data?.error ? data.error as { code?: string; reason?: string; message?: string } : undefined
    throw Object.assign(
      new Error(errObj?.message || (typeof data?.error === 'string' ? data.error : '') || 'The shared folder is unavailable. Check your Team access.'),
      { code: errObj?.code, reason: errObj?.reason, status: response.status },
    )
  }
  return (response.status === 204 ? '' : raw === 'blob' ? await response.blob() : raw ? await response.text() : await response.json()) as T
}

type MacBinding = { connection: string; peer: string; side?: string }

// One crew-sync binding read per identity + machine + project, shared by every caller (sidebar targets,
// terminal targets, linked agents, side chats) instead of one read each (#8074). Not a timed cache: an
// entry lives until the binding can change, which the server announces with a crew_panel notice for the
// project (crewroot.OnSyncWritten, #8001), or until team-updated, a live-feed drop, a failed read or an
// identity change.
const macBindingReads = new Map<string, { project: string; read: Promise<MacBinding | undefined>; stop: () => void; callers: number }>()

function dropMacBindingRead(key: string, why: string) {
  const entry = macBindingReads.get(key)
  if (!entry) return
  macBindingReads.delete(key)
  entry.stop()
  // Before: one GET /api/crew-sync per caller (callers=); now one read for all of them (reads=1).
  if (entry.callers > 1) console.info('[CREW_TEAM] event=mac_binding_shared', { project: entry.project, callers: entry.callers, reads: 1, reason: why })
}

function dropMacBindingReads(projects?: Set<string>) {
  for (const [key, entry] of [...macBindingReads]) {
    if (!projects || projects.has(entry.project)) dropMacBindingRead(key, projects ? 'team_updated' : 'reset')
  }
}

/** A local or SSH machine's Crew is kept online through its crew-sync binding; undefined elsewhere. */
async function macBinding(project: string, workspace = getRawActiveWorkspaceId()): Promise<MacBinding | undefined> {
  const ssh = isSSHConnectionId(workspace)
  if (workspace !== 'local' && !ssh) return undefined
  const identity = captureChatIdentity()
  const key = `${identity}\x00${workspace}\x00${project}`
  const stopped = stoppedMacBindings.get(key)
  if (stopped) throw stopped.error
  const shared = macBindingReads.get(key)
  if (shared) {
    shared.callers++
    return shared.read.then(binding => binding && { ...binding })
  }
  const feed = liveFeed.forConnection?.(workspace, project) ?? liveFeed
  const stopNotices = feed.subscribe(['crew_panel'], null, notice => {
    if (!notice || notice.kind === 'crew_panel') dropMacBindingRead(key, 'crew_panel')
  }, project)
  // A dropped live feed can miss the notice, so the next caller reads again.
  let feedStatus = feed.getStatus?.()
  const stopStatus = feed.onStatus?.(status => {
    if (feedStatus === 'live' && status !== 'live') dropMacBindingRead(key, 'feed_down')
    feedStatus = status
  })
  const read = readMacBinding(project, workspace, ssh, identity, key)
  macBindingReads.set(key, { project, read, stop: () => { stopNotices(); stopStatus?.() }, callers: 1 })
  read.catch(() => { if (macBindingReads.get(key)?.read === read) dropMacBindingRead(key, 'read_failed') })
  return read.then(binding => binding && { ...binding })
}

async function readMacBinding(project: string, workspace: string, ssh: boolean, identity: number, key: string): Promise<MacBinding | undefined> {
  const route = `/api/crew-sync/${encodeURIComponent(project)}`
  type Binding = { binding?: { connection_id: string; peer_project_id: string; side?: string } }
  let data: Binding
  try {
    if (ssh) {
      const response = await fetch(`${getDesktopApiBaseUrl()}/api/connections/${encodeURIComponent(workspace)}${route}`, { headers: { Authorization: `Bearer ${getAuthToken() || ''}` } })
      if (!response.ok) throw Object.assign(new Error('The machine Team connection is unavailable.'), { status: response.status })
      data = await response.json() as Binding
    } else if (workspace === getRawActiveWorkspaceId()) {
      data = (await api.get<Binding>(route, { skipSessionContext: true })).data
    } else {
      const response = await fetch(`${getLocalApiBaseUrl()}${route}`, { headers: { Authorization: `Bearer ${getAuthToken() || ''}` } })
      if (!response.ok) throw Object.assign(new Error('The local Team connection is unavailable.'), { status: response.status })
      data = await response.json() as Binding
    }
  } catch (error) {
    const status = teamFailure(error).status
    if (isChatIdentityCurrent(identity) && (status === 401 || status === 403 || status === 404)) {
      stoppedMacBindings.set(key, { project, error })
    }
    throw error
  }
  stoppedMacBindings.delete(key)
  return data.binding?.connection_id ? { connection: data.binding.connection_id, peer: data.binding.peer_project_id, side: data.binding.side } : undefined
}

/** Own native rows also exist before Team setup or a Mac/server pairing. */
export async function crewTerminalTarget(project: string, workspace = getRawActiveWorkspaceId()): Promise<TeamTarget> {
  return await teamTarget(project, workspace) ?? { project, ...(workspace !== getRawActiveWorkspaceId() && workspace !== 'local' ? { connection: workspace } : {}) }
}

/** Where this Crew's Team is kept: on the website the Crew itself; in the Mac app (or on a connected SSH machine)
 * its online copy, through that machine's saved sign-in (undefined until paired). */
async function teamTarget(project: string, workspace = getRawActiveWorkspaceId()): Promise<TeamTarget | undefined> {
  const resolved = workspace === 'local' ? (remoteProjectConnection(project) ?? workspace) : workspace
  const local = useCapabilitiesStore.getState().capabilities?.local_mode ?? isLocalDeployment()
  const ssh = isSSHConnectionId(resolved)
  if (!(local && (resolved === 'local' || ssh))) return { project, ...(resolved !== getRawActiveWorkspaceId() ? { connection: resolved } : {}) }
  const binding = await macBinding(project, resolved)
  return binding ? { connection: binding.connection, ...(ssh ? { sshConnection: resolved } : {}), project: binding.peer, localProject: project } : undefined
}

export function teamOnlineSchedules(target: TeamTarget, signal?: AbortSignal): Promise<TeamOnlineSchedulesView> {
  return teamRequest<TeamOnlineSchedulesView>(target, '/online-schedules', 'GET', undefined, false, signal)
}

export function runTeamOnlineSchedule(target: TeamTarget, onlineProjectId: string, scheduleId: string): Promise<TeamOnlineScheduleRunReply> {
  return teamRequest<TeamOnlineScheduleRunReply>(
    target,
    `/online-schedules/${encodeURIComponent(onlineProjectId)}/${encodeURIComponent(scheduleId)}/run`,
    'POST',
  )
}

/** Pauses or changes one online schedule from Team › Always-on agents (#6979); the server says who may. */
export function changeTeamOnlineSchedule(target: TeamTarget, onlineProjectId: string, scheduleId: string, change: { enabled?: boolean; cron_expression?: string; timezone?: string; message?: string }): Promise<unknown> {
  return teamRequest(target, `/online-schedules/${encodeURIComponent(onlineProjectId)}/${encodeURIComponent(scheduleId)}`, 'POST', change)
}

/** unbound: the Mac app's own Crew before Mac online pairs it, so there is no Team on a server yet (Team is off). */
export type TeamTabState = { view?: TeamTabView; target?: TeamTarget; unbound?: boolean; localSetups?: Record<string, TeamTabSetup>; error: string }

export async function readTeamTabState(target: TeamTarget): Promise<TeamTabState> {
  const view = await teamRequest<TeamTabView>(target, '/tab')
  return { view, target: { ...target, folderId: view.team.folder.id }, error: '' }
}

// One read of the Team tab per Crew for the whole page (the Team tab, the left menu, tabs, watching lines): every
// screen shares it. Live notices coalesce into a visible refresh at most every 15 s: the server sends one when a teammate's agent starts or
// stops and when the Team changes, and relays it to Macs (crew_team_push.go). The existing 60 s fallback covers missed notices.
type TabEntry = { state: TeamTabState; listeners: Set<(state: TeamTabState) => void>; load: (explicit?: boolean) => Promise<void>; retry: () => void; stop: () => void; stoppedOnRefusal: boolean }
const tabCache = new Map<string, TabEntry>()

function watchTeamTab(project: string, key: string, workspace: string, listener: (state: TeamTabState) => void, sidebarOpen = false) {
  let entry = tabCache.get(key)
  if (!entry) {
    // A turn sends many crew_panel notices. Never recursively re-read after a slow
    // request: live notices wait for the shared refresh window instead.
    let reading = false
    let again = false
    let last = ''
    let lastTargetProject: string | undefined
    let resolvedTarget: TeamTarget | undefined
    let refreshTimer: ReturnType<typeof setTimeout> | undefined
    let timer: number | undefined
    let unlive: (() => void) | undefined
    let polling = false
    let lastRead = 0
    const created: TabEntry = { state: { error: '' }, listeners: new Set(), load: async () => {}, retry: () => {}, stop: () => {}, stoppedOnRefusal: false }
    const publish = (state: TeamTabState) => {
      const text = JSON.stringify(state)
      if (text === last) return
      last = text
      created.state = state
      created.listeners.forEach(notify => notify(state))
    }
    const reload = () => {
      if (created.stoppedOnRefusal || refreshTimer || document.hidden) return
      const delay = Math.max(0, lastRead + 15000 - Date.now())
      refreshTimer = setTimeout(() => { refreshTimer = undefined; void created.load() }, delay)
    }
    const stopPolling = () => {
      if (refreshTimer) { clearTimeout(refreshTimer); refreshTimer = undefined }
      if (!polling) return
      polling = false
      document.removeEventListener('visibilitychange', reload)
      if (timer !== undefined) { window.clearInterval(timer); timer = undefined }
      unlive?.()
      unlive = undefined
    }
    const startPolling = () => {
      if (polling) return
      polling = true
      timer = window.setInterval(() => { if (!document.hidden) reload() }, 60000)
      document.addEventListener('visibilitychange', reload)
      // Subscribe on the project's own connection feed when viewing a remote/SSH project,
      // and ignore unscoped global `sessions` chatter so unrelated local chat turns never
      // wake every SSH/remote Team watcher (#7913).
      const feed = liveFeed.forConnection?.(workspace, project) ?? liveFeed
      unlive = feed.subscribe(['crew_panel', 'sessions', 'schedules'], null, notice => {
        if (notice?.kind === 'sessions' && !notice.project) return
        reload()
      }, project)
    }
    created.load = async (explicit = false) => {
      if (reading || (document.hidden && !explicit)) return
      if (explicit && document.hidden) console.info('[CREW_TEAM] event=sidebar_initial_read', { project, hidden: true })
      lastRead = Date.now()
      reading = true
      try {
        // Reuse this active watcher's already-resolved paired target across periodic/live
        // reloads so SSH/Mac watchers do not re-fetch GET /api/crew-sync/{project} every tick;
        // reset on team-updated, retry(), or any fetch error (#7913).
        const target = (!explicit && resolvedTarget) ? resolvedTarget : await teamTarget(project, workspace)
        resolvedTarget = target
        lastTargetProject = target?.project
        if (!target) {
          // An unpaired Mac or SSH machine still owns its schedules. Read only setup marks locally;
          // keep Team unbound so this never offers local sharing controls.
          const localTarget: TeamTarget = isSSHConnectionId(workspace) ? { project, sshConnection: workspace } : { project }
          const local = await teamRequest<TeamTabView>(localTarget, '/tab')
          created.stoppedOnRefusal = false
          startPolling()
          publish({ unbound: true, localSetups: Object.fromEntries((local?.agents || []).filter(agent => agent.mine && agent.setup).map(agent => [agent.tab, agent.setup!])), error: '' })
        }
        else {
          const [remote, local] = await Promise.all([
            readTeamTabState(target),
            target.localProject ? teamRequest<TeamTabView>({ project: target.localProject, ...(target.sshConnection ? { sshConnection: target.sshConnection } : {}) }, '/tab').catch(() => undefined) : Promise.resolve(undefined),
          ])
          created.stoppedOnRefusal = false
          startPolling()
          const localSetups = local?.agents?.length
            ? Object.fromEntries(local.agents.filter(agent => agent.mine && agent.setup).map(agent => [agent.tab, agent.setup!]))
            : undefined
          if (remote.target && remote.view?.share_places_enabled && local?.share_places_enabled) {
            const keys = new Map((local.agents || []).filter(a => a.mine && a.tab && a.key && a.kind !== 'terminal').map(a => [a.tab, a.key]))
            // Same owner tab correspondence as agentSetupForTab. A peer or an online agent
            // may have the same tab ID (notably "main") but never owns this machine's setup.
            const pairs = (remote.view.agents || []).flatMap(a => {
              const key = a.mine && a.place === 'mac' && !a.online_project && a.kind !== 'terminal' && a.tab && keys.get(a.tab)
              return key ? [[a.key, key]] : []
            })
            if (pairs.length) remote.target.localShareKeys = Object.fromEntries(pairs)
          }
          publish(localSetups ? { ...remote, localSetups } : remote)
        }
      } catch (e) {
        resolvedTarget = undefined
        if (isSteadyTeamRefusal(e)) {
          created.stoppedOnRefusal = true
          stopPolling()
        }
        publish({ ...created.state, error: teamError(e) })
      }
      reading = false
      // A save landed while this read was out: read once more so the screen shows it.
      if (again && !created.stoppedOnRefusal) { again = false; void created.load() }
      else again = false
    }
    created.retry = () => {
      resolvedTarget = undefined
      created.stoppedOnRefusal = false
      clearStoppedForProjects(project, lastTargetProject)
      startPolling()
      void created.load(true)
    }
    // The person's own change (saveTeam and the like) shows at once; other notices wait for the shared window.
    const teamUpdated = (event: Event) => {
      if (!teamUpdateMatchesProject(event, project, lastTargetProject)) return
      resolvedTarget = undefined
      const wasStopped = created.stoppedOnRefusal
      if (wasStopped) {
        created.stoppedOnRefusal = false
        clearStoppedForProjects(project, lastTargetProject)
        startPolling()
      }
      if (!wasStopped && !(event as CustomEvent<TeamUpdatedDetail | undefined>).detail?.own) return reload()
      if (refreshTimer) { clearTimeout(refreshTimer); refreshTimer = undefined }
      if (reading) again = true
      else void created.load()
    }
    startPolling()
    window.addEventListener('agentworks:team-updated', teamUpdated)
    created.stop = () => { stopPolling(); window.removeEventListener('agentworks:team-updated', teamUpdated) }
    tabCache.set(key, created)
    entry = created
    void created.load()
  }
  const watched = entry
  const retryErrored = watched.listeners.size > 0 && Boolean(watched.state.error) && !watched.stoppedOnRefusal
  watched.listeners.add(listener)
  listener(watched.state)
  // A passive subscriber may have mounted in a hidden tab and deferred its first read.
  // Opening the sidebar needs that read now, without restarting hidden polling or a stopped refusal.
  if (sidebarOpen && document.hidden && !watched.state.view && !watched.state.unbound && !watched.stoppedOnRefusal) {
    void watched.load(true)
  } else if (retryErrored) void watched.load()
  return () => {
    watched.listeners.delete(listener)
    if (watched.listeners.size) return
    watched.stop()
    tabCache.delete(key)
  }
}

export function useTeamTab(project?: string, connection?: string, surface?: 'sidebar'): TeamTabState & { retry: () => void } {
  const workspace = useWorkspaceConnectionStore(s => s.activeWorkspaceId)
  const user = useAuthStore(s => s.user?.id)
  const source = connection ?? (workspace === 'local' ? remoteProjectConnection(project) : undefined) ?? workspace
  const key = `${workspace}\x00${source}\x00${user}\x00${project}`
  const [loaded, setLoaded] = useState<{ key: string; state: TeamTabState }>()
  useEffect(() => {
    if (!project || !user) return
    return watchTeamTab(project, key, source, state => setLoaded({ key, state }), surface === 'sidebar')
  }, [project, source, user, key, surface])
  // Try again is the person asking: it forgets remembered refusals so the server answers afresh (#3790).
  const retry = useCallback(() => {
    const existing = tabCache.get(key)
    if (existing) existing.retry()
    else clearStoppedForProjects(project)
  }, [key, project])
  return { ...(loaded?.key === key ? loaded.state : { error: '' }), retry }
}

// A joined project's Team is the one used by the sending chat. Resolve
// its stable IDs on the server, then reuse the normal live Team view.
export function useChatTeam(project: string | undefined, chat: string | undefined, connection?: string) {
  const workspace = useWorkspaceConnectionStore(s => s.activeWorkspaceId)
  const user = useAuthStore(s => s.user?.id)
  const key = JSON.stringify([workspace, connection, user, project, chat])
  const [route, setRoute] = useState<{ key: string; project?: string; agent?: string }>()
  useEffect(() => {
    if (!project || !chat || !user) return
    const controller = new AbortController()
    const identity = captureChatIdentity()
    let revision = 0
    const resolve = () => {
      const request = ++revision
      void teamRequest<{ project?: string; agent?: string }>({ project, connection },
        '/chat-team?key=' + encodeURIComponent(chat), 'GET', undefined, false, controller.signal)
        .then(data => {
          if (request === revision && !controller.signal.aborted && isChatIdentityCurrent(identity)) setRoute({ key, project: data.project, agent: data.agent })
        })
        .catch(() => {
          if (request === revision && !controller.signal.aborted) setRoute({ key })
        })
    }
    resolve()
    const stop = liveFeed.subscribe(['crew_panel'], null, resolve, project)
    return () => { controller.abort(); stop() }
  }, [key, project, chat, user, connection])
  const current = route?.key === key ? route : undefined
  const state = useTeamTab(current?.project, connection)
  const agent = state.view?.agents?.find(row => row.mine && row.id === current?.agent)
  return { state, agent }
}

/** Shares the same cached Team tab subscription across a list of projects (e.g. Threads sidebar). */
export function useTeamTabs(projects: ReadonlyArray<{ id: string; connectionId?: string }>): Record<string, TeamTabState> {
  const workspace = useWorkspaceConnectionStore(s => s.activeWorkspaceId)
  const user = useAuthStore(s => s.user?.id)
  const spec = projects.map(project => `${project.id}\x01${project.connectionId ?? (workspace === 'local' ? remoteProjectConnection(project.id) : undefined) ?? workspace}`).join('\x02')
  const [byProject, setByProject] = useState<Record<string, TeamTabState>>({})
  useEffect(() => {
    if (!user || !spec) {
      setByProject({})
      return
    }
    const items = spec.split('\x02').map(entry => {
      const [id, source] = entry.split('\x01')
      return { id, source, key: `${workspace}\x00${source}\x00${user}\x00${id}` }
    })
    const activeIds = new Set(items.map(item => item.id))
    setByProject(prev => {
      const next: Record<string, TeamTabState> = {}
      for (const id of activeIds) if (prev[id]) next[id] = prev[id]
      return next
    })
    const stops = items.map(item =>
      watchTeamTab(item.id, item.key, item.source, state =>
        setByProject(prev => (prev[item.id] === state ? prev : { ...prev, [item.id]: state })),
      ),
    )
    return () => { stops.forEach(stop => stop()) }
  }, [workspace, user, spec])
  return byProject
}

/** The person changed the Team here: every Team screen re-reads now, not after the shared refresh window. */
/** New agent in an online project the Team uses (crew_team_online_agent.go): the server makes it as you. */
export function createOnlineAgent(target: TeamTarget, projectId: string, name: string): Promise<{ chat_id?: string; name?: string }> {
  return teamRequest(target, '/online-agent', 'POST', { project_id: projectId, name })
}
/** Creates an online project on the Team's server from a Mac project using Continue online's make-one path (#6730). */
export async function createOnlineProjectForMac(macProjectId: string, name: string): Promise<{ project_id: string; name: string; server?: string }> {
  const reply = await api.post<{ project_id: string; name: string; server?: string }>(
    `/api/crew-teams/${encodeURIComponent(macProjectId)}/online-project`,
    { name },
    { skipSessionContext: true },
  )
  return reply.data
}
export const teamChanged = (project?: string) => window.dispatchEvent(new CustomEvent('agentworks:team-updated', { detail: { own: true, ...(project ? { project } : {}) } }))
const changed = teamChanged

export async function saveTeam(target: TeamTarget, team: Team): Promise<Team> {
  const saved = target.connection && target.localProject
    ? await desktopMachineRequest<Team>(target.sshConnection, `/${encodeURIComponent(target.connection)}/crew-teams/${encodeURIComponent(target.localProject)}`, 'PUT', team)
    : await teamRequest<Team>(target, '', 'PUT', team)
  changed(target.localProject || target.project)
  return saved
}

/** The People list (crew_people.go): the Team and the Share as one list with two levels. The server words every line and
 * says what each person may be moved to; the card shows them and sends the person's choice.
 * Wire DTOs are generated from agent_go/pkg/apicontract/team_subdomains.go. */

/** The server's own words for a refusal, its code, and optional stable reason (#5871). */
export function teamFailure(cause: unknown): { code: string; reason: string; status?: number; message: string } {
  const response = (cause as { response?: { status?: number; data?: { error?: { code?: string; reason?: string; message?: string } | string } } })?.response
  const data = response?.data
  const error = typeof data?.error === 'object' ? data.error : undefined
  const status = (cause as { status?: number })?.status ?? response?.status
  return {
    code: error?.code || (cause as { code?: string })?.code || '',
    reason: error?.reason || (cause as { reason?: string })?.reason || '',
    status,
    message: error?.message || (typeof data?.error === 'string' ? data.error : '') || teamError(cause),
  }
}

/** An online project's Team target without reading its Team tab first (an online project has no Mac binding). */
export function onlineTeamTarget(project: string): TeamTarget {
  const workspace = getRawActiveWorkspaceId()
  const resolved = workspace === 'local' ? (remoteProjectConnection(project) ?? workspace) : workspace
  return { project, ...(resolved !== workspace ? { connection: resolved } : {}) }
}

export function crewPeople(target: TeamTarget): Promise<CrewPeopleView> {
  return teamRequest<CrewPeopleView>(teamBaseTarget(target), '/people')
}

/** One person's level: first what they gain and lose (confirm_needed), saved only with confirm=true (crew_people.go). */
export async function changeCrewPerson(target: TeamTarget, change: CrewPeopleChange): Promise<CrewPeopleReply> {
  const reply = await teamRequest<CrewPeopleReply>(teamBaseTarget(target), '/people', 'POST', change)
  if (!reply.confirm_needed && !reply.selection) changed(target.localProject || target.project)
  return reply
}

export type TeamSwitchResult = { team: Team; folder_created?: boolean }

/** The Team tab's switch is the server's record (crew_team.go decides the default folder and All agents in team). The
 * owner's own Mac app switches through its Mac, which also turns Mac online on and applies the record at once. */
export async function switchTeam(target: TeamTarget, on: boolean, ownMac = false): Promise<TeamSwitchResult> {
  if (!ownMac || !target.connection || !target.localProject) {
    const team = await teamRequest<Team>(target)
    const saved = await teamRequest<Team>(target, '', 'PUT', { ...team, on })
    changed(target.localProject || target.project)
    return { team: saved }
  }
  const result = await desktopMachineRequest<TeamSwitchResult>(target.sshConnection, `/${encodeURIComponent(target.connection)}/crew-teams/${encodeURIComponent(target.localProject)}/switch`, 'POST', { on })
  changed(target.localProject || target.project)
  return result
}

/** One of the Team's agents by its chat key. A Mac app tab of a teammate's agent carries the server's key after
 * ":team:" (teamSideChats). */
export function teamAgentFor(agents: TeamTabAgent[] | undefined, chatKey?: string) {
  if (!chatKey) return undefined
  const machineTab = machineTeamTabs.get(chatKey)
  if (machineTab) return agents?.find(item => item.can_set_purpose && item.tab === machineTab)
  return agents?.find(item => item.key === chatKey || item.watch_key === chatKey || chatKey.endsWith(`:team:${item.key}`) || !!item.watch_key && chatKey.endsWith(`:team:${item.watch_key}`))
}

/** Setup is available on an unpaired Mac too; it never supplies sharing controls.
 * For a local Mac project joined to a remote Team (#4823), merge local Mac automations
 * when the remote Team tab does not carry them so schedules show immediately. */
export function agentSetupForTab(state: TeamTabState, key: string | undefined, isDefault: boolean, own: boolean) {
  const tab = key ? (isDefault ? 'main' : key.split(':chat:')[1]) : undefined
  const local = own && tab ? state.localSetups?.[tab] : undefined
  if (state.unbound) return local
  const remote = teamAgentForTab(state, key, isDefault, own)?.setup
  if (!local?.automations?.length) return remote
  if (!remote) return local
  if (remote.automations?.length) return remote
  return { ...remote, automations: local.automations, starts_on_own: remote.starts_on_own || local.starts_on_own, next_automation: remote.next_automation || local.next_automation }
}

/** A chat on a linked SSH machine is this Mac's agent to the Team, under the tab id the Mac lists it by (the server
 * says which, #6758): its key on the machine -> that id. */
const machineTeamTabs = new Map<string, string>()
export function registerMachineTeamTab(chatKey: string, tab: string) { machineTeamTabs.set(chatKey, tab) }

/** The Team tab's row for one chat tab here: someone else's by its key; one of the person's own by its key on the
 * website, by its Mac tab ("main" for the default agent, else the tab id) in the Mac app, whose own tabs use this Mac's keys. */
export function teamAgentForTab(state: TeamTabState, key: string | undefined, isDefault: boolean, own: boolean) {
  const agents = state.view?.agents
  if (!agents || !key) return undefined
  if (!own || !state.target?.localProject) return teamAgentFor(agents, key)
  const tab = machineTeamTabs.get(key) ?? (isDefault ? 'main' : key.split(':chat:')[1])
  // The person's own online agent has no tab on this Mac: its row carries its key there.
  return agents.find(agent => agent.can_set_purpose && agent.tab === tab) 
    ?? (key.split(':')[0] === state.target.localProject ? undefined : teamAgentFor(agents, key))
}

/** One folder of the Crew for the Team's "+ Share this folder" and the shared folders' sizes (path=),
 * the same for the Mac app and the website: the server reads it where the Crew is (its own folder, or the owner's
 * Mac over Mac online) and, with that Mac off, says so in offline (crew_team_folders.go).
 * TeamFolderListing is generated from agent_go/pkg/apicontract/team_subdomains.go. */
/** The Dashboards tab (crew_dashboards_tab.go): everything the Crew publishes, each with who can open it and, on a
 * server Crew, its public link. Every line is the server's; the card shows them.
 * CrewDashboardsTab is generated from agent_go/pkg/apicontract/team.go. */
export function crewDashboardsTab(target: TeamTarget, kind: string): Promise<CrewDashboardsTab> {
  return teamRequest<CrewDashboardsTab>(teamBaseTarget(target), `/dashboards-tab?kind=${encodeURIComponent(kind)}`)
}
/** One page's buttons on the Artifacts page: the server's dashboard tool decides who may do each. */
export function teamDashboardAction(target: TeamTarget, id: string, action: 'link' | 'delete' | 'undelete'): Promise<{ url?: string; deleted?: boolean }> {
  return teamRequest<{ url?: string; deleted?: boolean }>(teamBaseTarget(target), '/dashboards/action', 'POST', { dashboard_id: id, action })
}
/** Share an Artifact with the Team (a self-contained copy in the Team's shared folder) or take the copy back. */
export function teamShareArtifact(target: TeamTarget, id: string, on: boolean): Promise<{ team_shared: boolean; note?: string }> {
  return teamRequest<{ team_shared: boolean; note?: string }>(teamBaseTarget(target), '/dashboards/action', 'POST', { dashboard_id: id, action: 'team_share', mode: on ? 'on' : 'off' })
}
/** A Team copy's page, to show in the Artifacts pane, and its link's code, which its comments go by. */
export function teamArtifactPage(target: TeamTarget, id: string): Promise<{ html: string; code?: string }> {
  return teamRequest<{ html: string; code?: string }>(teamBaseTarget(target), '/dashboards/action', 'POST', { dashboard_id: id, action: 'team_open' })
}
export function teamFolders(target: TeamTarget, query: string): Promise<TeamFolderListing> {
  return teamRequest<TeamFolderListing>(teamBaseTarget(target), `/folders?${query}`)
}

/** The Share page (crew_share_page.go, owner 9 Nov mocks): generated from agent_go/pkg/apicontract/team.go. */
export type CrewShareOptionKey = CrewShareOption['key']
/** Your own agent's card (#8197, owner 15 Dec 10:18), on the backend that holds its chat: draft it in one side call
 *  (no chat turn), save edited lines, and add the chat's grey line about sharing. A failed draft comes back with ok
 *  false and a note, never a refusal. */
export interface AgentCard { name?: string; icon?: string; /** A preview draft's choices, the best one first. */ icons?: string[]; purpose: string; questions: string[]; when_others_ask: string; ok: boolean; note?: string }
export async function agentCard(session: string, body: { draft?: boolean; /** Return the draft without saving it. */ preview?: boolean; name?: string; icon?: string; notice?: 'shared' | 'paired'; names?: string[]; purpose?: string; questions?: string[]; when_others_ask?: string }): Promise<AgentCard> {
  const response = await api.post(`/api/sessions/${encodeURIComponent(session)}/agent-card`, body)
  return response.data as AgentCard
}

export function crewSharePagePath(placesFor?: string): string {
  const scoped = placesFor?.trim()
  return scoped ? `/share?places_for=${encodeURIComponent(scoped)}` : '/share'
}

/** Save one agent's sharing or rule settings atomically via POST /api/crew-teams/{project}/agent-rule (#8197, #8903, #9008). */
export function saveTeamAgentRule(target: TeamTarget, patch: TeamAgentRulePatch): Promise<TeamAgentRuleResponse> {
  return teamRequest<TeamAgentRuleResponse>(teamBaseTarget(target), '/agent-rule', 'POST', patch)
}

/** Apply an atomic recipient-first Share delta for one agent (#9008), preserving unrelated grants and active legacy timers. */
export function saveTeamAgentAccess(
  target: TeamTarget,
  agentKey: string,
  changes: TeamShareAccessChange[],
): Promise<TeamAgentRuleResponse> {
  return saveTeamAgentRule(target, { agent_key: agentKey, access_changes: changes })
}
export async function crewSharePage(target: TeamTarget, placesFor?: string): Promise<CrewSharePage> {
  const remote = teamRequest<CrewSharePage>(teamBaseTarget(target), crewSharePagePath(placesFor))
  const key = placesFor && target.localShareKeys?.[placesFor]
  if (!target.localProject || !key) return remote
  // #8557: saved watches and the MCP address live where this chat runs.
  // Keep Team suggestions and permissions from the server. Query the machine only
  // when the owner opens Share, never on a roster refresh or when opening Pairing.
  const [page, machine] = await Promise.all([
    remote,
    teamRequest<CrewSharePage>({ project: target.localProject, sshConnection: target.sshConnection }, crewSharePagePath(key)),
  ])
  const local = machine.agents.find(a => a.key === key)?.ask?.places
  if (!local?.length) throw new Error('Could not check sharing on this machine. Reopen the chat and try again.')
  const card = page.agents.find(a => a.key === placesFor && (!a.team || a.team === target.project))
  if (card?.ask?.places) {
    const byID = new Map(local.map(p => [p.id, p]))
    const places = card.ask.places.map(p => {
      const saved = byID.get(p.id)
      if (!saved) return p
      return p.id === 'mcp' ? saved : { ...p, enabled: saved.enabled }
    })
    const changed = card.ask.places.filter((p, i) => p.enabled !== places[i].enabled || !!p.action !== !!places[i].action)
    if (changed.length) console.info('[CREW_TEAM] event=share_places_machine', { project: target.localProject, agent: placesFor, changed: changed.length })
    card.ask.places = places
  }
  return page
}
/** Live people currently watching this shared chat (#4863), excluding the caller. */
export function crewChatPresence(target: TeamTarget, agentId: string): Promise<ChatPresencePayload> {
  return teamRequest<ChatPresencePayload>(teamBaseTarget(target), `/chat-presence?agent_id=${encodeURIComponent(agentId)}`)
}
/** # tags and one ! skill on a Pair send (#6275); the server checks each against both the chat's owner and you. */
export type PairSendRefs = { workflow_context_refs?: WorkflowContextRef[]; agent_context_refs?: AgentContextRef[]; requested_skill_id?: string }
/** Send a message (and optional attachments) directly into a teammate's Chat together session (#4863). */
export function crewPairSend(target: TeamTarget, agentId: string, message: string, submissionId?: string, attachments?: PairAttachment[], deliveryMode?: 'steer' | 'queue', refs?: PairSendRefs): Promise<unknown> {
  return teamRequest<unknown>(teamBaseTarget(target), '/pair-send', 'POST', {
    agent_id: agentId,
    message,
    ...(submissionId ? { submission_id: submissionId } : {}),
    ...(deliveryMode ? { delivery_mode: deliveryMode } : {}),
    ...(attachments?.length ? { attachments } : {}),
    ...(refs?.workflow_context_refs?.length ? { workflow_context_refs: refs.workflow_context_refs } : {}),
    ...(refs?.agent_context_refs?.length ? { agent_context_refs: refs.agent_context_refs } : {}),
    ...(refs?.requested_skill_id ? { requested_skill_id: refs.requested_skill_id } : {}),
  })
}
/** What a pairing teammate's # and ! pickers offer in this chat: what the chat owner's turn can reach (#6275). */
export function crewPairRefs(target: TeamTarget, agentId: string): Promise<CrewReferenceSourceData & { skills: NativeSkillCatalog }> {
  return teamRequest<CrewReferenceSourceData & { skills: NativeSkillCatalog }>(teamBaseTarget(target), `/pair-refs?agent_id=${encodeURIComponent(agentId)}`)
}
/** Anyone pairing may answer the chat's question and approval cards and stop its running turn (owner, 7 Dec). */
export function crewPairAction(target: TeamTarget, agentId: string, action: 'answer' | 'stop', answer?: unknown): Promise<unknown> {
  return teamRequest<unknown>(teamBaseTarget(target), '/pair-action', 'POST', { agent_id: agentId, action, ...(answer ? { answer } : {}) })
}
/** Queued messages for a Chat together session (#4863); only the sender's own unstarted rows have can_cancel=true. */
export function crewPairQueue(target: TeamTarget, agentId: string): Promise<{ messages: PairQueuedMessage[] }> {
  return teamRequest<{ messages: PairQueuedMessage[] }>(teamBaseTarget(target), `/pair-queue?agent_id=${encodeURIComponent(agentId)}`)
}
/** The paired chat's running sub-agents and background commands, as the server lets the teammate see and use them (#6280). */
export type PairTasks = { items: SessionBackgroundWorkItem[]; can_dismiss: boolean; can_open_conversation: boolean }
export function crewPairTasks(target: TeamTarget, agentId: string): Promise<PairTasks> {
  return teamRequest<PairTasks>(teamBaseTarget(target), `/pair-tasks?agent_id=${encodeURIComponent(agentId)}`)
}
/** Stop one running sub-agent or background command of the paired chat; it runs as the chat's own Stop (#6280). */
export function crewPairStopTask(target: TeamTarget, agentId: string, task: string): Promise<unknown> {
  return teamRequest<unknown>(teamBaseTarget(target), '/pair-action', 'POST', { agent_id: agentId, action: 'stop_task', task })
}
/** Cancel one of your own unstarted queued messages in a Chat together session (#4863). */
export function crewPairCancelQueued(target: TeamTarget, agentId: string, messageId: string): Promise<{ cancelled: boolean }> {
  return teamRequest<{ cancelled: boolean }>(teamBaseTarget(target), `/pair-queue/${encodeURIComponent(messageId)}?agent_id=${encodeURIComponent(agentId)}`, 'DELETE')
}
/** Whether this app lists teammates' agents (teamSideChats): only the Mac app's own Crews do. Elsewhere a grouped
 * teammate agent is simply not shown, not "no longer shared". */
export function teammateAgentsListed(workspace = getRawActiveWorkspaceId()): boolean {
  return hasDesktopConnections() && workspace === 'local'
}

/** This screen is a browser on the Mac's own app, as a phone on its Remote Control is. */
export function onMacRemoteControl(workspace = getRawActiveWorkspaceId()): boolean {
  return !hasDesktopConnections() && workspace === 'local' && isLocalDeployment()
}

/** The person's own agents in the online projects the Team uses (owner, 26 Nov, #4121): real tabs of this Mac project
 * that run on the server, read and written through this Mac's sign-in (utils/remoteSessions.ts). Only projects the
 * person owns; its default agent there is just one of its agents, never this project's. Empty outside the Mac app's own Crew. */
const onlineProjectsSeen = new Map<string, { at: number; projects: TeamOnlineProject[] }>()
let onlineProjectsForgotten = 0
// Project agents are available to project users too. Only the personal
// side-chat list below requires can_make_agents.
export async function linkedAgentProjects(projectId: string, workspace = getRawActiveWorkspaceId()) {
  // A phone on this Mac's Remote Control lists them too, through the Mac (owner, 9 Dec, #6758).
  if (!teammateAgentsListed(workspace) && !onMacRemoteControl(workspace)) return []
  const effectiveWorkspace = workspace === 'local' ? (remoteProjectConnection(projectId) ?? workspace) : workspace
  // An SSH machine's crew-sync binding holds a server connection ID saved on that machine,
  // never on this Mac; sending it to /api/connections/<id> causes 404 connection_not_found (#7913).
  if (isSSHConnectionId(effectiveWorkspace)) return []
  const identity = captureChatIdentity()
  const binding = await macBinding(projectId, workspace)
  if (!binding || binding.side !== 'local' || !isChatIdentityCurrent(identity)) return []
  const base = `${getDesktopApiBaseUrl()}/api/connections/${encodeURIComponent(binding.connection)}`
  const headers = { Authorization: `Bearer ${getAuthToken() || ''}` }
  const seenKey = `${identity}:${projectId}`
  if (stoppedOnlineProjects.has(seenKey)) return []
  let seen = onlineProjectsSeen.get(seenKey)
  if (!seen || Date.now() - seen.at > 60_000) {
    const forgotten = onlineProjectsForgotten
    // The server knows the Team by its server copy (binding.peer), not by this Mac project.
    const reply = await fetch(`${base}/api/crew-teams/${encodeURIComponent(binding.peer)}/tab`, { headers })
    if (!isChatIdentityCurrent(identity)) return []
    if (!reply.ok) {
      if (reply.status === 403) {
        const body = await reply.json().catch(() => null)
        const reason = typeof body?.error === 'object' ? body?.error?.reason : undefined
        if (typeof reason === 'string' && STEADY_TEAM_REFUSAL_REASONS.has(reason)) {
          stoppedOnlineProjects.set(seenKey, { project: projectId, peer: binding.peer })
          onlineProjectsSeen.delete(seenKey)
          return []
        }
      }
      // Out of reach for a moment: the agents listed last stay (agentsElsewhere.ts).
      if (reply.status >= 500) throw new Error('This project’s server can’t be reached.')
      return []
    }
    const view = await reply.json() as TeamTabView
    seen = { at: Date.now(), projects: (view?.online_projects || []).filter(item => !!item.project_id) }
    // An answer asked for before a project was made must not hide that project for a minute (#6795).
    if (forgotten === onlineProjectsForgotten) onlineProjectsSeen.set(seenKey, seen)
  }
  if (!isChatIdentityCurrent(identity)) return []
  return seen.projects.map(online => ({ online, connection: binding.connection }))
}

export async function onlineAgentSideChats(profileId: string, projectId: string, workspace = getRawActiveWorkspaceId(), previous: AgentProfileSideChat[] = []): Promise<AgentProfileSideChat[]> {
  const projects = await linkedAgentProjects(projectId, workspace)
  const headers = { Authorization: `Bearer ${getAuthToken() || ''}` }
  const out: AgentProfileSideChat[] = []
  for (const {online, connection} of projects) {
    const base = `${getDesktopApiBaseUrl()}/api/connections/${encodeURIComponent(connection)}`
    // The project's own requests (attaching a file, listing its files for @) go to that server too (#4504).
    registerRemoteProject(online.project_id, connection)
    // A refusal for one project must survive a later project's outage.
    // Retain only rows still admitted by this exact binding and project.
    if (!online.can_make_agents) continue
    let rows: AgentProfileSideChat[]
    try {
      const response = await fetch(`${base}/api/agent-profiles/${encodeURIComponent(profileId)}/side-chats?project_id=${encodeURIComponent(online.project_id)}`, { headers })
      if (!response.ok) throw response
      rows = await response.json()
      if (!Array.isArray(rows)) throw new Error('Invalid chat list')
    } catch (error) {
      if (sidebarTransient(error)) {
        out.push(...previous.filter(row => row.online_project?.id === online.project_id && row.online_project?.connection === connection))
      }
      continue
    }
    for (const row of rows || []) {
      if (!row.session_id || !row.conversation_key) continue
      // Teammates' chats there come with the Team's own list (teamSideChats).
      if (row.can_write === false) continue
      registerRemoteSession(row.session_id, connection)
      out.push({ ...row, is_default_agent: false, chat_location: undefined, agent_id: undefined, co_owner_read: undefined, tab_owner_id: `project:${online.project_id}`, tab_owner_name: `${online.name} · online`,
        online_project: { id: online.project_id, name: online.name, connection: connection, space: online.space } })
    }
  }
  return out
}
/** Forget the online projects read for a Mac project, so the next list reads them again (after New agent online). */
export function forgetOnlineProjects(projectId: string) {
  onlineProjectsForgotten++
  const suffix = `:${projectId}`
  for (const key of Array.from(onlineProjectsSeen.keys())) {
    if (key === projectId || key.endsWith(suffix)) onlineProjectsSeen.delete(key)
  }
  clearStoppedForProjects(projectId)
}

/** The Team members' own agents in the owner's Mac app (owner, 5 Nov): the online copy's side-chat rows the person
 * does not write, as real tabs of this Crew (agents only: a schedule's own chat has a :schedule: key and stays out). Their chats are read from the server through this Mac's sign-in
 * (utils/remoteSessions.ts); the key carries the server's after ":team:". Empty outside the Mac app's own Crew. */
const teamSideChatsRefusedUntil = new Map<string, number>()

export async function teamSideChats(profileId: string, projectId: string, workspace = getRawActiveWorkspaceId()): Promise<AgentProfileSideChat[]> {
  if (!teammateAgentsListed(workspace)) return []
  const effectiveWorkspace = workspace === 'local' ? (remoteProjectConnection(projectId) ?? workspace) : workspace
  if (isSSHConnectionId(effectiveWorkspace)) return []
  const identity = captureChatIdentity()
  const backoffKey = `${identity}:${workspace}:${profileId}:${projectId}`
  if ((teamSideChatsRefusedUntil.get(backoffKey) ?? 0) > Date.now()) return []
  const binding = await macBinding(projectId, workspace)
  if (!binding || binding.side !== 'local' || !isChatIdentityCurrent(identity)) return []
  const response = await fetch(`${getDesktopApiBaseUrl()}/api/connections/${encodeURIComponent(binding.connection)}/api/agent-profiles/${encodeURIComponent(profileId)}/side-chats?project_id=${encodeURIComponent(binding.peer)}`, { headers: { Authorization: `Bearer ${getAuthToken() || ''}` } })
  if (!response.ok) {
    if (isChatIdentityCurrent(identity) && (response.status === 401 || response.status === 403 || response.status === 404 || response.status === 422)) {
      teamSideChatsRefusedUntil.set(backoffKey, Date.now() + 60_000)
    }
    throw Object.assign(new Error('Teammates\' agents could not be read.'), { status: response.status })
  }
  teamSideChatsRefusedUntil.delete(backoffKey)
  const rows = await response.json() as AgentProfileSideChat[]
  return (rows || []).filter(row => row.can_write === false && !row.on_your_mac && row.tab_owner_id && row.session_id && row.conversation_key.includes(':chat:')).map(row => {
    registerRemoteSession(row.session_id, binding.connection)
    // A teammate's chat in an online project already comes as <team>:team:<its key> (#6793).
    // Never carry direct online co-owner read onto a Mac project's :team: mirror (#8491).
    return { ...row, conversation_key: `${projectId}:team:${row.conversation_key.split(':team:').pop()}`, chat_location: undefined, agent_id: undefined, co_owner_read: undefined }
  })
}

/** A Team invite as the invited person sees it (owner, 5 Nov): accept on the web or on this Mac, or decline. */
export type TeamInvite = AvatarFields & { project_id: string; name: string; owner_name: string; connection?: string; can_add_to_mac?: boolean; folder?: TeamFolder; onboarding?: { first_task?: string; agents: { id: string; name: string; owner_name: string; purpose?: string }[] }; notice?: {line:string;multiple:string;joined:string;join:string;decline:string;join_all:string;review:string;open:string;connection_required:string;where?:string;new_folder?:string;choose_folder?:string;choose_hint?:string;choose_another?:string;place_question?:string;pin_question?:string;pin?:string;add_to_section?:string;new_section?:string;leave?:string} }
/** The server's answer for a chosen folder: link the project already there, or make the Team's project there. */
export type TeamJoinPreview = { kind: 'link' | 'new'; folder: string; project_id?: string; name?: string; confirm: string; use: string; move_notice?: string }

export async function answerTeamInvite(invite: TeamInvite, accept: boolean, sshConnection?: string) {
  await teamRequest<unknown>({ project: invite.project_id, connection: invite.connection, ...(sshConnection ? { sshConnection } : {}) }, '/invite', 'POST', { accept })
  changed(invite.project_id)
}

/** Open Team invites for the signed-in person, from each connected server in the Mac app, else this one. */
export function useTeamInvites() {
  const user = useAuthStore(s => s.user?.id)
  const workspace = useWorkspaceConnectionStore(s => s.activeWorkspaceId)
  const connections = useConnectedWorkStore(s => s.connections)
  const [invites, setInvites] = useState<TeamInvite[]>([])
  // The connections list is rebuilt (new objects) on every refresh of the connected servers; only its ids matter here.
  const connectionKey = connections.map(connection => connection.id).join(',')
  // A different person or workspace starts from nothing; a refresh of the same ones never empties the list.
  useEffect(() => { setInvites([]) }, [user, workspace])
  useEffect(() => {
    let active = true
    const load = async () => {
      const found: TeamInvite[] = []
      const sources = hasDesktopConnections() && getRawActiveWorkspaceId() === 'local' ? connections.filter(c => c.id !== 'local' && c.kind !== 'ssh').map(c => c.id) : [undefined]
      await Promise.all(sources.map(async connection => {
        try {
          let data: { invites?: TeamInvite[] }
          if (connection) {
            const response = await fetch(`${getDesktopApiBaseUrl()}/api/connections/${encodeURIComponent(connection)}/api/crew-teams`, { headers: { Authorization: `Bearer ${getAuthToken() || ''}` } })
            if (!response.ok) return
            data = await response.json()
          } else data = (await api.get<{ invites?: TeamInvite[] }>('/api/crew-teams', { skipSessionContext: true })).data
          for (const invite of data.invites || []) found.push({ ...invite, connection })
        } catch { /* An offline network keeps its copies on the computer. */ }
      }))
      // The same invites keep the same list, so the card is not re-rendered by every poll.
      if (active) setInvites(current => JSON.stringify(current) === JSON.stringify(found) ? current : found)
    }
    void load()
    const timer = window.setInterval(() => { if (!document.hidden) void load() }, 15000)
    window.addEventListener('agentworks:team-updated', load)
    return () => { active = false; window.clearInterval(timer); window.removeEventListener('agentworks:team-updated', load) }
  }, [user, workspace, connectionKey]) // eslint-disable-line react-hooks/exhaustive-deps -- connections is read through its ids
  return invites
}

/** The first-time Team wizard (crew_team_wizard.go): the server's options for each step, and one save at Finish.
 * TeamWizardView and TeamWizardChoice are generated from agent_go/pkg/apicontract/team_subdomains.go. */
/** The setup's options. */
export function teamWizard(target: TeamTarget): Promise<TeamWizardView> {
  return teamRequest<TeamWizardView>(teamBaseTarget(target), '/setup')
}
export async function finishTeamWizard(target: TeamTarget, choice: TeamWizardChoice): Promise<void> {
  try {
    await teamRequest<unknown>(teamBaseTarget(target), '/setup', 'POST', choice)
    changed(target.localProject || target.project)
  }
  catch (cause) {
    // A partly saved Team reloads the tab (the wizard is gone), so the server's line goes to the tab to keep showing.
    const failure = teamFailure(cause)
    if (failure.code === 'setup_partial') {
      window.dispatchEvent(new CustomEvent('agentworks:team-notice', { detail: failure.message }))
      changed(target.localProject || target.project)
    }
    throw cause
  }
}

/** How the Team works (crew_team_way.go): the apps and keys the whole Team uses, and the apps each person signs in to
 * themselves. The server decides what is shared by login type; every screen shows it and sends the choice.
 * TeamWayItem, TeamWayView, TeamKit* are generated from agent_go/pkg/apicontract/team_subdomains.go. */
export const teamWay = (target: TeamTarget) => teamRequest<TeamWayView>(target, '/way')
/** The Team kit (#3141): the server's one list of Team instructions, skills, tools and keys, and setup steps, with who
 * shared each and who has it. Read-only; changes still go through the way and setup actions. */
export const teamKit = (target: TeamTarget) => teamRequest<TeamKitView>(target, '/checklists', 'POST', { action: 'setup_kit' })
export async function changeTeamWay(target: TeamTarget, change: { op: 'add' | 'remove'; kind: TeamWayItem['kind'] | 'app'; id: string }): Promise<TeamWayView> {
  const view = await teamRequest<TeamWayView>(target, '/way', 'POST', change)
  changed(target.localProject || target.project)
  return view
}

export type TeamSearchResult = TeamSearchReply | TeamSearchAllReply

/** Fast read-only Team search across one Team or all Teams (project="all"). */
export function teamSearch(
  target: TeamTarget,
  params: { project?: string; query?: string; person?: string; since?: string; regex?: boolean } = {},
): Promise<TeamSearchResult> {
  const qs = new URLSearchParams()
  if (params.query) qs.set('query', params.query)
  if (params.person) qs.set('person', params.person)
  if (params.since) qs.set('since', params.since)
  if (params.regex) qs.set('regex', 'true')
  const suffix = qs.toString() ? `/search?${qs.toString()}` : '/search'
  const effectiveTarget: TeamTarget = params.project
    ? teamBaseTarget(target, params.project)
    : target
  return teamRequest<TeamSearchResult>(effectiveTarget, suffix)
}

export function crewSidebarWorkflows(target: TeamTarget) {
  return teamRequest<Array<{id: string; title: string; workspacePath: string; projectId: string; space?: string}>>(teamBaseTarget(target), '/workflows-tab')
}

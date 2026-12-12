import { useEffect, useMemo, useState, type ReactNode } from 'react'
import { Cog, Pin } from 'lucide-react'
import { useShallow } from 'zustand/react/shallow'
import type { AgentProfileSideChat } from '../../services/api-types'
import { listProjectSideChats } from '../../products/work/sideChatListCache'
import { agentSetupForTab, useTeamTabs } from '../../products/work/teamApi'
import { useLiveRefetch } from '../../hooks/useLiveRefetch'
import { useChatStore } from '../../stores/useChatStore'
import { useProductSurfaceStore } from '../../stores/useProductSurfaceStore'
import { hasActiveSessionWork } from '../../utils/activitySessions'
import { runtimeNeedsUserInput } from '../../utils/runtimeActivity'
import { captureChatIdentity, isChatIdentityCurrent } from '../../utils/chatIdentity'
import { matchesWorkConversation, workConversationAgent } from '../../utils/workConversationKey'
import { openAgentTab } from '../../utils/openAgentTab'
import { openProductWorkspace } from '../../utils/productWorkspaceNavigation'
import { openAppProduct } from '../../utils/appNavigation'
import { AgentSetupMark, shortAgo } from '../chat/AgentIcon'
import { CodingCliIcon } from '../chat/CodingCliIcon'
import { agentRowThemeProps } from './SidebarAgentRowLine'

export type SidebarViewMode = 'projects' | 'threads'
type ThreadStatus = 'running' | 'waiting' | 'idle'

type ThreadRelation = {
  kind: 'worker' | 'child'
  label: 'Worker' | 'Child'
  parentName?: string
}

type ThreadItem = {
  id: string
  projectId: string
  projectName: string
  chat: AgentProfileSideChat
  name: string
  relation?: ThreadRelation
  status: ThreadStatus
  lastMessageAt?: string
  timestamp: number
}

function resolveThreadRelation(chat: AgentProfileSideChat, byKey: Map<string, AgentProfileSideChat>): ThreadRelation | undefined {
  const parentKey = chat.forked_from && chat.forked_from !== chat.conversation_key ? chat.forked_from : undefined
  const parentRow = parentKey ? byKey.get(parentKey) : undefined
  const parentName = parentRow ? (parentRow.name?.trim() || (parentRow.is_default_agent ? 'Main' : undefined)) : undefined
  if (chat.worker) return { kind: 'worker', label: 'Worker', parentName }
  if (parentKey) return { kind: 'child', label: 'Child', parentName }
  return undefined
}

const VIEW_STORAGE_PREFIX = 'agentworks.sidebar.view.'
const PINNED_THREADS_PREFIX = 'agentworks.sidebar.pinnedThreads.'

export function readSidebarViewMode(scope: string): SidebarViewMode {
  if (!scope) return 'projects'
  try {
    return window.localStorage.getItem(`${VIEW_STORAGE_PREFIX}${scope}`) === 'threads' ? 'threads' : 'projects'
  } catch {
    return 'projects'
  }
}

export function writeSidebarViewMode(scope: string, mode: SidebarViewMode) {
  if (!scope) return
  try {
    window.localStorage.setItem(`${VIEW_STORAGE_PREFIX}${scope}`, mode)
  } catch { /* ignore storage quota errors */ }
}

function readPinnedThreads(scope: string): string[] {
  if (!scope) return []
  try {
    const raw = window.localStorage.getItem(`${PINNED_THREADS_PREFIX}${scope}`)
    const parsed = raw ? JSON.parse(raw) : []
    return Array.isArray(parsed) ? parsed.filter((item): item is string => typeof item === 'string') : []
  } catch {
    return []
  }
}

function writePinnedThreads(scope: string, ids: string[]) {
  if (!scope) return
  try {
    window.localStorage.setItem(`${PINNED_THREADS_PREFIX}${scope}`, JSON.stringify(ids))
  } catch { /* ignore storage quota errors */ }
}

export function SidebarThreadsView({
  projects,
  scope,
  switchControl,
}: {
  projects: ReadonlyArray<{ id: string; name: string; connection?: { id: string } }>
  scope: string
  switchControl?: ReactNode
}) {
  const teamByProject = useTeamTabs(projects.map(project => ({ id: project.id, connectionId: project.connection?.id })))
  const [pinnedIds, setPinnedIds] = useState<string[]>(() => readPinnedThreads(scope))
  const [reload, setReload] = useState(0)
  const [loaded, setLoaded] = useState<{ identity: number; byProject: Record<string, AgentProfileSideChat[]>; loading: boolean; error: boolean }>(() => ({
    identity: captureChatIdentity(),
    byProject: {},
    loading: projects.length > 0,
    error: false,
  }))

  useEffect(() => {
    setPinnedIds(readPinnedThreads(scope))
  }, [scope])

  const projectKey = projects.map(project => project.id).join(',')
  useLiveRefetch(() => setReload(value => value + 1), {
    kinds: ['sessions', 'crew_panel'],
    fallbackMs: 60_000,
    minIntervalMs: 5_000,
    enabled: projects.length > 0,
  })

  useEffect(() => {
    const ids = projectKey ? projectKey.split(',') : []
    const identity = captureChatIdentity()
    if (ids.length === 0) {
      setLoaded({ identity, byProject: {}, loading: false, error: false })
      return
    }
    let cancelled = false
    setLoaded(previous => ({
      identity,
      byProject: previous.identity === identity ? previous.byProject : {},
      loading: previous.identity !== identity || Object.keys(previous.byProject).length === 0,
      error: false,
    }))
    void Promise.allSettled(ids.map(async id => ({ id, rows: await listProjectSideChats('work', id, true, reload > 0) }))).then(results => {
      if (cancelled || !isChatIdentityCurrent(identity)) return
      const next: Record<string, AgentProfileSideChat[]> = {}
      let okCount = 0
      for (const result of results) {
        if (result.status === 'fulfilled') {
          next[result.value.id] = result.value.rows
          okCount += 1
        }
      }
      setLoaded(previous => {
        const merged = okCount > 0 ? next : previous.identity === identity ? previous.byProject : {}
        return { identity, byProject: merged, loading: false, error: okCount === 0 && Object.keys(merged).length === 0 }
      })
    })
    return () => { cancelled = true }
  }, [projectKey, reload])

  const sessions = useChatStore(state => state.activeSessionsCache)
  const activeTabMeta = useChatStore(useShallow(state => {
    const tab = state.activeTabId ? state.chatTabs[state.activeTabId] : undefined
    return {
      projectId: tab?.metadata?.agentProfileProjectId,
      conversationKey: tab?.metadata?.agentProfileConversationKey,
    }
  }))
  const selectedProjectId = useProductSurfaceStore(state => state.selectedWorkProjectId)

  const pinnedSet = useMemo(() => new Set(pinnedIds), [pinnedIds])
  const togglePin = (id: string) => {
    setPinnedIds(current => {
      const next = current.includes(id) ? current.filter(item => item !== id) : [id, ...current]
      writePinnedThreads(scope, next)
      return next
    })
  }

  const threads = useMemo<ThreadItem[]>(() => {
    const currentByProject = isChatIdentityCurrent(loaded.identity) ? loaded.byProject : {}
    const sessionById = new Map(sessions.map(session => [session.session_id, session]))
    const list: ThreadItem[] = []
    for (const project of projects) {
      const rows = currentByProject[project.id] || []
      const byKey = new Map(rows.map(chat => [chat.conversation_key, chat]))
      for (const chat of rows) {
        if (chat.can_write === false) continue
        const id = `${project.id}:${chat.conversation_key}`
        const session = chat.session_id ? sessionById.get(chat.session_id) : undefined
        const status: ThreadStatus = session && runtimeNeedsUserInput(session)
          ? 'waiting'
          : session && hasActiveSessionWork(session)
            ? 'running'
            : 'idle'
        // Keep hidden agents out of the flat list unless they are actively working, waiting, or pinned.
        if (!chat.is_default_agent && chat.pinned === false && status === 'idle' && !pinnedSet.has(id)) continue
        const lastMessageAt = chat.last_message_at
        const timestamp = Date.parse(lastMessageAt || '') || 0
        list.push({
          id,
          projectId: project.id,
          projectName: project.name,
          chat,
          name: chat.name || 'Agent',
          relation: resolveThreadRelation(chat, byKey),
          status,
          lastMessageAt,
          timestamp,
        })
      }
    }
    return list.sort((a, b) => b.timestamp - a.timestamp || a.name.localeCompare(b.name))
  }, [loaded, projects, sessions, pinnedSet])

  const openThread = (item: ThreadItem) => {
    const existing = Object.values(useChatStore.getState().chatTabs).find(tab =>
      matchesWorkConversation(tab, 'work', item.projectId, item.chat.conversation_key),
    )
    if (existing && useProductSurfaceStore.getState().selectedWorkProjectId === item.projectId) {
      openAgentTab(existing.tabId)
    } else {
      const agent = item.chat.is_default_agent ? undefined : workConversationAgent(item.chat.conversation_key)
      openProductWorkspace('work')
      openAppProduct({ surface: 'work', id: item.projectId, agent })
    }
    window.dispatchEvent(new Event('close-app-sidebar'))
  }

  if (loaded.loading) {
    return <div aria-label="Loading threads" className="space-y-1.5 px-1 py-2">
      {switchControl && <div className="flex items-center justify-between px-1 pb-0.5"><span className="text-[11px] font-medium text-muted-foreground">Threads</span>{switchControl}</div>}
      <div className="h-10 animate-pulse rounded-lg bg-muted" />
      <div className="h-10 animate-pulse rounded-lg bg-muted" />
      <div className="h-10 animate-pulse rounded-lg bg-muted" />
    </div>
  }

  if (loaded.error) {
    return <div className="space-y-1.5">
      {switchControl && <div className="flex items-center justify-between px-2 pt-2"><span className="text-[11px] font-medium text-muted-foreground">Threads</span>{switchControl}</div>}
      <div role="alert" className="mx-1 my-2 rounded-lg border border-border bg-card p-3 text-xs text-muted-foreground">
        <p className="font-medium text-foreground">Couldn’t load recent threads</p>
        <p className="mt-0.5">Try again or switch back to Projects.</p>
        <button type="button" onClick={() => setReload(value => value + 1)}
          className="mt-2 rounded-md border border-border bg-muted px-2.5 py-1 text-xs font-medium text-foreground hover:bg-muted/80 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring">
          Try again
        </button>
      </div>
    </div>
  }

  if (threads.length === 0) {
    return <div className="space-y-1.5">
      {switchControl && <div className="flex items-center justify-between px-2 pt-2"><span className="text-[11px] font-medium text-muted-foreground">Threads</span>{switchControl}</div>}
      <div className="mx-1 my-2 rounded-lg border border-border bg-card p-3 text-xs text-muted-foreground">
        <p className="font-medium text-foreground">No threads yet</p>
        <p className="mt-0.5">Open a project and start an agent to see threads here.</p>
      </div>
    </div>
  }

  const pinnedOrder = new Map(pinnedIds.map((id, index) => [id, index]))
  const pinned = threads.filter(item => pinnedSet.has(item.id)).sort((a, b) => (pinnedOrder.get(a.id) ?? 0) - (pinnedOrder.get(b.id) ?? 0))
  const attention = threads
    .filter(item => !pinnedSet.has(item.id) && (item.status === 'running' || item.status === 'waiting'))
    .sort((a, b) => Number(b.status === 'waiting') - Number(a.status === 'waiting') || b.timestamp - a.timestamp)
  const recent = threads.filter(item => !pinnedSet.has(item.id) && item.status === 'idle')

  const renderRow = (item: ThreadItem) => {
    const isPinned = pinnedSet.has(item.id)
    const isActive = selectedProjectId === item.projectId && activeTabMeta.projectId === item.projectId && activeTabMeta.conversationKey === item.chat.conversation_key
    const age = shortAgo(item.lastMessageAt)
    const statusSuffix = item.status === 'waiting' ? ' · Needs you' : ''
    const relationTooltip = item.relation
      ? item.relation.kind === 'worker'
        ? (item.relation.parentName ? ` · Worker for ${item.relation.parentName}` : ' · Worker')
        : (item.relation.parentName ? ` · Child of ${item.relation.parentName}` : ' · Child')
      : ''
    const subtitleTitle = `${item.projectName}${relationTooltip}${statusSuffix}`
    const team = teamByProject[item.projectId]
    const rawSetup = team ? agentSetupForTab(team, item.chat.conversation_key, !!item.chat.is_default_agent, item.chat.can_write !== false) : undefined
    const setup = rawSetup ? { ...rawSetup, reach: '' as const } : undefined
    return <div key={item.id} {...agentRowThemeProps(item.status === 'idle' ? null : item.status, isActive)} className={`group/thread relative flex items-start gap-0.5 rounded-lg py-0.5 ${isActive ? 'bg-card shadow-[0_1px_2px_hsl(var(--shadow-color)/0.08)] ring-1 ring-inset ring-border/75' : 'hover:bg-muted'}`}>
      <button type="button" role="listitem" aria-current={isActive ? 'page' : undefined} onClick={() => openThread(item)}
        className="flex min-w-0 flex-1 items-start gap-2 rounded-md px-2 py-1 text-left focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring">
        <span className="min-w-0 flex-1">
          <span className="flex items-center gap-1.5">
            <span className="min-w-0 flex-1 truncate text-[13px] font-medium text-foreground" title={item.name}>{item.name}</span>
            <AgentSetupMark setup={setup} className="hidden group-hover/thread:inline-flex group-focus-within/thread:inline-flex" />
            {age && <span className="shrink-0 tabular-nums text-[11px] text-muted-foreground">{age}</span>}
            {item.status !== 'idle' && <span aria-hidden="true" data-thread-status-dot className={`h-2 w-2 shrink-0 rounded-full ${item.status === 'running' ? 'bg-info motion-safe:animate-pulse' : 'bg-[hsl(var(--warning))]'}`} />}
          </span>
          <span className="flex items-center gap-1 text-[11px] text-muted-foreground" title={subtitleTitle}>
            <CodingCliIcon provider={item.chat.provider} className="inline-flex h-3.5 w-3.5 shrink-0 items-center" />
            {item.relation
              ? <span className="flex min-w-0 flex-1 items-center gap-[3px] overflow-hidden">
                <span className="min-w-0 max-w-[52%] shrink truncate">{item.projectName}</span>
                <span aria-hidden="true" className="shrink-0 opacity-70">·</span>
                {item.relation.kind === 'worker'
                  ? <span data-thread-relation="worker" aria-label="Worker" className="inline-flex shrink-0 items-center text-foreground/80">
                    <Cog aria-hidden="true" className="h-3 w-3 shrink-0" strokeWidth={1.75} />
                  </span>
                  : <span data-thread-relation="child" className="shrink-0 font-medium text-muted-foreground">{item.relation.label}</span>}
                {item.relation.parentName && <>
                  {item.relation.kind === 'child' && <span aria-hidden="true" className="shrink-0 opacity-70">·</span>}
                  <span className="min-w-0 shrink truncate">{item.relation.parentName}</span>
                </>}
                {item.status === 'waiting' && <>
                  <span aria-hidden="true" className="shrink-0 opacity-70">·</span>
                  <span className="shrink-0">Needs you</span>
                </>}
              </span>
              : <span className="min-w-0 truncate">{item.projectName}{statusSuffix}</span>}
          </span>
        </span>
      </button>
      <button type="button" onClick={() => togglePin(item.id)} aria-pressed={isPinned} aria-label={`${isPinned ? 'Unpin' : 'Pin'} ${item.name}`} title={isPinned ? 'Unpin thread' : 'Pin thread'}
        className={`mr-1 mt-1 h-6 w-6 shrink-0 place-items-center rounded-md hover:bg-background focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring ${isPinned ? 'grid text-primary' : 'hidden text-muted-foreground group-hover/thread:grid group-focus-within/thread:grid'}`}>
        <Pin className={`h-3 w-3 ${isPinned ? 'fill-current' : ''}`} aria-hidden="true" />
      </button>
    </div>
  }

  return <div aria-label="Threads" className="space-y-2">
    {pinned.length > 0 && <section aria-label="Pinned threads" className="space-y-0.5">
      <div className="flex items-center justify-between px-2 pb-0.5 pt-2">
        <h2 className="text-[11px] font-medium text-muted-foreground">Pinned</h2>
        {switchControl}
      </div>
      <div role="list" className="space-y-0.5">{pinned.map(renderRow)}</div>
    </section>}
    {attention.length > 0 && <section aria-label="Active threads" className="space-y-0.5">
      <div className="flex items-center justify-between px-2 pb-0.5 pt-2">
        <h2 className="text-[11px] font-medium text-muted-foreground">Active now</h2>
        {pinned.length === 0 && switchControl}
      </div>
      <div role="list" className="space-y-0.5">{attention.map(renderRow)}</div>
    </section>}
    {recent.length > 0 && <section aria-label="Recent threads" className="space-y-0.5">
      <div className="flex items-center justify-between px-2 pb-0.5 pt-2">
        <h2 className="text-[11px] font-medium text-muted-foreground">Recent</h2>
        {pinned.length === 0 && attention.length === 0 && switchControl}
      </div>
      <div role="list" className="space-y-0.5">{recent.map(renderRow)}</div>
    </section>}
  </div>
}

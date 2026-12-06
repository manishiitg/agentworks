import { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import { CalendarClock, Folder, Globe, Loader2, MessageSquareLock, Play } from 'lucide-react'
import { formatRelativeIso } from '../../utils/relativeTime'
import { openProjectInPlace } from '../../utils/openProjectInPlace'
import { useChatStore } from '../../stores/useChatStore'
import { openCrewFilesFolder, type CrewTeamSection } from './MacSharedAgents'
import { openTeammateAgent } from './openTeammateAgent'
import { openTerminalConversation } from './terminalConversationSelection'
import {
  isSteadyTeamRefusal,
  runTeamOnlineSchedule,
  teamFailure,
  teamOnlineSchedules,
  type TeamOnlineSchedule,
  type TeamOnlineSchedulesView,
  type TeamTabView,
  type TeamTarget,
} from './teamApi'

const RAIL_LIMIT = 4

export function TeamHubSidebar({
  target,
  projectId,
  view,
  sharedFolder,
  syncLine,
  onSelectTab,
  onRefusalNote,
}: {
  target: TeamTarget
  projectId: string
  view: TeamTabView
  sharedFolder?: string
  syncLine?: string
  onSelectTab: (tab: CrewTeamSection) => void
  onRefusalNote: (note: string) => void
}) {
  const [expandAgents, setExpandAgents] = useState(false)
  const [expandSchedules, setExpandSchedules] = useState(false)
  const [schedulesData, setSchedulesData] = useState<TeamOnlineSchedulesView | null>(null)
  const [schedulesLoading, setSchedulesLoading] = useState(true)
  const [schedulesError, setSchedulesError] = useState('')
  const [triggeringKey, setTriggeringKey] = useState('')
  const [openWhyKey, setOpenWhyKey] = useState('')

  const schedSeqRef = useRef(0)
  const schedInFlightRef = useRef(false)
  const schedAbortRef = useRef<AbortController | null>(null)
  const schedStoppedRef = useRef(false)

  useEffect(() => {
    setSchedulesData(null)
    setSchedulesLoading(true)
    setSchedulesError('')
    setExpandAgents(false)
    setExpandSchedules(false)
    setOpenWhyKey('')
    schedStoppedRef.current = false
  }, [target.project, target.connection])

  const loadSchedules = useCallback(async (force = false) => {
    if (!force && schedStoppedRef.current) return
    schedAbortRef.current?.abort()
    const abort = new AbortController()
    schedAbortRef.current = abort
    const seq = ++schedSeqRef.current
    schedInFlightRef.current = true
    if (force) {
      schedStoppedRef.current = false
      setSchedulesError('')
    }
    try {
      const data = await teamOnlineSchedules(target, abort.signal)
      if (abort.signal.aborted || schedSeqRef.current !== seq) return
      setSchedulesData(data)
      setSchedulesError('')
    } catch (e) {
      if (abort.signal.aborted || schedSeqRef.current !== seq) return
      if (isSteadyTeamRefusal(e)) schedStoppedRef.current = true
      setSchedulesError(teamFailure(e).message || 'Could not load linked online schedules.')
    } finally {
      if (schedSeqRef.current === seq) {
        schedInFlightRef.current = false
        setSchedulesLoading(false)
      }
    }
  }, [target.project, target.connection]) // eslint-disable-line react-hooks/exhaustive-deps

  useEffect(() => {
    void loadSchedules()
    const onUpdate = () => { void loadSchedules(true) }
    window.addEventListener('agentworks:team-updated', onUpdate)
    return () => {
      window.removeEventListener('agentworks:team-updated', onUpdate)
      schedAbortRef.current?.abort()
    }
  }, [loadSchedules])

  const hasRunningSchedule = Boolean(schedulesData?.schedules?.some(s => s.running))
  useEffect(() => {
    if (!hasRunningSchedule) return
    const timer = window.setInterval(() => {
      if (!document.hidden && !schedInFlightRef.current && !schedStoppedRef.current) {
        void loadSchedules()
      }
    }, 4000)
    return () => window.clearInterval(timer)
  }, [hasRunningSchedule, loadSchedules])

  const openOnlineProject = useCallback((onlineProjectId: string) => {
    const pid = onlineProjectId.replace(/^project:/, '')
    if (!pid) return
    if (target.connection) openProjectInPlace(target.connection, { surface: 'work', id: pid })
    else window.open(`/projects/${encodeURIComponent(pid)}`, '_blank', 'noopener')
  }, [target.connection])

  const onlineAgents = useMemo(() => {
    const projectNames = new Map((view.online_projects || []).map(p => [p.project_id, p.name]))
    const seen = new Set<string>()
    const rows: Array<{
      id: string
      name: string
      onlinePid: string
      projectName: string
      working: boolean
      mine: boolean
      purpose: string
      address: string
      last_message?: string
      last_message_at?: string
      chatShare?: string
      canPairWrite: boolean
      isSummaries: boolean
      isPrivate: boolean
      match?: TeamTabView['agents'][number]
    }> = []
    for (const row of view.reachable || []) {
      if (!row.online_project) continue
      const match = view.agents.find(a => a.id === row.agent_id)
      const onlinePid = row.online_project.replace(/^project:/, '')
      const projectName = projectNames.get(onlinePid) || row.person || 'Online project'
      const working = row.activity === 'running' || row.activity === 'waiting'
      const chatShare = row.chat_share || match?.chat_share
      seen.add(row.agent_id)
      rows.push({
        id: row.agent_id,
        name: row.name,
        onlinePid,
        projectName,
        working,
        mine: false,
        purpose: (row.purpose || match?.purpose || '').trim(),
        address: row.address || match?.address || '',
        last_message: row.last_message,
        last_message_at: row.last_message_at,
        chatShare,
        canPairWrite: Boolean(match?.can_pair_write),
        isSummaries: chatShare === 'summaries',
        isPrivate: chatShare === 'agent' || Boolean(match?.chat_private_line),
        match,
      })
    }
    // Include the viewer's own shared online-project agents (#6057): view.reachable excludes own agents,
    // while view.agents already projects them with mine=true, in_team=true, online_project=<id>.
    for (const agent of view.agents || []) {
      if (!agent.mine || !agent.in_team || !agent.online_project) continue
      const id = agent.id || agent.key
      if (!id || seen.has(id)) continue
      seen.add(id)
      const onlinePid = agent.online_project.replace(/^project:/, '')
      const projectName = projectNames.get(onlinePid) || agent.owner_name || 'Online project'
      const working = agent.activity === 'running' || agent.activity === 'waiting'
      rows.push({
        id,
        name: agent.name,
        onlinePid,
        projectName,
        working,
        mine: true,
        purpose: (agent.purpose || '').trim(),
        address: agent.address || '',
        last_message: agent.last_message,
        last_message_at: agent.last_message_at,
        chatShare: agent.chat_share,
        canPairWrite: true,
        isSummaries: false,
        isPrivate: false,
        match: agent,
      })
    }
    return rows.sort((a, b) =>
      Number(b.working) - Number(a.working)
      || (b.last_message_at || '').localeCompare(a.last_message_at || '')
      || a.name.localeCompare(b.name),
    )
  }, [view.reachable, view.agents, view.online_projects])

  const workingOnlineCount = useMemo(() => onlineAgents.filter(a => a.working).length, [onlineAgents])
  const visibleAgents = expandAgents ? onlineAgents : onlineAgents.slice(0, RAIL_LIMIT)

  const askOnlineAgent = (row: (typeof onlineAgents)[number]) => {
    onRefusalNote('')
    if (!row.address) {
      onRefusalNote(`"${row.name}" does not have a direct ask address yet. Open its online project instead.`)
      return
    }
    openTerminalConversation(projectId, target, { id: row.id, name: row.name, address: row.address }, row.mine, 'app')
  }

  const openOnlineAgent = (row: (typeof onlineAgents)[number]) => {
    onRefusalNote('')
    if (row.mine) {
      if (row.onlinePid) {
        openOnlineProject(row.onlinePid)
        return
      }
      if (row.address) {
        openTerminalConversation(projectId, target, { id: row.id, name: row.name, address: row.address }, true, 'app')
      }
      return
    }
    if (!row.canPairWrite && (row.isSummaries || row.isPrivate)) {
      onRefusalNote(
        row.isSummaries
          ? `${row.projectName} shares "${row.name}" as Summaries only. Full chat reading is off — use Ask to talk with ${row.name} directly or read its updates in Today’s Team summary.`
          : `${row.projectName} keeps "${row.name}"’s chat private (no server copy). You can still click Ask to request work directly.`,
      )
      return
    }
    if (row.match) {
      openTeammateAgent(projectId, row.match.watch_key || row.match.key, row.match.owner_id)
      return
    }
    if (row.onlinePid) {
      openOnlineProject(row.onlinePid)
      return
    }
    if (row.address) {
      openTerminalConversation(projectId, target, { id: row.id, name: row.name, address: row.address }, false, 'app')
    }
  }

  const allSchedules = schedulesData?.schedules || []
  const visibleSchedules = expandSchedules ? allSchedules : allSchedules.slice(0, RAIL_LIMIT)
  const runningScheduleCount = allSchedules.filter(s => s.running).length
  const scheduleRowKey = (s: TeamOnlineSchedule) => `${s.online_project_id}:${s.id}`

  const triggerSchedule = async (sched: TeamOnlineSchedule) => {
    const key = scheduleRowKey(sched)
    if (!sched.can_run) {
      setOpenWhyKey(prev => (prev === key ? '' : key))
      return
    }
    onRefusalNote('')
    setOpenWhyKey('')
    setTriggeringKey(key)
    try {
      const reply = await runTeamOnlineSchedule(target, sched.online_project_id, sched.id)
      const nowIso = new Date().toISOString()
      setSchedulesData(prev => prev ? {
        ...prev,
        schedules: prev.schedules.map(item =>
          scheduleRowKey(item) === key
            ? { ...item, running: true, last_status: 'running', last_run_at: nowIso, run_session_id: reply.session_id || item.run_session_id }
            : item,
        ),
      } : prev)
      useChatStore.getState().addToast(
        reply.message || `Started "${sched.name}" in ${sched.online_project}.`,
        'info',
      )
      void loadSchedules(true)
    } catch (e) {
      onRefusalNote(teamFailure(e).message || `Could not start "${sched.name}".`)
    } finally {
      setTriggeringKey(prev => (prev === key ? '' : prev))
    }
  }

  return (
    <div className="min-w-0 space-y-4">
      <section aria-label="Online agents" className="space-y-2.5 rounded-xl border border-border bg-card p-4">
        <div className="flex flex-wrap items-center gap-2">
          <h3 className="flex flex-1 items-center gap-1.5 text-sm font-semibold text-foreground">
            <Globe className="h-3.5 w-3.5 shrink-0 text-emerald-600 dark:text-emerald-400" aria-hidden="true" />
            <span>Online agents</span>
          </h3>
          <span className={onlineAgents.length > 0
            ? 'rounded-full border border-emerald-500/35 bg-emerald-500/10 px-2 py-0.5 text-[10.5px] font-medium text-emerald-700 dark:text-emerald-400'
            : 'rounded-full border border-border bg-muted/40 px-2 py-0.5 text-[10.5px] font-medium text-muted-foreground'}>
            {onlineAgents.length} online{workingOnlineCount > 0 ? ` · ${workingOnlineCount} active` : ''}
          </span>
          {onlineAgents.length > 0 && (
            <button
              type="button"
              onClick={() => onSelectTab('agents')}
              className="rounded-md px-1.5 py-0.5 text-[11px] text-muted-foreground hover:bg-muted hover:text-foreground"
            >
              All
            </button>
          )}
        </div>

        {onlineAgents.length === 0 ? (
          <div className="space-y-2 rounded-lg border border-dashed border-border p-3 text-xs text-muted-foreground">
            {view.online_projects?.[0]?.project_id ? (
              <>
                <p>
                  No agents from <strong>{view.online_projects[0].name || 'the linked online project'}</strong> are shared with this Team yet. Share an agent there or in <strong>Agents</strong> to see it here.
                </p>
                <div className="flex flex-wrap items-center gap-1.5">
                  <button
                    type="button"
                    onClick={() => openOnlineProject(view.online_projects![0].project_id)}
                    className="rounded-md bg-primary px-2.5 py-1 text-[11px] font-medium text-primary-foreground hover:opacity-90"
                  >
                    Open {view.online_projects[0].name || 'online project'}
                  </button>
                  <button
                    type="button"
                    onClick={() => onSelectTab('agents')}
                    className="rounded-md border border-border bg-background px-2.5 py-1 text-[11px] font-medium text-foreground hover:bg-muted"
                  >
                    Manage in Agents
                  </button>
                </div>
              </>
            ) : (
              <>
                <p>
                  No 24/7 online agents are linked to this Team yet. Add this Team to a server project’s{' '}
                  <strong>Access › Users</strong> to share its always-on agents here.
                </p>
                <button
                  type="button"
                  onClick={() => onSelectTab('agents')}
                  className="rounded-md bg-primary px-2.5 py-1 text-[11px] font-medium text-primary-foreground hover:opacity-90"
                >
                  Add online project
                </button>
              </>
            )}
          </div>
        ) : (
          <div className="space-y-2">
            {visibleAgents.map(row => {
              const secondaryLine = row.purpose || row.last_message || ''
              return (
                <div key={row.id} className="flex items-start gap-2 rounded-lg border border-border bg-muted/20 p-2.5">
                  <span className="mt-0.5 inline-flex h-6 w-6 shrink-0 items-center justify-center rounded-full bg-emerald-500/15 text-emerald-700 dark:text-emerald-300">
                    <Globe className="h-3.5 w-3.5" aria-hidden="true" />
                  </span>
                  <div className="min-w-0 flex-1 space-y-0.5">
                    <div className="flex flex-wrap items-center gap-1.5">
                      <span
                        aria-label={row.working ? 'Active' : 'Ready'}
                        className={row.working
                          ? 'h-2 w-2 shrink-0 animate-pulse rounded-full bg-emerald-500 ring-2 ring-emerald-500/25'
                          : 'h-2 w-2 shrink-0 rounded-full bg-emerald-500'}
                      />
                      <span className="truncate text-xs font-semibold text-foreground" title={row.name}>
                        {row.name}
                      </span>
                      {!row.canPairWrite && row.isSummaries && (
                        <span className="rounded-full bg-muted px-1.5 py-0.5 text-[10px] text-muted-foreground">
                          Summaries
                        </span>
                      )}
                      {!row.canPairWrite && row.isPrivate && (
                        <span className="inline-flex items-center gap-0.5 rounded-full bg-muted px-1.5 py-0.5 text-[10px] text-muted-foreground">
                          <MessageSquareLock className="h-2.5 w-2.5" aria-hidden="true" />
                          Private chat
                        </span>
                      )}
                    </div>
                    <p className="truncate text-[11px] text-muted-foreground" title={secondaryLine ? `${row.projectName} · ${secondaryLine}` : row.projectName}>
                      {row.projectName}{secondaryLine ? ` · ${secondaryLine}` : ''}
                    </p>
                    <p className="truncate text-[10.5px] text-muted-foreground">
                      {row.working
                        ? (row.last_message || 'Working…')
                        : `Ready${row.last_message_at ? ` · ${formatRelativeIso(row.last_message_at)}` : ''}`}
                    </p>
                  </div>
                  <div className="flex shrink-0 items-center gap-1">
                    <button
                      type="button"
                      onClick={() => askOnlineAgent(row)}
                      className="rounded-md bg-primary px-2 py-1 text-[11px] font-medium text-primary-foreground hover:opacity-90"
                    >
                      Ask
                    </button>
                    <button
                      type="button"
                      onClick={() => openOnlineAgent(row)}
                      className="rounded-md border border-border bg-background px-2 py-1 text-[11px] text-foreground hover:bg-muted"
                    >
                      Open
                    </button>
                  </div>
                </div>
              )
            })}
            {onlineAgents.length > RAIL_LIMIT && (
              <button
                type="button"
                onClick={() => setExpandAgents(prev => !prev)}
                className="rounded-md px-1.5 py-0.5 text-[11px] font-medium text-muted-foreground hover:bg-muted hover:text-foreground"
              >
                {expandAgents ? 'Show fewer' : `Show all ${onlineAgents.length}`}
              </button>
            )}
          </div>
        )}
      </section>

      <section aria-label="Online schedules" className="space-y-2.5 rounded-xl border border-border bg-card p-4">
        <div className="flex flex-wrap items-center gap-2">
          <h3 className="flex flex-1 items-center gap-1.5 text-sm font-semibold text-foreground">
            <CalendarClock className="h-3.5 w-3.5 shrink-0 text-blue-600 dark:text-blue-400" aria-hidden="true" />
            <span>Online schedules</span>
          </h3>
          {schedulesLoading ? (
            <span className="rounded-full border border-border bg-muted/40 px-2 py-0.5 text-[10.5px] font-medium text-muted-foreground">
              Loading…
            </span>
          ) : schedulesError ? (
            <button
              type="button"
              onClick={() => {
                setSchedulesLoading(true)
                void loadSchedules(true)
              }}
              className="rounded-md border border-border bg-background px-2 py-0.5 text-[11px] text-foreground hover:bg-muted"
            >
              Retry
            </button>
          ) : (
            <span className={runningScheduleCount > 0
              ? 'rounded-full border border-emerald-500/35 bg-emerald-500/10 px-2 py-0.5 text-[10.5px] font-medium text-emerald-700 dark:text-emerald-400'
              : allSchedules.length > 0
                ? 'rounded-full bg-blue-500/10 px-2 py-0.5 text-[10.5px] font-medium text-blue-700 dark:text-blue-400'
                : 'rounded-full border border-border bg-muted/40 px-2 py-0.5 text-[10.5px] font-medium text-muted-foreground'}>
              {runningScheduleCount > 0
                ? `${runningScheduleCount} running`
                : allSchedules.length > 0
                  ? `${allSchedules.length} ready`
                  : '0 schedules'}
            </span>
          )}
        </div>

        {schedulesLoading ? (
          <div className="space-y-2" aria-busy="true">
            <div className="h-11 animate-pulse rounded-lg bg-muted/60" />
            <div className="h-11 animate-pulse rounded-lg bg-muted/60" />
          </div>
        ) : schedulesError ? (
          <div role="alert" className="rounded-lg border border-rose-500/30 bg-rose-500/10 px-3 py-2 text-xs text-foreground">
            {schedulesError}
          </div>
        ) : allSchedules.length === 0 ? (
          <div className="space-y-2 rounded-lg border border-dashed border-border p-3 text-xs text-muted-foreground">
            <p>
              No runnable online schedules yet. Schedules created inside any linked online project appear here so teammates can run them in one click.
            </p>
            {view.online_projects?.[0]?.project_id ? (
              <button
                type="button"
                onClick={() => openOnlineProject(view.online_projects![0].project_id)}
                className="rounded-md border border-border bg-background px-2.5 py-1 text-[11px] font-medium text-foreground hover:bg-muted"
              >
                Open {view.online_projects[0].name || 'online project'}
              </button>
            ) : (
              <button
                type="button"
                onClick={() => onSelectTab('agents')}
                className="rounded-md border border-border bg-background px-2.5 py-1 text-[11px] font-medium text-foreground hover:bg-muted"
              >
                Add online project
              </button>
            )}
          </div>
        ) : (
          <div className="space-y-2">
            {schedulesData?.scheduler_paused && (
              <div role="status" className="rounded-lg border border-amber-500/35 bg-amber-500/10 px-3 py-2 text-[11.5px] text-foreground">
                {schedulesData.paused_reason || 'All server schedules are currently paused by an admin. Ask an admin to resume them in Schedules, or ask an online agent directly.'}
              </div>
            )}

            {visibleSchedules.map(sched => {
              const key = scheduleRowKey(sched)
              const isTriggering = triggeringKey === key
              const isRunning = sched.running || isTriggering
              const showWhy = openWhyKey === key && !sched.can_run
              return (
                <div key={key} className="space-y-1.5 rounded-lg border border-border bg-muted/20 p-2.5">
                  <div className="flex items-start gap-2">
                    <div className="min-w-0 flex-1 space-y-0.5">
                      <div className="flex flex-wrap items-center gap-1.5">
                        <span className="truncate text-xs font-semibold text-foreground" title={sched.name}>
                          {sched.name}
                        </span>
                        {isRunning ? (
                          <span className="inline-flex items-center gap-1 rounded-full border border-emerald-500/35 bg-emerald-500/10 px-1.5 py-0.5 text-[10px] font-medium leading-none text-emerald-700 dark:text-emerald-400">
                            <span className="h-1.5 w-1.5 animate-pulse rounded-full bg-emerald-500" aria-hidden="true" />
                            Running
                          </span>
                        ) : sched.last_status === 'failed' ? (
                          <span className="rounded-full border border-rose-500/30 bg-rose-500/10 px-1.5 py-0.5 text-[10px] font-medium leading-none text-rose-700 dark:text-rose-400">
                            Failed
                          </span>
                        ) : sched.last_status === 'paused' || !sched.enabled || schedulesData?.scheduler_paused ? (
                          <span className="rounded-full border border-amber-500/35 bg-amber-500/10 px-1.5 py-0.5 text-[10px] font-medium leading-none text-amber-700 dark:text-amber-400">
                            Paused
                          </span>
                        ) : sched.last_status === 'ok' ? (
                          <span className="rounded-full border border-border bg-background px-1.5 py-0.5 text-[10px] font-medium leading-none text-muted-foreground">
                            OK
                          </span>
                        ) : null}
                      </div>
                      <p className="truncate text-[11px] text-muted-foreground">
                        {sched.online_project} · {sched.cadence}
                        {sched.last_run_at
                          ? ` · ${sched.running ? 'Started ' : ''}${formatRelativeIso(sched.last_run_at)}`
                          : ''}
                      </p>
                    </div>
                    <div className="flex shrink-0 items-center gap-1">
                      {sched.running ? (
                        <button
                          type="button"
                          onClick={() => openOnlineProject(sched.online_project_id)}
                          className="rounded-md border border-emerald-500/35 bg-emerald-500/10 px-2 py-1 text-[11px] font-medium text-emerald-700 hover:bg-emerald-500/15 dark:text-emerald-400"
                        >
                          Open run
                        </button>
                      ) : sched.can_run ? (
                        <button
                          type="button"
                          disabled={Boolean(triggeringKey)}
                          onClick={() => void triggerSchedule(sched)}
                          className="inline-flex items-center gap-1 rounded-md bg-primary px-2 py-1 text-[11px] font-medium text-primary-foreground hover:opacity-90 disabled:opacity-50"
                        >
                          {isTriggering ? (
                            <>
                              <Loader2 className="h-3 w-3 animate-spin" aria-hidden="true" />
                              Running
                            </>
                          ) : (
                            <>
                              <Play className="h-2.5 w-2.5 fill-current" aria-hidden="true" />
                              Run now
                            </>
                          )}
                        </button>
                      ) : (
                        <button
                          type="button"
                          aria-expanded={showWhy}
                          onClick={() => setOpenWhyKey(prev => (prev === key ? '' : key))}
                          className="rounded-md border border-border bg-background px-2 py-1 text-[11px] text-muted-foreground hover:bg-muted hover:text-foreground"
                        >
                          Why?
                        </button>
                      )}
                    </div>
                  </div>
                  {showWhy && (
                    <p role="status" className="rounded-md border border-amber-500/30 bg-amber-500/10 px-2.5 py-1.5 text-[11px] text-foreground">
                      {sched.refusal_reason || 'This schedule cannot be run right now. Ask a project owner or message an online agent instead.'}
                    </p>
                  )}
                </div>
              )
            })}

            {allSchedules.length > RAIL_LIMIT && (
              <button
                type="button"
                onClick={() => setExpandSchedules(prev => !prev)}
                className="rounded-md px-1.5 py-0.5 text-[11px] font-medium text-muted-foreground hover:bg-muted hover:text-foreground"
              >
                {expandSchedules ? 'Show fewer' : `Show all ${allSchedules.length}`}
              </button>
            )}
          </div>
        )}
      </section>

      <section aria-label="Shared Team files" className="space-y-2 rounded-xl border border-border bg-card p-4">
        <div className="flex items-center gap-2">
          <h3 className="flex-1 text-sm font-semibold text-foreground">Shared Team files</h3>
          <button
            type="button"
            onClick={() => openCrewFilesFolder(projectId, sharedFolder || 'team')}
            className="inline-flex items-center gap-1 rounded-md border border-border bg-background px-2.5 py-1 text-[11px] text-foreground hover:bg-muted"
          >
            <Folder className="h-3 w-3 text-amber-500" aria-hidden="true" />
            Open in Files
          </button>
        </div>
        <p className="text-[11px] text-muted-foreground">
          <code>{sharedFolder || 'team/'}</code>
          {syncLine ? ` · ${syncLine}` : ''}
        </p>
      </section>
    </div>
  )
}

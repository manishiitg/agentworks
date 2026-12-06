import React, { useCallback, useEffect, useLayoutEffect, useMemo, useRef, useState } from 'react'
import { createPortal } from 'react-dom'
import { Settings, Volume2, VolumeX } from 'lucide-react'
import { openWorkspaceSettings } from '../utils/workspaceSettingsNavigation'
import api, { agentApi } from '../services/api'
import type { ActiveSessionInfo, PollingEvent } from '../services/api-types'
import { useAuthStore } from '../stores/useAuthStore'
import { useChatStore } from '../stores/useChatStore'
import { useChatTabsWithoutDrafts } from '../hooks/useChatTabsWithoutDrafts'
import { useLiveRefetch } from '../hooks/useLiveRefetch'
import { NeedCard } from '../products/work/ActivitySection'
import type { TeamNeed, TeamNeedAnswer } from '../products/work/TeamActivity'
import type { TaskFileContent } from '../products/work/TaskAttachments'
import type { NeedAnswerRequest, NeedAnswerResponse, NeedsYouListResponse, ProjectTaskNeedGroup } from '../generated/needs-you'
import { projectTaskAnswer, projectTaskMessage } from '../products/work/ProjectTasksRow'
import { openSidebarProject } from './workspace/SidebarServerGroup'
import { fillLastAgentDraft } from '../utils/agentPurposeDraft'
import { openGlobalTab } from '../utils/globalProductNavigation'
import { formatRelativeSeconds } from '../utils/relativeTime'
import { isAgentWorksForeground, playAlertSound, useNotificationSoundPrefs } from '../utils/sound'
import { collectLocalPromptNeeds, type LocalPromptNeed, type SoloNeedItem } from './MonitorNeedsYouSection'
import { TID } from '../testids'

export type { ProjectTaskNeedGroup }

export type TrayTeamNeedEntry = {
  key: string
  teamName: string
  need: TeamNeed
  onAnswer: (need: string, button: string, helper?: string, comment?: string) => Promise<TeamNeedAnswer>
  openFile?: (need: string, file: { id: string; name: string }) => Promise<TaskFileContent>
}

const APPROVAL_LABELS: Record<string, string> = {
  accept: 'Approve',
  acceptForSession: 'Approve for session',
  decline: 'Deny',
  cancel: 'Cancel',
}

type TrayFilter = 'all' | 'now' | 'team' | 'tasks'

function useNeedsYouFeed() {
  const userId = useAuthStore(state => state.user?.id || '')
  const [soloNeeds, setSoloNeeds] = useState<SoloNeedItem[]>([])
  const [taskGroups, setTaskGroups] = useState<ProjectTaskNeedGroup[]>([])
  const [refresh, setRefresh] = useState(0)

  const reload = useCallback(() => {
    setRefresh(v => v + 1)
  }, [])

  useLiveRefetch(reload, {
    kinds: ['needs_you'],
    fallbackMs: 60000,
    safetyMs: 60000,
    minIntervalMs: 3000,
    enabled: Boolean(userId),
  })

  useEffect(() => {
    window.addEventListener('agentworks:team-updated', reload)
    return () => window.removeEventListener('agentworks:team-updated', reload)
  }, [reload])

  useEffect(() => {
    if (!userId) {
      setSoloNeeds([])
      setTaskGroups([])
      return
    }
    let cancelled = false
    void api.get<NeedsYouListResponse>('/api/needs-you').then(({ data }) => {
      if (cancelled) return
      setSoloNeeds(Array.isArray(data?.needs) ? data.needs : [])
      setTaskGroups(Array.isArray(data?.project_tasks) ? data.project_tasks : [])
    }).catch(() => {
      // Quiet on transient poll errors; keep last known list.
    })
    return () => { cancelled = true }
  }, [userId, refresh])

  const answerSoloNeed = useCallback(async (needId: string, button: string, _helper?: string, comment?: string): Promise<TeamNeedAnswer> => {
    const payload: NeedAnswerRequest = { button, note: comment || '' }
    const { data } = await api.post<NeedAnswerResponse>(`/api/needs-you/${encodeURIComponent(needId)}/answer`, payload)
    setSoloNeeds(prev => prev.filter(item => item.id !== needId))
    window.dispatchEvent(new Event('agentworks:team-updated'))
    return data
  }, [])

  return { soloNeeds, taskGroups, answerSoloNeed }
}

/** Dedicated top-bar Needs-you tray (#5073): surfaces every item waiting on the user
 * across all projects and Teams (Blocked now + Team + collapsible Project tasks),
 * keeping the Process Monitor strictly for live running agents. */
export const NeedsYouTray: React.FC<{
  teamNeeds: TrayTeamNeedEntry[]
  open: boolean
  onToggle: () => void
  onClose: () => void
}> = ({ teamNeeds, open, onToggle, onClose }) => {
  const [filter, setFilter] = useState<TrayFilter>('all')
  const [busyId, setBusyId] = useState<string | null>(null)
  const [promptErrors, setPromptErrors] = useState<Record<string, string>>({})
  const [closedPromptIds, setClosedPromptIds] = useState<Set<string>>(() => new Set())
  const [taskGroupOpenById, setTaskGroupOpenById] = useState<Record<string, boolean>>({})
  const btnRef = useRef<HTMLButtonElement>(null)
  const panelRef = useRef<HTMLDivElement>(null)
  const [position, setPosition] = useState({ left: 0, top: 0 })

  const activeSessionsCache = useChatStore(state => state.activeSessionsCache) as ActiveSessionInfo[]
  const chatTabs = useChatTabsWithoutDrafts()
  const tabEvents = useChatStore(state => state.tabEvents) as Record<string, PollingEvent[]>
  const { soloNeeds, taskGroups, answerSoloNeed } = useNeedsYouFeed()
  const [soundPrefs, updateSoundPrefs] = useNotificationSoundPrefs()
  const soundMuted = !soundPrefs.enabled || soundPrefs.style === 'off'
  const seenTeamNeedIdsRef = useRef<Set<string> | null>(null)

  useEffect(() => {
    const ids = teamNeeds.map(entry => entry.need.id)
    if (seenTeamNeedIdsRef.current === null) {
      seenTeamNeedIdsRef.current = new Set(ids)
      return
    }
    const prev = seenTeamNeedIdsRef.current
    const newest = ids.find(id => !prev.has(id))
    seenTeamNeedIdsRef.current = new Set(ids)
    if (newest && !isAgentWorksForeground()) {
      playAlertSound('needs_you', { dedupeKey: `team-need:${newest}` })
    }
  }, [teamNeeds])

  const localPrompts = useMemo(
    () => collectLocalPromptNeeds(chatTabs, tabEvents, activeSessionsCache, closedPromptIds),
    [chatTabs, tabEvents, activeSessionsCache, closedPromptIds],
  )

  const blockedNowCount = localPrompts.length + soloNeeds.length
  const teamCount = teamNeeds.length
  const urgentCount = blockedNowCount + teamCount
  const taskCount = useMemo(
    () => taskGroups.reduce((sum, g) => sum + (g.needs_count || g.tasks.length), 0),
    [taskGroups],
  )
  const totalCount = urgentCount + taskCount

  useEffect(() => {
    if (totalCount === 0 && open) onClose()
  }, [totalCount, open, onClose])

  useEffect(() => {
    if (!open) return
    const outside = (event: PointerEvent) => {
      const target = event.target as Node
      if (!btnRef.current?.contains(target) && !panelRef.current?.contains(target)) onClose()
    }
    const escape = (event: KeyboardEvent) => {
      if (event.key === 'Escape') onClose()
    }
    document.addEventListener('pointerdown', outside)
    document.addEventListener('keydown', escape)
    return () => {
      document.removeEventListener('pointerdown', outside)
      document.removeEventListener('keydown', escape)
    }
  }, [open, onClose])

  useLayoutEffect(() => {
    if (!open) return
    const place = () => {
      const trigger = btnRef.current?.getBoundingClientRect()
      const panel = panelRef.current?.getBoundingClientRect()
      if (trigger && panel) {
        setPosition({
          left: Math.max(12, Math.min(trigger.right - panel.width, window.innerWidth - panel.width - 12)),
          top: trigger.bottom + 8,
        })
      }
    }
    place()
    window.addEventListener('resize', place)
    return () => window.removeEventListener('resize', place)
  }, [open, filter, urgentCount, taskCount])

  const answerPrompt = async (item: LocalPromptNeed, rawLabel: string) => {
    const question = item.prompt.questions[0]
    if (!question) return
    setBusyId(item.id)
    setPromptErrors(prev => ({ ...prev, [item.id]: '' }))
    try {
      await agentApi.submitCodingAgentQuestion(item.sessionId, item.prompt.provider, item.prompt.promptId, [
        { id: question.id, selectedLabels: [rawLabel] },
      ])
      setClosedPromptIds(prev => new Set(prev).add(item.prompt.promptId))
      const shown = item.kind === 'approval' ? (APPROVAL_LABELS[rawLabel] || rawLabel) : rawLabel
      useChatStore.getState().addToast(`${item.agentName}: sent "${shown}".`, 'info')
    } catch (err) {
      const msg = err instanceof Error ? err.message : 'Could not send answer.'
      if (/no longer pending|unavailable/i.test(msg)) {
        setClosedPromptIds(prev => new Set(prev).add(item.prompt.promptId))
      } else {
        setPromptErrors(prev => ({ ...prev, [item.id]: msg }))
      }
    } finally {
      setBusyId(null)
    }
  }

  const draftProjectTaskAnswer = (projectId: string, prompt: string) => {
    onClose()
    if (!fillLastAgentDraft(projectId, prompt)) {
      openSidebarProject('crew', projectId)
      window.setTimeout(() => {
        if (!fillLastAgentDraft(projectId, prompt)) {
          useChatStore.getState().addToast('Opened project — paste or send your answer in its chat.', 'info')
        }
      }, 450)
    }
  }

  if (totalCount === 0) return null

  const showNow = filter === 'all' || filter === 'now'
  const showTeam = filter === 'all' || filter === 'team'
  const showTasks = filter === 'all' || filter === 'tasks'

  const trayTitle = [
    urgentCount > 0 ? `${urgentCount} ${urgentCount === 1 ? 'needs' : 'need'} you` : '',
    taskCount > 0 ? `${taskCount} ${taskCount === 1 ? 'task needs' : 'tasks need'} you` : '',
  ].filter(Boolean).join(' · ')

  return (
    <>
      <button
        ref={btnRef}
        type="button"
        onClick={onToggle}
        aria-expanded={open}
        aria-label="Open Needs you tray"
        title={trayTitle}
        className={`flex h-7 items-center gap-1 rounded-full border px-2 text-[11px] font-medium tabular-nums transition-colors ${
          urgentCount > 0
            ? 'border-[hsl(var(--warning)/0.45)] bg-[hsl(var(--warning)/0.12)] text-foreground hover:bg-[hsl(var(--warning)/0.18)]'
            : 'border-border text-muted-foreground hover:bg-muted hover:text-foreground'
        }`}
      >
        <span aria-hidden="true" className="h-1.5 w-1.5 shrink-0 rounded-full bg-[hsl(var(--warning))]" />
        {urgentCount > 0 ? (
          <>
            <span className="text-[hsl(var(--warning))]">{urgentCount}</span>
            {taskCount > 0 && (
              <span className="text-[10.5px] text-muted-foreground">+{taskCount}</span>
            )}
          </>
        ) : (
          <span>{taskCount}</span>
        )}
      </button>

      {open && createPortal(
        <div
          ref={panelRef}
          role="dialog"
          data-workspace-collapse-ignore="true"
          aria-label="Needs you"
          data-testid={TID.NEEDS_YOU_TRAY}
          data-state="open"
          style={position}
          className="fixed z-50 flex max-h-[75vh] w-[34rem] max-w-[calc(100vw-1.5rem)] flex-col overflow-hidden rounded-xl border border-border bg-popover shadow-xl"
        >
          <div className="flex items-center justify-between gap-2 border-b border-border px-3 py-2.5">
            <span className="text-[11px] font-bold uppercase tracking-wide text-[hsl(var(--warning))]">
              Needs you
            </span>
            <div className="flex items-center gap-2">
              <span className="text-[11px] text-muted-foreground">
                {[
                  urgentCount > 0 ? `${urgentCount} urgent` : '',
                  taskCount > 0 ? `${taskCount} project ${taskCount === 1 ? 'task' : 'tasks'}` : '',
                ].filter(Boolean).join(' · ')}
              </span>
              <button
                type="button"
                onClick={() => updateSoundPrefs(cur => {
                  const nextEnabled = !cur.enabled || cur.style === 'off'
                  return { ...cur, enabled: nextEnabled, style: nextEnabled && cur.style === 'off' ? 'subtle' : cur.style }
                })}
                aria-label={soundMuted ? 'Unmute alert sounds' : 'Mute alert sounds'}
                title={soundMuted ? 'Alert sounds muted — click to unmute' : 'Mute alert sounds'}
                className="inline-flex h-6 w-6 items-center justify-center rounded-md text-muted-foreground hover:bg-muted hover:text-foreground"
              >
                {soundMuted
                  ? <VolumeX className="h-3.5 w-3.5" aria-hidden="true" />
                  : <Volume2 className="h-3.5 w-3.5" aria-hidden="true" />}
              </button>
              <button
                type="button"
                onClick={() => { onClose(); openWorkspaceSettings('connections', 'notifications') }}
                aria-label="Notification settings"
                title="Notification & sound settings"
                className="inline-flex h-6 w-6 items-center justify-center rounded-md text-muted-foreground hover:bg-muted hover:text-foreground"
              >
                <Settings className="h-3.5 w-3.5" aria-hidden="true" />
              </button>
            </div>
          </div>

          <div className="flex flex-wrap items-center gap-1.5 border-b border-border bg-muted/20 px-3 py-2">
            {([
              ['all', `All (${totalCount})`],
              ...(blockedNowCount > 0 ? [['now', `Blocked now (${blockedNowCount})`] as const] : []),
              ...(teamCount > 0 ? [['team', `Team (${teamCount})`] as const] : []),
              ...(taskCount > 0 ? [['tasks', `Project tasks (${taskCount})`] as const] : []),
            ] as readonly (readonly [TrayFilter, string])[]).map(([key, label]) => (
              <button
                key={key}
                type="button"
                onClick={() => setFilter(key)}
                className={`rounded-full px-2.5 py-0.5 text-[11px] transition-colors ${
                  filter === key
                    ? 'border border-foreground/20 bg-muted font-semibold text-foreground'
                    : 'border border-border text-muted-foreground hover:text-foreground'
                }`}
              >
                {label}
              </button>
            ))}
          </div>

          <div className="flex min-h-0 flex-1 flex-col gap-3 overflow-y-auto p-3">
            {showNow && blockedNowCount > 0 && (
              <section aria-label="Blocked right now" className="flex flex-col gap-1.5">
                <div className="flex items-center justify-between px-1 text-[10px] font-semibold uppercase tracking-wide text-[hsl(var(--warning))]">
                  <span>Blocked right now · {blockedNowCount}</span>
                  <span className="font-normal normal-case tracking-normal text-muted-foreground">Answer here or open chat</span>
                </div>
                <ol className="divide-y divide-amber-500/20 rounded-lg border border-amber-500/40 bg-amber-50/60 dark:bg-amber-500/5">
                  {localPrompts.map(item => {
                    const q = item.prompt.questions[0]
                    const isBusy = busyId === item.id
                    const badge = item.kind === 'approval' ? 'Approval' : item.kind === 'plan' ? 'Plan' : 'Question'
                    const options = q?.options.slice(0, 3) || []
                    return (
                      <li key={item.id} data-testid={TID.NEEDS_YOU_CARD} data-id={item.id} className="px-2.5 py-2 text-xs">
                        <div className="flex min-w-0 items-center gap-1.5 text-[11px] text-muted-foreground">
                          <span className="min-w-0 flex-1 truncate">
                            <span className="font-medium text-foreground/85">{item.agentName}</span>
                            {item.projectName && item.projectName !== item.agentName && ` · ${item.projectName}`}
                          </span>
                          <span className="shrink-0 rounded-full bg-[hsl(var(--warning)/0.16)] px-1.5 py-px text-[10px] font-semibold text-[hsl(var(--warning))]">
                            {badge}
                          </span>
                        </div>
                        {q && <p className="mt-1 break-words text-[13px] font-semibold leading-snug text-foreground">{q.header || q.question}</p>}
                        {q?.header && q.question && q.question !== q.header && (
                          <p className="mt-0.5 line-clamp-3 whitespace-pre-line break-words text-[11.5px] text-foreground/80">{q.question}</p>
                        )}
                        <div className="mt-2 flex flex-wrap items-center gap-1.5">
                          {options.map((opt, idx) => {
                            const display = item.kind === 'approval' ? (APPROVAL_LABELS[opt.label] || opt.label) : opt.label
                            return (
                              <button
                                key={opt.label}
                                type="button"
                                data-testid={/^approve\b/i.test(display) ? TID.NEEDS_YOU_APPROVE : undefined}
                                disabled={isBusy}
                                onClick={() => void answerPrompt(item, opt.label)}
                                className={`rounded-md px-2.5 py-1 text-xs font-medium disabled:opacity-50 ${idx === 0 ? 'bg-primary text-primary-foreground hover:bg-primary/90' : 'border border-border bg-background hover:bg-muted'}`}
                              >
                                {isBusy ? 'Sending…' : display}
                              </button>
                            )
                          })}
                          <button
                            type="button"
                            onClick={() => { onClose(); openGlobalTab(item.tabId) }}
                            className="ml-auto text-[11px] text-muted-foreground hover:text-foreground"
                          >
                            Open chat →
                          </button>
                        </div>
                        {promptErrors[item.id] && <p className="mt-1 text-[11px] text-destructive">{promptErrors[item.id]}</p>}
                      </li>
                    )
                  })}
                  {soloNeeds.map(need => (
                    <NeedCard key={`solo:${need.id}`} need={need} onAnswer={answerSoloNeed} />
                  ))}
                </ol>
              </section>
            )}

            {showTeam && teamCount > 0 && (
              <section aria-label="Team asks" className="flex flex-col gap-1.5">
                <div className="flex items-center justify-between px-1 text-[10px] font-semibold uppercase tracking-wide text-muted-foreground">
                  <span>Team asks · {teamCount}</span>
                  <span className="font-normal normal-case tracking-normal">Direct decision</span>
                </div>
                <ol className="divide-y divide-border rounded-lg border border-border bg-muted/25">
                  {teamNeeds.map(entry => (
                    <NeedCard
                      key={`team:${entry.key}`}
                      need={entry.need}
                      onAnswer={entry.onAnswer}
                      openFile={entry.openFile}
                    />
                  ))}
                </ol>
              </section>
            )}

            {showTasks && taskCount > 0 && (
              <section aria-label="Project tasks needing you" className="flex flex-col gap-2">
                <div className="flex items-center justify-between px-1 text-[10px] font-semibold uppercase tracking-wide text-muted-foreground">
                  <span>Project tasks · {taskCount} across {taskGroups.length} {taskGroups.length === 1 ? 'project' : 'projects'}</span>
                  <span className="font-normal normal-case tracking-normal">Click to expand</span>
                </div>
                {taskGroups.map((group, idx) => {
                  const defaultOpen = filter === 'tasks' ? idx === 0 : urgentCount === 0 && idx === 0
                  const isOpen = taskGroupOpenById[group.project_id] ?? defaultOpen
                  return (
                  <details
                    key={group.project_id}
                    open={isOpen}
                    onToggle={event => {
                      const nextOpen = (event.currentTarget as HTMLDetailsElement).open
                      setTaskGroupOpenById(prev => (prev[group.project_id] === nextOpen ? prev : { ...prev, [group.project_id]: nextOpen }))
                    }}
                    className="group overflow-hidden rounded-lg border border-border bg-muted/20"
                  >
                    <summary className="flex cursor-pointer list-none items-center justify-between gap-2 px-3 py-2 text-xs font-semibold text-foreground hover:bg-muted/40">
                      <span className="min-w-0 truncate">{group.project_name}</span>
                      <span className="shrink-0 text-[11px] font-semibold text-[hsl(var(--warning))]">
                        {group.needs_count} {group.needs_count === 1 ? 'needs' : 'need'} you <span className="inline-block transition-transform group-open:rotate-90">▸</span>
                      </span>
                    </summary>
                    <div className="divide-y divide-border border-t border-border bg-background/60">
                      {group.tasks.map(task => (
                        <div key={task.id} className="px-3 py-2 text-xs">
                          <div className="flex items-center justify-between gap-2 text-[10.5px] text-muted-foreground">
                            <span>{task.due ? `Due ${task.due}` : (group.lead || 'Project task')}{task.at ? ` · ${formatRelativeSeconds(task.at)}` : ''}</span>
                            <button
                              type="button"
                              onClick={() => { onClose(); openSidebarProject('crew', group.project_id) }}
                              className="text-[10.5px] text-muted-foreground hover:text-foreground"
                            >
                              Open project →
                            </button>
                          </div>
                          <p className="mt-0.5 break-words text-[12.5px] font-semibold leading-snug text-foreground">{task.title}</p>
                          {task.needs_you && (
                            <p className="mt-0.5 line-clamp-3 whitespace-pre-line break-words text-[11.5px] text-[hsl(var(--warning))]">{task.needs_you}</p>
                          )}
                          <div className="mt-2 flex flex-wrap items-center gap-1.5">
                            {task.yours && (
                              <button
                                type="button"
                                onClick={() => draftProjectTaskAnswer(group.project_id, projectTaskMessage('done', task))}
                                className="rounded-md bg-primary px-2.5 py-1 text-[11px] font-medium text-primary-foreground hover:bg-primary/90"
                              >
                                Done
                              </button>
                            )}
                            {task.proposed && !task.held && (
                              <button
                                type="button"
                                onClick={() => draftProjectTaskAnswer(group.project_id, projectTaskMessage('approve', task))}
                                className="rounded-md bg-primary px-2.5 py-1 text-[11px] font-medium text-primary-foreground hover:bg-primary/90"
                              >
                                Approve
                              </button>
                            )}
                            {task.choices?.slice(0, 3).map((choice, cIdx) => (
                              <button
                                key={choice}
                                type="button"
                                onClick={() => draftProjectTaskAnswer(group.project_id, projectTaskAnswer(task, choice))}
                                className={`rounded-md px-2.5 py-1 text-[11px] font-medium ${
                                  cIdx === 0 && !task.proposed && !task.yours
                                    ? 'bg-primary text-primary-foreground hover:bg-primary/90'
                                    : 'border border-border bg-background hover:bg-muted'
                                }`}
                              >
                                {choice}
                              </button>
                            ))}
                            <button
                              type="button"
                              onClick={() => draftProjectTaskAnswer(group.project_id, projectTaskMessage('dismiss', task))}
                              className="rounded-md border border-border bg-background px-2.5 py-1 text-[11px] hover:bg-muted"
                            >
                              Dismiss
                            </button>
                            <button
                              type="button"
                              onClick={() => draftProjectTaskAnswer(group.project_id, projectTaskMessage('reply', task))}
                              className="rounded-md border border-border bg-background px-2.5 py-1 text-[11px] hover:bg-muted"
                            >
                              Reply…
                            </button>
                          </div>
                        </div>
                      ))}
                    </div>
                  </details>
                  )
                })}
              </section>
            )}
          </div>
        </div>,
        document.body,
      )}
    </>
  )
}

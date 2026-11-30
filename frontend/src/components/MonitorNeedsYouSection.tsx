import React, { useCallback, useEffect, useState } from 'react'
import api, { agentApi } from '../services/api'
import type { ActiveSessionInfo, PollingEvent } from '../services/api-types'
import { useAuthStore } from '../stores/useAuthStore'
import { useChatStore, type ChatTab } from '../stores/useChatStore'
import { useLiveRefetch } from '../hooks/useLiveRefetch'
import { NeedCard } from '../products/work/ActivitySection'
import type { TeamNeed, TeamNeedAnswer } from '../products/work/TeamActivity'
import type { TaskFileContent } from '../products/work/TaskAttachments'
import { codingAgentQuestionCards, questionsOfThisTurn, withClosedQuestions, type CodingAgentQuestionPrompt } from '../utils/codingAgentQuestions'
import { runtimeNeedsUserInput, sessionRuntimeStatus } from '../utils/runtimeActivity'
import { crewProjectLabel } from '../utils/globalActivityPresentation'

export type SoloNeedItem = TeamNeed & {
  inbox_id?: string
  solo?: boolean
  project_id?: string
  session_id?: string
  chat_key?: string
}

export type LocalPromptNeed = {
  id: string
  kind: 'approval' | 'plan' | 'question'
  tabId: string
  sessionId: string
  agentName: string
  projectName: string
  prompt: CodingAgentQuestionPrompt
}

export type MonitorTeamNeedEntry = {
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

export function collectLocalPromptNeeds(
  chatTabs: Record<string, ChatTab>,
  tabEvents: Record<string, PollingEvent[]>,
  activeSessions: ActiveSessionInfo[],
  closedQuestionIds: Set<string>,
): LocalPromptNeed[] {
  const sessionById = new Map<string, ActiveSessionInfo>()
  for (const s of activeSessions) {
    if (s.session_id) sessionById.set(s.session_id, s)
  }
  const out: LocalPromptNeed[] = []
  for (const tab of Object.values(chatTabs)) {
    if (!tab.sessionId) continue
    if (tab.metadata?.isViewOnly || tab.metadata?.agentProfileTabCanWrite === false || tab.metadata?.agentProfileTabPinned === false) continue
    const events = tabEvents[tab.sessionId] || []
    if (!events.length) continue
    const session = sessionById.get(tab.sessionId)
    const isLive = Boolean(tab.isStreaming) || runtimeNeedsUserInput(session) || sessionRuntimeStatus(session) === 'busy'
    if (!isLive) continue
    const turnKeys = questionsOfThisTurn(events, undefined)
    const prompts = [...codingAgentQuestionCards(events).cards.values()].map(p => withClosedQuestions(p, closedQuestionIds))
    const pending = prompts.reverse().find(p => p.state === 'pending' && turnKeys.has(`${p.provider}:${p.promptId}`))
    if (!pending) continue
    const kind: LocalPromptNeed['kind'] =
      pending.requestKind === 'command_approval' ? 'approval'
        : pending.requestKind === 'plan_approval' ? 'plan'
          : 'question'
    out.push({
      id: `prompt:${tab.sessionId}:${pending.provider}:${pending.promptId}`,
      kind,
      tabId: tab.tabId,
      sessionId: tab.sessionId,
      agentName: tab.name?.trim() || session?.title?.trim() || 'Agent',
      projectName: crewProjectLabel(tab),
      prompt: pending,
    })
  }
  return out
}

export function useSoloNeedsYou() {
  const userId = useAuthStore(state => state.user?.id || '')
  const [needs, setNeeds] = useState<SoloNeedItem[]>([])
  const [refresh, setRefresh] = useState(0)

  const reload = useCallback(() => {
    setRefresh(v => v + 1)
  }, [])

  useLiveRefetch(reload, {
    kinds: ['sessions', 'crew_panel'],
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
      setNeeds([])
      return
    }
    let cancelled = false
    void api.get<{ needs?: SoloNeedItem[] }>('/api/needs-you').then(({ data }) => {
      if (!cancelled) setNeeds(Array.isArray(data?.needs) ? data.needs : [])
    }).catch(() => {
      // Quiet on transient poll errors; keep last known list.
    })
    return () => { cancelled = true }
  }, [userId, refresh])

  const answerSoloNeed = useCallback(async (needId: string, button: string, _helper?: string, comment?: string): Promise<TeamNeedAnswer> => {
    const { data } = await api.post<TeamNeedAnswer>(`/api/needs-you/${encodeURIComponent(needId)}/answer`, {
      button,
      note: comment || '',
    })
    setNeeds(prev => prev.filter(item => item.id !== needId))
    window.dispatchEvent(new Event('agentworks:team-updated'))
    return data
  }, [])

  return { soloNeeds: needs, answerSoloNeed }
}

export const MonitorNeedsYouSection: React.FC<{
  localPrompts: LocalPromptNeed[]
  soloNeeds: SoloNeedItem[]
  teamNeeds: MonitorTeamNeedEntry[]
  onAnswerSoloNeed: (need: string, button: string, helper?: string, comment?: string) => Promise<TeamNeedAnswer>
  onOpenTab: (tabId: string) => void
  onPromptClosed: (promptId: string) => void
}> = ({ localPrompts, soloNeeds, teamNeeds, onAnswerSoloNeed, onOpenTab, onPromptClosed }) => {
  const [busyId, setBusyId] = useState<string | null>(null)
  const [promptErrors, setPromptErrors] = useState<Record<string, string>>({})
  const totalCount = localPrompts.length + soloNeeds.length + teamNeeds.length
  if (totalCount === 0) return null

  const answerPrompt = async (item: LocalPromptNeed, rawLabel: string) => {
    const question = item.prompt.questions[0]
    if (!question) return
    setBusyId(item.id)
    setPromptErrors(prev => ({ ...prev, [item.id]: '' }))
    try {
      await agentApi.submitCodingAgentQuestion(item.sessionId, item.prompt.provider, item.prompt.promptId, [
        { id: question.id, selectedLabels: [rawLabel] },
      ])
      onPromptClosed(item.prompt.promptId)
      const shown = item.kind === 'approval' ? (APPROVAL_LABELS[rawLabel] || rawLabel) : rawLabel
      useChatStore.getState().addToast(`${item.agentName}: sent "${shown}".`, 'info')
    } catch (err) {
      const msg = err instanceof Error ? err.message : 'Could not send answer.'
      if (/no longer pending|unavailable/i.test(msg)) {
        onPromptClosed(item.prompt.promptId)
      } else {
        setPromptErrors(prev => ({ ...prev, [item.id]: msg }))
      }
    } finally {
      setBusyId(null)
    }
  }

  return (
    <section aria-label="Needs you" data-testid="monitor-needs-you" className="mb-1 flex flex-col gap-1">
      <div className="flex items-center justify-between gap-2 px-2 pt-1">
        <span className="text-[10px] font-semibold uppercase tracking-wide text-[hsl(var(--warning))]">
          Needs you · {totalCount}
        </span>
        <span className="text-[10.5px] text-muted-foreground">Answer here or open chat</span>
      </div>
      <ol className="divide-y divide-amber-500/20 rounded-lg border border-amber-500/40 bg-amber-50/60 dark:bg-amber-500/5">
        {localPrompts.map(item => {
          const q = item.prompt.questions[0]
          const isBusy = busyId === item.id
          const badge = item.kind === 'approval' ? 'Approval' : item.kind === 'plan' ? 'Plan' : 'Question'
          const options = q?.options.slice(0, 3) || []
          return (
            <li key={item.id} className="px-2.5 py-2 text-xs">
              <div className="flex min-w-0 items-center gap-1.5 text-[11px] text-muted-foreground">
                <span className="min-w-0 flex-1 truncate">
                  Your <span className="font-medium text-foreground/85">{item.agentName}</span>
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
                  onClick={() => onOpenTab(item.tabId)}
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
          <NeedCard
            key={`solo:${need.id}`}
            need={need}
            onAnswer={onAnswerSoloNeed}
          />
        ))}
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
  )
}

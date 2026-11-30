import { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import { Copy, Loader2, RefreshCw, Sparkles, Square, X } from 'lucide-react'
import { MarkdownRenderer } from '../../components/ui/MarkdownRenderer'
import { copyToClipboard } from '../../utils/textUtils'
import { randomUUID } from '../../utils/randomUUID'
import { useChatStore } from '../../stores/useChatStore'
import { teamAgentMail } from './TeamAgentAsk'
import { teamCatchUp, teamFailure, type TeamCatchUpBrief, type TeamTarget } from './teamApi'

export type CatchUpMemberOption = {
  user_id: string
  name: string
  you?: boolean
}

/**
 * Unified Person, Multi-person, and Entire-team Catch me up modal (#5110).
 * - Fetches the server-admitted brief (work_context, overlaps, chats, decisions;
 *   Only-me excluded, Agent-only metadata-only).
 * - Synthesizes on demand via the viewer's own Team agent without interrupting
 *   teammates (works even when teammates' Macs are offline).
 */
export function TeamCatchUpModal({
  target,
  teamName,
  members,
  initialUsers,
  initialPeriod = 'day',
  autoRun = true,
  onClose,
  onOpenAgents,
}: {
  target: TeamTarget
  teamName?: string
  members?: CatchUpMemberOption[]
  initialUsers?: string[]
  initialPeriod?: 'day' | 'week'
  autoRun?: boolean
  onClose: () => void
  onOpenAgents?: () => void
}) {
  const [period, setPeriod] = useState<'day' | 'week'>(initialPeriod)
  const [roster, setRoster] = useState<CatchUpMemberOption[]>(members || [])
  const [mode, setMode] = useState<'all' | 'custom'>(initialUsers && initialUsers.length > 0 ? 'custom' : 'all')
  const [selectedIds, setSelectedIds] = useState<string[]>(initialUsers || [])

  const [loadingBrief, setLoadingBrief] = useState(false)
  const [brief, setBrief] = useState<TeamCatchUpBrief | null>(null)
  const [briefError, setBriefError] = useState('')

  const [summarizing, setSummarizing] = useState(false)
  const [summaryText, setSummaryText] = useState('')
  const [summaryAgent, setSummaryAgent] = useState('')
  const [summaryError, setSummaryError] = useState('')
  const [refusedNoOwn, setRefusedNoOwn] = useState(false)

  const runSeqRef = useRef(0)
  const pollTimerRef = useRef<number | null>(null)
  const activeRunRef = useRef<{ inbox: string; message?: string } | null>(null)

  const clearPoll = useCallback(() => {
    if (pollTimerRef.current !== null) {
      window.clearInterval(pollTimerRef.current)
      pollTimerRef.current = null
    }
  }, [])

  useEffect(() => {
    const onKey = (e: KeyboardEvent) => { if (e.key === 'Escape') onClose() }
    window.addEventListener('keydown', onKey)
    return () => {
      window.removeEventListener('keydown', onKey)
      clearPoll()
      runSeqRef.current++
    }
  }, [clearPoll, onClose])

  const effectiveUsers = useMemo(() => {
    if (mode === 'all') return undefined
    return selectedIds.length > 0 ? selectedIds : undefined
  }, [mode, selectedIds])

  const runCatchUp = useCallback(async (nextPeriod: 'day' | 'week', nextUsers?: string[]) => {
    clearPoll()
    const seq = ++runSeqRef.current
    activeRunRef.current = null
    setLoadingBrief(true)
    setBriefError('')
    setSummarizing(false)
    setSummaryText('')
    setSummaryError('')
    setRefusedNoOwn(false)

    try {
      const data = await teamCatchUp(target, nextPeriod, nextUsers)
      if (runSeqRef.current !== seq) return
      setBrief(data)
      setLoadingBrief(false)

      // Seed full roster when opened from Teams Overview without a preloaded member list.
      if ((!nextUsers || nextUsers.length === 0) && data.people.length > 0) {
        setRoster(data.people.map(p => ({ user_id: p.user_id, name: p.name, you: p.you })))
      } else if (roster.length === 0 && data.people.length > 0) {
        setRoster(data.people.map(p => ({ user_id: p.user_id, name: p.name, you: p.you })))
      }

      // Quiet period: no LLM call needed.
      if (data.active_count === 0) return

      const sender = data.own_agents?.[0]
      if (!sender?.address) {
        setRefusedNoOwn(true)
        return
      }

      setSummaryAgent(sender.name)
      setSummarizing(true)
      const ask = await teamAgentMail(target, {
        action: 'ask',
        target: sender.address,
        message: data.prompt,
        submission_id: randomUUID(),
      })
      if (runSeqRef.current !== seq) return
      if (!ask.inbox_id) {
        setSummarizing(false)
        setSummaryError('Your agent did not return a reply thread. Try again.')
        return
      }
      const inbox = ask.inbox_id
      activeRunRef.current = { inbox, message: ask.message_id }
      let cursor = 0
      let reading = false

      const poll = async () => {
        if (reading || runSeqRef.current !== seq) return
        reading = true
        try {
          const res = await teamAgentMail(target, { action: 'read', inbox_id: inbox, after: cursor, limit: 20 })
          if (runSeqRef.current !== seq) return
          cursor = res.next_cursor || cursor
          const msgs = res.messages || []
          if (msgs.length > 0) {
            const combined = msgs.map(m => m.message).filter(Boolean).join('\n\n')
            if (combined) {
              setSummaryText(combined)
              setSummarizing(false)
              activeRunRef.current = null
              clearPoll()
            }
          }
        } catch (err) {
          if (runSeqRef.current === seq) {
            setSummaryError(err instanceof Error ? err.message : 'Could not read your agent reply.')
            setSummarizing(false)
            clearPoll()
          }
        } finally {
          reading = false
        }
      }

      void poll()
      pollTimerRef.current = window.setInterval(() => { if (!document.hidden) void poll() }, 2500)
    } catch (err) {
      if (runSeqRef.current !== seq) return
      setLoadingBrief(false)
      setSummarizing(false)
      setBriefError(teamFailure(err).message || 'Could not build the Catch me up brief.')
    }
  }, [clearPoll, roster.length, target])

  // Initial load on open.
  useEffect(() => {
    if (autoRun) {
      void runCatchUp(initialPeriod, initialUsers && initialUsers.length > 0 ? initialUsers : undefined)
    } else {
      // Load live snapshot & full roster immediately (read-only, zero LLM) so the picker is populated right away.
      setLoadingBrief(true)
      void teamCatchUp(target, initialPeriod).then(full => {
        setBrief(full)
        setLoadingBrief(false)
        if (full.people.length > 0) {
          setRoster(full.people.map(p => ({ user_id: p.user_id, name: p.name, you: p.you })))
        }
      }).catch(err => {
        setLoadingBrief(false)
        setBriefError(teamFailure(err).message || 'Could not load Team members.')
      })
    }
    // Load full roster in background if opened preselected to 1 person without a roster.
    if ((!members || members.length === 0) && initialUsers && initialUsers.length > 0) {
      void teamCatchUp(target, initialPeriod).then(full => {
        if (full.people.length > 0) {
          setRoster(full.people.map(p => ({ user_id: p.user_id, name: p.name, you: p.you })))
        }
      }).catch(() => {})
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [])

  const stopSummarizing = async () => {
    const run = activeRunRef.current
    clearPoll()
    runSeqRef.current++
    activeRunRef.current = null
    setSummarizing(false)
    if (run?.inbox) {
      try {
        await teamAgentMail(target, { action: 'stop', inbox_id: run.inbox, ...(run.message ? { message_id: run.message } : {}) })
      } catch { /* best effort */ }
    }
  }

  const togglePerson = (uid: string) => {
    const allIds = roster.map(r => r.user_id)
    let next = mode === 'all' ? [...allIds] : [...selectedIds]
    if (next.includes(uid)) {
      next = next.filter(id => id !== uid)
    } else {
      next.push(uid)
    }
    if (next.length === 0) {
      useChatStore.getState().addToast('Select at least one person.', 'info')
      return
    }
    if (next.length === allIds.length) {
      setMode('all')
      setSelectedIds(allIds)
    } else {
      setMode('custom')
      setSelectedIds(next)
    }
  }

  const selectAll = () => {
    setMode('all')
    setSelectedIds(roster.map(r => r.user_id))
    void runCatchUp(period, undefined)
  }

  const selectThree = () => {
    const nonSelf = roster.filter(r => !r.you)
    const pool = nonSelf.length >= 3 ? nonSelf : roster
    const three = pool.slice(0, 3).map(r => r.user_id)
    setMode('custom')
    setSelectedIds(three)
    void runCatchUp(period, three)
  }

  const changePeriod = (next: 'day' | 'week') => {
    setPeriod(next)
    void runCatchUp(next, effectiveUsers)
  }

  const copyOut = async (text: string, label: string) => {
    const ok = await copyToClipboard(text)
    useChatStore.getState().addToast(ok ? `Copied ${label}.` : `Could not copy ${label}.`, ok ? 'success' : 'error')
  }

  const quietPeople = (brief?.people || []).filter(p => p.quiet)
  const activePeople = (brief?.people || []).filter(p => !p.quiet)

  return (
    <div
      role="dialog"
      aria-modal="true"
      aria-label="Catch me up"
      onClick={e => { if (e.target === e.currentTarget) onClose() }}
      className="fixed inset-0 z-50 flex items-center justify-center bg-background/70 p-3 backdrop-blur-[1px]"
    >
      <div className="flex max-h-[86vh] w-full max-w-2xl flex-col overflow-hidden rounded-xl border border-border bg-card text-foreground shadow-xl">
        {/* Header + picker */}
        <div className="border-b border-border bg-muted/40 px-4 py-3">
          <div className="flex flex-wrap items-center justify-between gap-2">
            <div className="flex min-w-0 items-center gap-2">
              <Sparkles aria-hidden="true" className="h-4 w-4 shrink-0 text-primary" />
              <h2 className="truncate text-sm font-semibold">Catch me up{teamName ? ` · ${teamName}` : brief?.team_name ? ` · ${brief.team_name}` : ''}</h2>
            </div>
            <div className="flex items-center gap-2">
              <span role="radiogroup" aria-label="Timeframe" className="inline-flex rounded-md border border-border bg-background p-0.5 text-xs">
                <button type="button" role="radio" aria-checked={period === 'day'} onClick={() => changePeriod('day')} className={`rounded px-2 py-0.5 ${period === 'day' ? 'bg-primary text-primary-foreground font-medium' : 'text-muted-foreground hover:text-foreground'}`}>Today</button>
                <button type="button" role="radio" aria-checked={period === 'week'} onClick={() => changePeriod('week')} className={`rounded px-2 py-0.5 ${period === 'week' ? 'bg-primary text-primary-foreground font-medium' : 'text-muted-foreground hover:text-foreground'}`}>This week</button>
              </span>
              <button type="button" aria-label="Close Catch me up" onClick={onClose} className="rounded p-1 text-muted-foreground hover:bg-muted hover:text-foreground">
                <X className="h-4 w-4" />
              </button>
            </div>
          </div>

          {roster.length > 0 && (
            <div className="mt-2.5 space-y-2">
              <div className="flex flex-wrap items-center gap-1.5">
                <button
                  type="button"
                  onClick={selectAll}
                  className={`rounded-full border px-2.5 py-0.5 text-[11px] font-medium ${mode === 'all' ? 'border-primary bg-primary/10 text-primary' : 'border-border bg-background text-muted-foreground hover:text-foreground'}`}
                >
                  Entire team ({roster.length})
                </button>
                {roster.length >= 3 && (
                  <button
                    type="button"
                    onClick={selectThree}
                    className={`rounded-full border px-2.5 py-0.5 text-[11px] font-medium ${mode === 'custom' && selectedIds.length === 3 ? 'border-primary bg-primary/10 text-primary' : 'border-border bg-background text-muted-foreground hover:text-foreground'}`}
                  >
                    Pick 3 people
                  </button>
                )}
                <button
                  type="button"
                  disabled={loadingBrief || summarizing}
                  onClick={() => void runCatchUp(period, effectiveUsers)}
                  className="ml-auto inline-flex items-center gap-1 rounded-md bg-primary px-2.5 py-1 text-xs font-medium text-primary-foreground hover:opacity-90 disabled:opacity-50"
                >
                  {(loadingBrief || summarizing) ? <Loader2 className="h-3 w-3 animate-spin" /> : <Sparkles className="h-3 w-3" />}
                  Catch me up
                </button>
              </div>
              <div className="flex max-h-24 flex-wrap gap-1.5 overflow-y-auto" aria-label="Choose people">
                {roster.map(person => {
                  const checked = mode === 'all' || selectedIds.includes(person.user_id)
                  return (
                    <label
                      key={person.user_id}
                      className={`inline-flex cursor-pointer select-none items-center gap-1.5 rounded-full border px-2.5 py-0.5 text-[11.5px] ${
                        checked ? 'border-primary/40 bg-primary/10 text-foreground font-medium' : 'border-border bg-background text-muted-foreground'
                      }`}
                    >
                      <input
                        type="checkbox"
                        checked={checked}
                        onChange={() => togglePerson(person.user_id)}
                        className="h-3 w-3 accent-primary"
                      />
                      <span className="max-w-[140px] truncate">{person.name}{person.you ? ' (you)' : ''}</span>
                    </label>
                  )
                })}
              </div>
            </div>
          )}
        </div>

        {/* Body */}
        <div className="min-h-0 flex-1 space-y-3 overflow-y-auto p-4 text-sm">
          {briefError && (
            <div role="alert" className="flex items-center justify-between gap-2 rounded-lg border border-destructive/35 bg-destructive/10 px-3 py-2 text-xs text-destructive">
              <span>{briefError}</span>
              <button type="button" onClick={() => void runCatchUp(period, effectiveUsers)} className="shrink-0 rounded border border-destructive/40 px-2 py-0.5 font-medium hover:bg-destructive/15">Retry</button>
            </div>
          )}

          {loadingBrief && (
            <div className="space-y-2 py-4">
              <div className="flex items-center gap-2 text-xs text-muted-foreground">
                <Loader2 className="h-3.5 w-3.5 animate-spin text-primary" />
                <span>Gathering Team activity…</span>
              </div>
              <div className="h-3 w-2/3 animate-pulse rounded bg-muted" />
              <div className="h-12 w-full animate-pulse rounded bg-muted" />
              <div className="h-12 w-full animate-pulse rounded bg-muted" />
            </div>
          )}

          {!loadingBrief && brief && brief.active_count === 0 && (
            <div className="flex flex-wrap items-center justify-between gap-2 rounded-lg border border-border bg-muted/40 px-3 py-2.5 text-xs text-muted-foreground">
              <span>No shared Team activity for <strong className="text-foreground">{brief.scope_label}</strong> in {brief.label}.</span>
              {period === 'day' && (
                <button type="button" onClick={() => changePeriod('week')} className="rounded-md border border-border bg-background px-2.5 py-1 font-medium text-foreground hover:bg-muted">
                  Switch to This week
                </button>
              )}
            </div>
          )}

          {!loadingBrief && brief && refusedNoOwn && (
            <div className="space-y-2.5 rounded-lg border border-amber-500/35 bg-amber-500/10 p-3 text-xs">
              <p className="font-medium text-amber-700 dark:text-amber-300">
                Add one of your own agents to this Team to run Catch me up automatically
              </p>
              <p className="text-muted-foreground">
                Catch me up runs through your own agent so teammates are never interrupted. Share one of your agents in <strong>Team › Agents</strong>, or copy this brief into your own chat:
              </p>
              <textarea readOnly value={brief.prompt} rows={5} className="w-full rounded-md border border-border bg-background p-2 font-mono text-[11px] text-foreground" />
              <div className="flex items-center justify-end gap-2">
                <button type="button" onClick={() => void copyOut(brief.prompt, 'prompt')} className="inline-flex items-center gap-1 rounded-md border border-border bg-background px-2.5 py-1 font-medium text-foreground hover:bg-muted">
                  <Copy className="h-3 w-3" /> Copy prompt
                </button>
                {onOpenAgents && (
                  <button type="button" onClick={() => { onClose(); onOpenAgents() }} className="rounded-md bg-primary px-2.5 py-1 font-medium text-primary-foreground hover:opacity-90">
                    Open Team › Agents
                  </button>
                )}
              </div>
            </div>
          )}

          {!loadingBrief && brief && brief.active_count > 0 && !refusedNoOwn && (
            <>
              <div className="flex flex-wrap items-center justify-between gap-2">
                <span className="text-xs text-muted-foreground">
                  <strong className="text-foreground">{brief.scope_label}</strong> · {brief.label}{summaryAgent ? ` · via ${summaryAgent}` : ''}
                </span>
                <div className="flex items-center gap-1.5">
                  {summarizing && (
                    <button type="button" onClick={() => void stopSummarizing()} className="inline-flex items-center gap-1 rounded-md border border-border bg-background px-2 py-1 text-xs text-muted-foreground hover:bg-muted hover:text-foreground">
                      <Square className="h-2.5 w-2.5 fill-current" /> Stop
                    </button>
                  )}
                  {summaryText && (
                    <button type="button" onClick={() => void copyOut(summaryText, 'brief')} className="inline-flex items-center gap-1 rounded-md border border-border bg-background px-2 py-1 text-xs hover:bg-muted">
                      <Copy className="h-3 w-3" /> Copy brief
                    </button>
                  )}
                  <button type="button" disabled={summarizing} onClick={() => void runCatchUp(period, effectiveUsers)} className="inline-flex items-center gap-1 rounded-md border border-border bg-background px-2 py-1 text-xs hover:bg-muted disabled:opacity-50">
                    <RefreshCw className="h-3 w-3" /> Refresh
                  </button>
                </div>
              </div>

              {summaryError && (
                <div role="alert" className="rounded-lg border border-destructive/35 bg-destructive/10 px-3 py-2 text-xs text-destructive">
                  {summaryError}
                </div>
              )}

              {summarizing && !summaryText && (
                <div className="space-y-2 rounded-lg border border-border bg-muted/30 p-3">
                  <div className="flex items-center gap-2 text-xs text-muted-foreground">
                    <Loader2 className="h-3.5 w-3.5 animate-spin text-primary" />
                    <span>{summaryAgent || 'Your agent'} is summarizing {brief.scope_label} without interrupting anyone…</span>
                  </div>
                  <div className="h-3 w-3/4 animate-pulse rounded bg-muted" />
                  <div className="h-10 w-full animate-pulse rounded bg-muted" />
                  <div className="h-10 w-5/6 animate-pulse rounded bg-muted" />
                </div>
              )}

              {summaryText && (
                <div className="rounded-lg border border-border bg-background p-3 text-sm">
                  <MarkdownRenderer content={summaryText} />
                </div>
              )}

              {/* Immediate structured snapshot so the viewer sees live state right away */}
              <details open={!summaryText} className="rounded-lg border border-border bg-muted/20 p-2.5 text-xs">
                <summary className="cursor-pointer font-medium text-muted-foreground hover:text-foreground">
                  Live snapshot ({activePeople.length} active{quietPeople.length > 0 ? `, ${quietPeople.length} quiet` : ''})
                </summary>
                <div className="mt-2 space-y-2">
                  {activePeople.map(p => (
                    <div key={p.user_id} className="rounded-md border border-border bg-card p-2">
                      <div className="flex flex-wrap items-center gap-1.5">
                        <span className="font-semibold text-foreground">{p.name}</span>
                        {!p.online && <span className="rounded-full bg-muted px-1.5 py-px text-[10px] text-muted-foreground">Offline</span>}
                        {p.meta_only && <span className="rounded-full bg-muted px-1.5 py-px text-[10px] text-muted-foreground" title="Chat stays private; metadata only">Metadata only</span>}
                      </div>
                      <ul className="mt-1 space-y-0.5 text-[11px] text-muted-foreground">
                        {(p.agents || []).map(a => {
                          const bits = [
                            a.activity,
                            a.work_context?.pr_number ? `PR #${a.work_context.pr_number}${a.work_context.ci_state ? ` (${a.work_context.ci_state})` : ''}` : a.work_context?.branch,
                            a.work_context?.issue_ref,
                            a.overlaps?.length ? `${a.overlaps.length} overlap${a.overlaps.length === 1 ? '' : 's'}` : undefined,
                          ].filter(Boolean)
                          return <li key={a.id} className="truncate"><strong className="text-foreground">{a.name}</strong>{bits.length ? ` · ${bits.join(' · ')}` : ''}</li>
                        })}
                        {(p.decisions || []).slice(0, 2).map((d, idx) => (
                          <li key={idx} className="truncate">Decision: {d.line}</li>
                        ))}
                      </ul>
                    </div>
                  ))}
                  {quietPeople.length > 0 && (
                    <p className="text-[11px] text-muted-foreground">
                      No shared activity ({brief.label}): {quietPeople.map(p => p.name).join(', ')}
                    </p>
                  )}
                </div>
              </details>
            </>
          )}
        </div>
      </div>
    </div>
  )
}

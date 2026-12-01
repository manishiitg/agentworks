import { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import { parseTeamCatchUpBlock, teamCatchUpMarkdown, type TeamCatchUpBrief } from '../../components/ui/TeamCatchUpBlock'
import { Check, Copy, ExternalLink, Loader2, RefreshCw, Sparkles, X } from 'lucide-react'
import { MarkdownRenderer } from '../../components/ui/MarkdownRenderer'
import { copyToClipboard } from '../../utils/textUtils'
import { useChatStore } from '../../stores/useChatStore'
import {
  teamAskTeamPost,
  teamCatchUpGet,
  teamCatchUpPost,
  teamFailure,
  type TeamAskTeamRun,
  type TeamCatchUpPeriod,
  type TeamCatchUpReadAgent,
  type TeamCatchUpRun,
  type TeamCatchUpView,
  type TeamTarget,
} from './teamApi'

export type CatchUpMemberOption = {
  user_id: string
  name: string
  you?: boolean
}

const REQUEST_TIMEOUT_MS = 15_000

type ParsedSource = { label: string; url?: string }
type ParsedRow = {
  kind?: 'done' | 'in_progress' | 'blocked' | 'decided'
  text: string
  source?: ParsedSource
}
type ParsedSection = {
  heading: string
  needsYou?: boolean
  rows: ParsedRow[]
  extra: string[]
}
type ParsedSummary = {
  structured: boolean
  needsYou: ParsedRow[]
  people: ParsedSection[]
  quietLine?: string
  extra: string[]
}

const SOURCE_LINK_RE = /\s*\[([^\]]+)\]\((https?:\/\/[^\s)]+)\)\s*$/
const SOURCE_CODE_RE = /\s*`([^`]{2,48})`\s*$/
const KIND_PREFIX_RE = /^\*\*(Done|In progress|Blocked|Decided):?\*\*:?\s*(.*)$/i

function extractSource(raw: string): { text: string; source?: ParsedSource } {
  const linkMatch = raw.match(SOURCE_LINK_RE)
  if (linkMatch) {
    return {
      text: raw.slice(0, linkMatch.index).trim(),
      source: { label: linkMatch[1], url: linkMatch[2] },
    }
  }
  const codeMatch = raw.match(SOURCE_CODE_RE)
  if (codeMatch) {
    return {
      text: raw.slice(0, codeMatch.index).trim(),
      source: { label: codeMatch[1] },
    }
  }
  return { text: raw.trim() }
}

function parseCatchUpSummary(markdown: string): ParsedSummary {
  const lines = markdown.split(/\r?\n/)
  const needsYou: ParsedRow[] = []
  const people: ParsedSection[] = []
  const extra: string[] = []
  let quietLine: string | undefined
  let current: ParsedSection | null = null
  let foundSections = 0

  for (const rawLine of lines) {
    const line = rawLine.trim()
    if (!line) continue
    const headingMatch = line.match(/^#{2,3}\s+(.+)$/)
    if (headingMatch) {
      foundSections++
      const title = headingMatch[1].trim()
      if (/^needs\s+you\b/i.test(title)) {
        current = { heading: title, needsYou: true, rows: [], extra: [] }
      } else {
        current = { heading: title, rows: [], extra: [] }
        people.push(current)
      }
      continue
    }
    if (/^quiet\s*:/i.test(line)) {
      quietLine = line
      current = null
      continue
    }
    const bulletMatch = line.match(/^[-*]\s+(.+)$/)
    if (bulletMatch && current) {
      const body = bulletMatch[1].trim()
      if (current.needsYou) {
        const { text, source } = extractSource(body)
        needsYou.push({ text, source })
        continue
      }
      const kindMatch = body.match(KIND_PREFIX_RE)
      if (kindMatch) {
        const rawKind = kindMatch[1].toLowerCase()
        const kind: ParsedRow['kind'] =
          rawKind === 'done' ? 'done'
            : rawKind === 'in progress' ? 'in_progress'
              : rawKind === 'blocked' ? 'blocked'
                : 'decided'
        const { text, source } = extractSource(kindMatch[2])
        current.rows.push({ kind, text, source })
      } else {
        const { text, source } = extractSource(body)
        current.rows.push({ text, source })
      }
      continue
    }
    if (current) {
      current.extra.push(line)
    } else {
      extra.push(line)
    }
  }

  return {
    structured: foundSections > 0 && (needsYou.length > 0 || people.some(p => p.rows.length > 0)),
    needsYou,
    people,
    quietLine,
    extra,
  }
}

/** The writer's team-catchup JSON block maps straight onto the card rows; no Markdown guessing. */
function briefToParsed(brief: TeamCatchUpBrief): ParsedSummary {
  return {
    structured: true,
    needsYou: brief.needsYou.map(i => ({ text: i.text, source: i.source })),
    people: brief.people.map(p => ({ heading: p.name, rows: p.items.map(i => ({ kind: i.kind, text: i.text, source: i.source })), extra: [] })),
    quietLine: brief.quiet.length ? `Quiet: ${brief.quiet.join(', ')}` : undefined,
    extra: [],
  }
}

const KIND_STYLE: Record<NonNullable<ParsedRow['kind']>, { label: string; cls: string }> = {
  done: { label: 'Done', cls: 'text-emerald-600 dark:text-emerald-400' },
  in_progress: { label: 'In progress', cls: 'text-primary' },
  blocked: { label: 'Blocked', cls: 'text-destructive' },
  decided: { label: 'Decided', cls: 'text-purple-600 dark:text-purple-400' },
}

function personReadSubtitle(personHeading: string, readAgents?: TeamCatchUpReadAgent[]): string {
  if (!readAgents || readAgents.length === 0) return ''
  const lower = personHeading.toLowerCase()
  const matched = readAgents.filter(a => a.owner_name.toLowerCase() === lower || lower.startsWith(a.owner_name.toLowerCase()))
  if (matched.length === 0) return ''
  const allPrivate = matched.every(a => a.mode === 'private_status')
  if (allPrivate) {
    const names = matched.map(a => a.agent_name).join(', ')
    return `${names} · Private · status only`
  }
  const turns = matched.reduce((sum, a) => sum + (a.turns_read || 0), 0)
  const macOff = matched.every(a => !a.online)
  const bits = [`${matched.length} ${matched.length === 1 ? 'agent' : 'agents'}`]
  if (turns > 0) bits.push(`${turns} ${turns === 1 ? 'turn' : 'turns'}`)
  if (macOff) bits.push('Mac off')
  return bits.join(' · ')
}

function SourcePill({
  source,
  onClick,
}: {
  source?: ParsedSource
  onClick?: () => void
}) {
  if (!source) return null
  if (source.url) {
    return (
      <a
        href={source.url}
        target="_blank"
        rel="noopener noreferrer"
        className="ml-auto shrink-0 whitespace-nowrap rounded border border-primary/30 bg-primary/5 px-1.5 py-px text-[10.5px] font-medium text-primary hover:bg-primary/15"
      >
        {source.label}
      </a>
    )
  }
  if (onClick) {
    return (
      <button
        type="button"
        onClick={onClick}
        className="ml-auto shrink-0 whitespace-nowrap rounded border border-primary/30 bg-primary/5 px-1.5 py-px text-[10.5px] font-medium text-primary hover:bg-primary/15"
      >
        {source.label}
      </button>
    )
  }
  return (
    <span className="ml-auto shrink-0 whitespace-nowrap rounded border border-border bg-muted px-1.5 py-px text-[10.5px] text-muted-foreground">
      {source.label}
    </span>
  )
}

/**
 * Server-owned floating Catch me up card (#5143).
 * - Non-blocking bottom-right card (`aria-modal="false"`).
 * - Server keeps the per-viewer/per-Team mark, reads Whole-chat turns, picks the writer,
 *   queues non-steering work, tracks the reply, and stores the latest summary.
 * - Browser only renders server state and sends user actions (`start`, `cancel`, `set_writer`).
 */
export function TeamCatchUpModal({
  target,
  teamName,
  members,
  initialUsers,
  initialPeriod = 'since_last',
  autoRun = false,
  onClose,
  onOpenAgents,
  onOpenWriterChat,
  onOpenTeammateAgent,
  onMarkMoved,
  currentWriter,
}: {
  /** The address of the viewer's own shared agent whose chat is open: the default writer (owner, 1 Dec). */
  currentWriter?: string
  target: TeamTarget
  teamName?: string
  members?: CatchUpMemberOption[]
  initialUsers?: string[]
  initialPeriod?: TeamCatchUpPeriod
  autoRun?: boolean
  onClose: () => void
  onOpenAgents?: () => void
  onOpenWriterChat?: (writerId?: string, writerTab?: string) => void
  onOpenTeammateAgent?: (ownerId: string, agentId: string, watchKey?: string) => void
  onMarkMoved?: () => void
}) {
  const [period, setPeriod] = useState<TeamCatchUpPeriod>(initialPeriod)
  const [pickedWriter, setPickedWriter] = useState('')
  const [selectedIds, setSelectedIds] = useState<string[]>(initialUsers || [])
  const [showPicker, setShowPicker] = useState<boolean>(Boolean(initialUsers && initialUsers.length > 0))

  const [view, setView] = useState<TeamCatchUpView | null>(null)
  const [loading, setLoading] = useState(true)
  const [submitting, setSubmitting] = useState(false)
  const [error, setError] = useState('')
  const [askInput, setAskInput] = useState('')
  const [asking, setAsking] = useState(false)
  const [askError, setAskError] = useState('')

  const abortRef = useRef<AbortController | null>(null)
  const pollRef = useRef<number | null>(null)
  const markNotifiedRef = useRef<string>('')
  const initialAutoStartedRef = useRef(false)

  const clearPoll = useCallback(() => {
    if (pollRef.current !== null) {
      window.clearInterval(pollRef.current)
      pollRef.current = null
    }
  }, [])

  const abortInflight = useCallback(() => {
    abortRef.current?.abort()
    abortRef.current = null
  }, [])

  const applyView = useCallback((next: TeamCatchUpView) => {
    setView(next)
    if (next.run?.status === 'done' && next.run.mark_moved && markNotifiedRef.current !== next.run.id) {
      markNotifiedRef.current = next.run.id
      onMarkMoved?.()
    }
  }, [onMarkMoved])

  const withTimeout = useCallback(async <T,>(fn: (signal: AbortSignal) => Promise<T>): Promise<T> => {
    abortInflight()
    const controller = new AbortController()
    abortRef.current = controller
    let timedOut = false
    const timer = window.setTimeout(() => {
      timedOut = true
      controller.abort()
    }, REQUEST_TIMEOUT_MS)
    try {
      const res = await fn(controller.signal)
      window.clearTimeout(timer)
      return res
    } catch (err) {
      window.clearTimeout(timer)
      if (timedOut) {
        throw new Error('Timed out waiting for the Team server. Retry or check the server build.')
      }
      throw err
    }
  }, [abortInflight])

  const loadState = useCallback(async (ack = true) => {
    setError('')
    try {
      const data = await withTimeout(sig => teamCatchUpGet(target, ack, sig))
      applyView(data)
      setLoading(false)
      return data
    } catch (err) {
      if ((err as Error)?.name === 'AbortError') return null
      setLoading(false)
      setError(teamFailure(err).message || 'Could not load Catch me up.')
      return null
    }
  }, [applyView, target, withTimeout])

  const startRun = useCallback(async (nextPeriod: TeamCatchUpPeriod, nextUsers?: string[], writer?: string) => {
    setSubmitting(true)
    setError('')
    setShowPicker(false)
    try {
      const data = await withTimeout(sig =>
        teamCatchUpPost(target, {
          action: 'start',
          period: nextPeriod,
          users: nextUsers && nextUsers.length > 0 ? nextUsers : undefined,
          writer: writer || undefined,
        }, sig),
      )
      applyView(data)
      setLoading(false)
    } catch (err) {
      if ((err as Error)?.name !== 'AbortError') {
        setError(teamFailure(err).message || 'Could not start Catch me up.')
      }
    } finally {
      setSubmitting(false)
    }
  }, [applyView, target, withTimeout])

  const cancelRun = useCallback(async () => {
    setSubmitting(true)
    setError('')
    try {
      const data = await withTimeout(sig => teamCatchUpPost(target, { action: 'cancel' }, sig))
      applyView(data)
    } catch (err) {
      if ((err as Error)?.name !== 'AbortError') {
        setError(teamFailure(err).message || 'Could not cancel Catch me up.')
      }
    } finally {
      setSubmitting(false)
    }
  }, [applyView, target, withTimeout])

  const saveWriter = useCallback(async (writerAddress: string) => {
    setError('')
    try {
      const data = await withTimeout(sig => teamCatchUpPost(target, { action: 'set_writer', writer: writerAddress }, sig))
      applyView(data)
    } catch (err) {
      if ((err as Error)?.name !== 'AbortError') {
        setError(teamFailure(err).message || 'Could not change writer.')
      }
    }
  }, [applyView, target, withTimeout])

  const submitAsk = useCallback(async (writerAddress?: string) => {
    const question = askInput.trim()
    if (!question) return
    setAsking(true)
    setAskError('')
    try {
      const res = await teamAskTeamPost(target, {
        action: 'ask',
        question,
        writer: writerAddress || undefined,
      })
      setView(prev => (prev ? { ...prev, ask: res.ask, preferred_writer: res.preferred_writer ?? prev.preferred_writer } : prev))
      setAskInput('')
    } catch (err) {
      setAskError(teamFailure(err).message || 'Could not ask the team.')
    } finally {
      setAsking(false)
    }
  }, [askInput, target])

  const cancelAsk = useCallback(async () => {
    setAsking(true)
    setAskError('')
    try {
      const res = await teamAskTeamPost(target, { action: 'cancel' })
      setView(prev => (prev ? { ...prev, ask: res.ask } : prev))
    } catch (err) {
      setAskError(teamFailure(err).message || 'Could not cancel question.')
    } finally {
      setAsking(false)
    }
  }, [target])

  // Initial load (and auto-start if opened for a specific teammate or autoRun).
  useEffect(() => {
    const onKey = (e: KeyboardEvent) => { if (e.key === 'Escape') onClose() }
    window.addEventListener('keydown', onKey)
    void (async () => {
      if ((autoRun || (initialUsers && initialUsers.length > 0)) && !initialAutoStartedRef.current) {
        initialAutoStartedRef.current = true
        await startRun(initialPeriod, initialUsers)
      } else {
        await loadState(true)
      }
    })()
    return () => {
      window.removeEventListener('keydown', onKey)
      abortInflight()
      clearPoll()
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [])

  // Poll server while a Catch me up run or Ask the team question is in progress.
  const runStatus = view?.run?.status
  const askStatus = view?.ask?.status
  useEffect(() => {
    clearPoll()
    if (runStatus !== 'reading' && runStatus !== 'writing' && askStatus !== 'writing') return
    let inFlight = false
    pollRef.current = window.setInterval(() => {
      if (document.hidden || inFlight) return
      inFlight = true
      void teamCatchUpGet(target, true)
        .then(applyView)
        .catch(() => { /* keep polling until user closes or cancels */ })
        .finally(() => { inFlight = false })
    }, 2000)
    return clearPoll
  }, [applyView, askStatus, clearPoll, runStatus, target])

  const roster = useMemo(() => {
    const raw = view?.roster?.length ? view.roster : (members || [])
    const teammates = raw.filter(p => !p.you)
    return teammates.length > 0 ? teammates : raw
  }, [members, view?.roster])

  const ownAgents = view?.own_agents || []
  const run: TeamCatchUpRun | undefined = view?.run
  const ask: TeamAskTeamRun | undefined = view?.ask
  const isRunning = run?.status === 'reading' || run?.status === 'writing'
  const isAsking = ask?.status === 'writing'
  const isDone = run?.status === 'done' && !showPicker
  const isNothingNewRun = run?.status === 'nothing_new' && !showPicker
  // Only a loaded view can say nothing is new; a failed load shows its error alone.
  const isIdleNothingNew = !error && !!view && !isRunning && !isDone && !isNothingNewRun && period === 'since_last' && view.new_agents_count === 0 && !showPicker

  const brief = useMemo(() => (run?.summary ? parseTeamCatchUpBlock(run.summary) : null), [run?.summary])
  const parsedSummary = useMemo(() => (brief ? briefToParsed(brief) : run?.summary ? parseCatchUpSummary(run.summary) : null), [brief, run?.summary])

  const togglePerson = (uid: string) => {
    if (selectedIds.length === 0) {
      setSelectedIds([uid])
      return
    }
    if (selectedIds.includes(uid)) {
      setSelectedIds(selectedIds.filter(id => id !== uid))
    } else {
      const next = [...selectedIds, uid]
      if (next.length >= roster.length) {
        setSelectedIds([])
      } else {
        setSelectedIds(next)
      }
    }
  }

  const copyOut = async (text: string, label: string) => {
    const ok = await copyToClipboard(text)
    useChatStore.getState().addToast(ok ? `Copied ${label}.` : `Could not copy ${label}.`, ok ? 'success' : 'error')
  }

  const sinceLabel = view?.last_catch_up_label ? `Since last · ${view.last_catch_up_label}` : 'Since last catch-up'
  // The open chat writes by default when it is one of your shared agents; a pick in the menu wins; a running summary
  // shows the agent writing it.
  const openChatWriter = currentWriter && ownAgents.some(a => a.address === currentWriter) ? currentWriter : ''
  const activeWriterAddress = (isRunning && run?.writer_address) || pickedWriter || openChatWriter || view?.preferred_writer || run?.writer_address || ownAgents[0]?.address || ''

  return (
    <div
      role="dialog"
      aria-modal="false"
      aria-label="Catch me up"
      className="fixed bottom-4 right-4 z-50 flex max-h-[82vh] w-[440px] max-w-[calc(100vw-2rem)] flex-col overflow-hidden rounded-xl border border-border bg-card text-foreground shadow-2xl"
    >
      {/* Header */}
      <div className="flex items-center gap-2 border-b border-border bg-muted/40 px-3.5 py-2.5">
        <Sparkles aria-hidden="true" className="h-3.5 w-3.5 shrink-0 text-primary" />
        <div className="min-w-0 flex-1 truncate text-xs font-semibold">
          {isDone && run
            ? <>{run.window_label} <span className="font-normal text-muted-foreground">· {run.scope_label}</span></>
            : <>Catch me up{teamName || view?.team_name ? <span className="font-normal text-muted-foreground"> · {teamName || view?.team_name}</span> : null}</>}
        </div>
        {isDone && (
          <button
            type="button"
            onClick={() => setShowPicker(true)}
            title="Start a new catch-up"
            className="inline-flex items-center gap-1 rounded border border-border bg-background px-1.5 py-0.5 text-[11px] text-muted-foreground hover:bg-muted hover:text-foreground"
          >
            <RefreshCw className="h-2.5 w-2.5" /> New
          </button>
        )}
        <button
          type="button"
          aria-label="Close Catch me up"
          onClick={onClose}
          className="rounded p-1 text-muted-foreground hover:bg-muted hover:text-foreground"
        >
          <X className="h-3.5 w-3.5" />
        </button>
      </div>

      {/* Body */}
      <div className="min-h-0 flex-1 space-y-3 overflow-y-auto p-3.5 text-xs">
        {error && (
          <div role="alert" className="flex items-center justify-between gap-2 rounded-lg border border-destructive/35 bg-destructive/10 px-3 py-2 text-destructive">
            <span>{error}</span>
            <button type="button" onClick={() => void loadState(true)} className="shrink-0 rounded border border-destructive/40 px-2 py-0.5 font-medium hover:bg-destructive/15">
              Retry
            </button>
          </div>
        )}

        {loading && !view && (
          <div className="flex items-center gap-2 py-4 text-muted-foreground">
            <Loader2 className="h-3.5 w-3.5 animate-spin text-primary" />
            <span>Loading Catch me up…</span>
          </div>
        )}

        {/* Controls: shown while configuring, running, refused, or failed */}
        {!loading && !isDone && !isNothingNewRun && !isIdleNothingNew && (
          <div className="space-y-2.5">
            <div>
              <p className="mb-1 text-[11px] text-muted-foreground">From</p>
              <div role="radiogroup" aria-label="Timeframe" className="flex overflow-hidden rounded-lg border border-border bg-background text-[11.5px]">
                {([
                  ['since_last', sinceLabel],
                  ['day', 'Today'],
                  ['week', 'This week'],
                ] as const).map(([val, label]) => (
                  <button
                    key={val}
                    type="button"
                    role="radio"
                    aria-checked={period === val}
                    disabled={isRunning}
                    onClick={() => setPeriod(val)}
                    className={`flex-1 truncate border-r border-border px-2 py-1.5 last:border-r-0 ${
                      period === val ? 'bg-primary font-semibold text-primary-foreground' : 'text-muted-foreground hover:bg-muted/60 hover:text-foreground'
                    } disabled:opacity-60`}
                  >
                    {label}
                  </button>
                ))}
              </div>
            </div>

            {roster.length > 0 && (
              <div>
                <p className="mb-1 text-[11px] text-muted-foreground">Who</p>
                <div className="flex max-h-20 flex-wrap gap-1.5 overflow-y-auto" aria-label="Choose people">
                  <button
                    type="button"
                    disabled={isRunning}
                    onClick={() => setSelectedIds([])}
                    className={`rounded-full border px-2.5 py-0.5 text-[11px] ${
                      selectedIds.length === 0 ? 'border-primary bg-primary/10 font-medium text-primary' : 'border-border bg-background text-muted-foreground hover:text-foreground'
                    } disabled:opacity-60`}
                  >
                    Entire team
                  </button>
                  {roster.map(p => {
                    const active = selectedIds.includes(p.user_id)
                    return (
                      <button
                        key={p.user_id}
                        type="button"
                        disabled={isRunning}
                        onClick={() => togglePerson(p.user_id)}
                        className={`max-w-[140px] truncate rounded-full border px-2.5 py-0.5 text-[11px] ${
                          active ? 'border-primary bg-primary/10 font-medium text-primary' : 'border-border bg-background text-muted-foreground hover:text-foreground'
                        } disabled:opacity-60`}
                      >
                        {p.name}
                      </button>
                    )
                  })}
                </div>
              </div>
            )}

            {/* State 1: Ready prompt before starting */}
            {!isRunning && (
              <div className="space-y-2 border-t border-border pt-2.5">
                {period === 'since_last' && (view?.new_agents_count ?? 0) > 0 && (
                  <p className="text-[12.5px] text-foreground">
                    <strong>{view!.new_agents_count}</strong> teammate {view!.new_agents_count === 1 ? 'agent' : 'agents'} worked since your last catch-up
                    {view?.last_catch_up_label ? <> <strong>{view.last_catch_up_label}</strong></> : ''}.
                  </p>
                )}
                <div className="flex items-center gap-2">
                  <button
                    type="button"
                    disabled={submitting}
                    onClick={() => void startRun(period, selectedIds, activeWriterAddress)}
                    className="inline-flex items-center gap-1.5 rounded-lg bg-primary px-3 py-1.5 text-xs font-medium text-primary-foreground hover:opacity-90 disabled:opacity-50"
                  >
                    {submitting ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <Sparkles className="h-3.5 w-3.5" />}
                    Catch me up
                  </button>
                  {run?.status === 'done' && showPicker && (
                    <button
                      type="button"
                      onClick={() => setShowPicker(false)}
                      className="rounded-lg border border-border bg-background px-2.5 py-1.5 text-xs text-muted-foreground hover:bg-muted hover:text-foreground"
                    >
                      Back to summary
                    </button>
                  )}
                </div>
              </div>
            )}
          </div>
        )}

        {/* State 2: Reading & Writing progress (server-owned) */}
        {isRunning && run && (
          <div className="space-y-2.5 border-t border-border pt-2.5">
            <div>
              <p className="mb-1.5 text-[11px] font-medium text-muted-foreground">Reading what they did</p>
              {run.read_agents && run.read_agents.length > 0 ? (
                <ul className="space-y-1 text-[12px]">
                  {run.read_agents.map(a => (
                    <li key={a.agent_id} className="flex items-baseline gap-2">
                      <Check aria-hidden="true" className="h-3 w-3 shrink-0 text-emerald-600 dark:text-emerald-400" />
                      <span className="truncate font-medium text-foreground">{a.owner_name} · {a.agent_name}</span>
                      {a.mode === 'private_status' ? (
                        <>
                          <span className="rounded-full border border-border px-1.5 py-px text-[10px] text-muted-foreground">Private</span>
                          <span className="truncate text-[11px] text-muted-foreground">status and PRs only</span>
                        </>
                      ) : (
                        <span className="truncate text-[11px] text-muted-foreground">
                          {a.turns_read || 0} {a.turns_read === 1 ? 'turn' : 'turns'}
                          {a.source === 'server_copy' ? ' · from server copy (Mac off)' : ''}
                          {a.capped ? ' (newest)' : ''}
                        </span>
                      )}
                    </li>
                  ))}
                </ul>
              ) : null}
              {run.status === 'reading' && (
                <div className="mt-1 flex items-center gap-2 text-[12px] text-muted-foreground">
                  <Loader2 className="h-3.5 w-3.5 animate-spin text-primary" />
                  <span>
                    {run.read_agents && run.read_agents.length > 0
                      ? 'Still reading the other agents… this can take a minute.'
                      : "Reading teammates' shared turns… this can take a minute."}
                  </span>
                </div>
              )}
              {run.quiet_people && run.quiet_people.length > 0 && (
                <ul className="mt-1 space-y-0.5 text-[11.5px] text-muted-foreground">
                  {run.quiet_people.map(name => (
                    <li key={name} className="flex items-baseline gap-2">
                      <span>–</span>
                      <span>{name} · no shared work in this window</span>
                    </li>
                  ))}
                </ul>
              )}
            </div>

            {run.status === 'writing' && (
              <div className="rounded-lg border border-border bg-muted/30 p-2.5">
                <p className="flex items-center gap-2 text-[12px] text-foreground">
                  <span aria-hidden="true" className="h-2 w-2 shrink-0 animate-pulse rounded-full bg-amber-500" />
                  <span>
                    Writing the summary with <strong>{run.writer_name || 'your agent'}</strong>{' '}
                    <span className="text-muted-foreground">
                      ({run.writer_busy ? 'your agent, queued after current turn' : !run.writer_online ? 'waiting for Mac' : 'your agent, idle'})
                    </span>
                  </span>
                </p>
                <p className="mt-1 text-[11.5px] text-muted-foreground">
                  You can close this. The summary waits here when it's ready.
                </p>
              </div>
            )}
          </div>
        )}

        {/* State 3: Summary */}
        {isDone && run && (
          <div className="space-y-2.5">
            {(run.digests_read || 0) > 0 && (
              <p className="text-[11.5px] text-muted-foreground">
                From {run.digests_read === 1 ? "today's digest" : `${run.digests_read} daily digests`}
                {run.total_turns_read > 0
                  ? `, plus ${run.total_turns_read} ${run.total_turns_read === 1 ? 'turn' : 'turns'}${run.turns_since_digest ? ` since ${run.turns_since_digest.slice(11, 16)} UTC` : ''}`
                  : ''}
                {' · '}ready in seconds
              </p>
            )}
            {parsedSummary?.structured ? (
              <>
                {parsedSummary.needsYou.length > 0 && (
                  <div className="rounded-lg border border-amber-500/35 bg-amber-500/10 p-2.5">
                    <div className="mb-1.5 text-[10.5px] font-bold uppercase tracking-wider text-amber-700 dark:text-amber-300">
                      Needs you · {parsedSummary.needsYou.length}
                    </div>
                    <div className="space-y-1.5">
                      {parsedSummary.needsYou.map((item, idx) => (
                        <div key={idx} className="flex items-baseline gap-2 text-[12.5px]">
                          <span className="min-w-0 flex-1 text-foreground">{item.text}</span>
                          <SourcePill source={item.source} />
                        </div>
                      ))}
                    </div>
                  </div>
                )}

                {parsedSummary.people.map((sec, sIdx) => {
                  const sub = personReadSubtitle(sec.heading, run.read_agents)
                  const matchedAgent = (run.read_agents || []).find(
                    a => a.owner_name.toLowerCase() === sec.heading.toLowerCase() || sec.heading.toLowerCase().startsWith(a.owner_name.toLowerCase()),
                  )
                  return (
                    <div key={sIdx} className="border-t border-border pt-2.5 first:border-t-0 first:pt-0">
                      <h4 className="mb-1.5 flex flex-wrap items-baseline gap-1.5 text-[13px] font-semibold text-foreground">
                        <span>{sec.heading}</span>
                        {sub && <span className="text-[11px] font-normal text-muted-foreground">{sub}</span>}
                      </h4>
                      <div className="space-y-1">
                        {sec.rows.map((row, rIdx) => {
                          const style = row.kind ? KIND_STYLE[row.kind] : undefined
                          const canOpenTurn = Boolean(!row.source?.url && row.source && matchedAgent && onOpenTeammateAgent)
                          return (
                            <div key={rIdx} className="flex items-baseline gap-2 text-[12.5px]">
                              {style && <span className={`w-[70px] shrink-0 text-[11px] font-bold ${style.cls}`}>{style.label}</span>}
                              <span className="min-w-0 flex-1 text-foreground">{row.text}</span>
                              <SourcePill
                                source={row.source}
                                onClick={canOpenTurn && matchedAgent ? () => onOpenTeammateAgent!(matchedAgent.owner_id, matchedAgent.agent_id, matchedAgent.watch_key) : undefined}
                              />
                            </div>
                          )
                        })}
                        {sec.extra.length > 0 && (
                          <div className="pt-1 text-xs">
                            <MarkdownRenderer content={sec.extra.join('\n')} />
                          </div>
                        )}
                      </div>
                    </div>
                  )
                })}

                {parsedSummary.extra.length > 0 && (
                  <div className="text-xs">
                    <MarkdownRenderer content={parsedSummary.extra.join('\n')} />
                  </div>
                )}

                {(parsedSummary.quietLine || (run.quiet_people && run.quiet_people.length > 0)) && (
                  <p className="border-t border-border pt-2 text-[11.5px] text-muted-foreground">
                    {parsedSummary.quietLine || `Quiet: ${run.quiet_people!.join(', ')} (no shared work in this window)`}
                  </p>
                )}
              </>
            ) : (
              <div className="rounded-lg border border-border bg-background p-3 text-sm">
                <MarkdownRenderer content={run.summary || ''} />
              </div>
            )}
          </div>
        )}

        {/* State 4: Nothing new */}
        {(isNothingNewRun || isIdleNothingNew) && (
          <div className="space-y-3">
            <p className="text-[12.5px] text-foreground">
              Nothing new since your last catch-up
              {view?.last_catch_up_label ? <> <strong>{view.last_catch_up_label}</strong></> : ''}. No agent turn is used.
            </p>
            <div className="flex overflow-hidden rounded-lg border border-border bg-background text-xs">
              <button
                type="button"
                disabled={submitting}
                onClick={() => { setPeriod('day'); void startRun('day', selectedIds, activeWriterAddress) }}
                className="flex-1 border-r border-border px-3 py-1.5 text-muted-foreground hover:bg-muted hover:text-foreground disabled:opacity-50"
              >
                Today
              </button>
              <button
                type="button"
                disabled={submitting}
                onClick={() => { setPeriod('week'); void startRun('week', selectedIds, activeWriterAddress) }}
                className="flex-1 px-3 py-1.5 text-muted-foreground hover:bg-muted hover:text-foreground disabled:opacity-50"
              >
                This week
              </button>
            </div>
          </div>
        )}

        {/* Refused: no own shared agent */}
        {run?.status === 'refused' && !showPicker && (
          <div className="space-y-2 rounded-lg border border-amber-500/35 bg-amber-500/10 p-3">
            <p className="font-medium text-amber-700 dark:text-amber-300">
              Share one of your own agents to write summaries automatically
            </p>
            <p className="text-muted-foreground">
              Add an agent in <strong>Team › Agents</strong>, or copy the collected prompt into any chat:
            </p>
            <div className="flex items-center justify-end gap-2">
              {run.prompt && (
                <button
                  type="button"
                  onClick={() => void copyOut(run.prompt!, 'prompt')}
                  className="inline-flex items-center gap-1 rounded-md border border-border bg-background px-2.5 py-1 font-medium text-foreground hover:bg-muted"
                >
                  <Copy className="h-3 w-3" /> Copy prompt
                </button>
              )}
              {onOpenAgents && (
                <button
                  type="button"
                  onClick={() => { onClose(); onOpenAgents() }}
                  className="rounded-md bg-primary px-2.5 py-1 font-medium text-primary-foreground hover:opacity-90"
                >
                  Team › Agents
                </button>
              )}
            </div>
          </div>
        )}

        {/* Failed / Cancelled */}
        {(run?.status === 'failed' || run?.status === 'cancelled') && !showPicker && (
          <div className="space-y-2 rounded-lg border border-border bg-muted/30 p-3">
            <p className={run.status === 'failed' ? 'text-destructive' : 'text-muted-foreground'}>
              {run.status === 'failed' ? (run.error || 'Catch me up failed.') : 'Catch me up was cancelled.'}
            </p>
            <div className="flex items-center gap-2">
              <button
                type="button"
                disabled={submitting}
                onClick={() => void startRun(period, selectedIds, activeWriterAddress)}
                className="inline-flex items-center gap-1 rounded-md bg-primary px-2.5 py-1 font-medium text-primary-foreground hover:opacity-90 disabled:opacity-50"
              >
                <RefreshCw className="h-3 w-3" /> Try again
              </button>
              {run.prompt && (
                <button
                  type="button"
                  onClick={() => void copyOut(run.prompt!, 'prompt')}
                  className="inline-flex items-center gap-1 rounded-md border border-border bg-background px-2.5 py-1 font-medium text-foreground hover:bg-muted"
                >
                  <Copy className="h-3 w-3" /> Copy prompt
                </button>
              )}
            </div>
          </div>
        )}
        {/* Ask the team (Tab 5 of team-digest mockup): reads digests, decisions, and memory first, then Whole-chat turns only if needed */}
        {!loading && view && (
          <div className="space-y-2 border-t border-border pt-2.5">
            <div className="text-[10.5px] font-bold uppercase tracking-wider text-muted-foreground">
              Ask the team
            </div>
            <form
              className="flex items-center gap-1.5"
              onSubmit={e => {
                e.preventDefault()
                void submitAsk(activeWriterAddress)
              }}
            >
              <input
                type="text"
                aria-label="Ask the team"
                placeholder="Ask a specific question across the team…"
                value={askInput}
                disabled={asking || isAsking}
                onChange={e => setAskInput(e.target.value)}
                className="min-w-0 flex-1 rounded-lg border border-border bg-background px-2.5 py-1.5 text-xs text-foreground placeholder:text-muted-foreground focus:outline-none focus:ring-2 focus:ring-ring disabled:opacity-60"
              />
              <button
                type="submit"
                disabled={asking || isAsking || !askInput.trim()}
                className="inline-flex shrink-0 items-center gap-1 rounded-lg bg-primary px-3 py-1.5 text-xs font-medium text-primary-foreground hover:opacity-90 disabled:opacity-50"
              >
                {(asking || isAsking) && <Loader2 className="h-3 w-3 animate-spin" />}
                Ask
              </button>
            </form>

            {askError && (
              <p role="alert" className="text-[11.5px] text-destructive">{askError}</p>
            )}

            {isAsking && ask && (
              <div className="flex items-center gap-2 rounded-lg border border-border bg-muted/30 px-2.5 py-2 text-[11.5px]">
                <span aria-hidden="true" className="h-2 w-2 shrink-0 animate-pulse rounded-full bg-amber-500" />
                <span className="min-w-0 flex-1 truncate text-foreground">
                  Asking <strong>{ask.writer_name || 'your agent'}</strong>: “{ask.question}”
                </span>
                <button
                  type="button"
                  disabled={asking}
                  onClick={() => void cancelAsk()}
                  className="shrink-0 rounded border border-border bg-background px-2 py-0.5 text-[11px] text-muted-foreground hover:bg-muted hover:text-foreground"
                >
                  Cancel
                </button>
              </div>
            )}

            {ask?.status === 'done' && ask.answer && (
              <div className="space-y-1.5 rounded-lg border border-border bg-muted/25 p-2.5">
                <div className="flex items-start gap-2">
                  <p className="min-w-0 flex-1 text-[11.5px] font-medium text-muted-foreground">
                    Q: {ask.question}
                  </p>
                  <button
                    type="button"
                    onClick={() => void copyOut(ask.answer!, 'answer')}
                    title="Copy answer"
                    className="shrink-0 rounded p-0.5 text-muted-foreground hover:bg-muted hover:text-foreground"
                  >
                    <Copy className="h-3 w-3" />
                  </button>
                </div>
                <div className="text-[12.5px] text-foreground">
                  <MarkdownRenderer content={ask.answer} />
                </div>
                <p className="text-[11px] text-muted-foreground">
                  {ask.writer_name ? `${ask.writer_name} checked ` : 'Your agent checked '}
                  {ask.digests_included} {ask.digests_included === 1 ? 'digest' : 'digests'}
                  {ask.has_decisions ? ' · team/DECISIONS.md' : ''}
                  {ask.has_memory ? ' · team/MEMORY.md' : ''}
                  {ask.whole_chat_agents > 0 ? ` · ${ask.whole_chat_agents} Whole-chat ${ask.whole_chat_agents === 1 ? 'agent' : 'agents'} available` : ''}
                </p>
              </div>
            )}

            {ask?.status === 'refused' && (
              <p className="rounded-lg border border-amber-500/35 bg-amber-500/10 px-2.5 py-2 text-[11.5px] text-amber-700 dark:text-amber-300">
                Share one of your own agents in{' '}
                {onOpenAgents ? (
                  <button type="button" onClick={() => { onClose(); onOpenAgents() }} className="font-semibold underline">
                    Team › Agents
                  </button>
                ) : (
                  <strong>Team › Agents</strong>
                )}{' '}
                to ask the team.
              </p>
            )}

            {ask?.status === 'failed' && (
              <p className="text-[11.5px] text-destructive">
                {ask.error || 'Could not get an answer from your agent.'}
              </p>
            )}
          </div>
        )}
      </div>

      {/* Footer */}
      {(isRunning || isDone || ownAgents.length > 0) && !loading && (
        <div className="flex flex-wrap items-center gap-2 border-t border-border bg-muted/30 px-3.5 py-2 text-[11.5px] text-muted-foreground">
          {isDone && run ? (
            <>
              <span className="min-w-0 flex-1 truncate">
                Read {run.total_agents_read} {run.total_agents_read === 1 ? 'agent' : 'agents'}
                {run.total_turns_read > 0 ? ` · ${run.total_turns_read} ${run.total_turns_read === 1 ? 'turn' : 'turns'}` : ''}
                {run.writer_name ? ` · written by ${run.writer_name}` : ''}
              </span>
              {run.summary && (
                <button
                  type="button"
                  onClick={() => void copyOut(brief ? teamCatchUpMarkdown(brief) : run.summary!, 'summary')}
                  className="inline-flex items-center gap-1 rounded-md border border-border bg-background px-2 py-0.5 text-foreground hover:bg-muted"
                >
                  <Copy className="h-3 w-3" /> Copy
                </button>
              )}
              {onOpenWriterChat && (run.writer_id || run.writer_tab) && (
                <button
                  type="button"
                  onClick={() => { onOpenWriterChat(run.writer_id, run.writer_tab); onClose() }}
                  className="inline-flex items-center gap-1 rounded-md border border-border bg-background px-2 py-0.5 text-foreground hover:bg-muted"
                >
                  <ExternalLink className="h-3 w-3" /> Open in its chat
                </button>
              )}
            </>
          ) : (
            <>
              {ownAgents.length > 0 ? (
                <label className="inline-flex min-w-0 items-center gap-1.5">
                  <span className="shrink-0">Summary written by</span>
                  <select
                    aria-label="Summary written by"
                    title="Runs on this agent's model and your account"
                    value={activeWriterAddress}
                    onChange={e => { setPickedWriter(e.target.value); void saveWriter(e.target.value) }}
                    className="max-w-[175px] truncate rounded border border-border bg-background px-1.5 py-0.5 text-[11px] text-foreground"
                  >
                    {ownAgents.map(a => (
                      <option key={a.address} value={a.address}>
                        {a.tab === 'main' && a.name === 'Agent' ? 'Main agent' : a.name}{a.address === openChatWriter ? ' (this chat)' : ''}{a.busy ? ' (busy)' : !a.online ? ' (offline)' : ''}
                      </option>
                    ))}
                  </select>
                </label>
              ) : (
                <span className="truncate">No shared agent of yours yet</span>
              )}
              <span className="flex-1" />
              {isRunning && (
                <button
                  type="button"
                  disabled={submitting}
                  onClick={() => void cancelRun()}
                  className="rounded-md border border-border bg-background px-2.5 py-0.5 text-foreground hover:bg-muted disabled:opacity-50"
                >
                  Cancel
                </button>
              )}
            </>
          )}
        </div>
      )}
    </div>
  )
}

import axios from 'axios'
import { ExternalLink, Hash, Loader2, MessageSquare, Plus, RefreshCw, Search, Users, X } from 'lucide-react'
import { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import { createPortal } from 'react-dom'
import {
  conditionTriggersApi,
  type ConditionTrigger,
  type SlackPickerResponse,
  type SlackPickerTarget,
} from '../../api/conditionTriggers'
import { useProductSurfaceStore } from '../../stores/useProductSurfaceStore'
import { setWorkspaceViewTarget } from '../../hooks/useWorkspaceViewTarget'
import {
  extractFirstSlackArchiveUrl,
  parseSlackArchiveUrl,
  replyWaitDeliveredCount,
  slackWaitRemaining,
  slackWaitStatus,
  slackWaitWhere,
  type ParsedSlackUrl,
} from '../../utils/slackWaits'

export const SLACK_WATCH_DURATIONS = [
  { id: '3h', label: '3h', seconds: 3 * 3600, ongoing: false },
  { id: '1d', label: '1d', seconds: 24 * 3600, ongoing: false },
  { id: '7d', label: '7d', seconds: 7 * 24 * 3600, ongoing: false },
  { id: 'ongoing', label: 'Keep watching', seconds: 0, ongoing: true },
] as const

type DurationId = (typeof SLACK_WATCH_DURATIONS)[number]['id']

function formatError(err: unknown, fallback: string): string {
  if (axios.isAxiosError(err)) {
    const data = err.response?.data
    if (typeof data === 'string' && data.trim()) return data.trim()
    if (data && typeof data === 'object' && 'error' in data && typeof (data as { error?: unknown }).error === 'string') {
      return (data as { error: string }).error
    }
  }
  return err instanceof Error && err.message ? err.message : fallback
}

function openSlackConnections() {
  setWorkspaceViewTarget('mcp', 'slack')
  useProductSurfaceStore.getState().setPendingWorkView('mcp')
}

function targetKindBadge(kind: SlackPickerTarget['kind']): string {
  switch (kind) {
    case 'dm': return 'DM'
    case 'group_dm': return 'Group'
    case 'thread': return 'Thread'
    case 'channel': return 'Channel'
  }
}

function targetKindIcon(kind: SlackPickerTarget['kind']) {
  if (kind === 'group_dm') return <Users aria-hidden="true" className="h-3.5 w-3.5 shrink-0 text-muted-foreground" />
  if (kind === 'channel') return <Hash aria-hidden="true" className="h-3.5 w-3.5 shrink-0 text-muted-foreground" />
  return <MessageSquare aria-hidden="true" className="h-3.5 w-3.5 shrink-0 text-muted-foreground" />
}

export interface SlackWatchPickerProps {
  projectId: string
  sessionId?: string
  chatId?: string
  agentName?: string
  activeWaits: ConditionTrigger[]
  onChanged?: () => void
  onClose?: () => void
}

/**
 * Inline Slack watch manager & DM/thread/channel picker (#5963).
 * Used inside the Agent header dropdown ("Watch Slack" accordion) and the sidebar "Watch Slack…" modal.
 */
export function SlackWatchPicker({
  projectId,
  sessionId,
  chatId,
  agentName,
  activeWaits,
  onChanged,
  onClose,
}: SlackWatchPickerProps) {
  const slackWaits = useMemo(
    () => activeWaits.filter(w => w.reply_wait?.source === 'slack' && w.enabled && !w.completed_at),
    [activeWaits],
  )
  const [adding, setAdding] = useState(slackWaits.length === 0)
  const [query, setQuery] = useState('')
  const [loading, setLoading] = useState(false)
  const [loadError, setLoadError] = useState('')
  const [picker, setPicker] = useState<SlackPickerResponse | null>(null)
  const [selected, setSelected] = useState<SlackPickerTarget | null>(null)
  const [durationId, setDurationId] = useState<DurationId>('3h')
  const [autoReply, setAutoReply] = useState(false)
  const [submitting, setSubmitting] = useState(false)
  const [busyId, setBusyId] = useState('')
  const [actionError, setActionError] = useState('')
  const reqIdRef = useRef(0)

  const parsedLink = useMemo(() => parseSlackArchiveUrl(query), [query])

  const loadTargets = useCallback(async (q: string) => {
    const id = ++reqIdRef.current
    setLoading(true)
    setLoadError('')
    try {
      const res = await conditionTriggersApi.listSlackTargets(projectId, q)
      if (reqIdRef.current !== id) return
      setPicker(res)
      if (res.resolved) setSelected(res.resolved)
    } catch (err) {
      if (reqIdRef.current !== id) return
      if (axios.isAxiosError(err) && err.response?.status === 403 && err.response.data && typeof err.response.data === 'object') {
        setPicker(err.response.data as SlackPickerResponse)
      } else {
        setLoadError(formatError(err, "Couldn't load your Slack conversations right now."))
      }
    } finally {
      if (reqIdRef.current === id) setLoading(false)
    }
  }, [projectId])

  useEffect(() => {
    if (!adding || !projectId) return
    // Immediately resolve pasted Slack archive links; debounce normal search typing.
    if (parsedLink) {
      void loadTargets(parsedLink.url)
      return
    }
    const timer = window.setTimeout(() => {
      void loadTargets(query)
    }, query.trim() ? 220 : 0)
    return () => window.clearTimeout(timer)
  }, [adding, loadTargets, parsedLink, projectId, query])

  const startWatch = async () => {
    if (!selected || submitting) return
    const dur = SLACK_WATCH_DURATIONS.find(d => d.id === durationId) ?? SLACK_WATCH_DURATIONS[0]
    setSubmitting(true)
    setActionError('')
    try {
      await conditionTriggersApi.watchSlack(projectId, {
        sessionId,
        chatId,
        target: {
          channel_id: selected.channel_id,
          thread_ts: selected.thread_ts,
          label: selected.label,
          link: selected.link,
          preview: selected.preview,
        },
        connectionId: picker?.connection_id,
        durationSeconds: dur.ongoing ? undefined : dur.seconds,
        ongoing: dur.ongoing,
        autoReply,
      })
      setSelected(null)
      setQuery('')
      setAdding(false)
      onChanged?.()
    } catch (err) {
      setActionError(formatError(err, 'Could not start watching this Slack conversation.'))
    } finally {
      setSubmitting(false)
    }
  }

  const updateWatch = async (wait: ConditionTrigger, patch: Record<string, unknown>) => {
    setBusyId(wait.id)
    setActionError('')
    try {
      await conditionTriggersApi.manage(projectId, 'update', wait.id, patch, wait.revision, 'work')
      onChanged?.()
    } catch (err) {
      setActionError(formatError(err, 'Could not update this Slack watch.'))
    } finally {
      setBusyId('')
    }
  }

  const changeWatchDuration = (wait: ConditionTrigger, nextId: DurationId) => {
    const rw = wait.reply_wait!
    const preset = SLACK_WATCH_DURATIONS.find(d => d.id === nextId) ?? SLACK_WATCH_DURATIONS[0]
    if (preset.ongoing) {
      return updateWatch(wait, { reply_wait: { ...rw, ongoing: true, expires_at: 0 } })
    }
    return updateWatch(wait, {
      reply_wait: { ...rw, ongoing: false, expires_at: Math.floor(Date.now() / 1000) + preset.seconds },
    })
  }

  const isNotOwner = picker?.reason === 'not_project_owner'
  const isNotConnected = picker && !picker.connected && !isNotOwner

  return (
    <div className="space-y-2.5 text-xs" data-testid="slack-watch-picker">
      {slackWaits.length > 0 && (
        <div className="space-y-1.5" aria-label="Active Slack watches">
          {slackWaits.map(wait => {
            const rw = wait.reply_wait!
            const status = slackWaitStatus(wait)
            const replies = replyWaitDeliveredCount(wait)
            const isOngoing = Boolean(rw.ongoing)
            const label = slackWaitWhere(rw.label)
            const busy = busyId === wait.id
            return (
              <div
                key={wait.id}
                data-testid="slack-picker-active-watch"
                className="rounded-lg border border-border bg-background p-2 space-y-1.5"
              >
                <div className="flex items-center gap-1.5 min-w-0">
                  <span
                    className={`h-1.5 w-1.5 shrink-0 rounded-full ${status === 'error' ? 'bg-destructive' : isOngoing ? 'bg-emerald-500' : 'bg-primary animate-pulse'}`}
                    aria-hidden="true"
                  />
                  {rw.link ? (
                    <a
                      href={rw.link}
                      target="_blank"
                      rel="noreferrer"
                      className="min-w-0 flex-1 truncate font-medium text-foreground hover:underline inline-flex items-center gap-1"
                      title={label}
                    >
                      <span className="truncate">{label}</span>
                      <ExternalLink aria-hidden="true" className="h-3 w-3 shrink-0 opacity-60" />
                    </a>
                  ) : (
                    <span className="min-w-0 flex-1 truncate font-medium text-foreground" title={label}>{label}</span>
                  )}
                  <span className={`shrink-0 rounded-full px-1.5 py-0.5 text-[10.5px] font-medium ${status === 'error' ? 'bg-destructive/10 text-destructive' : isOngoing ? 'bg-emerald-500/10 text-emerald-700 dark:text-emerald-300' : 'bg-primary/10 text-primary'}`}>
                    {status === 'error'
                      ? 'Paused'
                      : isOngoing
                        ? (replies > 0 ? `Ongoing · ${replies}` : 'Keep watching')
                        : (replies > 0 ? `${replies} so far` : `Up to ${slackWaitRemaining(rw.expires_at)}`)}
                  </span>
                  <button
                    type="button"
                    disabled={busy}
                    onClick={() => void updateWatch(wait, { enabled: false })}
                    className="shrink-0 rounded px-1.5 py-0.5 text-[11px] text-muted-foreground hover:bg-muted hover:text-foreground disabled:opacity-50"
                  >
                    Stop
                  </button>
                </div>
                {rw.preview && (
                  <p className="truncate text-[11px] text-muted-foreground" title={rw.preview}>{rw.preview}</p>
                )}
                {status === 'error' ? (
                  <p className="text-[11px] text-destructive">
                    Can’t read Slack right now.{' '}
                    <button type="button" className="underline" onClick={() => { openSlackConnections(); onClose?.() }}>Reconnect in Connections</button>
                  </p>
                ) : (
                  <div className="flex flex-wrap items-center justify-between gap-1.5 pt-0.5">
                    <div className="flex flex-wrap items-center gap-1" role="group" aria-label="Watch duration">
                      {SLACK_WATCH_DURATIONS.map(preset => {
                        const active = preset.ongoing ? isOngoing : false
                        return (
                          <button
                            key={preset.id}
                            type="button"
                            disabled={busy}
                            onClick={() => void changeWatchDuration(wait, preset.id)}
                            className={`rounded border px-1.5 py-0.5 text-[10.5px] transition-colors disabled:opacity-50 ${active ? 'border-primary bg-primary/10 text-primary font-medium' : 'border-border bg-card text-muted-foreground hover:bg-muted hover:text-foreground'}`}
                          >
                            {preset.label}
                          </button>
                        )
                      })}
                    </div>
                    <label className="inline-flex cursor-pointer items-center gap-1 text-[11px] text-muted-foreground hover:text-foreground">
                      <input
                        type="checkbox"
                        className="h-3 w-3 accent-primary"
                        checked={Boolean(rw.auto_reply)}
                        disabled={busy}
                        onChange={e => void updateWatch(wait, { reply_wait: { ...rw, auto_reply: e.target.checked } })}
                      />
                      Reply by itself
                    </label>
                  </div>
                )}
              </div>
            )
          })}
        </div>
      )}

      {!adding ? (
        <button
          type="button"
          onClick={() => setAdding(true)}
          className="inline-flex items-center gap-1.5 rounded-md px-1.5 py-1 text-xs font-medium text-primary hover:bg-primary/10"
        >
          <Plus aria-hidden="true" className="h-3.5 w-3.5" />
          Watch another Slack DM or thread
        </button>
      ) : (
        <div className="space-y-2">
          {isNotOwner ? (
            <div className="rounded-lg border border-border bg-muted/40 p-2.5 text-muted-foreground" role="status">
              <p className="font-medium text-foreground">Only the project owner can watch Slack here</p>
              <p className="mt-0.5 text-[11px]">
                {picker.owner_name ? `Ask ${picker.owner_name} to assign this agent to a Slack DM or thread.` : picker.error}
              </p>
            </div>
          ) : isNotConnected ? (
            <div className="rounded-lg border border-border bg-muted/40 p-2.5 text-muted-foreground" role="status">
              <p className="font-medium text-foreground">Connect Slack as you first</p>
              <p className="mt-0.5 text-[11px]">Watches read Slack with your own personal Slack account — never anyone else’s.</p>
              <button
                type="button"
                onClick={() => { openSlackConnections(); onClose?.() }}
                className="mt-2 inline-flex items-center gap-1 rounded-md bg-primary px-2.5 py-1 text-[11.5px] font-medium text-primary-foreground hover:opacity-90"
              >
                Open Connections
              </button>
            </div>
          ) : (
            <>
              <label className="flex items-center gap-1.5 rounded-lg border border-input bg-background px-2 py-1.5">
                <Search aria-hidden="true" className="h-3.5 w-3.5 shrink-0 text-muted-foreground" />
                <input
                  type="text"
                  value={query}
                  onChange={e => setQuery(e.target.value)}
                  placeholder="Search DMs, channels, or paste a Slack link…"
                  aria-label="Search Slack conversations or paste a Slack link"
                  className="min-w-0 flex-1 bg-transparent text-xs outline-none placeholder:text-muted-foreground"
                />
                {query && (
                  <button type="button" aria-label="Clear search" onClick={() => { setQuery(''); setSelected(null) }} className="text-muted-foreground hover:text-foreground">
                    <X aria-hidden="true" className="h-3 w-3" />
                  </button>
                )}
              </label>

              {loadError && (
                <div className="flex items-center justify-between gap-2 rounded-lg border border-destructive/30 bg-destructive/10 px-2.5 py-1.5 text-[11.5px] text-destructive" role="alert">
                  <span className="min-w-0 flex-1">{loadError}</span>
                  <button type="button" onClick={() => void loadTargets(query)} className="inline-flex shrink-0 items-center gap-1 underline">
                    <RefreshCw aria-hidden="true" className="h-3 w-3" />Retry
                  </button>
                </div>
              )}

              {loading && !picker?.targets?.length ? (
                <div className="space-y-1.5 py-1" aria-label="Loading Slack conversations">
                  <div className="h-7 animate-pulse rounded-md bg-muted" />
                  <div className="h-7 animate-pulse rounded-md bg-muted" />
                  <div className="h-7 animate-pulse rounded-md bg-muted" />
                </div>
              ) : (
                <div className="max-h-44 space-y-0.5 overflow-y-auto" role="listbox" aria-label="Slack conversations">
                  {(picker?.targets ?? []).map(item => {
                    const key = `${item.channel_id}:${item.thread_ts || ''}`
                    const isSelected = selected && selected.channel_id === item.channel_id && (selected.thread_ts || '') === (item.thread_ts || '')
                    return (
                      <button
                        key={key}
                        type="button"
                        role="option"
                        aria-selected={Boolean(isSelected)}
                        onClick={() => setSelected(item)}
                        className={`flex w-full items-center gap-2 rounded-lg border px-2 py-1.5 text-left transition-colors ${isSelected ? 'border-primary/50 bg-primary/10' : 'border-transparent hover:bg-muted'}`}
                      >
                        {targetKindIcon(item.kind)}
                        <span className="min-w-0 flex-1">
                          <span className="block truncate font-medium text-foreground">{item.label}</span>
                          {item.preview && <span className="block truncate text-[11px] text-muted-foreground">{item.preview}</span>}
                        </span>
                        <span className="shrink-0 rounded-full bg-muted px-1.5 py-0.5 text-[10px] text-muted-foreground">
                          {targetKindBadge(item.kind)}
                        </span>
                      </button>
                    )
                  })}
                  {!loading && !loadError && picker?.connected && picker.targets.length === 0 && (
                    <p className="px-2 py-2 text-[11.5px] text-muted-foreground">
                      No matching DMs or channels. Paste any Slack message or thread link above.
                    </p>
                  )}
                </div>
              )}

              {selected && (
                <div className="space-y-2 rounded-lg border border-border bg-muted/30 p-2">
                  <div className="flex items-center justify-between gap-2">
                    <span className="min-w-0 truncate font-medium text-foreground">
                      Watch {selected.label}{selected.thread_ts ? ' (thread)' : ''}
                    </span>
                    <button type="button" onClick={() => setSelected(null)} className="text-[11px] text-muted-foreground hover:text-foreground">Change</button>
                  </div>
                  <div className="flex flex-wrap gap-1" role="group" aria-label="How long to watch">
                    {SLACK_WATCH_DURATIONS.map(d => (
                      <button
                        key={d.id}
                        type="button"
                        data-testid={`slack-picker-dur-${d.id}`}
                        onClick={() => setDurationId(d.id)}
                        className={`rounded-md border px-2 py-1 text-[11px] font-medium transition-colors ${durationId === d.id ? 'border-primary bg-primary/15 text-primary' : 'border-border bg-background text-muted-foreground hover:bg-muted hover:text-foreground'}`}
                      >
                        {d.label}
                      </button>
                    ))}
                  </div>
                  {durationId === 'ongoing' && (
                    <p className="text-[11px] text-muted-foreground">
                      Checks every 1m for 24h, then every 5m until you stop it. Only new messages from now on wake {agentName || 'this agent'}.
                    </p>
                  )}
                  <label className="flex cursor-pointer items-start gap-2 rounded-md border border-border bg-background px-2 py-1.5">
                    <input
                      type="checkbox"
                      data-testid="slack-picker-auto-reply"
                      className="mt-0.5 h-3.5 w-3.5 accent-primary"
                      checked={autoReply}
                      onChange={e => setAutoReply(e.target.checked)}
                    />
                    <span className="min-w-0">
                      <span className="block font-medium text-foreground">Reply on Slack by itself</span>
                      <span className="block text-[11px] text-muted-foreground">Off by default: it tells you here and drafts a reply first.</span>
                    </span>
                  </label>
                  <div className="flex items-center justify-end gap-2">
                    {slackWaits.length > 0 && (
                      <button type="button" onClick={() => setAdding(false)} className="rounded-md px-2 py-1 text-muted-foreground hover:bg-muted hover:text-foreground">
                        Cancel
                      </button>
                    )}
                    <button
                      type="button"
                      data-testid="slack-picker-submit"
                      disabled={submitting}
                      onClick={() => void startWatch()}
                      className="inline-flex items-center gap-1.5 rounded-md bg-primary px-3 py-1 font-medium text-primary-foreground hover:opacity-90 disabled:opacity-50"
                    >
                      {submitting && <Loader2 aria-hidden="true" className="h-3 w-3 animate-spin" />}
                      {durationId === 'ongoing' ? 'Keep watching' : `Watch (${durationId})`}
                    </button>
                  </div>
                </div>
              )}
            </>
          )}
        </div>
      )}

      {actionError && <p role="alert" className="text-[11.5px] text-destructive">{actionError}</p>}
    </div>
  )
}

/** Modal wrapper used when opening "Watch Slack…" from the left sidebar ⋯ menu (#5963). */
export function SlackWatchModal({
  projectId,
  sessionId,
  chatId,
  agentName,
  onClose,
}: {
  projectId: string
  sessionId?: string
  chatId?: string
  agentName: string
  onClose: () => void
}) {
  const [waits, setWaits] = useState<ConditionTrigger[]>([])
  const refresh = useCallback(() => {
    void conditionTriggersApi.list(projectId, 'work', true)
      .then(res => {
        setWaits((res.triggers || []).filter(t => {
          if (t.reply_wait?.source !== 'slack') return false
          if (sessionId && t.reply_wait.session_id === sessionId) return true
          if (chatId && t.target?.chat_id === chatId) return true
          return false
        }))
      })
      .catch(() => undefined)
  }, [chatId, projectId, sessionId])

  useEffect(() => {
    refresh()
  }, [refresh])

  useEffect(() => {
    const onKeyDown = (e: KeyboardEvent) => { if (e.key === 'Escape') onClose() }
    document.addEventListener('keydown', onKeyDown)
    return () => document.removeEventListener('keydown', onKeyDown)
  }, [onClose])

  return createPortal(
    <div
      className="fixed inset-0 z-[120] flex items-center justify-center bg-background/70 p-4 backdrop-blur-[1px]"
      onClick={onClose}
      role="presentation"
    >
      <div
        role="dialog"
        aria-label={`Watch Slack for ${agentName}`}
        onClick={e => e.stopPropagation()}
        className="w-full max-w-md rounded-2xl border border-border bg-popover p-4 text-popover-foreground shadow-xl"
      >
        <div className="mb-3 flex items-center justify-between gap-2">
          <div className="min-w-0">
            <h2 className="truncate text-sm font-semibold">Watch Slack</h2>
            <p className="truncate text-xs text-muted-foreground">New messages will wake {agentName}</p>
          </div>
          <button
            type="button"
            aria-label="Close"
            onClick={onClose}
            className="grid h-7 w-7 shrink-0 place-items-center rounded-md text-muted-foreground hover:bg-muted hover:text-foreground"
          >
            <X aria-hidden="true" className="h-4 w-4" />
          </button>
        </div>
        <SlackWatchPicker
          projectId={projectId}
          sessionId={sessionId}
          chatId={chatId}
          agentName={agentName}
          activeWaits={waits}
          onChanged={refresh}
          onClose={onClose}
        />
      </div>
    </div>,
    document.body,
  )
}

/**
 * Smart 1-click strip shown above the composer when the person pastes a Slack archive URL (#5963).
 */
export function SlackWatchComposerChip({
  projectId,
  sessionId,
  draft,
  onStarted,
}: {
  projectId: string
  sessionId: string
  draft: string
  onStarted: (clearedUrl: string, label: string) => void
}) {
  const parsed: ParsedSlackUrl | null = useMemo(() => extractFirstSlackArchiveUrl(draft), [draft])
  const [dismissedUrl, setDismissedUrl] = useState('')
  const [resolved, setResolved] = useState<{ url: string; target?: SlackPickerTarget; connectionId?: string; refused?: boolean } | null>(null)
  const [busy, setBusy] = useState<'' | '3h' | 'ongoing'>('')
  const [error, setError] = useState('')

  useEffect(() => {
    if (!parsed || parsed.url === dismissedUrl) return
    let live = true
    setError('')
    void conditionTriggersApi.listSlackTargets(projectId, parsed.url)
      .then(res => {
        if (!live) return
        if (!res.connected) setResolved({ url: parsed.url, refused: true })
        else setResolved({ url: parsed.url, target: res.resolved, connectionId: res.connection_id })
      })
      .catch(() => {
        if (live) setResolved({ url: parsed.url })
      })
    return () => { live = false }
  }, [dismissedUrl, parsed, projectId])

  if (!parsed || parsed.url === dismissedUrl) return null
  if (resolved?.url === parsed.url && resolved.refused) return null

  const target = resolved?.url === parsed.url ? resolved.target : undefined
  const label = target?.label || (parsed.isDirect ? 'Slack DM' : 'Slack thread')
  const preview = target?.preview

  const start = async (mode: '3h' | 'ongoing') => {
    setBusy(mode)
    setError('')
    try {
      await conditionTriggersApi.watchSlack(projectId, {
        sessionId,
        target: {
          channel_id: target?.channel_id || parsed.channelId,
          thread_ts: target?.thread_ts ?? parsed.threadTs,
          label: target?.label,
          link: target?.link || parsed.url,
          preview: target?.preview,
        },
        connectionId: resolved?.connectionId,
        durationSeconds: mode === '3h' ? 3 * 3600 : undefined,
        ongoing: mode === 'ongoing',
      })
      setDismissedUrl(parsed.url)
      onStarted(parsed.url, label)
    } catch (err) {
      setError(formatError(err, 'Could not start watching this Slack link.'))
    } finally {
      setBusy('')
    }
  }

  return (
    <div
      data-testid="slack-watch-composer-chip"
      className="mx-3 mb-1.5 flex flex-wrap items-center gap-x-2 gap-y-1.5 rounded-lg border border-primary/35 bg-primary/10 px-2.5 py-1.5 text-xs"
    >
      <MessageSquare aria-hidden="true" className="h-3.5 w-3.5 shrink-0 text-primary" />
      <span className="min-w-0 flex-1 truncate text-foreground">
        <strong className="font-medium">Watch {label}</strong>
        {preview && <span className="ml-1.5 text-muted-foreground">· {preview}</span>}
      </span>
      <div className="flex shrink-0 items-center gap-1.5">
        <button
          type="button"
          data-testid="slack-composer-watch-3h"
          disabled={Boolean(busy)}
          onClick={() => void start('3h')}
          className="inline-flex items-center gap-1 rounded-md bg-primary px-2 py-0.5 text-[11.5px] font-medium text-primary-foreground hover:opacity-90 disabled:opacity-50"
        >
          {busy === '3h' && <Loader2 aria-hidden="true" className="h-3 w-3 animate-spin" />}
          Watch (3h)
        </button>
        <button
          type="button"
          data-testid="slack-composer-watch-ongoing"
          disabled={Boolean(busy)}
          onClick={() => void start('ongoing')}
          className="inline-flex items-center gap-1 rounded-md border border-primary/40 bg-background px-2 py-0.5 text-[11.5px] font-medium text-primary hover:bg-primary/10 disabled:opacity-50"
        >
          {busy === 'ongoing' && <Loader2 aria-hidden="true" className="h-3 w-3 animate-spin" />}
          Keep watching
        </button>
        <button
          type="button"
          data-testid="slack-composer-dismiss"
          disabled={Boolean(busy)}
          onClick={() => setDismissedUrl(parsed.url)}
          className="rounded-md px-1.5 py-0.5 text-[11px] text-muted-foreground hover:bg-muted hover:text-foreground"
        >
          Just send as text
        </button>
      </div>
      {error && <p role="alert" className="w-full text-[11px] text-destructive">{error}</p>}
    </div>
  )
}

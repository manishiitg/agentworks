import axios from 'axios'
import { ExternalLink, Loader2, MessageSquare, Plus } from 'lucide-react'
import { useMemo, useState } from 'react'
import { conditionTriggersApi, type ConditionTrigger } from '../../api/conditionTriggers'
import { useProductSurfaceStore } from '../../stores/useProductSurfaceStore'
import { setWorkspaceViewTarget } from '../../hooks/useWorkspaceViewTarget'
import {
  extractFirstSlackArchiveUrl,
  replyWaitDeliveredCount,
  slackWaitRemaining,
  slackWaitStatus,
  slackWaitWhere,
  type ParsedSlackUrl,
} from '../../utils/slackWaits'

export const WATCH_SLACK_CHAT_PROMPT =
  'Watch a Slack DM, channel, or thread for me. Ask me which Slack conversation or link to watch, what you should do when new messages arrive, how long to keep watching (for example 3 hours, 1 day, 7 days, or ongoing), and whether to reply on Slack by itself — then set up the Slack watch using the automations tool (reply_wait source=slack, putting my instructions in target.message).'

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

/**
 * Compact active Slack watches panel shown when clicking the live header Slack pill (#5963, #5985).
 * Starting a new watch hands off directly to the chat agent so the person can say what to do.
 */
export function ActiveSlackWatchList({
  projectId,
  activeWaits,
  onChanged,
  onAskWatchSlack,
  onClose,
}: {
  projectId: string
  activeWaits: ConditionTrigger[]
  onChanged?: () => void
  onAskWatchSlack?: () => void
  onClose?: () => void
}) {
  const slackWaits = useMemo(
    () => activeWaits.filter(w => w.reply_wait?.source === 'slack' && w.enabled && !w.completed_at),
    [activeWaits],
  )
  const [busyId, setBusyId] = useState('')
  const [actionError, setActionError] = useState('')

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

  return (
    <div className="space-y-2 text-xs" data-testid="active-slack-watch-list">
      {slackWaits.length === 0 ? (
        <p className="text-muted-foreground">Not watching any Slack conversations right now.</p>
      ) : (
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
                data-testid="slack-active-watch-card"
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

      {onAskWatchSlack && (
        <button
          type="button"
          data-testid="active-slack-watch-add"
          onClick={() => { onClose?.(); onAskWatchSlack() }}
          className="inline-flex items-center gap-1.5 rounded-md px-1.5 py-1 text-xs font-medium text-primary hover:bg-primary/10"
        >
          <Plus aria-hidden="true" className="h-3.5 w-3.5" />
          Ask this agent to watch another Slack DM or thread
        </button>
      )}

      {actionError && <p role="alert" className="text-[11.5px] text-destructive">{actionError}</p>}
    </div>
  )
}

/**
 * Smart 1-click strip shown above the composer when the person pastes a Slack archive URL (#5963, #5985).
 * Parses the URL purely client-side with zero picker API calls.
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
  const [busy, setBusy] = useState<'' | '3h' | 'ongoing'>('')
  const [error, setError] = useState('')

  if (!parsed || parsed.url === dismissedUrl) return null

  const label = parsed.isDirect ? 'Slack DM' : parsed.threadTs ? 'Slack thread' : 'Slack channel'

  const start = async (mode: '3h' | 'ongoing') => {
    setBusy(mode)
    setError('')
    try {
      await conditionTriggersApi.watchSlack(projectId, {
        sessionId,
        target: {
          channel_id: parsed.channelId,
          thread_ts: parsed.threadTs,
          link: parsed.url,
        },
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

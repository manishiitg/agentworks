import axios from 'axios'
import { ChevronDown, ChevronRight, ExternalLink, Loader2, MessageSquare, Plus, SlidersHorizontal } from 'lucide-react'
import { useMemo, useState } from 'react'
import { conditionTriggersApi, type ConditionTrigger, type ReplyWaitMode } from '../../api/conditionTriggers'
import { useProductSurfaceStore } from '../../stores/useProductSurfaceStore'
import { setWorkspaceViewTarget } from '../../hooks/useWorkspaceViewTarget'
import {
  effectiveReplyMode,
  extractFirstSlackArchiveUrl,
  isManageableSlackWait,
  replyModeDescription,
  replyModeLabel,
  replyWaitDeliveredCount,
  slackWaitRemaining,
  slackWaitShortLabel,
  slackWaitStatus,
  slackWaitWhere,
  type ParsedSlackUrl,
} from '../../utils/slackWaits'

export const WATCH_SLACK_CHAT_PROMPT =
  'Watch one or more Slack channels, group DMs, DMs, or threads for me. Ask me which conversations or links to watch, what reply mode to use (Observe only, Draft & ask me, Auto-safe, or Auto-full), any wake filters (only @mentions, skip bots/me), and any custom rule — then create the Slack watches using the automations tool (reply_wait source=slack with reply_mode, skip_bots, skip_self, mentions_only, custom_rule, and my instructions in target.message).'

export const WATCH_UPDATES_CHAT_PROMPT =
  'Watch for updates from a connected app (Slack channels/DMs/threads, Gmail/email, GitHub PRs or issues, Google Docs, Linear, Notion, or another source). Ask me what to watch, what reply mode to use (Observe only, Draft & ask me, Auto-safe, or Auto-full), any wake filters, and any custom rule — then create the Watcher using the automations tool.'

export const SLACK_WATCH_DURATIONS = [
  { id: '3h', label: '3h', seconds: 3 * 3600, ongoing: false },
  { id: '1d', label: '1d', seconds: 24 * 3600, ongoing: false },
  { id: '7d', label: '7d', seconds: 7 * 24 * 3600, ongoing: false },
  { id: 'ongoing', label: 'Keep watching', seconds: 0, ongoing: true },
] as const

const REPLY_MODES: ReplyWaitMode[] = ['observe', 'draft', 'safe', 'full']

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

function modeBadgeClass(mode: ReplyWaitMode): string {
  switch (mode) {
    case 'observe': return 'bg-muted text-muted-foreground'
    case 'draft': return 'bg-primary/10 text-primary'
    case 'safe': return 'bg-emerald-500/10 text-emerald-700 dark:text-emerald-300'
    case 'full': return 'bg-amber-500/15 text-amber-700 dark:text-amber-300'
  }
}

interface SlackChannelGroup {
  targetId: string
  label: string
  waits: ConditionTrigger[]
  hasWholeChannel: boolean
  primary: ConditionTrigger
}

/** Group active Slack watches by channel/DM so 5 thread waits in #dev-qa collapse into one card (#6961). */
export function groupSlackWatches(waits: ConditionTrigger[]): SlackChannelGroup[] {
  const map = new Map<string, ConditionTrigger[]>()
  for (const w of waits) {
    const targetId = w.reply_wait?.target_id || w.id
    const list = map.get(targetId)
    if (list) list.push(w)
    else map.set(targetId, [w])
  }
  return Array.from(map.entries()).map(([targetId, list]) => {
    const whole = list.find(w => !w.reply_wait?.thread_id)
    const primary = whole ?? list[0]
    const label = list.length > 1 ? slackWaitShortLabel(primary) : slackWaitWhere(primary.reply_wait?.label)
    return { targetId, label, waits: list, hasWholeChannel: Boolean(whole), primary }
  })
}

/**
 * Grouped active Slack watches panel shown when clicking the live header Slack pill (#5963, #5985, #6961).
 * Collapses multiple thread waits in the same channel, exposes 4 reply modes + pre-LLM filters + custom rule,
 * and offers 1-click promotion to a whole-channel watch.
 */
export function ActiveSlackWatchList({
  projectId,
  sessionId,
  activeWaits,
  onChanged,
  onAskWatchSlack,
  onClose,
}: {
  projectId: string
  sessionId?: string
  activeWaits: ConditionTrigger[]
  onChanged?: () => void
  onAskWatchSlack?: () => void
  onClose?: () => void
}) {
  const slackWaits = useMemo(
    () => activeWaits.filter(w => isManageableSlackWait(w)),
    [activeWaits],
  )
  const groups = useMemo(() => groupSlackWatches(slackWaits), [slackWaits])
  const activeCount = useMemo(() => slackWaits.filter(w => w.enabled).length, [slackWaits])
  const pausedCount = slackWaits.length - activeCount
  const [busyKey, setBusyKey] = useState('')
  const [actionError, setActionError] = useState('')
  const [editingTarget, setEditingTarget] = useState('')
  const [expandedThreads, setExpandedThreads] = useState<Record<string, boolean>>({})
  const [ruleDrafts, setRuleDrafts] = useState<Record<string, string>>({})

  const runBusy = async (key: string, fn: () => Promise<void>) => {
    setBusyKey(key)
    setActionError('')
    try {
      await fn()
      onChanged?.()
    } catch (err) {
      setActionError(formatError(err, 'Could not update Slack watch.'))
    } finally {
      setBusyKey('')
    }
  }

  const updateGroup = (group: SlackChannelGroup, buildPatch: (wait: ConditionTrigger) => Record<string, unknown>) =>
    runBusy(group.targetId, async () => {
      for (const wait of group.waits) {
        await conditionTriggersApi.manage(projectId, 'update', wait.id, buildPatch(wait), wait.revision, 'work')
      }
    })

  const setGroupEnabled = (group: SlackChannelGroup, enabled: boolean) =>
    runBusy(group.targetId, async () => {
      for (const wait of group.waits) {
        if (wait.enabled !== enabled) {
          await conditionTriggersApi.manage(projectId, 'update', wait.id, { enabled }, wait.revision, 'work')
        }
      }
    })

  const stopGroup = (group: SlackChannelGroup) =>
    runBusy(group.targetId, async () => {
      for (const wait of group.waits) {
        await conditionTriggersApi.manage(projectId, 'delete', wait.id, undefined, wait.revision, 'work')
      }
    })

  const setOneEnabled = (wait: ConditionTrigger, enabled: boolean) =>
    runBusy(wait.id, async () => {
      await conditionTriggersApi.manage(projectId, 'update', wait.id, { enabled }, wait.revision, 'work')
    })

  const stopOne = (wait: ConditionTrigger) =>
    runBusy(wait.id, async () => {
      await conditionTriggersApi.manage(projectId, 'delete', wait.id, undefined, wait.revision, 'work')
    })

  const setAllEnabled = (enabled: boolean) =>
    runBusy('__all__', async () => {
      for (const wait of slackWaits) {
        if (wait.enabled !== enabled) {
          await conditionTriggersApi.manage(projectId, 'update', wait.id, { enabled }, wait.revision, 'work')
        }
      }
    })

  const stopAll = () =>
    runBusy('__all__', async () => {
      for (const wait of slackWaits) {
        await conditionTriggersApi.manage(projectId, 'delete', wait.id, undefined, wait.revision, 'work')
      }
    })

  const changeGroupDuration = (group: SlackChannelGroup, nextId: DurationId) => {
    const preset = SLACK_WATCH_DURATIONS.find(d => d.id === nextId) ?? SLACK_WATCH_DURATIONS[0]
    const expiresAt = preset.ongoing ? 0 : Math.floor(Date.now() / 1000) + preset.seconds
    return updateGroup(group, wait => ({
      reply_wait: { ...wait.reply_wait!, ongoing: preset.ongoing, expires_at: expiresAt },
    }))
  }

  const changeGroupMode = (group: SlackChannelGroup, mode: ReplyWaitMode) =>
    updateGroup(group, wait => ({
      reply_wait: {
        ...wait.reply_wait!,
        reply_mode: mode,
        auto_reply: mode === 'safe' || mode === 'full',
      },
    }))

  const toggleGroupFilter = (group: SlackChannelGroup, field: 'mentions_only' | 'skip_bots_self' | 'reactions_allowed') => {
    const rw = group.primary.reply_wait!
    const mode = effectiveReplyMode(rw)
    const reactionsNow = rw.reactions_allowed ?? (mode === 'safe' || mode === 'full')
    return updateGroup(group, wait => {
      const cur = wait.reply_wait!
      if (field === 'mentions_only') {
        return { reply_wait: { ...cur, mentions_only: !rw.mentions_only } }
      }
      if (field === 'skip_bots_self') {
        const next = !(rw.skip_bots || rw.skip_self)
        return { reply_wait: { ...cur, skip_bots: next, skip_self: next } }
      }
      return { reply_wait: { ...cur, reactions_allowed: !reactionsNow } }
    })
  }

  const saveCustomRule = (group: SlackChannelGroup, value: string) => {
    const trimmed = value.trim()
    if (trimmed === (group.primary.reply_wait?.custom_rule || '')) return
    return updateGroup(group, wait => ({
      reply_wait: { ...wait.reply_wait!, custom_rule: trimmed },
    }))
  }

  const promoteToWholeChannel = (group: SlackChannelGroup) => {
    const rw = group.primary.reply_wait!
    const effSession = sessionId || rw.session_id
    const mode = effectiveReplyMode(rw)
    return runBusy(`promote:${group.targetId}`, async () => {
      await conditionTriggersApi.watchSlack(projectId, {
        sessionId: effSession,
        connectionId: rw.connection_id,
        ongoing: true,
        replyMode: mode,
        autoReply: mode === 'safe' || mode === 'full',
        skipBots: rw.skip_bots,
        skipSelf: rw.skip_self,
        mentionsOnly: rw.mentions_only,
        reactionsAllowed: rw.reactions_allowed,
        customRule: rw.custom_rule,
        target: {
          channel_id: group.targetId,
          label: rw.label || group.label,
        },
      })
      for (const wait of group.waits) {
        if (wait.reply_wait?.thread_id) {
          await conditionTriggersApi.manage(projectId, 'delete', wait.id, undefined, wait.revision, 'work')
        }
      }
    })
  }

  return (
    <div className="space-y-2 text-xs" data-testid="active-slack-watch-list">
      {slackWaits.length > 1 && (
        <div className="flex items-center justify-between gap-2 text-[11px] text-muted-foreground">
          <span>
            {pausedCount === 0
              ? `${groups.length} ${groups.length === 1 ? 'conversation' : 'conversations'} (${slackWaits.length} watches)`
              : activeCount === 0
                ? `${groups.length} ${groups.length === 1 ? 'conversation' : 'conversations'} (all paused)`
                : `${activeCount} active · ${pausedCount} paused`}
          </span>
          <div className="flex items-center gap-1">
            {activeCount > 0 ? (
              <button
                type="button"
                data-testid="slack-watch-pause-all"
                disabled={busyKey !== ''}
                onClick={() => void setAllEnabled(false)}
                className="rounded px-1.5 py-0.5 text-[11px] text-muted-foreground hover:bg-muted hover:text-foreground disabled:opacity-50"
              >
                Pause all
              </button>
            ) : (
              <button
                type="button"
                data-testid="slack-watch-resume-all"
                disabled={busyKey !== ''}
                onClick={() => void setAllEnabled(true)}
                className="rounded px-1.5 py-0.5 text-[11px] font-medium text-primary hover:bg-primary/10 disabled:opacity-50"
              >
                Resume all
              </button>
            )}
            <button
              type="button"
              data-testid="slack-watch-stop-all"
              disabled={busyKey !== ''}
              onClick={() => void stopAll()}
              className="rounded px-1.5 py-0.5 text-[11px] text-muted-foreground hover:bg-muted hover:text-destructive disabled:opacity-50"
            >
              Remove all
            </button>
          </div>
        </div>
      )}

      {groups.length === 0 ? (
        <p className="text-muted-foreground">Not watching any Slack conversations right now.</p>
      ) : (
        <div className="space-y-1.5" aria-label="Active Slack watches">
          {groups.map(group => {
            const primary = group.primary
            const rw = primary.reply_wait!
            const groupEnabledCount = group.waits.filter(w => w.enabled).length
            const groupActive = groupEnabledCount > 0
            const groupPaused = !groupActive
            const groupMixedPaused = groupActive && groupEnabledCount < group.waits.length
            const status = groupActive && group.waits.some(w => w.enabled && slackWaitStatus(w) === 'error') ? 'error' : slackWaitStatus(primary)
            const totalReplies = group.waits.reduce((sum, w) => sum + replyWaitDeliveredCount(w), 0)
            const isOngoing = Boolean(rw.ongoing)
            const mode = effectiveReplyMode(rw)
            const busy = busyKey !== '' && (busyKey === group.targetId || busyKey === '__all__' || busyKey === `promote:${group.targetId}` || group.waits.some(w => w.id === busyKey))
            const isEditing = editingTarget === group.targetId
            const threadCount = group.waits.filter(w => Boolean(w.reply_wait?.thread_id)).length
            const canPromote = !group.hasWholeChannel && threadCount >= 2 && (group.targetId.startsWith('C') || group.targetId.startsWith('G'))
            const isExpanded = Boolean(expandedThreads[group.targetId])
            const skipBotsSelf = Boolean(rw.skip_bots || rw.skip_self)
            const reactionsOn = rw.reactions_allowed ?? (mode === 'safe' || mode === 'full')
            const ruleValue = ruleDrafts[group.targetId] ?? (rw.custom_rule || '')
            const detailSummary = group.waits.length > 1
              ? `${group.waits.length} threads`
              : isOngoing
                ? (totalReplies > 0 ? `Keep watching · ${totalReplies}` : 'Keep watching')
                : (totalReplies > 0 ? `${totalReplies} so far` : `Up to ${slackWaitRemaining(rw.expires_at)}`)

            return (
              <div
                key={group.targetId}
                data-testid="slack-active-watch-card"
                data-paused={groupPaused ? 'true' : 'false'}
                className={`rounded-lg border border-border p-2 space-y-1.5 ${groupPaused ? 'bg-muted/40' : 'bg-background'}`}
              >
                <div className="flex items-center gap-1.5 min-w-0">
                  <span
                    className={`h-1.5 w-1.5 shrink-0 rounded-full ${groupPaused ? 'bg-muted-foreground/50' : status === 'error' ? 'bg-destructive' : isOngoing ? 'bg-emerald-500' : 'bg-primary animate-pulse'}`}
                    aria-hidden="true"
                  />
                  {rw.link && group.waits.length === 1 ? (
                    <a
                      href={rw.link}
                      target="_blank"
                      rel="noreferrer"
                      className={`min-w-0 flex-1 truncate font-medium hover:underline inline-flex items-center gap-1 ${groupPaused ? 'text-muted-foreground' : 'text-foreground'}`}
                      title={group.label}
                    >
                      <span className="truncate">{group.label}</span>
                      <ExternalLink aria-hidden="true" className="h-3 w-3 shrink-0 opacity-60" />
                    </a>
                  ) : (
                    <span className={`min-w-0 flex-1 truncate font-medium ${groupPaused ? 'text-muted-foreground' : 'text-foreground'}`} title={group.label}>{group.label}</span>
                  )}
                  <span data-testid="slack-watch-mode-badge" className={`shrink-0 rounded-full px-1.5 py-0.5 text-[10.5px] font-medium ${modeBadgeClass(mode)} ${groupPaused ? 'opacity-70' : ''}`}>
                    {replyModeLabel(mode)}
                  </span>
                  <button
                    type="button"
                    data-testid="slack-watch-rules-toggle"
                    disabled={busy}
                    onClick={() => setEditingTarget(cur => (cur === group.targetId ? '' : group.targetId))}
                    className={`inline-flex shrink-0 items-center gap-1 rounded px-1.5 py-0.5 text-[11px] hover:bg-muted disabled:opacity-50 ${isEditing ? 'bg-muted text-foreground font-medium' : 'text-muted-foreground hover:text-foreground'}`}
                  >
                    <SlidersHorizontal aria-hidden="true" className="h-3 w-3" />
                    {isEditing ? 'Done' : 'Rules'}
                  </button>
                  {groupPaused ? (
                    <button
                      type="button"
                      data-testid="slack-watch-resume"
                      disabled={busy}
                      onClick={() => void setGroupEnabled(group, true)}
                      className="shrink-0 rounded px-1.5 py-0.5 text-[11px] font-medium text-primary hover:bg-primary/10 disabled:opacity-50"
                    >
                      Resume
                    </button>
                  ) : (
                    <button
                      type="button"
                      data-testid="slack-watch-pause"
                      disabled={busy}
                      onClick={() => void setGroupEnabled(group, false)}
                      className="shrink-0 rounded px-1.5 py-0.5 text-[11px] text-muted-foreground hover:bg-muted hover:text-foreground disabled:opacity-50"
                    >
                      Pause
                    </button>
                  )}
                  <button
                    type="button"
                    data-testid="slack-watch-stop"
                    disabled={busy}
                    onClick={() => void stopGroup(group)}
                    className="shrink-0 rounded px-1.5 py-0.5 text-[11px] text-muted-foreground hover:bg-muted hover:text-destructive disabled:opacity-50"
                  >
                    Remove
                  </button>
                </div>

                <div className="flex flex-wrap items-center gap-x-2 gap-y-1 text-[11px] text-muted-foreground">
                  <span>
                    {groupPaused
                      ? `Paused · ${detailSummary}`
                      : status === 'error'
                        ? 'Can’t read Slack'
                        : groupMixedPaused
                          ? `${groupEnabledCount} active · ${group.waits.length - groupEnabledCount} paused`
                          : detailSummary}
                  </span>
                  {(rw.mentions_only || skipBotsSelf) && (
                    <span>· {[rw.mentions_only ? '@mentions' : '', skipBotsSelf ? 'skip bots/me' : ''].filter(Boolean).join(', ')}</span>
                  )}
                  {group.waits.length > 1 && (
                    <button
                      type="button"
                      data-testid="slack-watch-expand-threads"
                      onClick={() => setExpandedThreads(prev => ({ ...prev, [group.targetId]: !prev[group.targetId] }))}
                      className="ml-auto inline-flex items-center gap-0.5 text-primary hover:underline"
                    >
                      {isExpanded ? <ChevronDown aria-hidden="true" className="h-3 w-3" /> : <ChevronRight aria-hidden="true" className="h-3 w-3" />}
                      {isExpanded ? 'Hide threads' : `Show ${group.waits.length} threads`}
                    </button>
                  )}
                </div>

                {group.waits.length === 1 && rw.preview && (
                  <p className="truncate text-[11px] text-muted-foreground" title={rw.preview}>{rw.preview}</p>
                )}

                {canPromote && (
                  <div className="flex flex-wrap items-center justify-between gap-2 rounded-md border border-dashed border-primary/40 bg-primary/5 px-2 py-1.5 text-[11px]">
                    <span className="text-foreground"><strong>{threadCount} separate threads</strong> in {group.label}</span>
                    <button
                      type="button"
                      data-testid="slack-watch-promote-channel"
                      disabled={busy}
                      onClick={() => void promoteToWholeChannel(group)}
                      className="rounded-md bg-primary px-2 py-0.5 text-[11px] font-medium text-primary-foreground hover:bg-primary/90 disabled:opacity-50"
                    >
                      Watch whole {group.label} instead
                    </button>
                  </div>
                )}

                {group.waits.length > 1 && isExpanded && (
                  <div className="space-y-1 border-t border-border pt-1.5" data-testid="slack-watch-thread-list">
                    {group.waits.map(item => {
                      const itemRw = item.reply_wait!
                      const itemPaused = !item.enabled
                      return (
                        <div key={item.id} className="flex items-center gap-1.5 text-[11px] text-muted-foreground">
                          <span className="min-w-0 flex-1 truncate" title={itemRw.preview || itemRw.thread_id}>
                            {itemRw.preview || (itemRw.thread_id ? `Thread ${itemRw.thread_id}` : 'Channel watch')}
                          </span>
                          <span className="shrink-0 text-[10.5px]">
                            {itemPaused ? 'Paused' : itemRw.ongoing ? 'Ongoing' : `Up to ${slackWaitRemaining(itemRw.expires_at)}`}
                          </span>
                          {itemPaused ? (
                            <button
                              type="button"
                              data-testid="slack-watch-thread-resume"
                              disabled={busy}
                              onClick={() => void setOneEnabled(item, true)}
                              className="shrink-0 rounded px-1 py-0.5 text-[10.5px] font-medium text-primary hover:bg-primary/10 disabled:opacity-50"
                            >
                              Resume
                            </button>
                          ) : (
                            <button
                              type="button"
                              data-testid="slack-watch-thread-pause"
                              disabled={busy}
                              onClick={() => void setOneEnabled(item, false)}
                              className="shrink-0 rounded px-1 py-0.5 text-[10.5px] hover:bg-muted hover:text-foreground disabled:opacity-50"
                            >
                              Pause
                            </button>
                          )}
                          <button
                            type="button"
                            data-testid="slack-watch-thread-stop"
                            disabled={busy}
                            onClick={() => void stopOne(item)}
                            className="shrink-0 rounded px-1 py-0.5 text-[10.5px] hover:bg-muted hover:text-destructive disabled:opacity-50"
                          >
                            Remove
                          </button>
                        </div>
                      )
                    })}
                  </div>
                )}

                {status === 'error' ? (
                  <p className="text-[11px] text-destructive">
                    Can’t read Slack right now.{' '}
                    <button type="button" className="underline" onClick={() => { openSlackConnections(); onClose?.() }}>Reconnect in Connections</button>
                  </p>
                ) : isEditing && (
                  <div className="space-y-2 border-t border-border pt-2" data-testid="slack-watch-rules-drawer">
                    <div className="space-y-1">
                      <p className="text-[11px] font-medium text-foreground">Reply mode</p>
                      <div className="grid grid-cols-4 gap-1" role="group" aria-label="Reply mode">
                        {REPLY_MODES.map(m => {
                          const active = mode === m
                          return (
                            <button
                              key={m}
                              type="button"
                              data-testid={`slack-watch-mode-${m}`}
                              disabled={busy}
                              onClick={() => void changeGroupMode(group, m)}
                              className={`rounded border px-1 py-1 text-[10.5px] transition-colors disabled:opacity-50 ${active ? 'border-primary bg-primary/10 text-primary font-medium' : 'border-border bg-card text-muted-foreground hover:bg-muted hover:text-foreground'}`}
                            >
                              {replyModeLabel(m)}
                            </button>
                          )
                        })}
                      </div>
                      <p className="text-[10.5px] text-muted-foreground">{replyModeDescription(mode)}</p>
                    </div>

                    <div className="space-y-1">
                      <p className="text-[11px] font-medium text-foreground">Wake filters (checked before waking agent)</p>
                      <div className="flex flex-wrap gap-1">
                        <button
                          type="button"
                          data-testid="slack-watch-filter-mentions"
                          disabled={busy}
                          onClick={() => void toggleGroupFilter(group, 'mentions_only')}
                          className={`rounded-full border px-2 py-0.5 text-[10.5px] transition-colors disabled:opacity-50 ${rw.mentions_only ? 'border-primary/50 bg-primary/10 text-primary font-medium' : 'border-border bg-card text-muted-foreground hover:bg-muted'}`}
                        >
                          {rw.mentions_only ? '✓ ' : ''}Only @mentions
                        </button>
                        <button
                          type="button"
                          data-testid="slack-watch-filter-skip-bots"
                          disabled={busy}
                          onClick={() => void toggleGroupFilter(group, 'skip_bots_self')}
                          className={`rounded-full border px-2 py-0.5 text-[10.5px] transition-colors disabled:opacity-50 ${skipBotsSelf ? 'border-primary/50 bg-primary/10 text-primary font-medium' : 'border-border bg-card text-muted-foreground hover:bg-muted'}`}
                        >
                          {skipBotsSelf ? '✓ ' : ''}Skip bots &amp; my posts
                        </button>
                        <button
                          type="button"
                          data-testid="slack-watch-filter-reactions"
                          disabled={busy}
                          onClick={() => void toggleGroupFilter(group, 'reactions_allowed')}
                          className={`rounded-full border px-2 py-0.5 text-[10.5px] transition-colors disabled:opacity-50 ${reactionsOn ? 'border-primary/50 bg-primary/10 text-primary font-medium' : 'border-border bg-card text-muted-foreground hover:bg-muted'}`}
                        >
                          {reactionsOn ? '✓ ' : ''}Allow emoji reactions
                        </button>
                      </div>
                    </div>

                    <div className="space-y-1">
                      <p className="text-[11px] font-medium text-foreground">Custom rule (optional)</p>
                      <input
                        type="text"
                        data-testid="slack-watch-custom-rule"
                        value={ruleValue}
                        disabled={busy}
                        maxLength={400}
                        placeholder="e.g. Answer QA status only; never commit to release dates"
                        onChange={e => setRuleDrafts(prev => ({ ...prev, [group.targetId]: e.target.value }))}
                        onBlur={() => void saveCustomRule(group, ruleValue)}
                        onKeyDown={e => { if (e.key === 'Enter') { e.currentTarget.blur() } }}
                        className="w-full rounded-md border border-border bg-card px-2 py-1 text-[11px] text-foreground placeholder:text-muted-foreground focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"
                      />
                    </div>

                    <div className="flex flex-wrap items-center gap-1 pt-0.5" role="group" aria-label="Watch duration">
                      {SLACK_WATCH_DURATIONS.map(preset => {
                        const active = preset.ongoing ? isOngoing : false
                        return (
                          <button
                            key={preset.id}
                            type="button"
                            disabled={busy}
                            onClick={() => void changeGroupDuration(group, preset.id)}
                            className={`rounded border px-1.5 py-0.5 text-[10.5px] transition-colors disabled:opacity-50 ${active ? 'border-primary bg-primary/10 text-primary font-medium' : 'border-border bg-card text-muted-foreground hover:bg-muted hover:text-foreground'}`}
                          >
                            {preset.label}
                          </button>
                        )
                      })}
                    </div>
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
          Watch more Slack channels, DMs, or group DMs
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

  const start = async (ongoing: boolean) => {
    setBusy(ongoing ? 'ongoing' : '3h')
    setError('')
    try {
      await conditionTriggersApi.watchSlack(projectId, {
        sessionId,
        ongoing,
        durationSeconds: ongoing ? undefined : 3 * 3600,
        target: {
          channel_id: parsed.channelId,
          ...(parsed.threadTs ? { thread_ts: parsed.threadTs } : {}),
          link: parsed.url,
        },
      })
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
      className="mb-1.5 flex flex-wrap items-center gap-2 rounded-lg border border-border bg-muted/50 px-2.5 py-1.5 text-xs"
    >
      <span className="inline-flex items-center gap-1.5 text-foreground font-medium">
        <MessageSquare aria-hidden="true" className="h-3.5 w-3.5 text-primary" />
        Watch this {label} in this chat?
      </span>
      <button
        type="button"
        data-testid="slack-composer-watch-3h"
        disabled={busy !== ''}
        onClick={() => void start(false)}
        className="inline-flex items-center gap-1 rounded-md border border-border bg-background px-2 py-0.5 text-xs font-medium text-foreground hover:bg-muted disabled:opacity-50"
      >
        {busy === '3h' && <Loader2 aria-hidden="true" className="h-3 w-3 animate-spin" />}
        Watch 3h
      </button>
      <button
        type="button"
        data-testid="slack-composer-watch-ongoing"
        disabled={busy !== ''}
        onClick={() => void start(true)}
        className="inline-flex items-center gap-1 rounded-md bg-primary px-2 py-0.5 text-xs font-medium text-primary-foreground hover:bg-primary/90 disabled:opacity-50"
      >
        {busy === 'ongoing' && <Loader2 aria-hidden="true" className="h-3 w-3 animate-spin" />}
        Keep watching
      </button>
      <button
        type="button"
        disabled={busy !== ''}
        onClick={() => setDismissedUrl(parsed.url)}
        className="ml-auto rounded px-1.5 py-0.5 text-[11px] text-muted-foreground hover:bg-muted hover:text-foreground"
      >
        Dismiss
      </button>
      {error && <p role="alert" className="w-full text-[11px] text-destructive">{error}</p>}
    </div>
  )
}

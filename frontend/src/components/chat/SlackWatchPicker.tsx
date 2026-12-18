import axios from 'axios'
import { ChevronDown, ChevronRight, CircleDot, ExternalLink, GitPullRequest, Loader2, Mail, MessageSquare, Plus, SlidersHorizontal, Sparkles, Zap } from 'lucide-react'
import { useMemo, useState } from 'react'
import { conditionTriggersApi, type ConditionGitHubPRMode, type ConditionTrigger, type ReplyWaitMode } from '../../api/conditionTriggers'
import { useProductSurfaceStore } from '../../stores/useProductSurfaceStore'
import { setWorkspaceViewTarget } from '../../hooks/useWorkspaceViewTarget'
import {
  appWatchBadge,
  buildEditWatcherPrompt,
  buildFixWatcherPrompt,
  effectiveReplyMode,
  extractFirstSlackArchiveUrl,
  githubPRModeDescription,
  githubPRModeLabel,
  isManageableSessionWatch,
  replyModeDescription,
  replyModeLabel,
  replyWaitDeliveredCount,
  slackWaitRemaining,
  slackWaitShortLabel,
  slackWaitStatus,
  slackWaitWhere,
  watchNeedsReconnect,
  type ParsedSlackUrl,
} from '../../utils/slackWaits'

export const WATCH_SLACK_CHAT_PROMPT =
  'Watch one or more Slack channels, group DMs, DMs, or threads for me. Ask me which conversations or links to watch, what reply mode to use (Observe only, Draft & ask me, Auto-safe, or Auto-full), any wake filters (only @mentions, skip bots/me), and any custom rule — then create the Slack watches using the automations tool (reply_wait source=slack with reply_mode, skip_bots, skip_self, mentions_only, custom_rule, and my instructions in target.message).'

export const WATCH_GITHUB_CHAT_PROMPT =
  'Watch a GitHub pull request or issue for me. Ask me for the PR or issue link/number and what mode to use (for PRs: Checks, Deploy, Auto-fix, or Merge-ready; for issues: reply mode and wake filters) — then create the Watcher using the automations tool.'

export const WATCH_GOOGLE_APPS_CHAT_PROMPT =
  'Watch Google apps (Gmail, Google Docs, Sheets, or Slides) for updates for me. Ask me whether to watch incoming Gmail messages or specific Google Docs/Sheets/Slides links, what to look for, and what to do when something changes — then create the Watcher targeting this chat using the automations tool.'

export const WATCH_LINEAR_CHAT_PROMPT =
  'Watch Linear tickets, teams, or projects for updates for me. Ask me which Linear issue, team, or filter to watch and what to do when updates arrive — then create the Watcher targeting this chat using the automations tool.'

export const WATCH_NOTION_CHAT_PROMPT =
  'Watch Notion pages or databases for updates for me. Ask me which Notion page/database link to watch and what changes should wake this chat — then create the Watcher targeting this chat using the automations tool.'

export const WATCH_UPDATES_CHAT_PROMPT =
  'Watch for updates from a connected app (Slack channels/DMs/threads, Gmail/Google Docs/Sheets/Slides, GitHub PRs or issues, Linear, Notion, or another source). Ask me what to watch, what reply mode to use (Observe only, Draft & ask me, Auto-safe, or Auto-full), any wake filters, and any custom rule — then create the Watcher using the automations tool.'

export const SLACK_WATCH_DURATIONS = [
  { id: '3h', label: '3h', seconds: 3 * 3600, ongoing: false },
  { id: '1d', label: '1d', seconds: 24 * 3600, ongoing: false },
  { id: '7d', label: '7d', seconds: 7 * 24 * 3600, ongoing: false },
  { id: 'ongoing', label: 'Keep watching', seconds: 0, ongoing: true },
] as const

const REPLY_MODES: ReplyWaitMode[] = ['observe', 'draft', 'safe', 'full']
const PR_MODES: ConditionGitHubPRMode[] = ['checks', 'deployment', 'autofix', 'ready']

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

function openGitHubConnections() {
  setWorkspaceViewTarget('mcp', 'github')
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

function githubPRModeBadgeClass(mode?: ConditionGitHubPRMode | string): string {
  switch (mode) {
    case 'checks':
    case 'deployment':
      return 'bg-muted text-muted-foreground'
    case 'autofix':
      return 'bg-primary/10 text-primary'
    case 'ready':
    default:
      return 'bg-emerald-500/10 text-emerald-700 dark:text-emerald-300'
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
// The same agent help offered elsewhere ("Fix with agent"): opens the chat agent on this watcher to change anything
// the quick settings above don't cover.
function ChangeWithAgentButton({ onClick }: { onClick: () => void }) {
  return (
    <button
      type="button"
      data-testid="watch-change-with-agent"
      onClick={onClick}
      className="ml-auto inline-flex items-center gap-1 rounded-md bg-primary/10 px-1.5 py-0.5 text-[11px] font-medium text-primary hover:bg-primary/15"
    >
      <Sparkles aria-hidden="true" className="h-3 w-3" />
      Change with agent
    </button>
  )
}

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
  onAskWatchUpdates,
  onSendWatchPrompt,
  onClose,
}: {
  projectId: string
  sessionId?: string
  activeWaits: ConditionTrigger[]
  onChanged?: () => void
  onAskWatchSlack?: () => void
  onAskWatchUpdates?: () => void
  onSendWatchPrompt?: (prompt: string) => void
  onClose?: () => void
}) {
  const managedWatches = useMemo(
    () => activeWaits.filter(w => isManageableSessionWatch(w)),
    [activeWaits],
  )
  const slackWaits = useMemo(
    () => managedWatches.filter(w => w.reply_wait?.source === 'slack'),
    [managedWatches],
  )
  const githubPRWatches = useMemo(
    () => managedWatches.filter(w => Boolean(w.github_pr)),
    [managedWatches],
  )
  const githubIssueWatches = useMemo(
    () => managedWatches.filter(w => w.reply_wait?.source === 'github_issue'),
    [managedWatches],
  )
  const appWatches = useMemo(
    () => managedWatches.filter(w => !w.github_pr && w.reply_wait?.source !== 'slack' && w.reply_wait?.source !== 'github_issue'),
    [managedWatches],
  )
  const groups = useMemo(() => groupSlackWatches(slackWaits), [slackWaits])
  const hasNonSlack = githubPRWatches.length > 0 || githubIssueWatches.length > 0 || appWatches.length > 0
  const activeCount = useMemo(() => managedWatches.filter(w => w.enabled).length, [managedWatches])
  const pausedCount = managedWatches.length - activeCount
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
      setActionError(formatError(err, 'Could not update watch.'))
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

  const updateOne = (wait: ConditionTrigger, patch: Record<string, unknown>) =>
    runBusy(wait.id, async () => {
      await conditionTriggersApi.manage(projectId, 'update', wait.id, patch, wait.revision, 'work')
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
      for (const wait of managedWatches) {
        if (wait.enabled !== enabled) {
          await conditionTriggersApi.manage(projectId, 'update', wait.id, { enabled }, wait.revision, 'work')
        }
      }
    })

  const stopAll = () =>
    runBusy('__all__', async () => {
      for (const wait of managedWatches) {
        await conditionTriggersApi.manage(projectId, 'delete', wait.id, undefined, wait.revision, 'work')
      }
    })

  const changePRMode = (wait: ConditionTrigger, nextMode: ConditionGitHubPRMode) => {
    const pr = wait.github_pr
    if (!pr || (pr.mode || 'ready') === nextMode) return
    const effSession = sessionId || pr.session_id || ''
    return runBusy(wait.id, async () => {
      if (!effSession) throw new Error('Open the originating chat to change this PR watch mode.')
      await conditionTriggersApi.watchPR(
        projectId,
        effSession,
        { repository: pr.repository, number: pr.number, worktree: pr.worktree || undefined },
        nextMode,
      )
      await conditionTriggersApi.manage(projectId, 'delete', wait.id, undefined, wait.revision, 'work')
      setEditingTarget('')
    })
  }

  const changeIssueDuration = (wait: ConditionTrigger, nextId: DurationId) => {
    const preset = SLACK_WATCH_DURATIONS.find(d => d.id === nextId) ?? SLACK_WATCH_DURATIONS[0]
    const expiresAt = preset.ongoing ? 0 : Math.floor(Date.now() / 1000) + preset.seconds
    return updateOne(wait, {
      reply_wait: { ...wait.reply_wait!, ongoing: preset.ongoing, expires_at: expiresAt },
    })
  }

  const changeIssueMode = (wait: ConditionTrigger, mode: ReplyWaitMode) =>
    updateOne(wait, {
      reply_wait: {
        ...wait.reply_wait!,
        reply_mode: mode,
        auto_reply: mode === 'safe' || mode === 'full',
      },
    })

  const toggleIssueFilter = (wait: ConditionTrigger, field: 'mentions_only' | 'skip_bots_self') => {
    const rw = wait.reply_wait!
    if (field === 'mentions_only') {
      return updateOne(wait, { reply_wait: { ...rw, mentions_only: !rw.mentions_only } })
    }
    const next = !(rw.skip_bots || rw.skip_self)
    return updateOne(wait, { reply_wait: { ...rw, skip_bots: next, skip_self: next } })
  }

  const saveIssueCustomRule = (wait: ConditionTrigger, value: string) => {
    const trimmed = value.trim()
    if (trimmed === (wait.reply_wait?.custom_rule || '')) return
    return updateOne(wait, { reply_wait: { ...wait.reply_wait!, custom_rule: trimmed } })
  }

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

  const canAddWatch = Boolean(onSendWatchPrompt || onAskWatchSlack || onAskWatchUpdates)
  const askSource = (prompt: string, fallback?: () => void) => {
    onClose?.()
    if (onSendWatchPrompt) onSendWatchPrompt(prompt)
    else if (fallback) fallback()
    else if (onAskWatchUpdates) onAskWatchUpdates()
    else onAskWatchSlack?.()
  }

  return (
    <div className="space-y-2 text-xs" data-testid="active-slack-watch-list">
      {managedWatches.length > 1 && (
        <div className="flex items-center justify-between gap-2 text-[11px] text-muted-foreground">
          <span>
            {pausedCount === 0
              ? !hasNonSlack
                ? `${groups.length} ${groups.length === 1 ? 'conversation' : 'conversations'} (${managedWatches.length} watches)`
                : `${managedWatches.length} watches`
              : activeCount === 0
                ? !hasNonSlack
                  ? `${groups.length} ${groups.length === 1 ? 'conversation' : 'conversations'} (all paused)`
                  : `${managedWatches.length} watches (all paused)`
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

      {managedWatches.length === 0 ? (
        <p className="text-muted-foreground">Not watching any conversations or app updates right now.</p>
      ) : (
        <div className="space-y-1.5" aria-label={hasNonSlack ? 'Active watches' : 'Active Slack watches'}>
          {groups.map(group => {
            const primary = group.primary
            const rw = primary.reply_wait!
            const groupEnabledCount = group.waits.filter(w => w.enabled).length
            const groupActive = groupEnabledCount > 0
            const groupPaused = !groupActive
            const groupMixedPaused = groupActive && groupEnabledCount < group.waits.length
            const status = groupActive && group.waits.some(w => w.enabled && slackWaitStatus(w) === 'error') ? 'error' : slackWaitStatus(primary)
            // Only a sign-in or permission error offers a reconnect; other failures say the next check retries (#8890).
            const needsReconnect = group.waits.some(watchNeedsReconnect)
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
                        ? (needsReconnect ? 'Can’t read Slack' : 'Last check failed')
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
                  <div className="flex flex-wrap items-center gap-x-2 gap-y-1 text-[11px] text-destructive">
                    <span>
                      {needsReconnect ? <>Can’t read Slack right now.{' '}
                        <button type="button" className="underline" onClick={() => { openSlackConnections(); onClose?.() }}>Reconnect in Connections</button></>
                        : 'The last check failed; the next check tries again.'}
                    </span>
                    {canAddWatch && (
                      <button
                        type="button"
                        data-testid="watch-fix-with-agent"
                        onClick={() => askSource(buildFixWatcherPrompt(group.waits.find(w => w.last_status === 'error') ?? primary))}
                        className="inline-flex items-center gap-1 rounded-md bg-primary/10 px-1.5 py-0.5 text-[11px] font-medium text-primary hover:bg-primary/15"
                      >
                        <Sparkles aria-hidden="true" className="h-3 w-3" />
                        Fix with agent
                      </button>
                    )}
                  </div>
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
                      {canAddWatch && <ChangeWithAgentButton onClick={() => askSource(buildEditWatcherPrompt(primary))} />}
                    </div>
                  </div>
                )}
              </div>
            )
          })}
          {githubPRWatches.map(item => {
            const pr = item.github_pr!
            const paused = !item.enabled
            const hasError = item.enabled && item.last_status === 'error'
            const prMode = (pr.mode || 'ready') as ConditionGitHubPRMode
            const prKey = `pr:${item.id}`
            const isEditing = editingTarget === prKey
            const busy = busyKey !== '' && (busyKey === item.id || busyKey === '__all__')
            const prUrl = `https://github.com/${pr.repository}/pull/${pr.number}`
            const prLabel = `${pr.repository} #${pr.number}`
            const detailSummary = prMode === 'ready'
              ? 'Until merge-ready'
              : prMode === 'autofix'
                ? 'Auto-fix'
                : prMode === 'deployment'
                  ? 'Deployment checks'
                  : 'CI checks'

            return (
              <div
                key={item.id}
                data-testid="github-pr-watch-card"
                data-paused={paused ? 'true' : 'false'}
                className={`rounded-lg border border-border p-2 space-y-1.5 ${paused ? 'bg-muted/40' : 'bg-background'}`}
              >
                <div className="flex items-center gap-1.5 min-w-0">
                  <span
                    className={`h-1.5 w-1.5 shrink-0 rounded-full ${paused ? 'bg-muted-foreground/50' : hasError ? 'bg-destructive' : 'bg-emerald-500'}`}
                    aria-hidden="true"
                  />
                  <GitPullRequest aria-hidden="true" className="h-3.5 w-3.5 shrink-0 text-muted-foreground" />
                  <a
                    href={prUrl}
                    target="_blank"
                    rel="noreferrer"
                    className={`min-w-0 flex-1 truncate font-medium hover:underline inline-flex items-center gap-1 ${paused ? 'text-muted-foreground' : 'text-foreground'}`}
                    title={prLabel}
                  >
                    <span className="truncate">{prLabel}</span>
                    <ExternalLink aria-hidden="true" className="h-3 w-3 shrink-0 opacity-60" />
                  </a>
                  <span data-testid="github-pr-mode-badge" className={`shrink-0 rounded-full px-1.5 py-0.5 text-[10.5px] font-medium ${githubPRModeBadgeClass(prMode)} ${paused ? 'opacity-70' : ''}`}>
                    {githubPRModeLabel(prMode)}
                  </span>
                  <button
                    type="button"
                    data-testid="github-pr-mode-toggle"
                    disabled={busy}
                    onClick={() => setEditingTarget(cur => (cur === prKey ? '' : prKey))}
                    className={`inline-flex shrink-0 items-center gap-1 rounded px-1.5 py-0.5 text-[11px] hover:bg-muted disabled:opacity-50 ${isEditing ? 'bg-muted text-foreground font-medium' : 'text-muted-foreground hover:text-foreground'}`}
                  >
                    <SlidersHorizontal aria-hidden="true" className="h-3 w-3" />
                    {isEditing ? 'Done' : 'Mode'}
                  </button>
                  {paused ? (
                    <button
                      type="button"
                      data-testid="github-pr-resume"
                      disabled={busy}
                      onClick={() => void setOneEnabled(item, true)}
                      className="shrink-0 rounded px-1.5 py-0.5 text-[11px] font-medium text-primary hover:bg-primary/10 disabled:opacity-50"
                    >
                      Resume
                    </button>
                  ) : (
                    <button
                      type="button"
                      data-testid="github-pr-pause"
                      disabled={busy}
                      onClick={() => void setOneEnabled(item, false)}
                      className="shrink-0 rounded px-1.5 py-0.5 text-[11px] text-muted-foreground hover:bg-muted hover:text-foreground disabled:opacity-50"
                    >
                      Pause
                    </button>
                  )}
                  <button
                    type="button"
                    data-testid="github-pr-remove"
                    disabled={busy}
                    onClick={() => void stopOne(item)}
                    className="shrink-0 rounded px-1.5 py-0.5 text-[11px] text-muted-foreground hover:bg-muted hover:text-destructive disabled:opacity-50"
                  >
                    Remove
                  </button>
                </div>

                <div className="flex flex-wrap items-center gap-x-2 gap-y-1 text-[11px] text-muted-foreground">
                  <span>
                    {paused ? `Paused · ${detailSummary}` : hasError ? (watchNeedsReconnect(item) ? 'Can’t read GitHub' : 'Last check failed') : `Watching · ${detailSummary}`}
                  </span>
                  {pr.worktree && <span className="truncate">· {pr.worktree}</span>}
                </div>

                {hasError ? (
                  <div className="flex flex-wrap items-center gap-x-2 gap-y-1 text-[11px] text-destructive">
                    <span>
                      {watchNeedsReconnect(item) ? <>Can’t read GitHub right now.{' '}
                        <button type="button" className="underline" onClick={() => { openGitHubConnections(); onClose?.() }}>Reconnect in Connections</button></>
                        : 'The last check failed; the next check tries again.'}
                    </span>
                    {canAddWatch && (
                      <button
                        type="button"
                        data-testid="watch-fix-with-agent"
                        onClick={() => askSource(buildFixWatcherPrompt(item))}
                        className="inline-flex items-center gap-1 rounded-md bg-primary/10 px-1.5 py-0.5 text-[11px] font-medium text-primary hover:bg-primary/15"
                      >
                        <Sparkles aria-hidden="true" className="h-3 w-3" />
                        Fix with agent
                      </button>
                    )}
                  </div>
                ) : isEditing && (
                  <div className="space-y-1.5 border-t border-border pt-2" data-testid="github-pr-mode-drawer">
                    <p className="text-[11px] font-medium text-foreground">PR watch mode</p>
                    <div className="grid grid-cols-4 gap-1" role="group" aria-label="PR watch mode">
                      {PR_MODES.map(m => {
                        const active = prMode === m
                        return (
                          <button
                            key={m}
                            type="button"
                            data-testid={`github-pr-mode-${m}`}
                            disabled={busy}
                            onClick={() => void changePRMode(item, m)}
                            className={`rounded border px-1 py-1 text-[10.5px] transition-colors disabled:opacity-50 ${active ? 'border-primary bg-primary/10 text-primary font-medium' : 'border-border bg-card text-muted-foreground hover:bg-muted hover:text-foreground'}`}
                          >
                            {githubPRModeLabel(m)}
                          </button>
                        )
                      })}
                    </div>
                    <p className="text-[10.5px] text-muted-foreground">{githubPRModeDescription(prMode)}</p>
                    <div className="flex justify-end">
                      {canAddWatch && <ChangeWithAgentButton onClick={() => askSource(buildEditWatcherPrompt(item))} />}
                    </div>
                  </div>
                )}
              </div>
            )
          })}

          {githubIssueWatches.map(item => {
            const rw = item.reply_wait!
            const paused = !item.enabled
            const hasError = item.enabled && item.last_status === 'error'
            const isOngoing = Boolean(rw.ongoing)
            const mode = effectiveReplyMode(rw)
            const totalReplies = replyWaitDeliveredCount(item)
            const issueKey = `issue:${item.id}`
            const isEditing = editingTarget === issueKey
            const busy = busyKey !== '' && (busyKey === item.id || busyKey === '__all__')
            const skipBotsSelf = Boolean(rw.skip_bots || rw.skip_self)
            const ruleValue = ruleDrafts[issueKey] ?? (rw.custom_rule || '')
            const label = rw.label || rw.target_id
            const detailSummary = isOngoing
              ? (totalReplies > 0 ? `Keep watching · ${totalReplies}` : 'Keep watching')
              : (totalReplies > 0 ? `${totalReplies} so far` : `Up to ${slackWaitRemaining(rw.expires_at)}`)

            return (
              <div
                key={item.id}
                data-testid="github-issue-watch-card"
                data-paused={paused ? 'true' : 'false'}
                className={`rounded-lg border border-border p-2 space-y-1.5 ${paused ? 'bg-muted/40' : 'bg-background'}`}
              >
                <div className="flex items-center gap-1.5 min-w-0">
                  <span
                    className={`h-1.5 w-1.5 shrink-0 rounded-full ${paused ? 'bg-muted-foreground/50' : hasError ? 'bg-destructive' : isOngoing ? 'bg-emerald-500' : 'bg-primary animate-pulse'}`}
                    aria-hidden="true"
                  />
                  <CircleDot aria-hidden="true" className="h-3.5 w-3.5 shrink-0 text-muted-foreground" />
                  {rw.link ? (
                    <a
                      href={rw.link}
                      target="_blank"
                      rel="noreferrer"
                      className={`min-w-0 flex-1 truncate font-medium hover:underline inline-flex items-center gap-1 ${paused ? 'text-muted-foreground' : 'text-foreground'}`}
                      title={label}
                    >
                      <span className="truncate">{label}</span>
                      <ExternalLink aria-hidden="true" className="h-3 w-3 shrink-0 opacity-60" />
                    </a>
                  ) : (
                    <span className={`min-w-0 flex-1 truncate font-medium ${paused ? 'text-muted-foreground' : 'text-foreground'}`} title={label}>{label}</span>
                  )}
                  <span data-testid="github-issue-mode-badge" className={`shrink-0 rounded-full px-1.5 py-0.5 text-[10.5px] font-medium ${modeBadgeClass(mode)} ${paused ? 'opacity-70' : ''}`}>
                    {replyModeLabel(mode)}
                  </span>
                  <button
                    type="button"
                    data-testid="github-issue-rules-toggle"
                    disabled={busy}
                    onClick={() => setEditingTarget(cur => (cur === issueKey ? '' : issueKey))}
                    className={`inline-flex shrink-0 items-center gap-1 rounded px-1.5 py-0.5 text-[11px] hover:bg-muted disabled:opacity-50 ${isEditing ? 'bg-muted text-foreground font-medium' : 'text-muted-foreground hover:text-foreground'}`}
                  >
                    <SlidersHorizontal aria-hidden="true" className="h-3 w-3" />
                    {isEditing ? 'Done' : 'Rules'}
                  </button>
                  {paused ? (
                    <button
                      type="button"
                      data-testid="github-issue-resume"
                      disabled={busy}
                      onClick={() => void setOneEnabled(item, true)}
                      className="shrink-0 rounded px-1.5 py-0.5 text-[11px] font-medium text-primary hover:bg-primary/10 disabled:opacity-50"
                    >
                      Resume
                    </button>
                  ) : (
                    <button
                      type="button"
                      data-testid="github-issue-pause"
                      disabled={busy}
                      onClick={() => void setOneEnabled(item, false)}
                      className="shrink-0 rounded px-1.5 py-0.5 text-[11px] text-muted-foreground hover:bg-muted hover:text-foreground disabled:opacity-50"
                    >
                      Pause
                    </button>
                  )}
                  <button
                    type="button"
                    data-testid="github-issue-remove"
                    disabled={busy}
                    onClick={() => void stopOne(item)}
                    className="shrink-0 rounded px-1.5 py-0.5 text-[11px] text-muted-foreground hover:bg-muted hover:text-destructive disabled:opacity-50"
                  >
                    Remove
                  </button>
                </div>

                <div className="flex flex-wrap items-center gap-x-2 gap-y-1 text-[11px] text-muted-foreground">
                  <span>{paused ? `Paused · ${detailSummary}` : hasError ? (watchNeedsReconnect(item) ? 'Can’t read GitHub' : 'Last check failed') : detailSummary}</span>
                  {(rw.mentions_only || skipBotsSelf) && (
                    <span>· {[rw.mentions_only ? '@mentions' : '', skipBotsSelf ? 'skip bots/me' : ''].filter(Boolean).join(', ')}</span>
                  )}
                </div>

                {hasError ? (
                  <div className="flex flex-wrap items-center gap-x-2 gap-y-1 text-[11px] text-destructive">
                    <span>
                      {watchNeedsReconnect(item) ? <>Can’t read GitHub right now.{' '}
                        <button type="button" className="underline" onClick={() => { openGitHubConnections(); onClose?.() }}>Reconnect in Connections</button></>
                        : 'The last check failed; the next check tries again.'}
                    </span>
                    {canAddWatch && (
                      <button
                        type="button"
                        data-testid="watch-fix-with-agent"
                        onClick={() => askSource(buildFixWatcherPrompt(item))}
                        className="inline-flex items-center gap-1 rounded-md bg-primary/10 px-1.5 py-0.5 text-[11px] font-medium text-primary hover:bg-primary/15"
                      >
                        <Sparkles aria-hidden="true" className="h-3 w-3" />
                        Fix with agent
                      </button>
                    )}
                  </div>
                ) : isEditing && (
                  <div className="space-y-2 border-t border-border pt-2" data-testid="github-issue-rules-drawer">
                    <div className="space-y-1">
                      <p className="text-[11px] font-medium text-foreground">Reply mode</p>
                      <div className="grid grid-cols-4 gap-1" role="group" aria-label="Reply mode">
                        {REPLY_MODES.map(m => {
                          const active = mode === m
                          return (
                            <button
                              key={m}
                              type="button"
                              data-testid={`github-issue-mode-${m}`}
                              disabled={busy}
                              onClick={() => void changeIssueMode(item, m)}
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
                          data-testid="github-issue-filter-mentions"
                          disabled={busy}
                          onClick={() => void toggleIssueFilter(item, 'mentions_only')}
                          className={`rounded-full border px-2 py-0.5 text-[10.5px] transition-colors disabled:opacity-50 ${rw.mentions_only ? 'border-primary/50 bg-primary/10 text-primary font-medium' : 'border-border bg-card text-muted-foreground hover:bg-muted'}`}
                        >
                          {rw.mentions_only ? '✓ ' : ''}Only @mentions
                        </button>
                        <button
                          type="button"
                          data-testid="github-issue-filter-skip-bots"
                          disabled={busy}
                          onClick={() => void toggleIssueFilter(item, 'skip_bots_self')}
                          className={`rounded-full border px-2 py-0.5 text-[10.5px] transition-colors disabled:opacity-50 ${skipBotsSelf ? 'border-primary/50 bg-primary/10 text-primary font-medium' : 'border-border bg-card text-muted-foreground hover:bg-muted'}`}
                        >
                          {skipBotsSelf ? '✓ ' : ''}Skip bots &amp; my posts
                        </button>
                      </div>
                    </div>

                    <div className="space-y-1">
                      <p className="text-[11px] font-medium text-foreground">Custom rule (optional)</p>
                      <input
                        type="text"
                        data-testid="github-issue-custom-rule"
                        value={ruleValue}
                        disabled={busy}
                        maxLength={400}
                        placeholder="e.g. Triage repro details only; never promise fixes"
                        onChange={e => setRuleDrafts(prev => ({ ...prev, [issueKey]: e.target.value }))}
                        onBlur={() => void saveIssueCustomRule(item, ruleValue)}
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
                            onClick={() => void changeIssueDuration(item, preset.id)}
                            className={`rounded border px-1.5 py-0.5 text-[10.5px] transition-colors disabled:opacity-50 ${active ? 'border-primary bg-primary/10 text-primary font-medium' : 'border-border bg-card text-muted-foreground hover:bg-muted hover:text-foreground'}`}
                          >
                            {preset.label}
                          </button>
                        )
                      })}
                    </div>
                    <div className="flex justify-end">
                      {canAddWatch && <ChangeWithAgentButton onClick={() => askSource(buildEditWatcherPrompt(item))} />}
                    </div>
                  </div>
                )}
              </div>
            )
          })}
          {appWatches.map(item => {
            const paused = !item.enabled
            const hasError = item.enabled && item.last_status === 'error'
            const busy = busyKey !== '' && (busyKey === item.id || busyKey === '__all__')
            const badge = appWatchBadge(item)
            const isInbox = item.check_mode === 'inbox'
            const subtitle = isInbox
              ? (item.email_source === 'personal_gmail' ? 'Your Gmail · new mail' : 'Project Inbox · addressed mail')
              : item.check_mode === 'event'
                ? 'On events'
                : 'Checking periodically'

            return (
              <div
                key={item.id}
                data-testid="app-watch-card"
                data-paused={paused ? 'true' : 'false'}
                className={`rounded-lg border border-border p-2 space-y-1 ${paused ? 'bg-muted/40' : 'bg-background'}`}
              >
                <div className="flex items-center gap-1.5 min-w-0">
                  <span
                    className={`h-1.5 w-1.5 shrink-0 rounded-full ${paused ? 'bg-muted-foreground/50' : hasError ? 'bg-destructive' : 'bg-emerald-500'}`}
                    aria-hidden="true"
                  />
                  {isInbox
                    ? <Mail aria-hidden="true" className="h-3.5 w-3.5 shrink-0 text-muted-foreground" />
                    : <Zap aria-hidden="true" className="h-3.5 w-3.5 shrink-0 text-muted-foreground" />}
                  <span className={`min-w-0 flex-1 truncate font-medium ${paused ? 'text-muted-foreground' : 'text-foreground'}`} title={item.name}>
                    {item.name}
                  </span>
                  <span className={`shrink-0 rounded-full bg-muted px-1.5 py-0.5 text-[10.5px] font-medium text-muted-foreground ${paused ? 'opacity-70' : ''}`}>
                    {badge.label}
                  </span>
                  {canAddWatch && (
                    <button
                      type="button"
                      data-testid="app-watch-edit"
                      disabled={busy}
                      onClick={() => askSource(buildEditWatcherPrompt(item))}
                      className="shrink-0 rounded px-1.5 py-0.5 text-[11px] text-muted-foreground hover:bg-muted hover:text-foreground disabled:opacity-50"
                    >
                      Edit
                    </button>
                  )}
                  {paused ? (
                    <button
                      type="button"
                      data-testid="app-watch-resume"
                      disabled={busy}
                      onClick={() => void setOneEnabled(item, true)}
                      className="shrink-0 rounded px-1.5 py-0.5 text-[11px] font-medium text-primary hover:bg-primary/10 disabled:opacity-50"
                    >
                      Resume
                    </button>
                  ) : (
                    <button
                      type="button"
                      data-testid="app-watch-pause"
                      disabled={busy}
                      onClick={() => void setOneEnabled(item, false)}
                      className="shrink-0 rounded px-1.5 py-0.5 text-[11px] text-muted-foreground hover:bg-muted hover:text-foreground disabled:opacity-50"
                    >
                      Pause
                    </button>
                  )}
                  <button
                    type="button"
                    data-testid="app-watch-remove"
                    disabled={busy}
                    onClick={() => void stopOne(item)}
                    className="shrink-0 rounded px-1.5 py-0.5 text-[11px] text-muted-foreground hover:bg-muted hover:text-destructive disabled:opacity-50"
                  >
                    Remove
                  </button>
                </div>
                <div className="flex flex-wrap items-center gap-x-2 text-[11px] text-muted-foreground">
                  <span>{paused ? `Paused · ${subtitle}` : hasError ? 'Needs attention' : subtitle}</span>
                </div>
                {(hasError || Boolean(item.last_error)) && (
                  <div className="space-y-1.5">
                    {item.last_error && (
                      <p className="line-clamp-3 break-words text-[11px] text-destructive" title={item.last_error}>{item.last_error}</p>
                    )}
                    {canAddWatch && (
                      <button
                        type="button"
                        data-testid="watch-fix-with-agent"
                        onClick={() => askSource(buildFixWatcherPrompt(item))}
                        className="inline-flex items-center gap-1 rounded-md bg-primary/10 px-2 py-0.5 text-[11px] font-medium text-primary hover:bg-primary/15"
                      >
                        <Sparkles aria-hidden="true" className="h-3 w-3" />
                        Fix with agent
                      </button>
                    )}
                  </div>
                )}
              </div>
            )
          })}
        </div>
      )}

      {canAddWatch && (
        <div className="space-y-1.5 border-t border-border pt-2" data-testid="watch-more-sources">
          <p className="text-[11px] font-medium text-muted-foreground">Watch more</p>
          <div className="flex flex-wrap gap-1">
            <button
              type="button"
              data-testid="active-slack-watch-add"
              onClick={() => askSource(WATCH_SLACK_CHAT_PROMPT, onAskWatchSlack)}
              className="inline-flex items-center gap-1 rounded-full border border-border bg-card px-2 py-0.5 text-[11px] font-medium text-foreground transition-colors hover:border-primary/50 hover:bg-primary/5 hover:text-primary"
            >
              <Plus aria-hidden="true" className="h-3 w-3" />
              {/* With a Slack watch already listed, this adds a watch on another conversation, not the same one again. */}
              {groups.length > 0 ? 'Another Slack chat' : 'Slack'}
            </button>
            <button
              type="button"
              data-testid="watch-add-github"
              onClick={() => askSource(WATCH_GITHUB_CHAT_PROMPT)}
              className="inline-flex items-center gap-1 rounded-full border border-border bg-card px-2 py-0.5 text-[11px] font-medium text-foreground transition-colors hover:border-primary/50 hover:bg-primary/5 hover:text-primary"
            >
              <Plus aria-hidden="true" className="h-3 w-3" />
              GitHub
            </button>
            <button
              type="button"
              data-testid="watch-add-google"
              onClick={() => askSource(WATCH_GOOGLE_APPS_CHAT_PROMPT)}
              className="inline-flex items-center gap-1 rounded-full border border-border bg-card px-2 py-0.5 text-[11px] font-medium text-foreground transition-colors hover:border-primary/50 hover:bg-primary/5 hover:text-primary"
            >
              <Plus aria-hidden="true" className="h-3 w-3" />
              Google apps
            </button>
            <button
              type="button"
              data-testid="watch-add-linear"
              onClick={() => askSource(WATCH_LINEAR_CHAT_PROMPT)}
              className="inline-flex items-center gap-1 rounded-full border border-border bg-card px-2 py-0.5 text-[11px] font-medium text-foreground transition-colors hover:border-primary/50 hover:bg-primary/5 hover:text-primary"
            >
              <Plus aria-hidden="true" className="h-3 w-3" />
              Linear
            </button>
            <button
              type="button"
              data-testid="watch-add-notion"
              onClick={() => askSource(WATCH_NOTION_CHAT_PROMPT)}
              className="inline-flex items-center gap-1 rounded-full border border-border bg-card px-2 py-0.5 text-[11px] font-medium text-foreground transition-colors hover:border-primary/50 hover:bg-primary/5 hover:text-primary"
            >
              <Plus aria-hidden="true" className="h-3 w-3" />
              Notion
            </button>
            <button
              type="button"
              data-testid="watch-add-other"
              onClick={() => askSource(WATCH_UPDATES_CHAT_PROMPT, onAskWatchUpdates)}
              className="inline-flex items-center gap-1 rounded-full border border-border bg-card px-2 py-0.5 text-[11px] text-muted-foreground transition-colors hover:border-primary/50 hover:bg-primary/5 hover:text-foreground"
            >
              <Plus aria-hidden="true" className="h-3 w-3" />
              Other…
            </button>
          </div>
        </div>
      )}

      {actionError && <p role="alert" className="text-[11.5px] text-destructive">{actionError}</p>}
    </div>
  )
}

/** Alias reflecting unified Slack + GitHub watch management (#7035). */
export const ActiveSessionWatchList = ActiveSlackWatchList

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

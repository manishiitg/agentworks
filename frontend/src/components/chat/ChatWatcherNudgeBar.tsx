import { useEffect, useMemo, useState } from 'react'
import { Eye, GitPullRequest, Mail, MessageSquare, X, Zap } from 'lucide-react'
import {
  CONDITION_TRIGGERS_CHANGED_EVENT,
  conditionTriggersApi,
  type ConditionTrigger,
} from '../../api/conditionTriggers'
import { openCrewAccess } from '../../products/work/MacSharedAgents'
import { projectActivitySetupMessage } from '../../products/work/ProjectActivityRows'
import { useCrewPanel } from '../../products/work/useCrewPanel'
import { useAuthStore } from '../../stores/useAuthStore'
import { projectMenuHistoryScope } from '../../stores/useProjectMenuHistoryStore'
import { useWorkspaceConnectionStore } from '../../stores/useWorkspaceConnectionStore'
import { captureChatIdentity, isChatIdentityCurrent } from '../../utils/chatIdentity'
import {
  dismissWatcherNudge,
  extractFirstSlackArchiveUrl,
  isWatcherNudgeDismissed,
  restoreWatcherNudge,
  summarizeProjectWatcherNudgeState,
  type ConnectedWatchSourceKind,
} from '../../utils/slackWaits'
import { OPEN_SLACK_WATCHES_EVENT } from './ReplySlackWaits'
import { WATCH_SLACK_CHAT_PROMPT } from './SlackWatchPicker'

const FIRST_CONNECT_KEY = 'first-connect'
const AUTOPILOT_BRIDGE_KEY = 'autopilot-bridge'

const GITHUB_WATCH_CHAT_PROMPT =
  'Help me set up a GitHub Watcher in this chat (PR checks/review comments or new issues). Check which repo this project uses and existing Watchers first, ask which PR/repo to watch if unclear, and default to Draft first before posting any external reply.'

const GMAIL_WATCH_CHAT_PROMPT =
  'Help me set up a personal Gmail Watcher (check_mode=inbox, email_source=personal_gmail) attached to this chat. Ask which sender, label, or subject matters, check existing Watchers first, and draft any reply for my approval first — never send emails automatically.'

const SOURCE_META: Record<
  ConnectedWatchSourceKind,
  { title: string; detail: string; kindLabel: string }
> = {
  slack: {
    title: 'Slack channel or DM',
    detail: 'Watch a channel, group DM, or thread · Draft & ask by default',
    kindLabel: 'Slack',
  },
  github: {
    title: 'GitHub PRs or issues',
    detail: 'Watch failing checks, review comments, or new issues',
    kindLabel: 'GitHub',
  },
  gmail: {
    title: 'Gmail inbox or label',
    detail: 'Watch matching incoming emails and draft replies for approval',
    kindLabel: 'Gmail',
  },
}

function sourceIcon(kind: ConnectedWatchSourceKind) {
  if (kind === 'github') return <GitPullRequest className="h-3.5 w-3.5 shrink-0 text-muted-foreground" aria-hidden="true" />
  if (kind === 'gmail') return <Mail className="h-3.5 w-3.5 shrink-0 text-muted-foreground" aria-hidden="true" />
  return <MessageSquare className="h-3.5 w-3.5 shrink-0 text-muted-foreground" aria-hidden="true" />
}

function formatConnectedSummary(sources: ConnectedWatchSourceKind[]): string {
  const labels = sources.map(s => (s === 'slack' ? 'Slack channel' : s === 'github' ? 'GitHub repo' : 'Gmail inbox'))
  if (labels.length === 1) return labels[0]
  if (labels.length === 2) return `${labels[0]} or ${labels[1]}`
  return `${labels[0]}, ${labels[1]}, or ${labels[2]}`
}

/**
 * Quiet composer-bar Watcher nudges (#6984):
 * 1. First connect: when Slack/GitHub/Gmail is connected and the project has 0 Watchers.
 * 2. Optional Autopilot bridge: when 2+ ongoing Watchers run and Autopilot is off.
 *
 * Anti-noise rules: hidden while streaming, hidden when a pasted Slack URL already shows
 * SlackWatchComposerChip, mutually exclusive (max 1 bar), and permanently dismissible per project.
 */
export function ChatWatcherNudgeBar({
  projectId,
  workspacePath = '',
  sessionId,
  draft,
  isEmptyChat = false,
  streaming = false,
  onSendPrompt,
  onToast,
}: {
  projectId: string
  workspacePath?: string
  sessionId: string
  draft: string
  isEmptyChat?: boolean
  streaming?: boolean
  onSendPrompt?: (message: string) => void
  onToast?: (message: string) => void
}) {
  const userId = useAuthStore(state => state.user?.id)
  const server = useWorkspaceConnectionStore(state => state.activeWorkspaceId)
  const scope = projectMenuHistoryScope(server || 'local', userId || 'pending', 'work', projectId || workspacePath)
  const { data: panel } = useCrewPanel(scope, projectId, workspacePath, Boolean(projectId))

  const [triggers, setTriggers] = useState<ConditionTrigger[] | null>(null)
  const [pickerOpen, setPickerOpen] = useState(false)
  const [selectedSource, setSelectedSource] = useState<ConnectedWatchSourceKind>('slack')
  const [dismissVersion, setDismissVersion] = useState(0)
  const [undoBanner, setUndoBanner] = useState<null | { key: string; message: string }>(null)

  useEffect(() => {
    setTriggers(null)
    setPickerOpen(false)
    setUndoBanner(null)
    if (!projectId) return
    let live = true
    const identity = captureChatIdentity()
    const load = () => {
      void conditionTriggersApi
        .list(projectId, 'work', true)
        .then(res => {
          if (live && isChatIdentityCurrent(identity)) {
            setTriggers(res.triggers || [])
          }
        })
        .catch(() => {
          if (live && isChatIdentityCurrent(identity)) setTriggers(prev => prev ?? [])
        })
    }
    load()
    const onChanged = (event: Event) => {
      const detail = (event as CustomEvent<{ projectId?: string }>).detail
      if (!detail?.projectId || detail.projectId === projectId) load()
    }
    window.addEventListener(CONDITION_TRIGGERS_CHANGED_EVENT, onChanged)
    return () => {
      live = false
      window.removeEventListener(CONDITION_TRIGGERS_CHANGED_EVENT, onChanged)
    }
  }, [projectId])

  const summary = useMemo(
    () => summarizeProjectWatcherNudgeState(triggers ?? [], panel),
    [triggers, panel],
  )

  useEffect(() => {
    if (summary.connectedSources.length > 0 && !summary.connectedSources.includes(selectedSource)) {
      setSelectedSource(summary.connectedSources[0])
    }
  }, [summary.connectedSources, selectedSource])

  // Never show while streaming or when SlackWatchComposerChip is active for a pasted Slack link.
  if (!projectId || streaming || extractFirstSlackArchiveUrl(draft)) return null
  if (triggers === null || !summary.panelLoaded) return null

  const firstConnectDismissed = isWatcherNudgeDismissed(projectId, FIRST_CONNECT_KEY)
  const autopilotBridgeDismissed = isWatcherNudgeDismissed(projectId, AUTOPILOT_BRIDGE_KEY)

  const showFirstConnect =
    isEmptyChat &&
    summary.totalWatcherCount === 0 &&
    summary.connectedSources.length > 0 &&
    !firstConnectDismissed

  const showAutopilotBridge =
    summary.ongoingWatcherCount >= 2 &&
    !summary.autopilotOn &&
    !autopilotBridgeDismissed

  // Force re-read when dismissVersion ticks.
  void dismissVersion

  if (!showFirstConnect && !showAutopilotBridge && !undoBanner) return null

  const dismiss = (key: string, message: string) => {
    dismissWatcherNudge(projectId, key)
    setPickerOpen(false)
    setUndoBanner({ key, message })
    setDismissVersion(v => v + 1)
  }

  const undo = (key: string) => {
    restoreWatcherNudge(projectId, key)
    setUndoBanner(null)
    setDismissVersion(v => v + 1)
  }

  const startSelectedSource = () => {
    setPickerOpen(false)
    if (selectedSource === 'slack') {
      if (typeof window !== 'undefined') {
        window.dispatchEvent(new CustomEvent(OPEN_SLACK_WATCHES_EVENT, { detail: { sessionId } }))
      }
      onSendPrompt?.(WATCH_SLACK_CHAT_PROMPT)
      return
    }
    if (selectedSource === 'github') {
      onSendPrompt?.(GITHUB_WATCH_CHAT_PROMPT)
      return
    }
    onSendPrompt?.(GMAIL_WATCH_CHAT_PROMPT)
  }

  const enableAutopilot = () => {
    dismissWatcherNudge(projectId, AUTOPILOT_BRIDGE_KEY)
    setDismissVersion(v => v + 1)
    if (summary.autopilotExists) {
      openCrewAccess(projectId, workspacePath, 'autopilot')
      onToast?.('Opened Autopilot — switch mode to Auto or Ask to track watcher items and held drafts.')
    } else if (onSendPrompt) {
      onSendPrompt(projectActivitySetupMessage)
    } else {
      openCrewAccess(projectId, workspacePath, 'autopilot')
    }
  }

  if (!showFirstConnect && !showAutopilotBridge && undoBanner) {
    return (
      <div
        data-testid="watcher-nudge-undo-bar"
        className="mx-3 mb-1.5 flex items-center justify-between gap-2 text-[11.5px] text-muted-foreground"
      >
        <span>{undoBanner.message}</span>
        <button
          type="button"
          data-testid="watcher-nudge-undo"
          onClick={() => undo(undoBanner.key)}
          className="rounded px-1.5 py-0.5 text-primary hover:bg-muted focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"
        >
          Undo
        </button>
      </div>
    )
  }

  return (
    <div className="mx-3 mb-1.5 flex flex-col gap-1.5 text-xs">
      {showFirstConnect && (
        <>
          <div
            data-testid="watcher-nudge-first-connect"
            className="flex flex-wrap items-center justify-between gap-2 rounded-lg border border-dashed border-border bg-muted/40 px-2.5 py-1.5 text-foreground"
          >
            <span className="inline-flex min-w-0 items-center gap-1.5">
              <Eye className="h-3.5 w-3.5 shrink-0 text-warning" aria-hidden="true" />
              <span className="truncate">
                Watch a {formatConnectedSummary(summary.connectedSources)} automatically?
              </span>
            </span>
            <span className="inline-flex shrink-0 items-center gap-1.5">
              <button
                type="button"
                data-testid="watcher-nudge-choose-source"
                onClick={() => setPickerOpen(prev => !prev)}
                className="rounded-md bg-primary px-2 py-0.5 text-[11px] font-medium text-primary-foreground hover:opacity-90 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"
              >
                Choose source…
              </button>
              <button
                type="button"
                data-testid="watcher-nudge-dismiss-first-connect"
                aria-label="Dismiss Watcher suggestion"
                onClick={() => dismiss(FIRST_CONNECT_KEY, 'Watcher suggestion hidden for this project.')}
                className="rounded p-0.5 text-muted-foreground hover:bg-muted hover:text-foreground focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"
              >
                <X className="h-3.5 w-3.5" aria-hidden="true" />
              </button>
            </span>
          </div>

          {pickerOpen && (
            <div
              data-testid="watcher-nudge-source-picker"
              className="flex flex-col gap-2 rounded-lg border border-border bg-popover p-3 text-popover-foreground shadow-md"
            >
              <div className="flex items-center justify-between gap-2">
                <span className="text-xs font-semibold">Pick something to watch</span>
                <button
                  type="button"
                  onClick={() => setPickerOpen(false)}
                  className="rounded px-1.5 py-0.5 text-[11px] text-muted-foreground hover:bg-muted hover:text-foreground"
                >
                  Close
                </button>
              </div>
              <div className="flex flex-col gap-1.5">
                {summary.connectedSources.map(kind => {
                  const meta = SOURCE_META[kind]
                  const active = selectedSource === kind
                  return (
                    <button
                      key={kind}
                      type="button"
                      data-testid={`watcher-nudge-source-${kind}`}
                      onClick={() => setSelectedSource(kind)}
                      className={`flex items-center justify-between gap-2 rounded-md border px-2.5 py-2 text-left transition-colors ${
                        active
                          ? 'border-primary bg-primary/10'
                          : 'border-border bg-background hover:border-primary/40'
                      }`}
                    >
                      <span className="flex min-w-0 items-center gap-2">
                        {sourceIcon(kind)}
                        <span className="min-w-0">
                          <span className="block text-xs font-medium text-foreground">{meta.title}</span>
                          <span className="block truncate text-[11px] text-muted-foreground">{meta.detail}</span>
                        </span>
                      </span>
                      <span className="shrink-0 text-[11px] text-muted-foreground">{meta.kindLabel}</span>
                    </button>
                  )
                })}
              </div>
              <div className="flex items-center justify-between gap-2">
                <span className="text-[11px] text-muted-foreground">
                  Default safety: <span className="font-medium text-foreground">Draft &amp; ask</span>
                </span>
                <button
                  type="button"
                  data-testid="watcher-nudge-start-source"
                  onClick={startSelectedSource}
                  className="rounded-md bg-primary px-2.5 py-1 text-[11px] font-medium text-primary-foreground hover:opacity-90 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"
                >
                  Start watching
                </button>
              </div>
            </div>
          )}
        </>
      )}

      {showAutopilotBridge && (
        <div
          data-testid="watcher-nudge-autopilot-bridge"
          className="flex flex-wrap items-center justify-between gap-2 rounded-lg border border-primary/30 bg-primary/5 px-2.5 py-1.5 text-foreground"
        >
          <span className="inline-flex min-w-0 items-center gap-1.5">
            <Zap className="h-3.5 w-3.5 shrink-0 text-primary" aria-hidden="true" />
            <span className="truncate">
              <span className="font-medium">{summary.ongoingWatcherCount} Watchers running</span> — track incoming items &amp; drafts in Autopilot?
            </span>
          </span>
          <span className="inline-flex shrink-0 items-center gap-1.5">
            <button
              type="button"
              data-testid="watcher-nudge-enable-autopilot"
              onClick={enableAutopilot}
              className="rounded-md bg-primary px-2 py-0.5 text-[11px] font-medium text-primary-foreground hover:opacity-90 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"
            >
              Turn on Autopilot
            </button>
            <button
              type="button"
              data-testid="watcher-nudge-keep-chat-only"
              onClick={() => dismiss(AUTOPILOT_BRIDGE_KEY, 'Keeping Watchers standalone in chat (Autopilot stays off).')}
              className="rounded-md border border-border bg-card px-2 py-0.5 text-[11px] text-foreground hover:bg-muted focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"
            >
              Keep in chat only
            </button>
          </span>
        </div>
      )}
    </div>
  )
}

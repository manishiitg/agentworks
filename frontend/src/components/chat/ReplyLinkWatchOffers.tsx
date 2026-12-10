import { useState } from 'react'
import axios from 'axios'
import { Eye, FileText, GitPullRequest, Loader2, MessageSquare, NotebookText, Ticket, X } from 'lucide-react'
import { useShallow } from 'zustand/react/shallow'
import { conditionTriggersApi } from '../../api/conditionTriggers'
import { useChatStore } from '../../stores/useChatStore'
import { sendWorkspacePaneMessageToChat } from '../../utils/workspacePaneChat'
import {
  dismissWatcherNudge,
  isWatcherNudgeDismissed,
  restoreWatcherNudge,
  type ReplyLinkWatchOffer,
  type WatchableLinkKind,
} from '../../utils/slackWaits'

const THREE_HOURS_SECONDS = 3 * 60 * 60

function useChatMeta(sessionId: string): { projectId: string; tabId: string } {
  return useChatStore(useShallow(state => {
    if (!sessionId) return { projectId: '', tabId: '' }
    for (const [key, item] of Object.entries(state.chatTabs)) {
      if (item.sessionId === sessionId) {
        return {
          projectId: item.metadata?.agentProfileId === 'work' ? item.metadata.agentProfileProjectId || '' : '',
          tabId: item.tabId || key,
        }
      }
    }
    return { projectId: '', tabId: '' }
  }))
}

function linkIcon(kind: WatchableLinkKind) {
  switch (kind) {
    case 'slack':
      return <MessageSquare className="h-3.5 w-3.5 shrink-0 text-warning" aria-hidden="true" />
    case 'github_pr':
    case 'github_issue':
      return <GitPullRequest className="h-3.5 w-3.5 shrink-0 text-warning" aria-hidden="true" />
    case 'google_doc':
      return <FileText className="h-3.5 w-3.5 shrink-0 text-warning" aria-hidden="true" />
    case 'linear':
      return <Ticket className="h-3.5 w-3.5 shrink-0 text-warning" aria-hidden="true" />
    case 'notion':
      return <NotebookText className="h-3.5 w-3.5 shrink-0 text-warning" aria-hidden="true" />
    default:
      return <Eye className="h-3.5 w-3.5 shrink-0 text-warning" aria-hidden="true" />
  }
}

function buildAgentSetupPrompt(offer: ReplyLinkWatchOffer, variant: 'primary' | 'secondary'): string {
  switch (offer.kind) {
    case 'github_issue':
      return `Set up a GitHub issue Watcher attached to this chat for ${offer.url} (${offer.title}) to notify me when new comments arrive. Check existing Watchers first and default to Draft & ask before posting any reply.`
    case 'google_doc': {
      const scope = variant === 'secondary' ? 'new comments or mentions only' : 'comments and edits'
      return `Set up a scheduled Watcher attached to this chat for ${offer.badge} ${offer.url} to notify me on ${scope} (checking every 15 minutes). Check existing Watchers first and default to Draft & ask before posting any reply.`
    }
    case 'linear': {
      const scope = variant === 'secondary' ? 'new comments only' : 'status, assignee, or new comments'
      return `Set up a scheduled Watcher attached to this chat for ${offer.title} (${offer.url}) to notify me on ${scope}. Check existing Watchers first and default to Draft & ask before posting any reply.`
    }
    case 'notion': {
      const scope = variant === 'secondary' ? 'page content or property edits only' : 'page edits and comments'
      return `Set up a scheduled Watcher attached to this chat for Notion page ${offer.title} (${offer.url}) to notify me on ${scope}. Check existing Watchers first and default to Draft & ask before posting any reply.`
    }
    default:
      return `Set up a Watcher attached to this chat for ${offer.url}. Check existing Watchers first and default to Draft & ask.`
  }
}

/**
 * Unified inside-chat Watch chip rendered below a reply whenever the turn mentions
 * a Slack, GitHub PR/Issue, Google Doc/Sheet/Slides, Linear ticket, or Notion link (#6993).
 *
 * - Slack & GitHub PR: native 1-click server Watchers (zero LLM turn).
 * - GitHub Issue, Google Doc, Linear, Notion: sends a crisp Watcher-setup message to this chat.
 * - Hidden while streaming, max 1 offer per reply, permanently dismissible per link with Undo.
 */
export function ReplyLinkWatchOffers({
  offers,
  sessionId,
  streaming = false,
  onStarted,
}: {
  offers: ReplyLinkWatchOffer[]
  sessionId: string
  streaming?: boolean
  onStarted?: () => void
}) {
  const { projectId, tabId } = useChatMeta(sessionId)
  const [busyKey, setBusyKey] = useState('')
  const [startedKeys, setStartedKeys] = useState<Set<string>>(() => new Set())
  const [justDismissed, setJustDismissed] = useState<Map<string, ReplyLinkWatchOffer>>(() => new Map())
  const [error, setError] = useState('')

  if (!projectId || !sessionId || streaming) return null

  const visible = offers.filter(o => !startedKeys.has(o.key) && !isWatcherNudgeDismissed(projectId, o.key))
  const undoItems = [...justDismissed.values()].filter(o => !startedKeys.has(o.key))
  if (!visible.length && !undoItems.length) return null

  const runAction = async (offer: ReplyLinkWatchOffer, variant: 'primary' | 'secondary') => {
    setBusyKey(`${offer.key}:${variant}`)
    setError('')
    try {
      if (offer.kind === 'slack' && offer.slackChannelId) {
        const isThread = Boolean(offer.slackThreadTs)
        const ongoing = variant === 'primary' ? !isThread : isThread
        await conditionTriggersApi.watchSlack(projectId, {
          sessionId,
          target: {
            channel_id: offer.slackChannelId,
            ...(offer.slackThreadTs ? { thread_ts: offer.slackThreadTs } : {}),
            link: offer.url,
          },
          durationSeconds: ongoing ? undefined : THREE_HOURS_SECONDS,
          ongoing,
          replyMode: 'draft',
          skipBots: true,
          skipSelf: true,
        })
        onStarted?.()
      } else if (offer.kind === 'github_pr' && offer.githubRepo && offer.githubNumber) {
        const mode = variant === 'secondary' ? 'checks' : 'ready'
        await conditionTriggersApi.watchPR(projectId, sessionId, {
          repository: offer.githubRepo,
          number: offer.githubNumber,
        }, mode)
        onStarted?.()
      } else {
        if (!tabId) throw new Error('This chat is not ready to send messages yet.')
        await sendWorkspacePaneMessageToChat({
          tabId,
          message: buildAgentSetupPrompt(offer, variant),
        })
      }
      setStartedKeys(prev => new Set(prev).add(offer.key))
    } catch (err) {
      setError(
        axios.isAxiosError(err) && typeof err.response?.data === 'string'
          ? err.response.data
          : err instanceof Error
            ? err.message
            : 'Could not start watching this link. Try again.',
      )
    } finally {
      setBusyKey('')
    }
  }

  const dismiss = (offer: ReplyLinkWatchOffer) => {
    dismissWatcherNudge(projectId, offer.key)
    setJustDismissed(prev => {
      const next = new Map(prev)
      next.set(offer.key, offer)
      return next
    })
  }

  const undoDismiss = (offer: ReplyLinkWatchOffer) => {
    restoreWatcherNudge(projectId, offer.key)
    setJustDismissed(prev => {
      const next = new Map(prev)
      next.delete(offer.key)
      return next
    })
  }

  return (
    <div className="mt-1.5 flex flex-col gap-1 text-xs" aria-label="Watch links mentioned in this turn">
      {visible.slice(0, 1).map(offer => {
        const busyPrimary = busyKey === `${offer.key}:primary`
        const busySecondary = busyKey === `${offer.key}:secondary`
        const busy = busyPrimary || busySecondary
        return (
          <div
            key={offer.key}
            data-testid="link-watch-offer-row"
            data-link-kind={offer.kind}
            className="inline-flex w-fit max-w-full flex-wrap items-center gap-x-2 gap-y-1 rounded-lg border border-dashed border-border bg-muted/40 px-2.5 py-1 text-foreground transition-colors hover:border-primary/40 hover:bg-muted/60"
          >
            {linkIcon(offer.kind)}
            <span className="rounded bg-muted px-1.5 py-0.5 text-[10.5px] font-medium text-muted-foreground">
              {offer.badge}
            </span>
            <span className="min-w-0 truncate">
              Watch <span className="font-medium">{offer.title}</span>
            </span>
            <button
              type="button"
              data-testid="link-watch-offer-primary"
              disabled={busy}
              onClick={() => void runAction(offer, 'primary')}
              className="inline-flex items-center gap-1 rounded-md bg-primary px-2 py-0.5 text-[11px] font-medium text-primary-foreground transition-opacity hover:opacity-90 disabled:opacity-50 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"
            >
              {busyPrimary && <Loader2 className="h-3 w-3 animate-spin" aria-hidden="true" />}
              {offer.primaryLabel}
            </button>
            {offer.secondaryLabel && (
              <button
                type="button"
                data-testid="link-watch-offer-secondary"
                disabled={busy}
                onClick={() => void runAction(offer, 'secondary')}
                className="inline-flex items-center gap-1 rounded-md border border-border bg-card px-2 py-0.5 text-[11px] text-foreground hover:bg-muted disabled:opacity-50 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"
              >
                {busySecondary && <Loader2 className="h-3 w-3 animate-spin" aria-hidden="true" />}
                {offer.secondaryLabel}
              </button>
            )}
            <button
              type="button"
              data-testid="link-watch-offer-dismiss"
              disabled={busy}
              aria-label={`Dismiss watch offer for ${offer.title}`}
              title="Don't suggest watching this link again"
              onClick={() => dismiss(offer)}
              className="rounded p-0.5 text-muted-foreground hover:bg-muted hover:text-foreground disabled:opacity-50 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"
            >
              <X className="h-3.5 w-3.5" aria-hidden="true" />
            </button>
          </div>
        )
      })}
      {undoItems.map(offer => (
        <div key={`undo-${offer.key}`} data-testid="link-watch-offer-dismissed" className="inline-flex items-center gap-2 text-[11.5px] text-muted-foreground">
          <span>Won&apos;t suggest watching {offer.title} again.</span>
          <button
            type="button"
            data-testid="link-watch-offer-undo"
            onClick={() => undoDismiss(offer)}
            className="rounded px-1.5 py-0.5 text-primary hover:bg-muted"
          >
            Undo
          </button>
        </div>
      ))}
      {error && <span role="alert" className="text-destructive">{error}</span>}
    </div>
  )
}

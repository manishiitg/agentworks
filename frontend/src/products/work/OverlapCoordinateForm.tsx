import { useState } from 'react'
import { Check, Copy, Loader2 } from 'lucide-react'
import type { TeamOverlap, TeamTarget } from './teamApi'
import { buildAskForMePrompt, teamAgentMail, TeamAgentMailError } from './TeamAgentAsk'
import { randomUUID } from '../../utils/randomUUID'
import { copyToClipboard } from '../../utils/textUtils'
import { useChatStore } from '../../stores/useChatStore'

export function buildCoordinateMessage(ov: TeamOverlap, myBranch?: string): string {
  const files = (ov.files || []).slice(0, 3).map(f => `\`${f}\``).join(', ')
  const more = (ov.files || []).length > 3 ? ` (+${(ov.files || []).length - 3} more)` : ''
  if (ov.kind === 'branch') {
    return `Heads up — we are both active on branch \`${ov.peer_branch || myBranch || 'this branch'}\` in \`${ov.repo}\`. Are you still pushing commits to this branch, or should one of us split onto a new branch?`
  }
  const branchBit = myBranch && ov.peer_branch ? ` (my branch \`${myBranch}\`, yours \`${ov.peer_branch}\`)` : ''
  return `Quick check to avoid a merge conflict — we're both editing ${files || 'the same area'}${more} in \`${ov.repo}\`${branchBit}. What changes are you making there?`
}

/**
 * Shared coordinate-ask form used by OverlapChip and OwnChatOverlapBanner (#5810):
 * owns the editable prefilled prompt, AgentBridge teamAgentMail send,
 * offline_choice wait/queue recovery, copy fallback when no own agent is shared,
 * and toast feedback.
 */
export function OverlapCoordinateForm({
  overlap,
  target,
  myBranch,
  own,
  compact = false,
  onCancel,
  onSent,
  onDone,
}: {
  overlap: TeamOverlap
  target?: TeamTarget | null
  myBranch?: string
  /** Your own In-team agent: it sends the note to the teammate's agent for you (messages are for agents, #6067). */
  own?: { name: string; address: string }
  compact?: boolean
  onCancel: () => void
  onSent?: (delivery?: string) => void
  onDone?: () => void
}) {
  const canSend = Boolean(target && overlap.peer_address && own?.address)
  const [text, setText] = useState(() => buildCoordinateMessage(overlap, myBranch))
  const [busy, setBusy] = useState(false)
  const [sent, setSent] = useState<{ delivery?: string } | null>(null)
  const [offlineChoice, setOfflineChoice] = useState<string | undefined>()
  const [error, setError] = useState<string | undefined>()

  const send = async (wait = false) => {
    if (!target || !overlap.peer_address || !own?.address || busy) return
    const msg = text.trim()
    if (!msg) return
    setBusy(true)
    setError(undefined)
    setOfflineChoice(undefined)
    try {
      const res = await teamAgentMail(target, {
        action: 'ask',
        target: own.address,
        message: buildAskForMePrompt(overlap.peer_owner, overlap.peer_name, overlap.peer_address, msg),
        submission_id: randomUUID(),
        ...(wait ? { offline: 'wait' } : {}),
      })
      setBusy(false)
      setSent({ delivery: res.delivery })
      useChatStore.getState().addToast(`Your ${own.name} is asking ${overlap.peer_owner}'s ${overlap.peer_name}.`, 'success')
      onSent?.(res.delivery)
    } catch (cause) {
      setBusy(false)
      if (cause instanceof TeamAgentMailError && cause.refusal.code === 'offline_choice') {
        setOfflineChoice(cause.refusal.line || 'This agent is offline right now.')
      } else {
        setError(cause instanceof Error ? cause.message : 'Could not send coordinate ask.')
      }
    }
  }

  const copy = async () => {
    const ok = await copyToClipboard(text)
    useChatStore.getState().addToast(ok ? 'Copied coordinate message.' : 'Could not copy message.', ok ? 'success' : 'error')
  }

  if (!canSend) {
    return (
      <div className="space-y-2">
        <p className="text-[11.5px] text-foreground">
          Share one of your own agents in <strong>Team › Agents</strong> to ask <strong>{overlap.peer_name}</strong> automatically, or copy this message into your chat:
        </p>
        <textarea
          readOnly
          value={text}
          rows={compact ? 2 : 4}
          className="w-full rounded-md border border-border bg-muted/40 p-2 text-[11.5px] text-foreground"
        />
        <div className="flex items-center justify-end gap-1.5">
          <button type="button" onClick={onCancel} className="rounded-md border border-border bg-background px-2 py-1 text-[11px] hover:bg-muted">
            {compact ? 'Cancel' : 'Back'}
          </button>
          <button type="button" onClick={copy} className="inline-flex items-center gap-1 rounded-md bg-primary px-2.5 py-1 text-[11px] font-medium text-primary-foreground hover:opacity-90">
            <Copy className="h-3 w-3" /> Copy message
          </button>
        </div>
      </div>
    )
  }

  if (sent && !compact) {
    return (
      <div className="space-y-2">
        <div className="flex items-center gap-1.5 font-medium text-emerald-700 dark:text-emerald-400">
          <Check className="h-3.5 w-3.5 shrink-0" />
          <span>{sent.delivery === 'delivered' ? `Delivered to ${overlap.peer_name}` : `Sent to ${overlap.peer_name} (waiting for reply)`}</span>
        </div>
        <p className="rounded-md border border-border bg-muted/40 p-2 text-[11px] text-muted-foreground">{text}</p>
        <div className="flex justify-end">
          <button type="button" onClick={onDone || onCancel} className="rounded-md border border-border bg-background px-2.5 py-1 text-[11px] hover:bg-muted">Done</button>
        </div>
      </div>
    )
  }

  return (
    <div className={compact ? 'mt-2 space-y-1.5 border-t border-amber-500/25 pt-2' : 'space-y-2'}>
      {!compact && (
        <div className="text-[11px] text-muted-foreground">
          Your {own?.name || 'agent'} asks <strong className="text-foreground">{overlap.peer_owner} · {overlap.peer_name}</strong> for you (respects their <em>when others ask</em> rules):
        </div>
      )}
      <textarea
        aria-label="Coordinate message"
        value={text}
        onChange={e => setText(e.target.value)}
        rows={compact ? 2 : 4}
        className={compact
          ? 'w-full resize-none rounded border border-border bg-background px-2 py-1.5 text-xs text-foreground focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring'
          : 'w-full rounded-md border border-border bg-background p-2 text-[11.5px] text-foreground focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring'}
      />
      {error && <p className="text-[11px] text-destructive">{error}</p>}
      {offlineChoice && (
        <div className={compact
          ? 'flex flex-wrap items-center justify-between gap-2 text-[11px] text-amber-900 dark:text-amber-200'
          : 'flex items-center justify-between gap-2 rounded-md border border-amber-500/35 bg-amber-500/10 p-2 text-[11px] text-amber-700 dark:text-amber-300'}
        >
          <span>{offlineChoice}</span>
          <button
            type="button"
            disabled={busy}
            onClick={() => void send(true)}
            className={compact
              ? 'rounded border border-amber-500/40 bg-background px-2 py-0.5 font-medium text-foreground hover:bg-muted disabled:opacity-50'
              : 'shrink-0 rounded border border-amber-500/40 px-2 py-0.5 font-medium hover:bg-amber-500/15 disabled:opacity-50'}
          >
            {compact ? 'Queue until online' : 'Wait'}
          </button>
        </div>
      )}
      <div className={`flex items-center ${compact ? 'justify-end gap-1.5' : 'justify-between gap-2'}`}>
        {!compact && (
          <span className="text-[10.5px] text-muted-foreground">{overlap.peer_online ? 'Online' : 'Offline · queues until online'}</span>
        )}
        <div className="flex items-center gap-1.5">
          <button
            type="button"
            onClick={onCancel}
            className={compact
              ? 'rounded px-2 py-0.5 text-[11px] text-muted-foreground hover:bg-muted'
              : 'rounded-md border border-border bg-background px-2 py-1 text-[11px] hover:bg-muted'}
          >
            {compact ? 'Cancel' : 'Back'}
          </button>
          <button
            type="button"
            disabled={busy || !text.trim()}
            onClick={() => void send(false)}
            className={compact
              ? 'inline-flex items-center gap-1 rounded bg-primary px-2.5 py-0.5 text-[11px] font-medium text-primary-foreground hover:bg-primary/90 disabled:opacity-50'
              : 'inline-flex items-center gap-1 rounded-md bg-primary px-2.5 py-1 text-[11px] font-medium text-primary-foreground hover:opacity-90 disabled:opacity-50'}
          >
            {busy && <Loader2 aria-hidden="true" className="h-3 w-3 animate-spin" />}
            Send ask
          </button>
        </div>
      </div>
    </div>
  )
}

import { Check, Hourglass, MessageSquare } from 'lucide-react'
import { useCallback, useEffect, useState } from 'react'
import axios from 'axios'
import { conditionTriggersApi, type ConditionTrigger } from '../../api/conditionTriggers'
import { useChatStore } from '../../stores/useChatStore'
import { slackWaitRemaining, slackWaitStatus, slackWaitWhere } from '../../utils/slackWaits'

const WAIT_LIMIT_SECONDS = 3 * 60 * 60

function useChatProject(sessionId: string) {
  const tab = useChatStore(state => Object.values(state.chatTabs).find(item => item.sessionId === sessionId))
  const projectId = tab?.metadata?.agentProfileId === 'work' ? tab.metadata.agentProfileProjectId : undefined
  return projectId || ''
}

/** The Slack reply waits this chat started (#5550), refreshed every minute while the window is visible. */
export function useSessionSlackWaits(sessionId: string) {
  const projectId = useChatProject(sessionId)
  const [waits, setWaits] = useState<ConditionTrigger[]>([])
  const load = useCallback(async () => {
    if (!projectId || !sessionId) return []
    const result = await conditionTriggersApi.list(projectId, 'work', true)
    return result.triggers.filter(item => item.slack_thread?.session_id === sessionId)
  }, [projectId, sessionId])
  const refresh = useCallback(() => { void load().then(setWaits).catch(() => undefined) }, [load])
  useEffect(() => {
    setWaits([])
    if (!projectId || !sessionId) return
    let live = true
    const tick = () => { void load().then(items => { if (live) setWaits(items) }).catch(() => undefined) }
    tick()
    const timer = window.setInterval(() => { if (document.visibilityState !== 'hidden') tick() }, 60_000)
    window.addEventListener('focus', tick)
    return () => { live = false; window.clearInterval(timer); window.removeEventListener('focus', tick) }
  }, [load, projectId, sessionId])
  return { waits, refresh }
}

// Under the reply that sent a Slack message: where it went, whether the chat is waiting for replies, and Stop or
// Wait again. Replies come into the chat as Watcher events; the agent stops the wait when it has what it needs.
export function ReplySlackWaits({ waits, sessionId, onChange }: { waits: ConditionTrigger[]; sessionId: string; onChange?: () => void }) {
  const projectId = useChatProject(sessionId)
  const [busy, setBusy] = useState('')
  const [error, setError] = useState('')
  if (!projectId || !waits.length) return null
  const showError = (e: unknown) => setError(axios.isAxiosError(e) && typeof e.response?.data === 'string' ? e.response.data : e instanceof Error ? e.message : 'Could not update this wait. Try again.')
  const run = async (id: string, action: () => Promise<unknown>) => {
    setBusy(id); setError('')
    try { await action(); onChange?.() } catch (e) { showError(e) } finally { setBusy('') }
  }
  const stop = (wait: ConditionTrigger) => run(wait.id, () => conditionTriggersApi.manage(projectId, 'update', wait.id, { enabled: false }, wait.revision, 'work'))
  const again = (wait: ConditionTrigger) => run(wait.id, () => {
    const thread = wait.slack_thread!
    if (wait.completed_at) return conditionTriggersApi.waitSlackReplies(projectId, sessionId, thread)
    return conditionTriggersApi.manage(projectId, 'update', wait.id, { enabled: true, slack_thread: { ...thread, expires_at: Math.floor(Date.now() / 1000) + WAIT_LIMIT_SECONDS } }, wait.revision, 'work')
  })
  // Reply on Slack by itself (#5660): off by default; the server tells the woken chat on every check.
  const setAutoReply = (wait: ConditionTrigger, on: boolean) => run(wait.id, () => conditionTriggersApi.manage(projectId, 'update', wait.id, { slack_thread: { ...wait.slack_thread!, auto_reply: on } }, wait.revision, 'work'))
  const btn = 'shrink-0 whitespace-nowrap rounded px-1.5 text-muted-foreground hover:bg-muted hover:text-foreground disabled:opacity-50 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring'
  return <div className="mt-1 flex flex-col gap-1 text-xs" aria-label="Slack messages from this turn">
    {waits.map(wait => {
      const thread = wait.slack_thread!
      const status = slackWaitStatus(wait)
      const replies = wait.slack_replies ?? 0
      const where = slackWaitWhere(thread.label)
      return <div key={wait.id} data-testid="slack-wait-row" className="flex flex-wrap items-center gap-x-3 gap-y-1 text-muted-foreground">
        {thread.link
          ? <a className="inline-flex items-center gap-1 underline hover:text-foreground" href={thread.link} target="_blank" rel="noreferrer" title="Open in Slack"><MessageSquare className="h-3.5 w-3.5" aria-hidden="true" />{where}</a>
          : <span className="inline-flex items-center gap-1"><MessageSquare className="h-3.5 w-3.5" aria-hidden="true" />{where}</span>}
        {status === 'waiting' && <span className="inline-flex shrink-0 items-center gap-1 whitespace-nowrap">
          <span data-testid="slack-wait-status" className="inline-flex shrink-0 items-center gap-1.5 whitespace-nowrap rounded-full bg-primary/10 px-2 py-0.5 text-primary"><span className="h-1.5 w-1.5 animate-pulse rounded-full bg-current" aria-hidden="true" />{replies > 0 ? `Waiting for replies · ${replies} so far` : `Waiting for replies · up to ${slackWaitRemaining(thread.expires_at)}`}</span>
          <label className="inline-flex shrink-0 cursor-pointer items-center gap-1.5 whitespace-nowrap hover:text-foreground" title="When on, the agent answers replies on Slack as you, without asking first">
            <input type="checkbox" data-testid="slack-wait-auto-reply" className="h-3 w-3 accent-primary" checked={!!thread.auto_reply} disabled={busy === wait.id} onChange={event => void setAutoReply(wait, event.target.checked)} />
            Reply on Slack by itself
          </label>
          <button type="button" disabled={busy === wait.id} className={btn} onClick={() => void stop(wait)}>Stop</button>
        </span>}
        {status === 'error' && <span className="inline-flex shrink-0 items-center gap-1 whitespace-nowrap">
          <span data-testid="slack-wait-status" className="rounded-full bg-destructive/10 px-2 py-0.5 text-destructive" title={wait.last_error}>Paused · can't read Slack</span>
          <span>Reconnect Slack as you in Vault; waiting picks up where it stopped.</span>
          <button type="button" disabled={busy === wait.id} className={btn} onClick={() => void stop(wait)}>Stop</button>
        </span>}
        {status !== 'waiting' && status !== 'error' && <span className="inline-flex shrink-0 items-center gap-1 whitespace-nowrap">
          <span data-testid="slack-wait-status" className="inline-flex items-center gap-1">{status === 'done' ? <><Check className="h-3.5 w-3.5" aria-hidden="true" />Done · {replies} {replies === 1 ? 'reply' : 'replies'}</> : status === 'expired' ? 'Stopped · no replies in time' : 'Stopped waiting'}</span>
          <button type="button" disabled={busy === wait.id} className={`${btn} inline-flex items-center gap-1`} onClick={() => void again(wait)}><Hourglass className="h-3 w-3" aria-hidden="true" />Wait again</button>
        </span>}
        {error && busy === '' && <span role="alert" className="text-destructive">{error}</span>}
      </div>
    })}
  </div>
}

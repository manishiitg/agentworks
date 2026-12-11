import axios from 'axios'
import { Check, Loader2, Send, ShieldAlert, X } from 'lucide-react'
import { useCallback, useEffect, useRef, useState } from 'react'
import {
  CONDITION_TRIGGERS_CHANGED_EVENT,
  conditionTriggersApi,
  type ConditionTrigger,
  type HeldReplyDraft,
} from '../../api/conditionTriggers'
import { liveFeedForProject } from '../../services/liveFeed'
import { useChatStore } from '../../stores/useChatStore'
import { captureChatIdentity, isChatIdentityCurrent } from '../../utils/chatIdentity'
import { effectiveReplyMode } from '../../utils/slackWaits'

const RAW_SLACK_ID_RE = /^(?:<@)?[#@]?[UWCDG][A-Z0-9]{6,20}>?$/

function isRawSlackId(value?: string): boolean {
  return Boolean(value && RAW_SLACK_ID_RE.test(value.trim()))
}

function draftDisplayTarget(draft: HeldReplyDraft, linkedWatch?: ConditionTrigger): string {
  const draftLabel = draft.label?.trim() || ''
  if (draftLabel && !isRawSlackId(draftLabel)) return draftLabel
  const watchLabel = linkedWatch?.reply_wait?.label?.trim() || ''
  if (watchLabel && !isRawSlackId(watchLabel)) return watchLabel
  if (draft.source === 'slack') {
    const tid = draft.target_id?.trim() || ''
    if (tid.startsWith('U') || tid.startsWith('W') || tid.startsWith('D')) return 'direct message'
    if (tid.startsWith('G')) return 'group message'
  }
  return draftLabel || draft.target_id || (draft.source === 'slack' ? 'Slack' : 'GitHub')
}

function useChatProjectId(sessionId: string): string {
  return useChatStore(state => {
    if (!sessionId) return ''
    for (const item of Object.values(state.chatTabs)) {
      if (item.sessionId === sessionId) {
        return item.metadata?.agentProfileId === 'work' ? item.metadata.agentProfileProjectId || '' : ''
      }
    }
    return ''
  })
}

function formatDraftReason(reason?: string): string {
  switch (reason) {
    case 'reply_policy_draft': return 'Held by policy · Draft & ask'
    case 'reactions_disabled': return 'Held · reactions disabled'
    case 'agent_requested_review': return 'Agent asked for your review'
    default: return reason ? `Held · ${reason}` : 'Waiting for approval'
  }
}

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

/**
 * Loads pending outbound reply drafts held by the server send gate for this chat (#6961).
 */
export function useSessionReplyDrafts(sessionId: string, refreshSignal = 0) {
  const projectId = useChatProjectId(sessionId)
  const [drafts, setDrafts] = useState<HeldReplyDraft[]>([])
  const sessionRef = useRef(sessionId)
  sessionRef.current = sessionId

  const load = useCallback(async () => {
    if (!projectId || !sessionId || typeof conditionTriggersApi.listDrafts !== 'function') return []
    const res = await conditionTriggersApi.listDrafts(projectId, sessionId, 'pending')
    return res?.drafts ?? []
  }, [projectId, sessionId])

  const applyDrafts = useCallback((items: HeldReplyDraft[]) => {
    setDrafts(prev => (prev.length === 0 && items.length === 0 ? prev : items))
  }, [])

  const refresh = useCallback(() => {
    const targetSession = sessionId
    const identity = captureChatIdentity()
    void load().then(items => {
      if (sessionRef.current === targetSession && isChatIdentityCurrent(identity)) {
        applyDrafts(items)
      }
    }).catch(() => undefined)
  }, [applyDrafts, load, sessionId])

  useEffect(() => {
    setDrafts([])
    if (!projectId || !sessionId) return
    let live = true
    const tick = () => {
      void load().then(items => { if (live) applyDrafts(items) }).catch(() => undefined)
    }
    tick()
    const timer = window.setInterval(() => { if (document.visibilityState !== 'hidden') tick() }, 30_000)
    const onChanged = (event: Event) => {
      const detail = (event as CustomEvent<{ projectId?: string }>).detail
      if (!detail?.projectId || detail.projectId === projectId) tick()
    }
    const unsubscribeFeed = liveFeedForProject(projectId).subscribe(['needs_you'], null, tick, projectId)
    window.addEventListener('focus', tick)
    window.addEventListener(CONDITION_TRIGGERS_CHANGED_EVENT, onChanged)
    return () => {
      live = false
      window.clearInterval(timer)
      unsubscribeFeed()
      window.removeEventListener('focus', tick)
      window.removeEventListener(CONDITION_TRIGGERS_CHANGED_EVENT, onChanged)
    }
  }, [applyDrafts, load, projectId, sessionId])

  const lastRefreshSignalRef = useRef(refreshSignal)
  useEffect(() => {
    if (lastRefreshSignalRef.current === refreshSignal) return
    lastRefreshSignalRef.current = refreshSignal
    if (projectId && sessionId) refresh()
  }, [projectId, refresh, refreshSignal, sessionId])

  return { projectId, drafts, setDrafts, refresh }
}

/**
 * Inline 1-click Draft approval cards shown in chat whenever the server reply gate holds
 * an outbound Slack or GitHub reply (#6961). Clicking Send executes the exact held MCP
 * call deterministically via approve_draft (never asking the LLM to re-generate or resend).
 */
export function SlackDraftCards({
  sessionId,
  waits,
  refreshSignal = 0,
  onChanged,
}: {
  sessionId: string
  waits?: ConditionTrigger[]
  refreshSignal?: number
  onChanged?: () => void
}) {
  const { projectId, drafts, setDrafts, refresh } = useSessionReplyDrafts(sessionId, refreshSignal)
  const [edits, setEdits] = useState<Record<string, string>>({})
  const [busyId, setBusyId] = useState('')
  const [sentIds, setSentIds] = useState<Record<string, boolean>>({})
  const [errorById, setErrorById] = useState<Record<string, string>>({})

  if (!projectId || drafts.length === 0) return null

  const approve = async (draft: HeldReplyDraft) => {
    setBusyId(draft.id)
    setErrorById(prev => ({ ...prev, [draft.id]: '' }))
    const edited = edits[draft.id]
    try {
      await conditionTriggersApi.approveDraft(projectId, draft.id, edited !== undefined ? edited : draft.text)
      setSentIds(prev => ({ ...prev, [draft.id]: true }))
      onChanged?.()
      window.setTimeout(() => {
        setDrafts(prev => prev.filter(d => d.id !== draft.id))
      }, 1500)
    } catch (err) {
      setErrorById(prev => ({ ...prev, [draft.id]: formatError(err, 'Could not send this draft.') }))
    } finally {
      setBusyId('')
    }
  }

  const dismiss = async (draft: HeldReplyDraft) => {
    setBusyId(draft.id)
    setErrorById(prev => ({ ...prev, [draft.id]: '' }))
    try {
      await conditionTriggersApi.dismissDraft(projectId, draft.id)
      setDrafts(prev => prev.filter(d => d.id !== draft.id))
      onChanged?.()
    } catch (err) {
      setErrorById(prev => ({ ...prev, [draft.id]: formatError(err, 'Could not skip this draft.') }))
    } finally {
      setBusyId('')
    }
  }

  const upgradeWatchToSafe = async (draft: HeldReplyDraft) => {
    const watch = waits?.find(w => w.id === draft.watch_id && w.reply_wait)
    if (!watch || !watch.reply_wait) return
    setBusyId(draft.id)
    setErrorById(prev => ({ ...prev, [draft.id]: '' }))
    try {
      await conditionTriggersApi.manage(
        projectId,
        'update',
        watch.id,
        { reply_wait: { ...watch.reply_wait, reply_mode: 'safe', auto_reply: true } },
        watch.revision,
        'work',
      )
      onChanged?.()
      refresh()
    } catch (err) {
      setErrorById(prev => ({ ...prev, [draft.id]: formatError(err, 'Could not update watch mode.') }))
    } finally {
      setBusyId('')
    }
  }

  return (
    <div className="mx-3 my-2 shrink-0 max-h-72 space-y-2 overflow-y-auto" data-testid="slack-draft-cards" aria-label="Held reply drafts">
      {drafts.map(draft => {
        const linkedWatch = waits?.find(w => w.id === draft.watch_id && w.reply_wait)
        const where = draftDisplayTarget(draft, linkedWatch)
        const value = edits[draft.id] ?? draft.text
        const busy = busyId === draft.id
        const sent = Boolean(sentIds[draft.id])
        const err = errorById[draft.id] || draft.error
        const canUpgradeSafe = Boolean(linkedWatch && draft.source === 'slack' && effectiveReplyMode(linkedWatch.reply_wait) === 'draft')

        return (
          <div
            key={draft.id}
            data-testid="slack-draft-card"
            className={`rounded-xl border bg-card text-xs shadow-sm ${sent ? 'border-emerald-500/40' : 'border-primary/35'}`}
          >
            <div className={`flex flex-wrap items-center justify-between gap-2 border-b border-border px-3 py-2 ${sent ? 'bg-emerald-500/10' : 'bg-primary/5'}`}>
              <span className="inline-flex min-w-0 items-center gap-1.5 font-medium text-foreground">
                {sent
                  ? <Check aria-hidden="true" className="h-3.5 w-3.5 shrink-0 text-emerald-600 dark:text-emerald-400" />
                  : <ShieldAlert aria-hidden="true" className="h-3.5 w-3.5 shrink-0 text-primary" />}
                <span className="truncate">{sent ? `Sent to ${where}` : `Draft reply for ${where}`}</span>
              </span>
              <span className={`rounded-full px-2 py-0.5 text-[10.5px] font-medium ${sent ? 'bg-emerald-500/15 text-emerald-700 dark:text-emerald-300' : 'bg-amber-500/15 text-amber-700 dark:text-amber-300'}`}>
                {sent ? 'Approved & sent' : formatDraftReason(draft.reason)}
              </span>
            </div>
            <div className="space-y-2 p-3">
              {sent ? (
                <p className="whitespace-pre-wrap text-foreground">{value}</p>
              ) : (
                <>
                  <textarea
                    data-testid="slack-draft-textarea"
                    aria-label={`Draft reply text for ${where}`}
                    value={value}
                    disabled={busy}
                    rows={3}
                    onChange={e => setEdits(prev => ({ ...prev, [draft.id]: e.target.value }))}
                    className="w-full resize-y rounded-lg border border-border bg-background px-2.5 py-2 text-xs text-foreground focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring disabled:opacity-50"
                  />
                  <div className="flex flex-wrap items-center gap-2">
                    <button
                      type="button"
                      data-testid="slack-draft-send"
                      disabled={busy || !value.trim()}
                      onClick={() => void approve(draft)}
                      className="inline-flex items-center gap-1.5 rounded-md bg-primary px-2.5 py-1 text-xs font-medium text-primary-foreground hover:bg-primary/90 disabled:opacity-50"
                    >
                      {busy ? <Loader2 aria-hidden="true" className="h-3 w-3 animate-spin" /> : <Send aria-hidden="true" className="h-3 w-3" />}
                      {`Send to ${where}`}
                    </button>
                    <button
                      type="button"
                      data-testid="slack-draft-skip"
                      disabled={busy}
                      onClick={() => void dismiss(draft)}
                      className="inline-flex items-center gap-1 rounded-md border border-border bg-background px-2 py-1 text-xs text-muted-foreground hover:bg-muted hover:text-foreground disabled:opacity-50"
                    >
                      <X aria-hidden="true" className="h-3 w-3" />
                      Skip
                    </button>
                    {canUpgradeSafe && (
                      <button
                        type="button"
                        data-testid="slack-draft-allow-safe"
                        disabled={busy}
                        onClick={() => void upgradeWatchToSafe(draft)}
                        className="ml-auto rounded px-1.5 py-1 text-[11px] text-primary hover:bg-primary/10 disabled:opacity-50"
                      >
                        {`Allow Auto (safe) for ${where}`}
                      </button>
                    )}
                  </div>
                </>
              )}
              {err && <p role="alert" className="text-[11px] text-destructive">{err}</p>}
            </div>
          </div>
        )
      })}
    </div>
  )
}

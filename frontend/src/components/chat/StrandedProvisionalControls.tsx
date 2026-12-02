import React, { useCallback, useContext, useEffect, useMemo, useState } from 'react'
import { useChatStore } from '../../stores/useChatStore'
import { useQueuedMessageControlsStore } from '../../stores/useQueuedMessageControlsStore'
import { isProvisionalUserMessage, readClientMessageId } from '../../utils/clientMessageIdentity'
import { recordChatSubmissionTelemetry } from '../../utils/chatDeliveryTelemetry'
import { deliveryTickState } from '../events/system/deliveryTickState'
import { ChatCompactingContext } from '../events/system/DeliveryTick'
import { MessageEditContext } from './EditResendMessage'
import { queuedMessageDelivered } from './QueuedMessageControls'
import { TID } from '../../testids'

// Grace period before an idle provisional bubble without a durable echo shows
// Send again · Edit · Remove, so a fresh send transitioning into a turn never flashes.
export const STRANDED_IDLE_GRACE_MS = 8_000

export type StrandedClassification =
  | { kind: 'none' }
  | { kind: 'busy' }
  | { kind: 'grace'; waitMs: number }
  | { kind: 'unconfirmed' }
  | { kind: 'idle_stranded' }

function parseIsoMs(raw: unknown): number {
  if (typeof raw !== 'string' || !raw.trim()) return 0
  const parsed = Date.parse(raw)
  return Number.isFinite(parsed) ? parsed : 0
}

function httpErrorStatus(error: unknown): number | undefined {
  return (error as { response?: { status?: number }; status?: number } | undefined)?.response?.status
    ?? (error as { status?: number } | undefined)?.status
}

export function classifyStrandedProvisional(input: {
  metadata?: Record<string, unknown>
  eventTimestamp?: string
  hasDurableSequence: boolean
  hasActiveQueueControls: boolean
  sessionBusy: boolean
  nowMs: number
  /** Local clock when the bubble was first observed, guarding against forward server clock skew. */
  observedAtMs?: number
}): StrandedClassification {
  const { metadata, eventTimestamp, hasDurableSequence, hasActiveQueueControls, sessionBusy, nowMs, observedAtMs } = input
  if (hasDurableSequence || metadata?.provisional !== true || metadata?.source === 'team_pair' || hasActiveQueueControls) {
    return { kind: 'none' }
  }
  const tickState = deliveryTickState(metadata)
  if (
    tickState === 'failed'
    || tickState === 'unflushed'
    || (metadata?.delivery_status === 'unconfirmed' && metadata?.confirmation !== 'confirmed')
  ) {
    return { kind: 'unconfirmed' }
  }
  if (sessionBusy) return { kind: 'busy' }
  const rawAnchorMs = parseIsoMs(metadata.confirmed_at) || parseIsoMs(eventTimestamp)
  const anchorMs = rawAnchorMs > 0 && observedAtMs && observedAtMs > 0
    ? Math.min(rawAnchorMs, observedAtMs)
    : rawAnchorMs
  if (anchorMs > 0) {
    const remaining = STRANDED_IDLE_GRACE_MS - (nowMs - anchorMs)
    if (remaining > 0) return { kind: 'grace', waitMs: Math.min(remaining, STRANDED_IDLE_GRACE_MS) }
  }
  return { kind: 'idle_stranded' }
}

export type StrandedProvisionalRecovery = {
  active: boolean
  mode: 'unconfirmed' | 'idle_stranded' | null
  busy: boolean
  canResend: boolean
  canEdit: boolean
  refusal: string
  removeError: string
  resend: () => Promise<void>
  edit: () => Promise<void>
  remove: () => Promise<void>
  retryFailed: () => Promise<void>
}

const DRAFT_PRESENT_REFUSAL = 'Your message box already has a draft. Clear or send it first, or use Send again / Remove.'
const SERVER_REMOVE_ERROR = "Couldn't reach the server to remove this message."

export function useStrandedProvisionalRecovery(input: {
  sessionId?: string
  eventId?: string
  eventTimestamp?: string
  editSequence?: number
  metadata?: Record<string, unknown>
  content: string
  attachments?: string[]
  onResend?: (text: string) => void
}): StrandedProvisionalRecovery {
  const { sessionId, eventId, eventTimestamp, editSequence, metadata, content, attachments = [], onResend } = input
  const controls = useQueuedMessageControlsStore(state => sessionId ? state.bySession[sessionId] : undefined)
  const compacting = useContext(ChatCompactingContext)
  const messageEdit = useContext(MessageEditContext)
  const [observedAtMs] = useState(Date.now)
  const [nowMs, setNowMs] = useState(Date.now)
  const [busy, setBusy] = useState(false)
  const [refusal, setRefusal] = useState('')
  const [removeError, setRemoveError] = useState('')
  const [failedAction, setFailedAction] = useState<'resend' | 'edit' | 'remove'>('remove')

  const clientId = typeof metadata?.client_message_id === 'string' ? metadata.client_message_id.trim() : ''
  const queuedMessage = clientId ? controls?.messages[clientId] : undefined
  const hasActiveQueueControls = Boolean(
    !queuedMessageDelivered(metadata)
    && controls
    && queuedMessage?.message_id
    && (queuedMessage.can_manage === true || queuedMessage.can_dismiss === true),
  )
  const hasDurableSequence = typeof editSequence === 'number' && editSequence > 0
  const writable = Boolean(sessionId && (controls || onResend))
  const sessionBusy = Boolean(controls?.busy || compacting !== '')

  const classification = useMemo<StrandedClassification>(() => {
    if (!writable) return { kind: 'none' }
    return classifyStrandedProvisional({
      metadata,
      eventTimestamp,
      hasDurableSequence,
      hasActiveQueueControls,
      sessionBusy,
      nowMs,
      observedAtMs,
    })
  }, [writable, metadata, eventTimestamp, hasDurableSequence, hasActiveQueueControls, sessionBusy, nowMs, observedAtMs])

  useEffect(() => {
    if (classification.kind !== 'grace') return
    const timer = window.setTimeout(() => setNowMs(Date.now()), classification.waitMs + 25)
    return () => window.clearTimeout(timer)
  }, [classification])

  // Refresh the clock when the session transitions back to idle so grace calculation is accurate.
  useEffect(() => {
    if (!sessionBusy) setNowMs(Date.now())
  }, [sessionBusy])

  // Clear the draft-present refusal automatically once the composer is cleared.
  useEffect(() => {
    if (refusal && controls?.canEdit !== false) setRefusal('')
  }, [refusal, controls?.canEdit])

  const mode = classification.kind === 'unconfirmed' || classification.kind === 'idle_stranded'
    ? classification.kind
    : null
  const active = mode !== null
  const tickState = deliveryTickState(metadata)
  const submissionId = clientId || eventId || (typeof metadata?.message_id === 'string' ? metadata.message_id : '')

  // Content-free telemetry: makes every stuck-bubble recovery prompt visible in server logs (#5326).
  useEffect(() => {
    if (!active || !sessionId || !submissionId) return
    recordChatSubmissionTelemetry('receipt_shown', sessionId, `${submissionId}:stranded`, {
      eventId: eventId || submissionId,
      deliveryStatus: mode === 'unconfirmed' ? 'stranded_unconfirmed' : 'stranded_idle',
      transport: tickState || 'unknown',
    })
  }, [active, mode, sessionId, submissionId, eventId, tickState])

  const removeFromLocalTranscript = useCallback(() => {
    if (!sessionId) return
    useChatStore.getState().patchTabEvents(sessionId, events => events.filter(event => {
      if (!isProvisionalUserMessage(event)) return true
      if (eventId && event.id === eventId) return false
      if (clientId && readClientMessageId(event) === clientId) return false
      return true
    }))
  }, [sessionId, eventId, clientId])

  const clearOrphanedQueueIfAny = useCallback(async () => {
    const metaQueueId = typeof metadata?.queue_message_id === 'string' ? metadata.queue_message_id.trim() : ''
    const queueMessageId = metaQueueId || (clientId ? controls?.startedQueueIds?.[clientId] || '' : '')
    if (!queueMessageId || !controls?.removeOrphanedQueueMessage) return
    try {
      await controls.removeOrphanedQueueMessage(queueMessageId)
    } catch (error) {
      // 404 means the server already cleaned up the queue row.
      if (httpErrorStatus(error) === 404) return
      throw error
    }
  }, [metadata?.queue_message_id, clientId, controls])

  const logAction = useCallback((action: 'resend' | 'edit' | 'remove') => {
    if (!sessionId || !submissionId) return
    recordChatSubmissionTelemetry('send_decision', sessionId, `${submissionId}:${action}`, {
      eventId: eventId || submissionId,
      deliveryStatus: `stranded_${action}`,
      transport: 'stranded_recovery',
    })
  }, [sessionId, submissionId, eventId])

  const canResend = Boolean(onResend && content.trim())
  const canEdit = Boolean((controls?.restoreDraft || messageEdit?.putInComposer) && (content.trim() || attachments.length > 0))

  const resend = useCallback(async () => {
    if (busy || !onResend || !content.trim()) return
    setBusy(true)
    setRefusal('')
    setRemoveError('')
    try {
      await clearOrphanedQueueIfAny()
      removeFromLocalTranscript()
      logAction('resend')
      onResend(content)
    } catch {
      setFailedAction('resend')
      setRemoveError(SERVER_REMOVE_ERROR)
    } finally {
      setBusy(false)
    }
  }, [busy, onResend, content, clearOrphanedQueueIfAny, removeFromLocalTranscript, logAction])

  const edit = useCallback(async () => {
    if (busy || !canEdit) return
    if (controls?.canEdit === false) {
      setRefusal(DRAFT_PRESENT_REFUSAL)
      return
    }
    setBusy(true)
    setRefusal('')
    setRemoveError('')
    try {
      await clearOrphanedQueueIfAny()
      removeFromLocalTranscript()
      logAction('edit')
      if (controls?.restoreDraft) controls.restoreDraft(content, attachments)
      else messageEdit?.putInComposer(content)
    } catch {
      setFailedAction('edit')
      setRemoveError(SERVER_REMOVE_ERROR)
    } finally {
      setBusy(false)
    }
  }, [busy, canEdit, controls, clearOrphanedQueueIfAny, removeFromLocalTranscript, logAction, content, attachments, messageEdit])

  const remove = useCallback(async () => {
    if (busy) return
    setBusy(true)
    setRefusal('')
    setRemoveError('')
    try {
      await clearOrphanedQueueIfAny()
      removeFromLocalTranscript()
      logAction('remove')
    } catch {
      setFailedAction('remove')
      setRemoveError(SERVER_REMOVE_ERROR)
    } finally {
      setBusy(false)
    }
  }, [busy, clearOrphanedQueueIfAny, removeFromLocalTranscript, logAction])

  const retryFailed = useCallback(async () => {
    if (failedAction === 'resend') return resend()
    if (failedAction === 'edit') return edit()
    return remove()
  }, [failedAction, resend, edit, remove])

  return { active, mode, busy, canResend, canEdit, refusal, removeError, resend, edit, remove, retryFailed }
}

/** Inline Send again · Edit · Remove actions for a stranded provisional bubble (#5326). */
export const StrandedProvisionalActions: React.FC<{ recovery: StrandedProvisionalRecovery }> = ({ recovery }) => {
  if (!recovery.active) return null
  const items: React.ReactNode[] = []
  if (recovery.canResend) {
    items.push(
      <button
        key="resend"
        type="button"
        data-testid={TID.STRANDED_MESSAGE_RESEND}
        disabled={recovery.busy}
        onClick={() => { void recovery.resend() }}
        className="font-medium text-primary underline-offset-2 hover:underline disabled:opacity-40 disabled:no-underline"
      >
        Send again
      </button>,
    )
  }
  if (recovery.canEdit) {
    items.push(
      <button
        key="edit"
        type="button"
        data-testid={TID.STRANDED_MESSAGE_EDIT}
        disabled={recovery.busy}
        onClick={() => { void recovery.edit() }}
        className="text-muted-foreground underline-offset-2 hover:text-foreground hover:underline disabled:opacity-40 disabled:no-underline"
      >
        Edit
      </button>,
    )
  }
  items.push(
    <button
      key="remove"
      type="button"
      data-testid={TID.STRANDED_MESSAGE_REMOVE}
      disabled={recovery.busy}
      onClick={() => { void recovery.remove() }}
      className="text-muted-foreground underline-offset-2 hover:text-foreground hover:underline disabled:opacity-40 disabled:no-underline"
    >
      Remove
    </button>,
  )
  return (
    <span data-testid={TID.STRANDED_MESSAGE_CONTROLS} data-state={recovery.mode ?? undefined} className="inline-flex flex-wrap items-center gap-x-1.5 text-[11px]">
      {items.map((item, index) => (
        <React.Fragment key={index}>
          {index > 0 && <span aria-hidden="true" className="text-border">·</span>}
          {item}
        </React.Fragment>
      ))}
    </span>
  )
}

/** Quiet explanation and inline refusal/error line below a stranded provisional bubble (#5326). */
export const StrandedProvisionalNotice: React.FC<{ recovery: StrandedProvisionalRecovery }> = ({ recovery }) => {
  if (!recovery.active) return null
  const baseText = recovery.mode === 'unconfirmed'
    ? 'Delivery unconfirmed. It will not be sent again automatically.'
    : 'No reply started. You can send it again or remove it.'
  return (
    <div data-testid={TID.STRANDED_MESSAGE_NOTICE} className="mt-0.5 flex max-w-full flex-col items-end gap-0.5 text-right text-[11px]">
      {!recovery.removeError && (
        <p className={recovery.mode === 'unconfirmed' ? 'text-amber-500' : 'text-muted-foreground'}>
          {baseText}
        </p>
      )}
      {recovery.refusal && (
        <p role="status" className="text-amber-500">{recovery.refusal}</p>
      )}
      {recovery.removeError && (
        <p role="alert" className="text-destructive">
          {recovery.removeError}{' '}
          <button
            type="button"
            disabled={recovery.busy}
            onClick={() => { void recovery.retryFailed() }}
            className="font-medium text-primary underline-offset-2 hover:underline disabled:opacity-40"
          >
            Try again
          </button>
        </p>
      )}
    </div>
  )
}

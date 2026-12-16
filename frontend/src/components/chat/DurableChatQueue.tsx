import { forwardRef, useCallback, useEffect, useImperativeHandle, useMemo, useRef, useState } from 'react'
import { useQuery, useQueryClient } from '@tanstack/react-query'
import { agentApi } from '../../services/api'
import { chatModelChangedEvent, useChatStore } from '../../stores/useChatStore'
import { captureChatIdentity, isChatIdentityCurrent } from '../../utils/chatIdentity'
import { clientMessageEventId, isProvisionalUserMessage, pendingQueuedProvisionals, userMessageMetadata } from '../../utils/clientMessageIdentity'
import { useQueuedMessageControlsStore, type SwitchAndContinueOptions } from '../../stores/useQueuedMessageControlsStore'
import { chatContextChangedEvent, chatSendMessageEvent } from '../../products/work/ChatContextItems'
import { workChatModelsQueryKey } from '../../products/work/useWorkChatModels'
import { composerTextFromSentMessage } from '../../utils/chatMessageContent'
import type { AgentProfileEffectiveChatModel } from '../../services/api-types'
import type { PendingQueuedMessage, UsageLimitFallbackAccount } from '../../../shared/session/types'

export interface DurableChatQueueHandle { recallLatest: () => boolean }

/** A queued bubble the server has handed to the agent stays visible as being sent until its durable user row replaces it. */
function markDelivering(sessionId: string, ids: Set<string>) {
  // Use patchTabEvents (never setTabEvents) so pending micro-batched tool events are preserved.
  useChatStore.getState().patchTabEvents(sessionId, events => events.map(event => {
    if (!ids.has(event.id) || !isProvisionalUserMessage(event) || userMessageMetadata(event).delivery_status === 'delivering') return event
    const outer = event.data as unknown as Record<string, unknown>
    const inner = (outer.data ?? {}) as Record<string, unknown>
    return { ...event, data: { ...outer, data: { ...inner, metadata: { ...userMessageMetadata(event), confirmation: undefined, delivery_status: 'delivering' } } } } as typeof event
  }))
}

/** Drop provisional queued bubbles whose queue row left the server queue cleanly (#6857).
 * Durable echoes, failed sends, and still-unconfirmed delivering bubbles stay untouched. */
export function pruneRemovedQueuedProvisionals<T extends { id?: string; type?: string; data?: unknown }>(
  events: T[],
  removedIds: ReadonlySet<string>,
): T[] {
  if (removedIds.size === 0) return events
  return events.filter(event => {
    if (!event.id || !removedIds.has(event.id)) return true
    if (!isProvisionalUserMessage(event as never)) return true
    const metadata = userMessageMetadata(event as never)
    if (metadata.confirmation === 'failed') return true
    if (metadata.delivery_status === 'queued_for_turn') return false
    if (metadata.delivery_status === 'delivering' && metadata.confirmation === 'confirmed') return false
    return true
  })
}

/** This is the server queue, never a second browser dispatch worker. */
export const DurableChatQueue = forwardRef<DurableChatQueueHandle, {
  sessionId: string; tabId: string; busy: boolean
  canEdit?: boolean; onEdit?: (content: string, attachments?: string[], requestedSkillId?: string) => void
}>(function DurableChatQueue({ sessionId, tabId, busy, canEdit = true, onEdit }, ref) {
  const [identity] = useState(captureChatIdentity)
  const [action, setAction] = useState<string | null>(null)
  const [error, setError] = useState('')
  const previous = useRef<PendingQueuedMessage[]>([])
  const client = useQueryClient()
  const key = useMemo(() => ['chat-queued-messages', identity, sessionId] as const, [identity, sessionId])
  const owns = useCallback(() => isChatIdentityCurrent(identity) && useChatStore.getState().getTab(tabId)?.sessionId === sessionId, [identity, tabId, sessionId])
  const query = useQuery({
    queryKey: key,
    queryFn: async () => {
      const messages = await agentApi.getChatQueueState(sessionId)
      if (!owns()) throw new Error('Conversation changed')
      return messages
    },
    enabled: isChatIdentityCurrent(identity),
    refetchInterval: state => {
      const recoveryState = state.state.data?.usage_limit_recovery?.state
      return busy || state.state.data?.messages.length || recoveryState === 'scheduled' || recoveryState === 'started' ? 2000 : false
    },
    refetchOnWindowFocus: true,
  })
  // Refresh the server queue when a running turn ends so a newly armed usage-limit
  // continuation appears immediately instead of staying on the pre-failure poll (#8272).
  const prevBusyRef = useRef(busy)
  useEffect(() => {
    const wasBusy = prevBusyRef.current
    prevBusyRef.current = busy
    if (wasBusy && !busy && owns()) {
      void client.invalidateQueries({ queryKey: key })
    }
  }, [busy, owns, client, key])
  // The server arms the continuation just after the turn ends, so the refresh above can still read
  // "not scheduled" and then stop polling. Its usage_limit_notice says it is armed: refresh again then.
  const armedNoticeId = useChatStore(state => {
    const events = state.tabEvents[sessionId]
    if (!events) return ''
    for (let i = events.length - 1; i >= Math.max(0, events.length - 50); i--) {
      if (events[i].type === 'usage_limit_notice') return events[i].id
    }
    return ''
  })
  useEffect(() => {
    if (armedNoticeId && owns()) void client.invalidateQueries({ queryKey: key })
  }, [armedNoticeId, owns, client, key])
  useEffect(() => {
    if (!query.data || !owns()) return
    // Server deliveries have no sending browser to create their pending card.
    // Project the authoritative queue through the same identity-based echo path.
    const store = useChatStore.getState()
    const pending = pendingQueuedProvisionals(query.data.messages, store.getTabEvents(sessionId), sessionId)
    if (pending.length) store.addTabEvents(sessionId, pending)
    const currentIds = new Set(query.data.messages.map(message => message.client_message_id))
    const removedIds = new Set(previous.current.filter(message => !message.steering && !currentIds.has(message.client_message_id))
      .map(message => clientMessageEventId(message.client_message_id)))
    previous.current = query.data.messages
    const startedIds = new Set(query.data.messages.filter(message => message.started).map(message => clientMessageEventId(message.client_message_id)))
    if (startedIds.size) markDelivering(sessionId, startedIds)
    if (removedIds.size) {
      const store = useChatStore.getState()
      const events = store.getTabEvents(sessionId)
      // A removed queue row can no longer remain a queued or confirmed-delivering provisional bubble.
      // A durable user echo is always retained.
      store.setTabEvents(sessionId, pruneRemovedQueuedProvisionals(events, removedIds))
    }
  }, [query.data, sessionId, owns])

  const change = async (message: PendingQueuedMessage, steer: boolean, retry = false, edit = false) => {
    if ((message.can_manage !== true && !(message.can_dismiss === true && !steer && !edit)) || !message.message_id || action || !owns() || (edit && message.attachment_pending)) return
    setAction(message.message_id)
    setError('')
    try {
      let steered = false
      if (retry) await agentApi.retryQueuedMessage(sessionId, message.message_id)
      else if (steer) steered = await agentApi.steerQueuedMessage(sessionId, message.message_id)
      else await agentApi.removeQueuedMessage(sessionId, message.message_id)
      if (!owns()) return
      if (steered) {
        markDelivering(sessionId, new Set([clientMessageEventId(message.client_message_id)]))
      } else if (!steer && !retry) {
        const store = useChatStore.getState()
        const id = clientMessageEventId(message.client_message_id)
        store.setTabEvents(sessionId, store.getTabEvents(sessionId).filter(event => event.id !== id || !isProvisionalUserMessage(event)))
      }
      if (edit) onEdit?.(composerTextFromSentMessage(message.content, message.requested_skill_id), message.attachment_paths, message.requested_skill_id)
      await client.invalidateQueries({ queryKey: key })
    } catch {
      if (owns()) {
        setError('Could not update this queued message. Refreshing its status…')
        await client.invalidateQueries({ queryKey: key })
      }
    } finally {
      if (owns()) setAction(null)
    }
  }
  // A started message already sits in the chat as a sending bubble until its turn's user row replaces it.
  const messages = (query.data?.messages ?? []).filter(message => !message.started)
  useImperativeHandle(ref, () => ({ recallLatest: () => {
    if (!canEdit || !onEdit || !owns()) return false
    const message = [...messages].reverse().find(message => message.can_manage === true && message.message_id && !message.steering && !message.delivery_error && !message.attachment_pending)
    if (!message) return false
    if (!action) void change(message, false, false, true)
    return true
  } }))
  // The queued message's own row in the chat shows its controls (Edit, Steer now, Retry, remove); there is no separate bar.
  const publish = useQueuedMessageControlsStore(state => state.set)
  const changeRef = useRef(change)
  changeRef.current = change
  const cancelingRecoveryRef = useRef(false)
  const switchingRecoveryRef = useRef(false)
  const data = query.data?.messages
  const recovery = query.data?.usage_limit_recovery
  useEffect(() => {
    const byId: Record<string, PendingQueuedMessage> = {}
    const startedQueueIds: Record<string, string> = {}
    for (const message of data ?? []) {
      if (!message.client_message_id) continue
      if (message.started) {
        if (message.message_id) startedQueueIds[message.client_message_id] = message.message_id
      } else {
        byId[message.client_message_id] = message
      }
    }
    publish(sessionId, {
      messages: byId,
      startedQueueIds,
      busy,
      recovery,
      cancelRecovery: async () => {
        if (cancelingRecoveryRef.current || !owns() || !recovery?.can_cancel || !recovery.message_id) return
        cancelingRecoveryRef.current = true
        try {
          await agentApi.removeQueuedMessage(sessionId, recovery.message_id)
          if (owns()) await client.invalidateQueries({ queryKey: key })
        } finally {
          cancelingRecoveryRef.current = false
        }
      },
      loadFallbacks: async () => {
        if (!owns()) return undefined
        const next = await agentApi.getChatQueueState(sessionId, { fallbacks: true })
        if (!owns()) return undefined
        // Seed the shared queue cache with the fresh response so a newly armed
        // scheduled recovery updates controls.recovery and resumes polling (#8272).
        client.setQueryData(key, next)
        return next.usage_limit_recovery
      },
      loadCapacityChoices: async () => (await agentApi.getChatQueueState(sessionId, { fallbacks: true, reason: 'model_capacity' })).usage_limit_recovery ?? { state: 'unavailable', can_cancel: false },
      switchAndContinue: async (account: UsageLimitFallbackAccount, reasonOrOptions?: 'model_capacity' | SwitchAndContinueOptions) => {
        if (switchingRecoveryRef.current || !owns()) return
        switchingRecoveryRef.current = true
        try {
          const opts: SwitchAndContinueOptions = typeof reasonOrOptions === 'string'
            ? { reason: reasonOrOptions }
            : (reasonOrOptions ?? {})
          const meta = useChatStore.getState().getTab(tabId)?.metadata
          const profileId = meta?.agentProfileId || ''
          const projectId = meta?.agentProfileOnlineProject?.id || meta?.agentProfileProjectId || ''
          const conversationKey = meta?.agentProfileConversationKey || (meta?.agentProfileIsDefaultAgent ? projectId : '')
          const chosenModelId = opts.modelId || account.model_id || ''
          const chosenEffort = opts.reasoningEffort !== undefined
            ? opts.reasoningEffort
            : (account.same_provider ? (meta?.agentProfileReasoningEffort || '') : '')
          const switchLabel = opts.modelLabel && !account.display_name.includes(opts.modelLabel)
            ? `${account.display_name} · ${opts.modelLabel}`
            : account.display_name
          const result = await agentApi.setChatContext({
            session_id: sessionId,
            action: 'switch_and_continue',
            switch: {
              project_id: projectId,
              engine: account.engine,
              model_id: chosenModelId,
              ...(chosenEffort ? { reasoning_effort: chosenEffort } : {}),
              connection_id: account.connection_id,
              label: switchLabel,
              ...(opts.reason ? { reason: opts.reason } : {}),
            },
          })
          window.dispatchEvent(new CustomEvent(chatContextChangedEvent, { detail: result.context }))
          if (result.message) useChatStore.getState().addToast(result.message, 'success')
          if (profileId && projectId) {
            if (conversationKey) {
              client.setQueriesData<{ effective_chat_models?: AgentProfileEffectiveChatModel[] }>(
                { queryKey: workChatModelsQueryKey(profileId, projectId) },
                prev => {
                  if (!prev || !Array.isArray(prev.effective_chat_models)) return prev
                  return {
                    ...prev,
                    effective_chat_models: prev.effective_chat_models.map(item =>
                      item.conversation_key !== conversationKey ? item : {
                        ...item,
                        engine: account.engine,
                        provider: account.provider,
                        model_id: chosenModelId || item.model_id,
                        reasoning_effort: chosenEffort,
                        connection_id: account.connection_id,
                        display_label: opts.modelLabel || item.display_label,
                        own_model: true,
                        error: undefined,
                      },
                    ),
                  }
                },
              )
            }
            useChatStore.getState().setTabMetadata(tabId, {
              agentProfileEngine: account.engine,
              ...(chosenModelId ? { agentProfileModelID: chosenModelId } : {}),
              agentProfileReasoningEffort: chosenEffort || undefined,
              agentProfileConnectionID: account.connection_id,
              ...(opts.modelLabel ? { agentProfileChatModelLabel: opts.modelLabel } : {}),
              agentProfileChatModelOverride: true,
              agentProfileModelUnavailable: undefined,
              agentProfileRuntimeDirty: Boolean(sessionId),
            })
            window.dispatchEvent(new CustomEvent(chatModelChangedEvent, { detail: { sessionId } }))
            await client.invalidateQueries({ queryKey: workChatModelsQueryKey(profileId, projectId) })
          }
          if (owns()) await client.invalidateQueries({ queryKey: key })
          if (result.starter_message) {
            window.dispatchEvent(new CustomEvent(chatSendMessageEvent, { detail: { sessionId, text: result.starter_message } }))
          }
        } catch (cause) {
          const detail = (cause as { response?: { data?: { error?: string | { message?: string } } } })?.response?.data?.error
          const reason = typeof detail === 'string' ? detail : detail?.message
          throw new Error(reason || 'Could not switch to that account. Try another account or open AI accounts.')
        } finally {
          switchingRecoveryRef.current = false
        }
      },
      busyMessageId: action,
      canEdit,
      editable: Boolean(onEdit),
      act: (message, kind) => void changeRef.current(message, kind === 'steer', kind === 'retry', kind === 'edit'),
      restoreDraft: onEdit ? (content, attachments) => { if (owns()) onEdit(composerTextFromSentMessage(content), attachments) } : undefined,
      removeOrphanedQueueMessage: async (messageId: string) => {
        if (!owns()) return
        await agentApi.removeQueuedMessage(sessionId, messageId)
        if (owns()) await client.invalidateQueries({ queryKey: key })
      },
    })
  }, [data, recovery, action, busy, canEdit, onEdit, sessionId, tabId, publish, owns, client, key])
  useEffect(() => () => publish(sessionId, undefined), [sessionId, publish])
  if (!error && !query.isError) return null
  return <p role="alert" className="mb-1 text-xs text-amber-500">{error || 'Could not refresh queued messages.'}
    <button type="button" className="ml-2 underline" onClick={() => void query.refetch()}>Retry</button>
  </p>
})

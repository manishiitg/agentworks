import { create } from 'zustand'
import type { PendingQueuedMessage, UsageLimitFallbackAccount, UsageLimitRecoveryStatus } from '../../shared/session/types'

/** Optional model/effort override when switching accounts or CLIs from a recovery card (#8272). */
export interface SwitchAndContinueOptions {
  modelId?: string
  reasoningEffort?: string
  modelLabel?: string
  reason?: 'model_capacity'
}

/** What the queued message's own row in the chat needs to show its controls. The server queue stays the source of truth: DurableChatQueue polls it and owns the actions. */
export interface QueuedMessageControls {
  recovery?: UsageLimitRecoveryStatus
  cancelRecovery?: () => Promise<void>
  switchAndContinue?: (account: UsageLimitFallbackAccount, reasonOrOptions?: 'model_capacity' | SwitchAndContinueOptions) => Promise<void>
  loadFallbacks?: () => Promise<UsageLimitRecoveryStatus | undefined | void>
  /** #6125: the server's choices for a model-at-capacity card (kept by the card, not the queue poll). */
  loadCapacityChoices?: () => Promise<UsageLimitRecoveryStatus>
  messages: Record<string, PendingQueuedMessage> // by client_message_id
  /** Server queue message IDs for rows already marked started, by client_message_id (#5326). */
  startedQueueIds?: Record<string, string>
  /** True while a conversation turn is currently running for this session (#5326). */
  busy?: boolean
  busyMessageId: string | null
  canEdit: boolean
  editable: boolean
  act: (message: PendingQueuedMessage, kind: 'edit' | 'steer' | 'retry' | 'remove') => void
  /** Put a recovered stranded message back into this chat's composer (#5326). */
  restoreDraft?: (content: string, attachments?: string[]) => void
  /** Best-effort removal of an orphaned server queue row when removing a stranded provisional (#5326). */
  removeOrphanedQueueMessage?: (messageId: string) => Promise<void>
}

interface Store {
  bySession: Record<string, QueuedMessageControls | undefined>
  set: (sessionId: string, controls: QueuedMessageControls | undefined) => void
}

export const useQueuedMessageControlsStore = create<Store>(set => ({
  bySession: {},
  set: (sessionId, controls) => set(state => {
    const bySession = { ...state.bySession }
    if (controls) bySession[sessionId] = controls
    else delete bySession[sessionId]
    return { bySession }
  }),
}))

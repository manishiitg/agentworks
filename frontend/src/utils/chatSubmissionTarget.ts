import type { FileContextItem } from '../stores/types'

export interface ChatSubmissionOptions {
  requestedSkillId?: string
  requestedSkillLabel?: string // optimistic display only; never dispatch authority
  /** The Plan switch was on for this message (#3699). */
  planMode?: boolean
  /** At least part of this message came from voice dictation (#6941). */
  dictated?: boolean
  pendingAttachments?: { hash: string; name: string }[]
  fileContext?: FileContextItem[]
  fileContextConsumed?: boolean
  deliveryMode?: 'steer' | 'queue'
  isAutoNotification?: boolean
  sourceTabId?: string
  sourceSessionId?: string
  sourceComposerId?: string
  identity?: number
  submissionId?: string
  submittedAtPerformanceMS?: number
  submittedAtClientTime?: string
  optimisticUserEventId?: string
  onRejected?: (failure: { message: string; code?: string }) => void
  queuedDelivery?: boolean
  builderHandoff?: { tabId?: string; sessionId?: string }
}

// PLAT-746-938: a file-only message is content; an empty composer is not.
export function hasChatSubmissionContent(text: string, files: readonly FileContextItem[] = [], pending: readonly { hash: string; name: string }[] = [], requestedSkillId?: string): boolean {
  return Boolean(text.trim() || files.length || pending.length || requestedSkillId)
}

// Only submissions already pending from the same composer share its newly
// created conversation. Returning to Builder mounts a different composer.
const pendingBuilders = new Map<string, { target: NonNullable<ChatSubmissionOptions['builderHandoff']>; count: number }>()
export function acquireBuilderSubmission(key: string) {
  let batch = pendingBuilders.get(key)
  if (!batch) {
    batch = { target: {}, count: 0 }
    pendingBuilders.set(key, batch)
  }
  batch.count++
  const owned = batch
  return { target: owned.target, release: () => {
    if (--owned.count === 0 && pendingBuilders.get(key) === owned) pendingBuilders.delete(key)
  } }
}

// Only an authoritative reconciled rejection proves that a retry can use a
// fresh receipt. Network failures, conflicts and uncertainty retain identity.
// turn_running is authoritative: the backend answered before the lane, so the
// message was provably never sent or queued.
export function isConfirmedUndeliveredSubmission(error: unknown): boolean {
  if (typeof error !== 'object' || error === null || !('response' in error)) return false
  const response = (error as { response?: { status?: number; data?: { error?: string } } }).response
  return response?.status === 409 && (response.data?.error === 'delivery_not_sent' || response.data?.error === 'turn_running')
}

// A committed upload keeps its writer-issued identity after the upload UI
// closes. Typed/selected file paths alone never mint attachment admission.
export function submittedChatAttachmentReferences(files: readonly FileContextItem[] = [], pending: readonly { hash: string; name: string }[] = []) {
  const refs = new Map<string, { hash: string; name: string }>()
  for (const ref of [...pending, ...files.flatMap(file => file.admittedAttachment ? [file.admittedAttachment] : [])]) refs.set(ref.hash, { ...ref })
  return [...refs.values()]
}

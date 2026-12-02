// The chat stream says a chat's review threads changed (a review_thread or
// reply_review_outcome event arrived). Kept apart from both stores so the chat
// store can announce it without importing the review store.
type Listener = (sessionId: string) => void

const listeners = new Set<Listener>()

export const REVIEW_THREAD_EVENT_TYPES: ReadonlySet<string> = new Set(['review_thread', 'reply_review_outcome'])

export function onReviewThreadsChanged(listener: Listener): () => void {
  listeners.add(listener)
  return () => { listeners.delete(listener) }
}

export function notifyReviewThreadsChanged(sessionId: string, events: ReadonlyArray<{ type?: string }>): void {
  if (!sessionId || !events.some(event => REVIEW_THREAD_EVENT_TYPES.has(event.type || ''))) return
  for (const listener of listeners) listener(sessionId)
}

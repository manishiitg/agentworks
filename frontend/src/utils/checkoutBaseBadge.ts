import type { ChatCheckout, CheckoutBaseState } from './chatChangedPaths'

/** What the checkout row's badge says (#5627, approved branch-status-badge-mockup); null shows nothing. */
export type CheckoutBaseBadge = {
  tone: 'behind' | 'conflict'
  label: string
  title: string
  detail: string
  ask: string
  askLabel: string
  files: string[]
  fetched: string
  stale: boolean
}

const STALE_SECONDS = 24 * 60 * 60
const operation: Record<string, string> = { merge: 'merge', rebase: 'rebase', cherry_pick: 'cherry-pick' }

/** "fetched 12 min ago" from Unix seconds; "never fetched" when 0 or absent. */
export function fetchedAgo(fetchedAt: number | undefined, nowSeconds = Date.now() / 1000): string {
  if (!fetchedAt) return 'never fetched'
  const seconds = Math.max(0, nowSeconds - fetchedAt)
  if (seconds < 60) return 'fetched just now'
  if (seconds < 3600) return `fetched ${Math.round(seconds / 60)} min ago`
  if (seconds < 2 * 86400) return `fetched ${Math.round(seconds / 3600)} h ago`
  return `fetched ${Math.round(seconds / 86400)} days ago`
}

const fileList = (files: string[]) => files.length > 6 ? `${files.slice(0, 6).join(', ')} and ${files.length - 6} more` : files.join(', ')

export function checkoutBaseBadge(checkout: ChatCheckout, nowSeconds = Date.now() / 1000): CheckoutBaseBadge | null {
  const state: CheckoutBaseState | undefined = checkout.base_state
  if (!state) return null
  const base = state.base.replace(/^origin\//, '') || 'the base branch'
  const where = checkout.root || 'the project folder'
  const files = state.conflict_files || []
  const fetched = fetchedAgo(state.fetched_at, nowSeconds)
  const stale = !state.fetched_at || nowSeconds - state.fetched_at > STALE_SECONDS
  if (state.conflict && state.conflict !== 'would_conflict') {
    const op = operation[state.conflict] || state.conflict
    return {
      tone: 'conflict', label: `${op} half done`, title: `A ${op} is half done in this checkout`, files, fetched, stale,
      detail: files.length ? `${files.length === 1 ? '1 file still has' : `${files.length} files still have`} conflicts. The checkout is stuck until it's finished or aborted.` : 'The checkout is stuck until it\'s finished or aborted.',
      askLabel: 'Ask the agent to finish it',
      ask: `In ${where}, a ${op} is half done${files.length ? ` (conflicts in: ${fileList(files)})` : ''}. Finish it by resolving the conflicts, or abort it if that is safer, and tell me which you did.`,
    }
  }
  if (state.conflict === 'would_conflict') {
    return {
      tone: 'conflict', label: `conflicts with ${base}`, title: `Merging into ${base} would clash`, files, fetched, stale,
      detail: `${base} changed the same lines as this branch${files.length ? ' in:' : '.'}`,
      askLabel: 'Ask the agent to fix it',
      ask: `In ${where}, ${checkout.branch} clashes with ${base}${files.length ? ` in: ${fileList(files)}` : ''}. Fetch, rebase ${checkout.branch} onto ${state.base}, resolve the conflicts keeping both sides' intent, and tell me what you chose.`,
    }
  }
  if (state.behind > 0) {
    return {
      tone: 'behind', label: `${state.behind} behind ${base}`, title: `${state.behind} ${state.behind === 1 ? 'commit' : 'commits'} behind ${base}`, files: [], fetched, stale,
      detail: state.ahead > 0 ? `${base} moved on since this branch started. No clashes expected.` : `${base} moved on. This branch has nothing of its own yet, so it can simply move forward.`,
      askLabel: 'Ask the agent to update it',
      ask: `In ${where}, bring ${base} into ${checkout.branch}: fetch, then rebase onto ${state.base}. Fix any conflicts, then tell me what changed.`,
    }
  }
  return null
}

import type { PollingEvent } from '../services/api-types'

export type CodingAgentChoiceAnswer = { id: string; selectedLabels: string[]; otherText?: string }

export type CodingAgentQuestionPrompt = {
  provider: string
  promptId: string
  state: 'pending' | 'answered' | 'interrupted' | 'unanswered'
  questions: Array<{ id: string; header: string; question: string; multiSelect: boolean; allowOther?: boolean; minSelections?: number; maxSelections?: number; options: Array<{ label: string; description: string }> }>
  answers: CodingAgentChoiceAnswer[]
  statusMessage?: string
  requestKind?: 'question' | 'command_approval' | 'plan_approval' | 'form'
  /** A worker chat's question the server sent to its parent chat; the person can still answer it here. */
  forwardedTo?: string
  /** When it was answered (the settled event's time). */
  answeredAt?: string
  /** A worker's question that goes to its parent at this time if the person doesn't answer (server: forward_at, #6139). */
  forwardAt?: string
  forwardParent?: string
  forwardMinutes?: number
  /** The person kept it, or wrote instead: the countdown stopped. */
  forwardKept?: boolean
}

// A question the agent asks never traps the person: they can skip it or type their own answer in the message box.
export const SKIPPED_QUESTION_ANSWER = 'No answer: the person skipped this question. Continue with your best judgment, or ask again in plain text.'

/** Every question takes a typed answer, so the message box and Skip can answer it. */
export function takesTypedAnswer(prompt: Pick<CodingAgentQuestionPrompt, 'questions'>) {
  return prompt.questions.length > 0 && prompt.questions.every(question => question.allowOther)
}

/** The same typed text answers every question of a prompt. */
export function typedAnswers(prompt: Pick<CodingAgentQuestionPrompt, 'questions'>, text: string): CodingAgentChoiceAnswer[] {
  return prompt.questions.map(question => ({ id: question.id, selectedLabels: [], otherText: text }))
}

export type CodingAgentQuestionAnswerHandler = (provider: string, promptId: string, answers: CodingAgentChoiceAnswer[], auto?: boolean) => Promise<void>

const record = (value: unknown): Record<string, unknown> => value && typeof value === 'object' ? value as Record<string, unknown> : {}
const text = (value: unknown) => typeof value === 'string' ? value.trim() : ''

// Both chat renderers fold requested/settled events into the original card.
// Correlation uses the provider AND prompt ID; question IDs can recur later.
export function codingAgentQuestionCards(events: PollingEvent[]) {
  const cards = new Map<string, CodingAgentQuestionPrompt>()
  const pending = new Map<string, CodingAgentQuestionPrompt>()
  // The newest card per key, answered or not: a forward update can arrive after it settled.
  const latest = new Map<string, CodingAgentQuestionPrompt>()
  const hiddenEvents = new Set<string>()
  for (const event of events) {
    if (event.type !== 'coding_agent_question') continue
    const outer = record(event.data)
    const payload = record(outer.data || outer)
    const provider = text(payload.provider)
    const promptId = text(payload.prompt_id)
    if (!promptId) continue
    const key = `${provider}:${promptId}`
    if (payload.kind === 'requested' || payload.kind === 'user_input_prompt_requested' || payload.kind === 'recovered') {
      if (pending.has(key)) {
        if (payload.kind === 'recovered') pending.get(key)!.statusMessage = text(record(payload.metadata).message) || undefined
        hiddenEvents.add(event.id); continue
      }
      const questions = (Array.isArray(payload.questions) ? payload.questions : []).map(value => {
        const q = record(value)
        return {
          id: text(q.id), header: text(q.header), question: text(q.question), multiSelect: q.multi_select === true || q.multiSelect === true,
          allowOther: q.allow_other === true,
          minSelections: typeof q.min_selections === 'number' ? q.min_selections : undefined,
          maxSelections: typeof q.max_selections === 'number' ? q.max_selections : undefined,
          options: (Array.isArray(q.options) ? q.options : []).map(option => {
            const o = record(option)
            return { label: text(o.label), description: text(o.description) }
          }).filter(option => option.label),
        }
      }).filter(q => q.id && q.question && (q.options.length || q.allowOther))
      if (!questions.length) continue
      const prompt: CodingAgentQuestionPrompt = { provider, promptId, state: 'pending', questions, answers: [] }
      const requestKind = record(payload.metadata).native_request_kind
      if (requestKind === 'question' || requestKind === 'command_approval' || requestKind === 'plan_approval' || requestKind === 'form') prompt.requestKind = requestKind
      if (payload.kind === 'recovered') prompt.statusMessage = text(record(payload.metadata).message) || undefined
      const metadata = record(payload.metadata)
      const forwardAt = text(metadata.forward_at)
      if (forwardAt) {
        prompt.forwardAt = forwardAt
        prompt.forwardParent = text(metadata.forward_parent) || undefined
        prompt.forwardMinutes = typeof metadata.forward_minutes === 'number' ? metadata.forward_minutes : undefined
      }
      const forwardedTo = text(record(payload.metadata).forwarded_to)
      if (forwardedTo) {
        prompt.forwardedTo = forwardedTo
        prompt.statusMessage ||= `Sent to ${forwardedTo}, which answers instead of you. You can still answer here.`
      }
      cards.set(event.id, prompt)
      pending.set(key, prompt)
      latest.set(key, prompt)
    } else if (typeof payload.kind === 'string' && payload.kind.startsWith('forward_')) {
      // A forward state update (kept, answered) changes the card; it is never its own row.
      hiddenEvents.add(event.id)
      const prompt = latest.get(key)
      if (!prompt) continue
      const message = text(record(payload.metadata).message)
      if (payload.kind === 'forward_kept') prompt.forwardKept = true
      if (message) prompt.statusMessage = message
    } else if (payload.kind === 'settled' || payload.kind === 'user_input_prompt_settled') {
      const prompt = pending.get(key)
      if (!prompt) continue // A history page may contain only the settlement.
      // The server explains closures such as restart; unanswered never means a choice was made.
      prompt.statusMessage = text(record(payload.metadata).message) || undefined
      prompt.state = payload.outcome === 'answered' ? 'answered' : payload.outcome === 'unanswered' ? 'unanswered' : 'interrupted'
      if (payload.outcome === 'forwarded') prompt.forwardedTo = text(record(payload.metadata).forwarded_to) || prompt.forwardParent
      prompt.answeredAt = text(event.timestamp) || text(payload.timestamp) || undefined
      prompt.answers = (Array.isArray(payload.answers) ? payload.answers : []).map(value => {
        const answer = record(value)
        return { id: text(answer.id), otherText: text(answer.other_text) || undefined, selectedLabels: Array.isArray(answer.selected_labels)
          ? answer.selected_labels.filter((label): label is string => typeof label === 'string')
          : [text(answer.selected_label)].filter(Boolean) }
      })
      hiddenEvents.add(event.id)
      pending.delete(key)
    }
  }
  return { cards, hiddenEvents }
}

/** Changes the person typed to a waiting plan (the message box or Review with… findings): they are the person's
 * own message, so the chat shows them as one, not only as "Changes asked" (#5676). */
export function planChangesText(prompt: CodingAgentQuestionPrompt): string {
  if (prompt.requestKind !== 'plan_approval' || prompt.state !== 'answered') return ''
  return prompt.answers.map(answer => answer.otherText?.trim() || '').find(Boolean) || ''
}

// Questions that can be waiting on the person in the running turn: asked in it, or reloaded by the server after a
// restart. An older card whose settlement is outside the loaded history page must not be pinned on every new turn.
export function questionsOfThisTurn(events: PollingEvent[], turnStartedAt: number | undefined): Set<string> {
  const keys = new Set<string>()
  // For the first seconds of a turn its start is not known yet: the person's last message starts it. Without this,
  // every unsettled question in the loaded history flashed above the message box on each new message (#4053).
  if (turnStartedAt === undefined) {
    for (let index = events.length - 1; index >= 0; index--) {
      if (events[index].type !== 'user_message') continue
      const at = Date.parse(text(events[index].timestamp))
      if (Number.isFinite(at)) turnStartedAt = at
      break
    }
  }
  for (const event of events) {
    if (event.type !== 'coding_agent_question') continue
    const outer = record(event.data)
    const payload = record(outer.data || outer)
    const at = Date.parse(text(event.timestamp) || text(payload.timestamp))
    if (turnStartedAt === undefined || payload.kind === 'recovered' || !Number.isFinite(at) || at >= turnStartedAt) {
      keys.add(`${text(payload.provider)}:${text(payload.prompt_id)}`)
    }
  }
  return keys
}

// A prompt the server answered "no longer pending" (it was lost with a server restart) is shown closed in
// every view, never answerable again.
export function withClosedQuestions<T extends { promptId: string; state: CodingAgentQuestionPrompt['state'] }>(
  prompt: T,
  closed?: ReadonlySet<string>,
): T {
  return closed?.has(prompt.promptId) && prompt.state === 'pending' ? { ...prompt, state: 'interrupted' as const } : prompt
}

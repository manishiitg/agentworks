// @vitest-environment happy-dom
import React, { act } from 'react'
import { createRoot } from 'react-dom/client'
import { expect, it } from 'vitest'
import { ComposerPendingPrompt } from './ComposerPendingPrompt'
import { PlanReadyBar } from './PlanModeControls'
import { codingAgentQuestionCards, planChangesText, questionsOfThisTurn, SKIPPED_QUESTION_ANSWER } from '../../utils/codingAgentQuestions'
import { latestPlanReplyEvent, planReplyText } from '../../utils/planSummary'
import type { PollingEvent } from '../../services/api-types'
import type { CodingAgentChoiceAnswer, CodingAgentQuestionPrompt } from '../../utils/codingAgentQuestions'
Object.assign(globalThis, { IS_REACT_ACT_ENVIRONMENT: true })

// #3076: multiple questions overflowed the docked composer. Navigate the real
// composer card, retain earlier choices, and never send until the explicit final action.
it('walks questions without losing answers or submitting from a choice shortcut', async () => {
  const prompt: CodingAgentQuestionPrompt = { provider: 'codex-cli', promptId: 'question-flow', state: 'pending', answers: [], questions: [
    { id: 'first', header: 'First', question: 'Which direction?', multiSelect: false, options: [{ label: 'Alpha', description: '' }, { label: 'Beta', description: '' }] },
    { id: 'second', header: 'Second', question: 'Which checks?', multiSelect: true, maxSelections: 2, options: [{ label: 'One', description: '' }, { label: 'Two', description: '' }] },
  ] }
  const replies: CodingAgentChoiceAnswer[][] = []
  const host = document.createElement('div'), root = createRoot(host)
  document.body.append(host)
  const render = () => act(async () => root.render(<ComposerPendingPrompt prompt={prompt} onAnswer={async (_provider, _id, answers) => { replies.push(answers) }} />))
  const click = async (text: string) => act(async () => [...host.querySelectorAll('button')].find(button => button.textContent === text)!.click())
  try {
    await render()
    expect(host.querySelectorAll('fieldset')).toHaveLength(1)
    expect(host.textContent).toContain('Question 1 of 2')
    await act(async () => host.querySelector<HTMLElement>('[data-testid="coding-agent-question-card"]')!.dispatchEvent(new KeyboardEvent('keydown', { key: '2', bubbles: true })))
    expect(replies).toHaveLength(0)
    await click('Next')
    expect(host.textContent).toContain('Question 2 of 2')
    await click('Back')
    expect(host.querySelector<HTMLInputElement>('input[value="Beta"]')!.checked).toBe(true)
    await click('Next')
    await act(async () => host.querySelector<HTMLInputElement>('input[value="One"]')!.click())
    expect(replies).toHaveLength(0)
    await click('Send answer')
    expect(replies).toEqual([[{ id: 'first', selectedLabels: ['Beta'] }, { id: 'second', selectedLabels: ['One'] }]])
    // Settled history still shows every original question/answer, not just the final page.
    prompt.state = 'answered'; prompt.answers = replies[0]
    await render()
    expect(host.querySelectorAll('fieldset')).toHaveLength(2)
  } finally {
    await act(async () => root.unmount()); host.remove()
  }
})

// #3076: a restored question can be outside the loaded history page. Its new
// message-mode carrier includes the question, but loading the original cannot duplicate it.
it('shows a restored ordinary question without treating its id as a permission approval', async () => {
  const question = { id: 'command_permission', header: 'Choice', question: 'Which file name?', options: [{ label: 'Draft', description: '' }, { label: 'Final', description: '' }] }
  const event = (id: string, kind: string): PollingEvent => ({ id, type: 'coding_agent_question', session_id: 'restored-chat', data: { data: {
    provider: 'claude-code', prompt_id: 'clarification:restored', kind, questions: [question], metadata: { native_request_kind: 'question', message: 'The app restarted. Your answer continues this chat as a new message.' },
  } } } as PollingEvent)
  const requested = event('requested', 'requested'), recovered = event('recovered', 'recovered')
  const page = codingAgentQuestionCards([recovered])
  expect(page.cards.size).toBe(1)
  const full = codingAgentQuestionCards([requested, recovered])
  expect(full.cards.size).toBe(1)
  expect(full.hiddenEvents.has('recovered')).toBe(true)
  const prompt = [...page.cards.values()][0]
  expect(prompt.requestKind).toBe('question')
  const host = document.createElement('div'), root = createRoot(host)
  const answers: CodingAgentChoiceAnswer[][] = []
  try {
    await act(async () => root.render(<ComposerPendingPrompt prompt={prompt} onAnswer={async (_provider, _id, value) => { answers.push(value) }} />))
    expect(host.textContent).toContain('The app restarted')
    expect(host.textContent).not.toContain('Approval needed')
    await act(async () => [...host.querySelectorAll('button')].find(button => button.textContent === 'Final')!.click())
    expect(answers).toEqual([[{ id: 'command_permission', selectedLabels: ['Final'] }]])
  } finally { await act(async () => root.unmount()) }
})

// #5592: a worker's question went to its parent chat; the card says so and the person can still answer it.
it('shows where a worker question was sent and keeps it answerable', async () => {
  const question = { id: 'q1', header: 'Choice', question: 'Which file name?', options: [{ label: 'Draft', description: '' }, { label: 'Final', description: '' }] }
  const event: PollingEvent = { id: 'asked', type: 'coding_agent_question', session_id: 'worker', data: { data: {
    provider: 'claude-code', prompt_id: 'async-1', kind: 'requested', questions: [question], metadata: { native_request_kind: 'question', forwarded_to: 'Lead' },
  } } } as PollingEvent
  const prompt = [...codingAgentQuestionCards([event]).cards.values()][0]
  expect(prompt.forwardedTo).toBe('Lead')
  const host = document.createElement('div'), root = createRoot(host)
  const answers: CodingAgentChoiceAnswer[][] = []
  try {
    await act(async () => root.render(<ComposerPendingPrompt prompt={prompt} onAnswer={async (_provider, _id, value) => { answers.push(value) }} />))
    expect(host.textContent).toContain('Sent to Lead')
    await act(async () => [...host.querySelectorAll('button')].find(button => button.textContent === 'Draft')!.click())
    expect(answers).toEqual([[{ id: 'q1', selectedLabels: ['Draft'] }]])
  } finally { await act(async () => root.unmount()) }
})

// #5676: changes typed to a waiting plan (or Review with… findings sent to it) were dropped from the chat; the
// answered plan shows them as the person's message. A plain Reject has no text to show.
it('keeps the changes the person sent to a waiting plan as their message', () => {
  const question = { id: 'plan', header: 'Plan', question: '# Ship it\n1. Step', allow_other: true, options: [{ label: 'Approve', description: '' }, { label: 'Reject', description: '' }] }
  const event = (id: string, data: Record<string, unknown>): PollingEvent => ({ id, type: 'coding_agent_question', session_id: 's', timestamp: '2026-01-01T10:00:00Z', data: { data: {
    provider: 'claude-code', prompt_id: 'plan-1', questions: [question], metadata: { native_request_kind: 'plan_approval' }, ...data,
  } } } as PollingEvent)
  const asked = event('asked', { kind: 'requested' })
  const changed = codingAgentQuestionCards([asked, event('settled', { kind: 'settled', outcome: 'answered', answers: [{ id: 'plan', other_text: 'Please address these 2 findings' }] })])
  const prompt = [...changed.cards.values()][0]
  expect(planChangesText(prompt)).toBe('Please address these 2 findings')
  expect(prompt.answeredAt).toBe('2026-01-01T10:00:00Z')
  const rejected = codingAgentQuestionCards([asked, event('settled', { kind: 'settled', outcome: 'answered', answers: [{ id: 'plan', selected_labels: ['Reject'] }] })])
  expect(planChangesText([...rejected.cards.values()][0])).toBe('')
})

// #3711 & #4955: a pending plan renders readable inline with Approve & start / Make changes / Reject and opens full side view with backdrop dismiss; the answered record shrinks to one slim line.
it('shows a pending plan readable inline, opens the full plan in the pane, and shrinks once approved', async () => {
  const plan = '# Add rate limiting\n\nUploads have no limit.\n\n1. Add a limiter.\n2. Wire it in.\n3. Last step visible inline and in pane.'
  const prompt: CodingAgentQuestionPrompt = { provider: 'claude-code', promptId: 'plan:1', state: 'pending', requestKind: 'plan_approval', answers: [], questions: [
    { id: 'plan', header: '', question: `Approve this plan?\n${plan}`, multiSelect: false, allowOther: true, options: [{ label: 'Approve', description: '' }, { label: 'Reject', description: '' }] },
  ] }
  const replies: CodingAgentChoiceAnswer[][] = []
  const host = document.createElement('div'), root = createRoot(host)
  document.body.append(host)
  const button = (scope: ParentNode, text: string) => [...scope.querySelectorAll('button')].find(item => item.textContent?.trim() === text)!
  try {
    await act(async () => root.render(<ComposerPendingPrompt prompt={prompt} onAnswer={async (_provider, _id, answers) => { replies.push(answers) }} />))
    const line = host.querySelector('[data-testid="plan-line"]')!
    expect(line.textContent).toContain('Plan ready')
    expect(line.textContent).toContain('Add rate limiting')
    expect(line.textContent).toContain('3 steps')
    expect(line.textContent).toContain('Last step visible inline and in pane')
    expect(line.textContent).toContain('Make changes')
    expect(line.textContent).toContain('Approve & start')
    // Can collapse inline body and reopen.
    await act(async () => host.querySelector<HTMLButtonElement>('[data-testid="plan-inline-toggle"]')!.click())
    expect(host.querySelector('[data-testid="plan-inline-body"]')).toBeNull()
    await act(async () => host.querySelector<HTMLButtonElement>('[data-testid="plan-inline-toggle"]')!.click())
    expect(host.querySelector('[data-testid="plan-inline-body"]')).not.toBeNull()
    // Full side view opens with backdrop and approves cleanly.
    await act(async () => button(host, 'View plan').click())
    const pane = document.querySelector('[data-testid="plan-pane"]')!
    expect(document.querySelector('[data-testid="plan-pane-backdrop"]')).not.toBeNull()
    expect(pane.textContent).toContain('Last step visible inline and in pane')
    await act(async () => button(pane, 'Approve & start').click())
    expect(replies).toEqual([[{ id: 'plan', selectedLabels: ['Approve'] }]])
    expect(document.querySelector('[data-testid="plan-pane"]')).toBeNull()
    const { CodingAgentQuestionCard } = await import('../CodingAgentQuestionCard')
    await act(async () => root.render(<CodingAgentQuestionCard prompt={{ ...prompt, state: 'answered', answers: replies[0] }} />))
    expect(host.querySelector('[data-testid="plan-line"]')!.getAttribute('data-outcome')).toBe('approved')
    expect(host.textContent).toContain('Plan approved')
    await act(async () => root.render(<CodingAgentQuestionCard prompt={{ ...prompt, state: 'answered', answers: [{ id: 'plan', selectedLabels: [], otherText: 'Use 30 a minute' }] }} />))
    expect(host.querySelector('[data-testid="plan-line"]')!.getAttribute('data-outcome')).toBe('changed')
    await act(async () => root.render(<CodingAgentQuestionCard prompt={{ ...prompt, state: 'answered', answers: replies[0] }} />))
    expect(host.textContent).not.toContain('Uploads have no limit.')
  } finally {
    await act(async () => root.unmount()); host.remove()
  }
})

// The owner was stuck on a question with no way out: a question that takes typed answers can be skipped,
// and Skip answers every question so the agent carries on.
it('skips a question the person does not want to answer', async () => {
  const prompt: CodingAgentQuestionPrompt = { provider: 'claude-code', promptId: 'skip-me', state: 'pending', answers: [], questions: [
    { id: '0', header: '', question: 'Which mockup?', multiSelect: false, allowOther: true, options: [{ label: 'A', description: '' }, { label: 'B', description: '' }] },
    { id: '1', header: '', question: 'Which colour?', multiSelect: false, allowOther: true, options: [{ label: 'Red', description: '' }] },
  ] }
  const replies: CodingAgentChoiceAnswer[][] = []
  const host = document.createElement('div'), root = createRoot(host)
  document.body.append(host)
  try {
    await act(async () => root.render(<ComposerPendingPrompt prompt={prompt} onAnswer={async (_provider, _id, answers) => { replies.push(answers) }} />))
    await act(async () => host.querySelector<HTMLButtonElement>('[data-testid="coding-agent-question-skip"]')!.click())
    expect(replies).toEqual([[{ id: '0', selectedLabels: [], otherText: SKIPPED_QUESTION_ANSWER }, { id: '1', selectedLabels: [], otherText: SKIPPED_QUESTION_ANSWER }]])
  } finally {
    act(() => root.unmount())
    host.remove()
  }
})

// An answered question from an earlier turn whose settlement was outside the loaded
// history was pinned above the message box on every new turn. Only this turn's
// questions, or ones the server reloaded after a restart, can be waiting now.
it('pins only questions from the running turn or reloaded after a restart', () => {
  const turnStart = Date.parse('2026-01-02T10:00:00Z')
  const event = (promptId: string, kind: string, timestamp: string): PollingEvent => ({ id: `${promptId}:${kind}`, type: 'coding_agent_question', timestamp, data: { data: { provider: 'codex-cli', prompt_id: promptId, kind } } } as PollingEvent)
  const keys = questionsOfThisTurn([
    event('old', 'requested', '2026-01-01T09:00:00Z'),
    event('restored', 'recovered', '2026-01-01T09:00:00Z'),
    event('now', 'requested', '2026-01-02T10:00:05Z'),
  ], turnStart)
  expect([...keys].sort()).toEqual(['codex-cli:now', 'codex-cli:restored'])
  // Before the turn's start is known, the person's last message starts it: an old question does not flash.
  const early = questionsOfThisTurn([
    event('old', 'requested', '2026-01-01T09:00:00Z'),
    { id: 'u', type: 'user_message', timestamp: '2026-01-02T10:00:00Z', data: {} } as PollingEvent,
  ], undefined)
  expect([...early]).toEqual([])
})

// #4982: PlanReadyBar lets the user read the reply-based plan inline or in the side pane and submit changes directly.
it('PlanReadyBar previews/opens the plan and submits inline change requests', async () => {
  const plan = '# Ship search filters\n\n1. Add filter chips.\n2. Wire query params.'
  const changesSent: string[] = []
  let started = 0
  const host = document.createElement('div'), root = createRoot(host)
  document.body.append(host)
  const setTextarea = (el: HTMLTextAreaElement, value: string) => {
    const setter = Object.getOwnPropertyDescriptor(HTMLTextAreaElement.prototype, 'value')!.set!
    setter.call(el, value)
    el.dispatchEvent(new Event('input', { bubbles: true }))
  }
  try {
    await act(async () => root.render(
      <PlanReadyBar
        plan={plan}
        onStart={() => { started += 1 }}
        onSendChanges={(text) => { changesSent.push(text) }}
        onExit={() => {}}
      />
    ))
    expect(host.textContent).toContain('Ship search filters')
    expect(host.textContent).toContain('2 steps')
    expect(host.querySelector('[data-testid="plan-ready-inline-body"]')).toBeNull()
    await act(async () => host.querySelector<HTMLButtonElement>('[data-testid="plan-ready-inline-toggle"]')!.click())
    expect(host.querySelector('[data-testid="plan-ready-inline-body"]')?.textContent).toContain('Wire query params')
    // Make changes opens inline composer and sends changes.
    await act(async () => host.querySelector<HTMLButtonElement>('[data-testid="plan-ready-changes"]')!.click())
    const input = host.querySelector<HTMLTextAreaElement>('[data-testid="plan-changes-input"]')!
    expect(input).not.toBeNull()
    await act(async () => setTextarea(input, 'Also persist filter state in URL'))
    await act(async () => host.querySelector<HTMLButtonElement>('[data-testid="plan-changes-submit"]')!.click())
    expect(changesSent).toEqual(['Also persist filter state in URL'])
    expect(host.querySelector('[data-testid="plan-changes-composer"]')).toBeNull()
    // View plan opens the side drawer with Approve & start.
    await act(async () => host.querySelector<HTMLButtonElement>('[data-testid="plan-ready-view"]')!.click())
    const pane = document.querySelector('[data-testid="plan-pane"]')!
    expect(pane.textContent).toContain('Add filter chips')
    await act(async () => [...pane.querySelectorAll('button')].find(b => b.textContent?.includes('Approve & start'))!.click())
    expect(started).toBe(1)
    expect(document.querySelector('[data-testid="plan-pane"]')).toBeNull()
  } finally {
    await act(async () => root.unmount()); host.remove()
  }
})

// #4982: Clicking Make changes on a pending Claude plan card submits otherText directly.
it('PlanLine Make changes submits typed changes directly to plan approval prompt', async () => {
  const prompt: CodingAgentQuestionPrompt = { provider: 'claude-code', promptId: 'plan:2', state: 'pending', requestKind: 'plan_approval', answers: [], questions: [
    { id: 'plan', header: '', question: 'Approve this plan?\n# Refactor auth\n\n1. Split middleware.', multiSelect: false, allowOther: true, options: [{ label: 'Approve', description: '' }, { label: 'Reject', description: '' }] },
  ] }
  const replies: CodingAgentChoiceAnswer[][] = []
  const host = document.createElement('div'), root = createRoot(host)
  document.body.append(host)
  const setTextarea = (el: HTMLTextAreaElement, value: string) => {
    const setter = Object.getOwnPropertyDescriptor(HTMLTextAreaElement.prototype, 'value')!.set!
    setter.call(el, value)
    el.dispatchEvent(new Event('input', { bubbles: true }))
  }
  try {
    await act(async () => root.render(<ComposerPendingPrompt prompt={prompt} onAnswer={async (_p, _id, answers) => { replies.push(answers) }} />))
    await act(async () => host.querySelector<HTMLButtonElement>('[data-testid="plan-make-changes"]')!.click())
    const input = host.querySelector<HTMLTextAreaElement>('[data-testid="plan-changes-input"]')!
    await act(async () => setTextarea(input, 'Keep legacy token fallback'))
    await act(async () => host.querySelector<HTMLButtonElement>('[data-testid="plan-changes-submit"]')!.click())
    expect(replies).toEqual([[{ id: 'plan', selectedLabels: [], otherText: 'Keep legacy token fallback' }]])
  } finally {
    await act(async () => root.unmount()); host.remove()
  }
})

it('latestPlanReplyEvent extracts latest assistant plan reply and stops at user_message', () => {
  const events: PollingEvent[] = [
    { id: 'u1', type: 'user_message', session_id: 's1', data: {} } as PollingEvent,
    { id: 'a1', type: 'unified_completion', session_id: 's1', data: { data: { final_result: '# My Plan\n\n1. Step one.\n```next\n{"summary":"s","question":"q","options":["a"]}\n```' } } } as PollingEvent,
  ]
  const found = latestPlanReplyEvent(events)
  expect(found?.id).toBe('a1')
  expect(planReplyText(found)).toBe('# My Plan\n\n1. Step one.')
  expect(latestPlanReplyEvent([...events, { id: 'u2', type: 'user_message', session_id: 's1', data: {} } as PollingEvent])).toBeUndefined()
})

// #8780: Optional free-form MCP form fields (only option is "(leave empty)" + allowOther) must show an open
// textarea immediately instead of hiding it behind a radio list, and submit "(leave empty)" when left blank.
it('renders optional free-form fields directly as a textarea and submits typed or empty answers', async () => {
  const makePrompt = (): CodingAgentQuestionPrompt => ({
    provider: 'agy-cli', promptId: 'form:opt-free-text', state: 'pending', requestKind: 'form', answers: [],
    questions: [
      { id: 'notes', header: '', question: 'Extra notes\n(optional)', multiSelect: false, allowOther: true, options: [{ label: '(leave empty)', description: '' }] },
    ],
  })
  const replies: CodingAgentChoiceAnswer[][] = []
  const host = document.createElement('div'), root = createRoot(host)
  document.body.append(host)
  const setTextarea = (el: HTMLTextAreaElement, value: string) => {
    const setter = Object.getOwnPropertyDescriptor(HTMLTextAreaElement.prototype, 'value')!.set!
    setter.call(el, value)
    el.dispatchEvent(new Event('input', { bubbles: true }))
  }
  try {
    await act(async () => root.render(<ComposerPendingPrompt prompt={makePrompt()} onAnswer={async (_p, _id, answers) => { replies.push(answers) }} />))
    expect(host.querySelectorAll('input[type="radio"]')).toHaveLength(0)
    const textarea = host.querySelector('textarea')
    expect(textarea).not.toBeNull()
    // Leaving blank is immediately ready and submits "(leave empty)" for the backend form validator.
    const sendBtn = [...host.querySelectorAll('button')].find(b => b.textContent === 'Send answer') as HTMLButtonElement
    expect(sendBtn.disabled).toBe(false)
    await act(async () => sendBtn.click())
    expect(replies).toEqual([[{ id: 'notes', selectedLabels: ['(leave empty)'] }]])

    // Typing text submits otherText instead of "(leave empty)".
    replies.length = 0
    await act(async () => root.render(<ComposerPendingPrompt key="typed" prompt={{ ...makePrompt(), promptId: 'form:opt-free-text-2' }} onAnswer={async (_p, _id, answers) => { replies.push(answers) }} />))
    const input = host.querySelector('textarea')!
    await act(async () => setTextarea(input, 'Keep it minimal'))
    await act(async () => ([...host.querySelectorAll('button')].find(b => b.textContent === 'Send answer') as HTMLButtonElement).click())
    expect(replies).toEqual([[{ id: 'notes', selectedLabels: [], otherText: 'Keep it minimal' }]])
  } finally {
    await act(async () => root.unmount()); host.remove()
  }
})

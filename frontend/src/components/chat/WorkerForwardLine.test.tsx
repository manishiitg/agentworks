// @vitest-environment happy-dom
import React, { act } from 'react'
import { createRoot } from 'react-dom/client'
import { expect, it } from 'vitest'
import { ComposerPendingPrompt } from './ComposerPendingPrompt'
import { codingAgentQuestionCards } from '../../utils/codingAgentQuestions'
import type { PollingEvent } from '../../services/api-types'
Object.assign(globalThis, { IS_REACT_ACT_ENVIRONMENT: true })

const question = (kind: string, extra: Record<string, unknown> = {}, outcome?: string): PollingEvent => ({
  id: `p1:${kind}`, type: 'coding_agent_question', timestamp: '2026-12-07T05:40:00Z',
  data: { data: { provider: 'claude-code', prompt_id: 'p1', kind, outcome,
    questions: [{ id: 'q1', question: 'Which branch?', options: [{ label: 'main' }, { label: 'dev' }] }],
    metadata: { native_request_kind: 'question', ...extra } } },
} as unknown as PollingEvent)

// #6139: a worker's question shows when it goes to the parent, the person can send it now or keep it, and the card
// then says what happened (sent, kept, answered by the parent). The time comes from the server.
it('shows the countdown, the person\'s two choices, and what happened after', async () => {
  const forwardAt = new Date(Date.now() + 12 * 60000 - 1000).toISOString()
  const waiting = codingAgentQuestionCards([question('requested', { forward_at: forwardAt, forward_parent: 'Release planner', forward_minutes: 15 })])
  const prompt = [...waiting.cards.values()][0]
  expect(prompt.forwardParent).toBe('Release planner')

  const actions: string[] = []
  const host = document.createElement('div'), root = createRoot(host)
  document.body.append(host)
  try {
    const render = (key: string) => act(async () => root.render(<ComposerPendingPrompt key={key} prompt={prompt} onAnswer={async () => {}} onForward={async (action) => { actions.push(action) }} />))
    await render('first')
    expect(host.querySelector('[data-testid="worker-forward-line"]')?.textContent).toContain('Sends to Release planner in 12 min')
    await act(async () => [...host.querySelectorAll('button')].find(button => button.textContent === 'Send to Release planner now')!.click())
    // The buttons stay off until the server's event updates the card; a fresh card takes the other choice.
    await render('second')
    await act(async () => [...host.querySelectorAll('button')].find(button => button.textContent === 'Keep for me')!.click())
    expect(actions).toEqual(['now', 'keep'])
  } finally {
    await act(async () => root.unmount())
    host.remove()
  }

  const kept = [...codingAgentQuestionCards([question('requested', { forward_at: forwardAt, forward_parent: 'Release planner' }), question('forward_kept', { message: 'Kept for you.' })]).cards.values()][0]
  expect(kept.forwardKept).toBe(true)
  expect(kept.statusMessage).toBe('Kept for you.')

  const sent = codingAgentQuestionCards([
    question('requested', { forward_at: forwardAt, forward_parent: 'Release planner' }),
    question('settled', { forwarded_to: 'Release planner', message: "Sent to Release planner — you didn't reply in 15 min." }, 'forwarded'),
    question('forward_answered', { message: 'Answered by Release planner.' }),
  ])
  const card = [...sent.cards.values()][0]
  expect(card.state).not.toBe('pending')
  expect(card.forwardedTo).toBe('Release planner')
  expect(card.statusMessage).toBe('Answered by Release planner.')
  expect(sent.hiddenEvents.has('p1:forward_answered')).toBe(true)
})

// #6139: a worker's next card counts down to its parent too; Let it pick now / Keep for me, then "Sent to".
it('shows a next card\'s countdown and that it was sent', async () => {
  const { NextCardForwardLine } = await import('./WorkerForwardLine')
  const host = document.createElement('div'), root = createRoot(host)
  const actions: string[] = []
  try {
    const forwardAt = new Date(Date.now() + 5 * 60000 - 1000).toISOString()
    await act(async () => root.render(<NextCardForwardLine forwardAt={forwardAt} parent="Release planner" onAction={async action => { actions.push(action) }} />))
    expect(host.textContent).toContain('5 min')
    await act(async () => { [...host.querySelectorAll('button')].find(b => b.textContent === 'Keep for me')!.click() })
    expect(actions).toEqual(['keep'])
    await act(async () => root.render(<NextCardForwardLine awaitingFrom="Release planner" />))
    expect(host.textContent).toContain('Sent to Release planner')
    await act(async () => root.render(<NextCardForwardLine />))
    expect(host.querySelector('[data-testid="next-card-forward-line"]')).toBeNull()
  } finally {
    await act(async () => root.unmount())
  }
})

it('shows a standalone countdown strip for a plain-text worker reply', async () => {
  const { NextCardForwardLine } = await import('./WorkerForwardLine')
  const host = document.createElement('div'), root = createRoot(host)
  const actions: string[] = []
  try {
    const forwardAt = new Date(Date.now() + 8 * 60000 - 1000).toISOString()
    await act(async () => root.render(<NextCardForwardLine kind="reply" forwardAt={forwardAt} parent="chat & coding agents" onAction={async action => { actions.push(action) }} />))
    const strip = host.querySelector('[data-testid="worker-reply-forward-line"]')
    expect(strip?.textContent).toContain("Sends to chat & coding agents in 8 min if you don't reply.")
    await act(async () => { [...host.querySelectorAll('button')].find(b => b.textContent === 'Send to chat & coding agents now')!.click() })
    expect(actions).toEqual(['now'])
  } finally {
    await act(async () => root.unmount())
  }
})

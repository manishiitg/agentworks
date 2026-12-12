// @vitest-environment happy-dom
import { act } from 'react'
import { createRoot } from 'react-dom/client'
import { expect, it, vi } from 'vitest'
import { useChatStore } from '../../stores/useChatStore'
import { agentApi } from '../../services/api'
import { NextStepsCard, NextStepsSlot, NextStepsSlotHost, resetDismissedNextStepsForTest, useIsNextStepsDismissed, useNextSteps } from './NextStepsCard'
import { diagnoseNextSteps, type NextOption } from '../../utils/nextSteps'

;(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true

function mount(node: React.ReactNode) {
  const el = document.createElement('div')
  document.body.appendChild(el)
  const root = createRoot(el)
  act(() => root.render(node))
  return { el, render: (next: React.ReactNode) => act(() => root.render(next)) }
}

const text = (el: HTMLElement, id: string) => el.querySelector(`[data-testid="${id}"]`)?.textContent

it('shows the card in place when the chat has no slot on screen', () => {
  const { el } = mount(<div data-testid="composer"><NextStepsSlot tabId="tab-a"><p>card</p></NextStepsSlot></div>)
  expect(text(el, 'composer')).toBe('card')
})

it("moves the card into the chat's transcript slot, and back when the slot goes", () => {
  const card = <div data-testid="composer"><NextStepsSlot tabId="tab-b"><p>card</p></NextStepsSlot></div>
  const { el, render } = mount(<><div data-testid="transcript"><NextStepsSlotHost slotId="tab-b" /></div>{card}</>)
  expect(text(el, 'transcript')).toBe('card')
  expect(text(el, 'composer')).toBe('')
  render(<><div data-testid="transcript" />{card}</>)
  expect(text(el, 'composer')).toBe('card')
})

const goalSteps = { summary: '', question: 'How?', options: [{ text: 'Fix and rerun until green', goal: 'All workspace tests pass' }, { text: 'Plan the move', plan: 'Move history to the database' }, { text: 'Leave it' }] }

it('shows goal and plan answers as Start as goal / Plan first where the app has them, and sends the option', () => {
  const picked: NextOption[] = []
  const { el } = mount(<NextStepsCard steps={goalSteps} modes={{ goal: true, plan: true }} onPick={option => picked.push(option)} onDismiss={() => {}} />)
  const goal = el.querySelector<HTMLButtonElement>('[data-testid="next-steps-option"][data-index="0"]')!
  expect(goal.dataset.mode).toBe('goal')
  expect(goal.textContent).toContain('Start as goal')
  expect(goal.textContent).toContain('All workspace tests pass')
  expect(el.querySelector<HTMLButtonElement>('[data-testid="next-steps-option"][data-index="1"]')!.dataset.mode).toBe('plan')
  act(() => goal.click())
  expect(picked).toEqual([goalSteps.options[0]])
})

it('shows goal and plan answers as plain answers in an app without them', () => {
  const { el } = mount(<NextStepsCard steps={goalSteps} onPick={() => {}} onDismiss={() => {}} />)
  const goal = el.querySelector<HTMLButtonElement>('[data-testid="next-steps-option"][data-index="0"]')!
  expect(goal.dataset.mode).toBeUndefined()
  expect(goal.textContent).toContain('Fix and rerun until green')
  expect(goal.textContent).not.toContain('Start as goal')
})

it('persists dismissal across switching chats, clears left-menu Pick state, and notifies backend until a newer reply arrives (#7338, #7344)', () => {
  resetDismissedNextStepsForTest()
  const forwardSpy = vi.spyOn(agentApi, 'forwardWorkerQuestion').mockResolvedValue(undefined)
  const blockA = 'Done.\n```next\n{"summary":"Merged PR","question":"Deploy now?","options":["Yes","No"]}\n```'
  const blockB = 'Deployed.\n```next\n{"summary":"Live","question":"Check logs?","options":["Check","Done"]}\n```'
  useChatStore.setState({
    tabEvents: {
      'sess-a': [{ id: 'ev-1', type: 'unified_completion', timestamp: '2026-12-12T10:00:00Z', data: { data: { final_result: blockA } } }],
      'sess-b': [{ id: 'ev-b', type: 'unified_completion', timestamp: '2026-12-12T10:00:00Z', data: { data: { final_result: blockB } } }],
    },
    activeSessionsCache: [
      { session_id: 'sess-a', runtime_state: { next_card_waiting: true } } as never,
    ],
  })

  function Harness({ session }: { session: string }) {
    const { steps, dismiss } = useNextSteps(session, true)
    const isDismissed = useIsNextStepsDismissed(session)
    return <>
      <span data-testid="dismissed-flag">{String(isDismissed)}</span>
      {steps ? <NextStepsCard steps={steps} onPick={() => {}} onDismiss={dismiss} /> : <div data-testid="empty" />}
    </>
  }

  try {
    const { el, render } = mount(<Harness session="sess-a" />)
    expect(el.querySelector('[data-testid="next-steps-card"]')).not.toBeNull()
    expect(text(el, 'dismissed-flag')).toBe('false')

    const closeBtn = el.querySelector<HTMLButtonElement>('button[aria-label="Dismiss"]')!
    act(() => closeBtn.click())
    expect(el.querySelector('[data-testid="next-steps-card"]')).toBeNull()
    expect(text(el, 'dismissed-flag')).toBe('true')
    expect(forwardSpy).toHaveBeenCalledWith('sess-a', 'next-card', 'dismiss')
    expect(useChatStore.getState().activeSessionsCache.find(s => s.session_id === 'sess-a')?.runtime_state?.next_card_waiting).toBe(false)

    // Switch to another chat and come back: dismissed card must stay gone.
    render(<Harness session="sess-b" />)
    expect(el.querySelector('[data-testid="next-steps-card"]')).not.toBeNull()
    expect(text(el, 'dismissed-flag')).toBe('false')
    render(<Harness session="sess-a" />)
    expect(el.querySelector('[data-testid="next-steps-card"]')).toBeNull()
    expect(text(el, 'dismissed-flag')).toBe('true')

    // Rehydrating the same reply with a new synthetic event id still stays dismissed.
    act(() => {
      useChatStore.setState({
        tabEvents: {
          ...useChatStore.getState().tabEvents,
          'sess-a': [{ id: 'ev-rehydrated', type: 'unified_completion', timestamp: '2026-12-12T10:00:00Z', data: { data: { final_result: blockA } } }],
        },
      })
    })
    expect(el.querySelector('[data-testid="next-steps-card"]')).toBeNull()
    expect(text(el, 'dismissed-flag')).toBe('true')

    // A newer reply with new next steps shows up again (and Pick badge is no longer suppressed).
    act(() => {
      useChatStore.setState({
        tabEvents: {
          ...useChatStore.getState().tabEvents,
          'sess-a': [{ id: 'ev-2', type: 'unified_completion', timestamp: '2026-12-12T10:01:00Z', data: { data: { final_result: blockB } } }],
        },
      })
    })
    expect(el.querySelector('[data-testid="next-steps-card"]')?.textContent).toContain('Check logs?')
    expect(text(el, 'dismissed-flag')).toBe('false')
  } finally {
    forwardSpy.mockRestore()
    resetDismissedNextStepsForTest()
  }
})

it('falls back inline when a registered slot host is detached from the DOM', () => {
  const { el, render } = mount(<>
    <div data-testid="transcript"><NextStepsSlotHost slotId="tab-detached" /></div>
    <div data-testid="composer"><NextStepsSlot tabId="tab-detached"><p>card</p></NextStepsSlot></div>
  </>)
  expect(text(el, 'transcript')).toBe('card')
  expect(text(el, 'composer')).toBe('')
  const host = el.querySelector('[data-next-steps-slot="tab-detached"]')!
  host.remove()
  // Re-render while NextStepsSlotHost is still mounted in React (its ref callback has not fired null):
  render(<>
    <div data-testid="transcript"><NextStepsSlotHost slotId="tab-detached" /></div>
    <div data-testid="composer"><NextStepsSlot tabId="tab-detached"><p>card-after-detach</p></NextStepsSlot></div>
  </>)
  expect(text(el, 'composer')).toBe('card-after-detach')
})

it('diagnoses why currentNextStepsEvent matched or returned undefined', () => {
  const block = 'Done.\n```next\n{"summary":"S","question":"Q?","options":["A"]}\n```'
  expect(diagnoseNextSteps(undefined).reason).toBe('no_events')
  expect(diagnoseNextSteps([{ id: 'u1', type: 'user_message', timestamp: '2026-12-12T10:00:00Z', data: { data: { content: 'hi' } } }]).reason).toBe('user_after_reply')
  expect(diagnoseNextSteps([{ id: 'c1', type: 'unified_completion', timestamp: '2026-12-12T10:00:00Z', data: { data: { final_result: 'plain reply' } } }]).reason).toBe('no_next_block')
  expect(diagnoseNextSteps([
    { id: 'c1', type: 'unified_completion', timestamp: '2026-12-12T10:00:00Z', data: { data: { final_result: block } } },
    { id: 'cc1', type: 'context_compaction', timestamp: '2026-12-12T10:01:00Z', data: { data: { phase: 'end' } } },
  ]).reason).toBe('matched')
})

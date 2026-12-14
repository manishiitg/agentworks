// @vitest-environment happy-dom
import { act } from 'react'
import { createRoot } from 'react-dom/client'
import { expect, it, vi } from 'vitest'
import { useChatStore } from '../../stores/useChatStore'
import { agentApi } from '../../services/api'
import { NextStepsCard, NextStepsSlot, NextStepsSlotHost, resetDismissedNextStepsForTest, useNextSteps } from './NextStepsCard'
import type { NextOption } from '../../utils/nextSteps'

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

it('falls back inline when a registered slot host is detached from the DOM', () => {
  const { el, render } = mount(<>
    <div data-testid="transcript"><NextStepsSlotHost slotId="tab-detached" /></div>
    <div data-testid="composer"><NextStepsSlot tabId="tab-detached"><p>card</p></NextStepsSlot></div>
  </>)
  expect(text(el, 'transcript')).toBe('card')
  expect(text(el, 'composer')).toBe('')
  const host = el.querySelector('[data-next-steps-slot="tab-detached"]')!
  host.remove()
  render(<>
    <div data-testid="transcript"><NextStepsSlotHost slotId="tab-detached" /></div>
    <div data-testid="composer"><NextStepsSlot tabId="tab-detached"><p>card-after-detach</p></NextStepsSlot></div>
  </>)
  expect(text(el, 'composer')).toBe('card-after-detach')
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

it('reads the card from backend runtime_state.next_card, clears it optimistically on dismiss, and shows newer cards (#7344, #7443)', () => {
  resetDismissedNextStepsForTest()
  const forwardSpy = vi.spyOn(agentApi, 'forwardWorkerQuestion').mockResolvedValue(undefined)
  const cardA = { event_id: 'ev-1', summary: 'Merged PR', question: 'Deploy now?', options: [{ text: 'Yes' }, { text: 'No' }] }
  const cardB = { event_id: 'ev-2', summary: 'Live', question: 'Check logs?', options: [{ text: 'Check' }, { text: 'Done' }] }
  useChatStore.setState({
    activeSessionsCache: [
      { session_id: 'sess-a', runtime_state: { next_card: cardA, next_card_waiting: true, observed_at: '2026-12-12T10:00:00Z' } } as never,
    ],
    sessionRuntimeStates: {
      'sess-b': { next_card: cardB, next_card_waiting: true, observed_at: '2026-12-12T10:00:00Z' } as never,
    },
  })

  function Harness({ session }: { session: string }) {
    const { steps, dismiss } = useNextSteps(session, true)
    return steps ? <NextStepsCard steps={steps} onPick={() => {}} onDismiss={dismiss} /> : <div data-testid="empty" />
  }

  try {
    const { el, render } = mount(<Harness session="sess-a" />)
    expect(el.querySelector('[data-testid="next-steps-card"]')?.textContent).toContain('Deploy now?')

    const closeBtn = el.querySelector<HTMLButtonElement>('button[aria-label="Dismiss"]')!
    act(() => closeBtn.click())
    expect(el.querySelector('[data-testid="next-steps-card"]')).toBeNull()
    expect(forwardSpy).toHaveBeenCalledWith('sess-a', 'next-card', 'dismiss')
    const rtAfter = useChatStore.getState().activeSessionsCache.find(s => s.session_id === 'sess-a')?.runtime_state
    expect(rtAfter?.next_card).toBeUndefined()
    expect(rtAfter?.next_card_waiting).toBe(false)

    // Even if a stale poll briefly returns the just-dismissed card event_id during flight, optimistic guard keeps it hidden.
    act(() => {
      useChatStore.setState({
        activeSessionsCache: [
          { session_id: 'sess-a', runtime_state: { next_card: cardA, next_card_waiting: true, observed_at: '2026-12-12T10:00:01Z' } } as never,
        ],
      })
    })
    expect(el.querySelector('[data-testid="next-steps-card"]')).toBeNull()

    // A session whose runtime_state arrived via SSE/restore (outside activeSessionsCache) renders its card too.
    render(<Harness session="sess-b" />)
    expect(el.querySelector('[data-testid="next-steps-card"]')?.textContent).toContain('Check logs?')

    // A newer reply with a new event_id shows up immediately on sess-a.
    render(<Harness session="sess-a" />)
    act(() => {
      useChatStore.setState({
        sessionRuntimeStates: {
          ...useChatStore.getState().sessionRuntimeStates,
          'sess-a': { next_card: cardB, next_card_waiting: true, observed_at: '2026-12-12T10:02:00Z' } as never,
        },
      })
    })
    expect(el.querySelector('[data-testid="next-steps-card"]')?.textContent).toContain('Check logs?')
  } finally {
    forwardSpy.mockRestore()
    resetDismissedNextStepsForTest()
  }
})

it('falls back to tabEvents on paired-mac or legacy next_card_waiting sessions, but respects backend dismissal on upgraded sessions (#7443)', () => {
  resetDismissedNextStepsForTest()
  const forwardSpy = vi.spyOn(agentApi, 'forwardWorkerQuestion').mockResolvedValue(undefined)
  const block = 'Done.\n```next\n{"summary":"Mac done","question":"Pick on mobile?","options":["Yes","No"]}\n```'
  useChatStore.setState({
    tabEvents: {
      'paired-mac-proj.conv': [{ id: 'ev-mac', type: 'unified_completion', timestamp: '2026-12-12T10:00:00Z', data: { data: { final_result: block } } }],
      'sess-upgraded-dismissed': [{ id: 'ev-dismissed', type: 'unified_completion', timestamp: '2026-12-12T10:00:00Z', data: { data: { final_result: block } } }],
      'sess-legacy': [{ id: 'ev-legacy', type: 'unified_completion', timestamp: '2026-12-12T10:00:00Z', data: { data: { final_result: block } } }],
    },
    activeSessionsCache: [
      { session_id: 'paired-mac-proj.conv', runtime_state: { phase: 'completed', observed_at: '2026-12-12T10:00:00Z' } } as never,
      { session_id: 'sess-upgraded-dismissed', runtime_state: { phase: 'completed', next_card_waiting: false, observed_at: '2026-12-12T10:00:00Z' } } as never,
      { session_id: 'sess-legacy', runtime_state: { phase: 'completed', next_card_waiting: true, observed_at: '2026-12-12T10:00:00Z' } } as never,
    ],
    sessionRuntimeStates: {},
  })

  function Harness({ session }: { session: string }) {
    const { steps, dismiss } = useNextSteps(session, true)
    return steps ? <NextStepsCard steps={steps} onPick={() => {}} onDismiss={dismiss} /> : <div data-testid="empty" />
  }

  try {
    const { el, render } = mount(<Harness session="paired-mac-proj.conv" />)
    expect(el.querySelector('[data-testid="next-steps-card"]')?.textContent).toContain('Pick on mobile?')

    // Legacy backend setting next_card_waiting=true without next_card also renders via fallback.
    render(<Harness session="sess-legacy" />)
    expect(el.querySelector('[data-testid="next-steps-card"]')?.textContent).toContain('Pick on mobile?')

    // Upgraded backend that explicitly cleared/dismissed the card (runtime_state present, next_card_waiting=false) does NOT resurrect via fallback.
    render(<Harness session="sess-upgraded-dismissed" />)
    expect(el.querySelector('[data-testid="next-steps-card"]')).toBeNull()
  } finally {
    forwardSpy.mockRestore()
    resetDismissedNextStepsForTest()
  }
})

it('omits Dismiss when onDismiss is not provided and clears locally without calling forwardWorkerQuestion', () => {
  resetDismissedNextStepsForTest()
  const forwardSpy = vi.spyOn(agentApi, 'forwardWorkerQuestion').mockResolvedValue(undefined)
  const card = { event_id: 'ev-pair', summary: 'Ready.', question: 'Ship?', options: [{ text: 'Yes' }, { text: 'Wait' }] }
  useChatStore.setState({
    activeSessionsCache: [
      { session_id: 'sess-pair', runtime_state: { next_card: card, next_card_waiting: true, observed_at: '2026-12-14T06:00:00Z' } } as never,
    ],
    sessionRuntimeStates: {},
  })
  const picked: string[] = []
  function PairHarness() {
    const { steps, clear } = useNextSteps('sess-pair', true)
    return steps ? <NextStepsCard steps={steps} modes={{}} onPick={option => { clear(); picked.push(option.text) }} /> : <div data-testid="empty" />
  }
  try {
    const { el } = mount(<PairHarness />)
    expect(el.querySelector('[data-testid="next-steps-card"]')?.textContent).toContain('Ship?')
    expect(el.querySelector('button[aria-label="Dismiss"]')).toBeNull()
    expect(el.querySelector('[data-testid="next-steps-turn-off"]')).toBeNull()
    const opt = el.querySelector<HTMLButtonElement>('[data-testid="next-steps-option"]')!
    act(() => opt.click())
    expect(picked).toEqual(['Yes'])
    expect(el.querySelector('[data-testid="next-steps-card"]')).toBeNull()
    expect(forwardSpy).not.toHaveBeenCalled()
  } finally {
    forwardSpy.mockRestore()
    resetDismissedNextStepsForTest()
  }
})

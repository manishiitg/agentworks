// @vitest-environment happy-dom
import { act } from 'react'
import { createRoot } from 'react-dom/client'
import { afterEach, beforeEach, expect, it, vi } from 'vitest'
import { RunOnlineChip } from './RunOnlineChip'
import { usePublishContinueOnlineStatus } from './useContinueOnlineStatus'

let host: HTMLDivElement
let root: ReturnType<typeof createRoot>
const move = vi.fn()
beforeEach(() => {
  move.mockClear()
  host = document.createElement('div')
  document.body.appendChild(host)
  root = createRoot(host)
})
afterEach(async () => {
  await act(async () => root.unmount())
  host.remove()
})

const button = () => host.querySelector<HTMLButtonElement>('[data-testid="run-online"]')!
const chip = (started: boolean) => <RunOnlineChip tabId="my-chat" sessionId={null} started={started} onContinue={move} />

it('needs no Team, leaves blank placement alone and starts only after confirmation', async () => {
  await act(async () => root.render(chip(false)))
  expect(button()).toBeNull()
  await act(async () => root.render(chip(true)))
  expect(button().getAttribute('aria-label')).toBe('Run online')
  expect(button().textContent).toBe('')
  expect(button().querySelector('svg')).not.toBeNull()
  await act(async () => button().focus())
  expect(document.querySelector('[role="tooltip"]')?.textContent).toContain('Run online')
  expect(document.querySelector('[role="tooltip"]')?.textContent).toContain('separate chat')
  expect(document.querySelector('dialog')).toBeNull()
  expect(move).not.toHaveBeenCalled()
  const dialogButton = (label: string) => Array.from(document.querySelectorAll<HTMLButtonElement>('dialog button')).find(b => b.textContent === label)!
  await act(async () => button().click())
  expect(document.querySelector('dialog')?.textContent).toContain('separate chat')
  await act(async () => dialogButton('Not now').click())
  expect(move).not.toHaveBeenCalled()
  expect(document.querySelector('dialog')).toBeNull()
  await act(async () => button().click())
  await act(async () => dialogButton('Run online').click())
  expect(move).toHaveBeenCalledTimes(1)
  expect(document.querySelector('dialog')).toBeNull()
})

it('points to this tab’s plan instead of starting a second transfer or claiming readiness', async () => {
  function WithPlan({ phase }: { phase: 'moving' | 'failed' | 'moved' }) {
    usePublishContinueOnlineStatus('my-chat', phase)
    return <>{chip(true)}<section id="online-plan-my-chat" tabIndex={-1} /></>
  }
  for (const phase of ['moving', 'failed', 'moved'] as const) {
    await act(async () => root.render(<WithPlan phase={phase} />))
    expect(button().getAttribute('aria-label')).toBe({
      moving: 'Transferring…', failed: 'Transfer stopped', moved: 'View transfer',
    }[phase])
    expect(button().textContent).toBe('')
    await act(async () => button().click())
    expect(document.activeElement?.id).toBe('online-plan-my-chat')
    expect(document.querySelector('dialog')).toBeNull()
    expect(move).not.toHaveBeenCalled()
  }
})

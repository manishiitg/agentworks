// @vitest-environment happy-dom
import { act } from 'react'
import { createRoot } from 'react-dom/client'
import { expect, it, vi } from 'vitest'
import type { TeamOnboardingStateResponse } from '../../api/teamOnboarding'
import { onboardingProgress, TeamOnboardingRow } from './TeamOnboardingRow'
import type { TeamSetupList } from './TeamSetups'

vi.mock('./teamApi', () => ({ teamUpdateMatchesProject: () => true }))
vi.mock('../../api/teamOnboarding', () => ({ teamOnboardingApi: { state: vi.fn() } }))

const list = { to_do: 1, setups: [
  { id: 'ready', for_you: true, done: 2, total: 2 },
  { id: 'pending', for_you: true, done: 1, total: 2, pending: true },
  { id: 'skipped', for_you: true, skipped: true, done: 0, total: 1 },
  { id: 'someone-else', for_you: false, done: 1, total: 1 },
] } as TeamSetupList

it('counts only assigned steps once, without counting automatic items or skipped steps as done', () => {
  const bundle = { enabled: true, setup_allowed: true, items: [
    { id: 'checklist:pending', state: 'new' },
    { id: 'plugin', state: 'done' },
    { id: 'automatic', state: 'available' },
    { id: 'others', state: 'done', for_me: false },
  ] } as TeamOnboardingStateResponse
  expect(onboardingProgress(list, bundle)).toEqual({ done: 2, total: 4 })
  expect(onboardingProgress(list, { ...bundle, setup_allowed: false })).toBeUndefined()
  expect(onboardingProgress({ to_do: 0, setups: [] })).toBeUndefined()
  expect(onboardingProgress()).toBeUndefined()
})

it('opens immediately, updates to 3/3 without Done or Open, and keeps Hide independent', async () => {
  Object.assign(globalThis, { IS_REACT_ACT_ENVIRONMENT: true })
  const host = document.createElement('div')
  const root = createRoot(host)
  const onOpen = vi.fn(), onHide = vi.fn()
  const render = (data: TeamSetupList) => act(async () => root.render(
    <TeamOnboardingRow list={data} project="example" onOpen={onOpen} onHide={onHide} />,
  ))
  try {
    await render(list)
    expect(host.textContent).toContain('1/3')
    await act(async () => host.querySelector('button')!.click())
    expect(onOpen).toHaveBeenCalledTimes(1)
    await render({ to_do: 0, setups: list.setups.slice(0, 3).map(s => ({ ...s, done: s.total, pending: false, skipped: false })) })
    expect(host.textContent).toContain('3/3')
    expect(host.textContent).not.toMatch(/Done|Open/)
    await act(async () => host.querySelector<HTMLButtonElement>('[aria-label="Hide Onboarding"]')!.click())
    expect(onHide).toHaveBeenCalledTimes(1)
    expect(onOpen).toHaveBeenCalledTimes(1)
  } finally { await act(async () => root.unmount()) }
})

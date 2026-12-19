// @vitest-environment happy-dom
import { act } from 'react'
import { createRoot } from 'react-dom/client'
import { expect, it, vi } from 'vitest'
import { TeamOnboardingReminder } from './TeamOnboardingReminder'
import { openCrewAccess } from './MacSharedAgents'
import { teamRequest } from './teamApi'

vi.mock('./MacSharedAgents', () => ({ openCrewAccess: vi.fn() }))
vi.mock('../../stores/useWorkspaceConnectionStore', () => ({
  getRawActiveWorkspaceId: () => 'local',
  getWorkspaceScopedStorageKey: (key: string) => key,
  useWorkspaceConnectionStore: () => 'local',
}))
vi.mock('../../stores/useAuthStore', () => ({ useAuthStore: () => 'member' }))
vi.mock('../../hooks/useLiveRefetch', () => ({ useLiveRefetch: vi.fn() }))
vi.mock('./teamApi', () => ({
  teamRequest: vi.fn(),
  useTeamTab: () => ({ view: { team: { on: true } }, target: { project: 'team' } }),
}))

it('prioritizes one setup reminder without skipping steps, and returns only for new pending revisions', async () => {
  Object.assign(globalThis, { IS_REACT_ACT_ENVIRONMENT: true })
  localStorage.clear()
  const host = document.createElement('div')
  const root = createRoot(host)
  const pending = (id: string, revision = 1) => ({ id, revision, instruction_revision: 1, pending: true })
  const steps = (...setups: ReturnType<typeof pending>[]) =>
    vi.mocked(teamRequest).mockResolvedValue({ setups, to_do: setups.length })
  const refresh = () => act(async () => { window.dispatchEvent(new Event('agentworks:team-updated')) })
  const click = (label: string) => act(async () => {
    Array.from(host.querySelectorAll('button')).find(b => b.textContent === label || b.getAttribute('aria-label') === label)!.click()
  })
  try {
    steps(pending('first'), pending('second'))
    await act(async () => root.render(<TeamOnboardingReminder project="example">Plugin</TeamOnboardingReminder>))
    expect(host.textContent).toContain('2 recommended')
    expect(host.textContent).not.toContain('Plugin')
    await click('Open Recommended')
    expect(openCrewAccess).toHaveBeenCalledWith('example', '', 'team', 'onboarding')
    await click('Dismiss recommended reminder')
    expect(host.textContent).toBe('Plugin')
    expect(teamRequest).toHaveBeenCalledTimes(1)
    steps(pending('second'))
    await refresh()
    expect(host.textContent).toBe('Plugin')
    steps(pending('second', 2))
    await refresh()
    expect(host.textContent).toContain('1 recommended')
    steps()
    await refresh()
    expect(host.textContent).toBe('Plugin')
  } finally { await act(async () => root.unmount()) }
})

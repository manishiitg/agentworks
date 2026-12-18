// @vitest-environment happy-dom
import { act } from 'react'
import { createRoot } from 'react-dom/client'
import { describe, expect, it, vi } from 'vitest'
import { TeamOnboardingPlan, type OnboardingPlanView } from './TeamOnboardingPlan'
import { START_PROJECT_CHAT_EVENT } from './startProjectChat'
import { teamRequest } from './teamApi'

vi.mock('./teamApi', () => ({
  teamRequest: vi.fn(),
  teamFailure: (e: unknown) => ({ message: e instanceof Error ? e.message : String(e) }),
}))
const target = { project: 'proj-1' }

async function renderPlan(view: OnboardingPlanView, setupChild = <div data-testid="setup-kit">Team Kit</div>) {
  Object.assign(globalThis, { IS_REACT_ACT_ENVIRONMENT: true })
  vi.mocked(teamRequest).mockReset().mockResolvedValue(view)
  const host = document.body.appendChild(document.createElement('div'))
  const root = createRoot(host)
  await act(async () => {
    root.render(<TeamOnboardingPlan target={target} projectId="proj-1">{setupChild}</TeamOnboardingPlan>)
    await Promise.resolve()
    await Promise.resolve()
  })
  return {
    host,
    cleanup: async () => { await act(async () => root.unmount()); host.remove() },
  }
}

describe('TeamOnboardingPlan', () => {
  it('keeps one task, no duplicate Brain or directory, and preserves existing featured IDs when editing', async () => {
    const { host, cleanup } = await renderPlan({
      first_task: 'Find the guide', agents: [], featured: ['a1'], saved: true, can_edit: true,
    })
    try {
      expect(teamRequest).toHaveBeenCalledTimes(1)
      expect(host.textContent).not.toMatch(/Team Brain|Agents to meet|First day|Draft with|Saved by/)
      expect(host.textContent).toContain('Team Kit')
      await act(async () => host.querySelector<HTMLButtonElement>('button[aria-label="Edit first task"]')!.click())
      expect(host.textContent).not.toContain('Agents to introduce')
      const save = [...host.querySelectorAll('button')].find(b => b.textContent === 'Save')!
      await act(async () => save.click())
      expect(teamRequest).toHaveBeenLastCalledWith(target, '/checklists', 'POST', {
        action: 'onboarding_save', first_task: 'Find the guide', featured: ['a1'],
      })
    } finally { await cleanup() }
  })

  it('hides setup children and edit controls for a project User and starts the first task via event', async () => {
    const { host, cleanup } = await renderPlan({
      first_task: 'Review the dashboard metrics',
      featured: ['a1'],
      agents: [{ id: 'a1', name: 'Guide', owner_id: 'owner', owner_name: 'Owner', purpose: 'Answers questions' }],
      saved: true,
      can_edit: false,
      setup: false,
      welcome: true,
    })
    try {
      expect(host.textContent).toContain('Review the dashboard metrics')
      expect(host.textContent).not.toMatch(/Agents to meet|Ask through your agent/)
      expect(host.querySelector('[data-testid="setup-kit"]')).toBeNull()
      expect(host.textContent).not.toContain('Edit')

      let started: { projectId?: string; text?: string } | undefined
      const onStart = (event: Event) => { started = (event as CustomEvent).detail }
      window.addEventListener(START_PROJECT_CHAT_EVENT, onStart)
      try {
        const button = Array.from(host.querySelectorAll('button')).find(b => b.textContent?.includes('Start task'))
        expect(button).toBeDefined()
        await act(async () => { button!.click() })
        expect(started).toEqual({ projectId: 'proj-1', text: 'Review the dashboard metrics' })
      } finally {
        window.removeEventListener(START_PROJECT_CHAT_EVENT, onStart)
      }
    } finally {
      await cleanup()
    }
  })

  it('renders only children when the flag is off', async () => {
    const { host, cleanup } = await renderPlan({
      off: true,
      first_task: '',
      featured: [],
      agents: [],
      saved: false,
      can_edit: false,
    })
    try {
      expect(host.querySelector('[data-testid="setup-kit"]')).not.toBeNull()
      expect(host.textContent).not.toContain('First task')
    } finally {
      await cleanup()
    }
  })
})

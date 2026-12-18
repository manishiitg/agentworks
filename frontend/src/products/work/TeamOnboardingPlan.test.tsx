// @vitest-environment happy-dom
import { act } from 'react'
import { createRoot } from 'react-dom/client'
import { describe, expect, it, vi } from 'vitest'
import { TeamOnboardingPlan, type OnboardingPlanView } from './TeamOnboardingPlan'
import { START_PROJECT_CHAT_EVENT } from './startProjectChat'
import { teamRequest, useTeamTab } from './teamApi'

vi.mock('./teamApi', () => ({
  teamRequest: vi.fn(),
  teamFailure: (e: unknown) => ({ message: e instanceof Error ? e.message : String(e) }),
  useTeamTab: vi.fn(),
}))
vi.mock('./openTeammateAgent', () => ({ openTeammateAgent: vi.fn() }))
vi.mock('../../stores/useChatStore', () => ({ useChatStore: { getState: () => ({ addToast: vi.fn() }) } }))
vi.mock('../../utils/agentPurposeDraft', () => ({ sendToOpenChat: vi.fn() }))

const target = { project: 'proj-1' }

async function renderPlan(view: OnboardingPlanView, setupChild = <div data-testid="setup-kit">Team Kit</div>) {
  Object.assign(globalThis, { IS_REACT_ACT_ENVIRONMENT: true })
  vi.mocked(teamRequest).mockResolvedValue(view)
  vi.mocked(useTeamTab).mockReturnValue({
    view: { agents: [{ id: 'a1', key: 'k1', owner_id: 'owner', owner_name: 'Owner', name: 'Guide', access: 'ask', mine: false }] },
    retry: vi.fn(),
  } as unknown as ReturnType<typeof useTeamTab>)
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
  it('reads current resources only on demand, shows GitHub Knowledge Base repos and never offers setup to a User', async () => {
    const { host, cleanup } = await renderPlan({
      first_task: 'Find the test guide', agents: [], featured: [], saved: true, can_edit: false, setup: false,
    })
    const request = vi.mocked(teamRequest)
    const click = (text: string) => act(async () => {
      const button = Array.from(host.querySelectorAll('button')).find(el => el.textContent?.startsWith(text))
      expect(button).toBeDefined()
      button!.click()
    })
    try {
      expect(request.mock.calls.some(call => (call[3] as { action: string }).action === 'context')).toBe(false)
      request.mockClear()
      request.mockResolvedValueOnce({
        version: 2,
        team_brain_repo: 'acme/team-docs',
        brain_repos: [
          { repo: 'acme/team-docs', local_path: '/tmp/team-docs', synced: true, github_url: 'https://github.com/acme/team-docs', source: 'team', sources: ['team'], access: { repo: 'acme/team-docs', pull: true, push: true } },
        ],
        sources: [
          { id: 'guide', title: 'Test guide', kind: 'Link', url: 'https://example.com/guide' },
        ],
      })
      await click('Team Brain')
      expect(host.textContent).toContain('acme/team-docs')
      expect(host.textContent).toContain('Test guide')
      expect(host.textContent).not.toContain('Add shared links')
      expect(host.textContent).not.toContain('Proposed updates')
      await click('Team Brain')
      request.mockResolvedValueOnce({ version: 3, sources: [], brain_repos: [] })
      await click('Team Brain')
      expect(host.textContent).not.toContain('Test guide')
      expect(host.textContent).not.toContain('acme/team-docs')
      expect(request.mock.calls.map(x => x[3])).toEqual([{ action: 'context' }, { action: 'context' }])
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
      expect(host.textContent).toContain('Ask through your agent')
      expect(host.querySelector('[data-testid="setup-kit"]')).toBeNull()
      expect(host.textContent).not.toContain('Edit plan')

      let started: { projectId?: string; text?: string } | undefined
      const onStart = (event: Event) => { started = (event as CustomEvent).detail }
      window.addEventListener(START_PROJECT_CHAT_EVENT, onStart)
      try {
        const button = Array.from(host.querySelectorAll('button')).find(b => b.textContent?.includes('Start with my agent'))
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
      expect(host.textContent).not.toContain('First day')
    } finally {
      await cleanup()
    }
  })
})

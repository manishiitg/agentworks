// @vitest-environment happy-dom
import React, { act } from 'react'
import { createRoot } from 'react-dom/client'
import { afterEach, expect, it, vi } from 'vitest'
import TeamsOverviewPage from './TeamsOverviewPage'
import { openCrewTeam, useTeamCrews } from './TeamMonitor'

vi.mock('./TeamMonitor', () => ({
  openCrewTeam: vi.fn(),
  useTeamCrews: vi.fn(),
}))
vi.mock('./WorkspacePageHeader', () => ({
  WorkspacePageHeader: ({ title }: { title: string }) => <header data-testid="standalone-header">{title}</header>,
}))
vi.mock('../../products/work/TeamOverview', () => ({
  TeamOverviewDetails: () => null,
}))

Object.assign(globalThis, { IS_REACT_ACT_ENVIRONMENT: true })
const host = document.createElement('div')
document.body.append(host)
const root = createRoot(host)

afterEach(async () => {
  await act(async () => root.render(null))
  localStorage.clear()
  vi.clearAllMocks()
})

it('shows people count, waiting-on-a-person badge, Open action, and hides standalone header when embedded', async () => {
  vi.mocked(useTeamCrews).mockReturnValue({
    loading: false,
    overview: true,
    notice: '',
    summary: '2 working now · 1 Team active',
    people: [],
    sources: [
      {
        connectionId: 'srv-1',
        network: 'Example',
        networkId: 'https://example.com',
        company: [],
        crews: [
          {
            id: 'team-proj',
            name: 'Product team',
            team_live: {
              project_id: 'team-proj',
              name: 'Product team',
              summary: '2 working',
              people: [
                { user_id: 'u1', name: 'Alex', online: true, line: 'Active' },
                { user_id: 'u1', name: 'Alex', online: true, line: 'Second device' },
                { user_id: 'u2', name: 'Blair', online: true, line: 'Active' },
              ],
              agents: [
                { id: 'a1', name: 'Builder', person: 'Alex', owner_id: 'u1', activity: 'running' },
                { id: 'a2', name: 'Reviewer', person: 'Blair', owner_id: 'u2', activity: 'waiting' },
              ],
              idle: [],
              needs: [{ id: 'n1', agent: 'Reviewer', at: '2026-12-06T07:00:00Z', buttons: ['Approve'], for: 'Alex', for_me: true, line: 'Approve deploy' }],
              work: { working: 2, label: '2 working' },
            } as any,
          },
        ],
      },
    ],
  })

  await act(async () => root.render(<TeamsOverviewPage embedded />))
  expect(host.querySelector('[data-testid="standalone-header"]')).toBeNull()
  expect(host.textContent).toContain('2 people')
  expect(host.textContent).toContain('2 working')
  expect(host.textContent).toContain('2 waiting on a person')
  // A view of the team, not an agentic page (owner, #8127): no Catch up on the board.
  expect(host.textContent).not.toContain('Catch')

  const openBtn = [...host.querySelectorAll('button')].find(b => b.textContent?.trim() === 'Open')!
  expect(openBtn).toBeTruthy()
  await act(async () => openBtn.click())
  expect(openCrewTeam).toHaveBeenCalledWith('srv-1', 'team-proj')
  // The board asks as the board (board=1), which the server refuses to people it doesn't show the overview to (#8127).
  expect(useTeamCrews).toHaveBeenCalledWith('day', false, { board: true })

  const toggleBtn = () => [...host.querySelectorAll('button')].find(b => b.textContent?.includes('top bar'))!
  expect(toggleBtn().textContent?.trim()).toBe('Hide from top bar')
  await act(async () => toggleBtn().click())
  expect(toggleBtn().textContent?.trim()).toBe('Show in top bar')
  await act(async () => toggleBtn().click())
  expect(toggleBtn().textContent?.trim()).toBe('Hide from top bar')
})

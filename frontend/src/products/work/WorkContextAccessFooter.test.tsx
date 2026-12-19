// @vitest-environment happy-dom
import { act, type ReactNode } from 'react'
import { createRoot } from 'react-dom/client'
import { describe, expect, it, vi } from 'vitest'
import { Globe } from 'lucide-react'

const capturedTeamTabProps = vi.hoisted(() => ({ brainPanelAvailable: undefined as boolean | undefined }))
vi.mock('./TeamTab', () => ({ TeamTab: ({ brainPanelAvailable }: { brainPanelAvailable?: boolean }) => { capturedTeamTabProps.brainPanelAvailable = brainPanelAvailable; return <div>Inline tabs</div> } }))
vi.mock('./OnlineAgentsSection', () => ({ OnlineAgentsSection: () => null }))
vi.mock('./CrewTeamPanel', () => ({ CrewTeamPanel: () => <div>Team panel</div> }))
vi.mock('./TeamPanelHeader', () => ({ TeamPanelHeader: ({ menu }: { menu?: ReactNode }) => <div>Team header{menu}</div> }))
vi.mock('../../components/chat/PendingAgentForks', () => ({ PendingAgentForks: () => null }))

import { WorkContextAccessFooter } from './WorkContextAccessFooter'
import type { CrewMenuItem } from './crewProjectMenu'
import type { TeamTabState } from './teamApi'

Object.assign(globalThis, { IS_REACT_ACT_ENVIRONMENT: true })

const emptyTeamState: TeamTabState = {
  target: null,
  view: null,
  loading: false,
  error: null,
  reload: vi.fn(),
} as unknown as TeamTabState

const sampleItem: CrewMenuItem = {
  id: 'mcp:team',
  label: 'Team',
  icon: Globe,
  group: 'Share',
  view: 'mcp',
  target: 'team',
}

describe('WorkContextAccessFooter hook order', () => {
  it('transitions between empty and non-empty accessItems without a React hook-order crash', async () => {
    const host = document.createElement('div')
    document.body.append(host)
    const root = createRoot(host)
    const baseProps = {
      projectId: 'proj-1',
      scope: 'Crew/example',
      teamState: emptyTeamState,
      showTeam: false,
      needsCount: 0,
      noTeamYet: false,
      teamHidden: false,
      onOpen: vi.fn(),
      onSelectPerson: vi.fn(),
      onToggleTeamCollapsed: vi.fn(),
      onHideTeam: vi.fn(),
    }

    try {
      await act(async () => {
        root.render(<WorkContextAccessFooter {...baseProps} accessItems={[]} />)
      })
      expect(host.innerHTML).toBe('')

      await act(async () => {
        root.render(<WorkContextAccessFooter {...baseProps} accessItems={[sampleItem]} />)
      })
      expect(host.textContent).toContain('Team')

      // #7971: a server Team has team.on=false, but must never drop to the old roster-only footer.
      for (const kind of ['mac_team', 'online_team', 'own_space']) {
        const teamState = { ...emptyTeamState, view: { panel_kind: kind, team: { on: kind === 'mac_team' } } } as TeamTabState
        await act(async () => root.render(<WorkContextAccessFooter {...baseProps} showTeam teamState={teamState} accessItems={[sampleItem]} />))
        if (kind === 'own_space') expect(host.textContent).toContain('Only you')
        else expect(host.textContent).toContain('Inline tabs')
        // An older Team server sends no team_panel: the open Team row still has the ⚙ menu (owner, 19:43).
        if (kind !== 'own_space') expect(host.querySelector('[aria-label="Team menu"]')).not.toBeNull()
        expect(host.textContent).not.toContain('Team panel')
      }

      await act(async () => {
        root.render(<WorkContextAccessFooter {...baseProps} accessItems={[]} />)
      })
      expect(host.innerHTML).toBe('')

      // #9031: projectUser (access.role === 'user', gated out of Brain panel by crew_panel_sources.go !projectUser)
      // retains legacy Team Brain fallback; normal users with Brain panel access do not get a duplicate row.
      const macTeamState = { ...emptyTeamState, view: { panel_kind: 'mac_team', team: { on: true } } } as TeamTabState
      await act(async () => root.render(<WorkContextAccessFooter {...baseProps} showTeam teamState={macTeamState} access={{ role: 'user', tree: [], asking: [] }} accessItems={[sampleItem]} />))
      expect(capturedTeamTabProps.brainPanelAvailable).toBe(false)
      await act(async () => root.render(<WorkContextAccessFooter {...baseProps} showTeam teamState={macTeamState} access={{ role: 'owner', tree: [], asking: [] }} accessItems={[sampleItem]} />))
      expect(capturedTeamTabProps.brainPanelAvailable).toBe(true)
      await act(async () => root.render(<WorkContextAccessFooter {...baseProps} showTeam teamState={macTeamState} access={{ role: 'owner', tree: [], asking: [] }} brainPanelAvailable={false} accessItems={[sampleItem]} />))
      expect(capturedTeamTabProps.brainPanelAvailable).toBe(false)
    } finally {
      await act(async () => root.unmount())
      host.remove()
    }
  })
})

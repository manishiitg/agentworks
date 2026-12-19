// @vitest-environment happy-dom
import { act } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { companyAppsApi } from '../../api/companyApps'
import { teamOnboardingApi, type TeamOnboardingStateResponse } from '../../api/teamOnboarding'
import { UnifiedTeamOnboardingPanel } from '../../products/work/UnifiedTeamOnboardingPanel'
import { OPEN_RECOMMENDED_EVENT, UnifiedTeamOnboardingBanner } from './UnifiedTeamOnboardingBanner'

Object.assign(globalThis, { IS_REACT_ACT_ENVIRONMENT: true })

describe('UnifiedTeamOnboardingBanner & Panel — Recommended (#8688, #9057)', () => {
  let host: HTMLDivElement
  let root: Root

  beforeEach(() => {
    host = document.createElement('div')
    document.body.appendChild(host)
    root = createRoot(host)
    vi.spyOn(companyAppsApi, 'mine').mockResolvedValue({
      apps: [],
      collapsed: false,
      panel_hidden: false,
      to_connect: 0,
    })
  })

  afterEach(async () => {
    await act(async () => root.unmount())
    host.remove()
    vi.restoreAllMocks()
  })

  it('supports 1-click Set up all and per-item Add / Review / Conflict / Removal actions', async () => {
    const initial: TeamOnboardingStateResponse = {
      enabled: true,
      project: 'team-1',
      revision: 4,
      pending_count: 4,
      actionable_count: 2,
      conflict_count: 1,
      removed_count: 1,
      items: [
        { id: 'command:ship', kind: 'command', name: '/ship', provenance: 'team', digest: 'd1', mode: 'direct', state: 'new', audience_label: 'Everyone' },
        { id: 'mcp:linear', kind: 'mcp', name: 'Connect Linear MCP', provenance: 'team', digest: 'd2', mode: 'chat', state: 'new', audience_label: 'Everyone' },
        { id: 'schedule:standup', kind: 'schedule', name: 'Morning standup', provenance: 'team', digest: 'd3', mode: 'direct', state: 'conflict', audience_label: 'Everyone' },
        { id: 'skill:old', kind: 'skill', name: 'old-guide', provenance: 'team', digest: 'd4', mode: 'direct', state: 'removed', audience_label: 'Everyone' },
      ],
    }
    const afterBulk: TeamOnboardingStateResponse = {
      ...initial,
      pending_count: 2,
      actionable_count: 0,
      items: [
        { ...initial.items[0], state: 'done' },
        { ...initial.items[1], state: 'done' },
        initial.items[2],
        initial.items[3],
      ],
    }

    vi.spyOn(teamOnboardingApi, 'state').mockResolvedValue(initial)
    const applySpy = vi.spyOn(teamOnboardingApi, 'apply').mockResolvedValue({
      state: afterBulk,
      applied_direct: 1,
      skipped_edited: 1,
      skipped_scripted: 0,
      batched_prompt: 'Complete the remaining Recommended items: Connect Linear MCP',
    })
    const onSendPrompt = vi.fn()

    await act(async () => {
      root.render(
        <UnifiedTeamOnboardingBanner
          workspacePath="Crew/team-1"
          project="team-1"
          onSendPrompt={onSendPrompt}
        />,
      )
    })

    const buttons = () => Array.from(host.querySelectorAll('button'))
    const findBtn = (label: string) => buttons().find(b => b.textContent?.trim() === label)

    expect(host.textContent).toContain('Recommended')
    expect(findBtn('Set up all (2)')).toBeTruthy()
    expect(findBtn('Review')).toBeTruthy()

    // Expand Review and verify per-item actions exist before clicking Set up all.
    await act(async () => { findBtn('Review')!.click() })
    expect(host.textContent).toContain('/ship')
    expect(findBtn('Add')).toBeTruthy()
    expect(host.textContent).toContain('Keep mine')
    expect(host.textContent).toContain('Remove')

    // Click Set up all -> runs direct sync + sends single batched prompt.
    await act(async () => { findBtn('Set up all (2)')!.click() })
    expect(applySpy).toHaveBeenCalledWith('Crew/team-1', 'team-1', 'apply_all', undefined)
    expect(onSendPrompt).toHaveBeenCalledWith('Complete the remaining Recommended items: Connect Linear MCP')
  })

  it('works in a project with no Team and opens the same Recommended list via event/callback', async () => {
    vi.spyOn(teamOnboardingApi, 'state').mockResolvedValue({
      enabled: true,
      setup_allowed: true,
      project: '',
      revision: 1,
      pending_count: 1,
      actionable_count: 1,
      conflict_count: 0,
      removed_count: 0,
      items: [
        { id: 'org_app:Notion', kind: 'connect_app', name: 'Notion', provenance: 'org', app_state: 'connect', digest: 'd1', mode: 'connect', state: 'new', description: 'Not connected' },
      ],
    })
    const listener = vi.fn((ev: Event) => ev.preventDefault())
    window.addEventListener(OPEN_RECOMMENDED_EVENT, listener)

    try {
      await act(async () => {
        root.render(<UnifiedTeamOnboardingBanner workspacePath="Crew/solo-proj" />)
      })

      const reviewBtn = Array.from(host.querySelectorAll('button')).find(b => b.textContent?.trim() === 'Review')
      expect(reviewBtn).toBeTruthy()
      await act(async () => { reviewBtn!.click() })
      expect(listener).toHaveBeenCalledTimes(1)
    } finally {
      window.removeEventListener(OPEN_RECOMMENDED_EVENT, listener)
    }
  })

  it('renders fallback when unified_team_onboarding is disabled on server', async () => {
    vi.spyOn(teamOnboardingApi, 'state').mockResolvedValue({
      enabled: false,
      project: 'team-1',
      revision: 0,
      items: [],
      pending_count: 0,
      actionable_count: 0,
      conflict_count: 0,
      removed_count: 0,
    })

    await act(async () => {
      root.render(
        <UnifiedTeamOnboardingBanner
          workspacePath="Crew/team-1"
          project="team-1"
        >
          <div data-testid="legacy-fallback">Legacy notice</div>
        </UnifiedTeamOnboardingBanner>,
      )
    })

    expect(host.querySelector('[data-testid="legacy-fallback"]')?.textContent).toBe('Legacy notice')
  })

  it('suppresses banner and legacy children for Project Users (setup_allowed=false) and supports revision-scoped dismiss (#8766)', async () => {
    vi.spyOn(teamOnboardingApi, 'state').mockResolvedValue({
      enabled: true,
      setup_allowed: false,
      project: 'team-1',
      revision: 2,
      items: [],
      pending_count: 0,
      actionable_count: 0,
      conflict_count: 0,
      removed_count: 0,
    })

    await act(async () => {
      root.render(
        <UnifiedTeamOnboardingBanner workspacePath="Crew/team-1" project="team-1">
          <div data-testid="legacy-fallback">Legacy notice</div>
        </UnifiedTeamOnboardingBanner>,
      )
    })

    expect(host.querySelector('[data-testid="legacy-fallback"]')).toBeNull()
    expect(host.textContent).toBe('')

    // Builder sees Org/Team badges and can dismiss the banner for the current revision.
    const activeState: TeamOnboardingStateResponse = {
      enabled: true,
      setup_allowed: true,
      project: 'team-1',
      revision: 3,
      pending_count: 1,
      actionable_count: 1,
      auto_available_count: 2,
      conflict_count: 0,
      removed_count: 0,
      banner_dismissed: false,
      banner_revision: 'rev-hash-1',
      items: [
        { id: 'skill:org-guide', kind: 'skill', name: 'org-guide', provenance: 'org', digest: 'd1', mode: 'direct', state: 'new', audience_label: 'Everyone' },
        { id: 'secret:API_KEY', kind: 'secret', name: 'API_KEY', provenance: 'org', auto_available: true, digest: 'd2', mode: 'vault', state: 'available' },
      ],
    }
    vi.spyOn(teamOnboardingApi, 'state').mockResolvedValue(activeState)
    const dismissSpy = vi.spyOn(teamOnboardingApi, 'apply').mockResolvedValue({
      state: { ...activeState, banner_dismissed: true },
      applied_direct: 0,
      skipped_edited: 0,
      skipped_scripted: 0,
    })

    await act(async () => {
      root.render(
        <UnifiedTeamOnboardingBanner key="builder" workspacePath="Crew/team-1" project="team-1">
          <div data-testid="legacy-fallback">Legacy notice</div>
        </UnifiedTeamOnboardingBanner>,
      )
    })

    const dismissBtn = host.querySelector<HTMLButtonElement>('button[aria-label="Dismiss recommended banner"]')
    expect(dismissBtn).toBeTruthy()
    await act(async () => { dismissBtn!.click() })
    expect(dismissSpy).toHaveBeenCalledWith('Crew/team-1', 'team-1', 'dismiss_banner', undefined)
    expect(host.querySelector('[data-testid="legacy-fallback"]')).toBeNull()
    expect(host.textContent).toBe('')
  })

  it('UnifiedTeamOnboardingPanel renders Recommended without a Team, Org app Connect/Ask for access/Asked states, and closed Already available group', async () => {
    vi.spyOn(teamOnboardingApi, 'state').mockResolvedValue({
      enabled: true,
      setup_allowed: true,
      project: '',
      revision: 1,
      pending_count: 4,
      actionable_count: 4,
      auto_available_count: 2,
      conflict_count: 0,
      removed_count: 0,
      items: [
        { id: 'org_app:Notion', kind: 'connect_app', name: 'Notion', provenance: 'org', app_state: 'connect', description: 'Not connected', digest: 'd1', mode: 'connect', state: 'new' },
        { id: 'org_app:Sentry', kind: 'connect_app', name: 'Sentry', provenance: 'org', app_state: 'ask_access', description: 'You don’t have access yet', digest: 'd2', mode: 'connect', state: 'new' },
        { id: 'org_app:Linear', kind: 'connect_app', name: 'Linear', provenance: 'org', app_state: 'asked', description: 'Waiting for an admin', digest: 'd3', mode: 'connect', state: 'waiting' },
        { id: 'skill:org-guide', kind: 'skill', name: 'org-guide', provenance: 'org', digest: 'd4', mode: 'direct', state: 'new' },
        { id: 'plugin:review', kind: 'plugin', name: 'review', provenance: 'org_team', digest: 'd5', mode: 'direct', state: 'update' },
        { id: 'org_app:Google', kind: 'connect_app', name: 'Google', provenance: 'org', app_state: 'connected', auto_available: true, description: 'Connected', digest: 'd6', mode: 'connect', state: 'available' },
        { id: 'secret:API_KEY', kind: 'secret', name: 'API_KEY', provenance: 'org', auto_available: true, digest: 'd7', mode: 'vault', state: 'available' },
      ],
    })
    const connectSpy = vi.spyOn(companyAppsApi, 'connect').mockResolvedValue({
      auth_url: 'https://auth.example.com/notion',
    })
    vi.spyOn(window, 'open').mockImplementation(() => null)

    await act(async () => {
      root.render(
        <UnifiedTeamOnboardingPanel
          projectId="solo-proj"
          workspacePath="Crew/solo-proj"
          refreshKey={1}
        />,
      )
    })

    const buttons = () => Array.from(host.querySelectorAll('button'))
    const findBtn = (label: string) => buttons().find(b => b.textContent?.trim() === label)

    expect(host.textContent).toContain('Recommended')
    expect(findBtn('Set up all (2)')).toBeTruthy()
    expect(findBtn('Connect')).toBeTruthy()
    expect(findBtn('Ask for access')).toBeTruthy()
    expect(findBtn('Add')).toBeTruthy()
    expect(findBtn('Update')).toBeTruthy()
    expect(findBtn('Publish')).toBeFalsy() // Hidden when there is no Team target
    expect(host.textContent).toContain('Asked')

    const details = host.querySelector('details')
    expect(details).toBeTruthy()
    expect(details!.open).toBe(false)
    expect(details!.textContent).toContain('Already available (2)')

    // Clicking Connect invokes the real companyAppsApi.connect flow and shows Finish signing in… + copy link.
    await act(async () => { findBtn('Connect')!.click() })
    expect(connectSpy).toHaveBeenCalledWith('Crew/solo-proj', 'Notion')
    expect(host.textContent).toContain('Finish signing in…')
  })
})

// @vitest-environment happy-dom
import { act } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { teamOnboardingApi, type TeamOnboardingStateResponse } from '../../api/teamOnboarding'
import { UnifiedTeamOnboardingBanner } from './UnifiedTeamOnboardingBanner'

Object.assign(globalThis, { IS_REACT_ACT_ENVIRONMENT: true })

describe('UnifiedTeamOnboardingBanner (#8688)', () => {
  let host: HTMLDivElement
  let root: Root

  beforeEach(() => {
    host = document.createElement('div')
    document.body.appendChild(host)
    root = createRoot(host)
  })

  afterEach(async () => {
    await act(async () => root.unmount())
    host.remove()
    vi.restoreAllMocks()
  })

  it('supports 1-click hybrid Apply all and per-item Review / Skip / Conflict / Removal actions', async () => {
    const initial: TeamOnboardingStateResponse = {
      enabled: true,
      project: 'team-1',
      revision: 4,
      pending_count: 4,
      actionable_count: 2,
      conflict_count: 1,
      removed_count: 1,
      items: [
        { id: 'command:ship', kind: 'command', name: '/ship', digest: 'd1', mode: 'direct', state: 'new', audience_label: 'Everyone' },
        { id: 'mcp:linear', kind: 'mcp', name: 'Connect Linear MCP', digest: 'd2', mode: 'chat', state: 'new', audience_label: 'Everyone' },
        { id: 'schedule:standup', kind: 'schedule', name: 'Morning standup', digest: 'd3', mode: 'direct', state: 'conflict', audience_label: 'Everyone' },
        { id: 'skill:old', kind: 'skill', name: 'old-guide', digest: 'd4', mode: 'direct', state: 'removed', audience_label: 'Everyone' },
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
      batched_prompt: 'Complete the remaining Team Onboarding items: Connect Linear MCP',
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

    expect(findBtn('Update all (2)')).toBeTruthy()
    expect(findBtn('Review')).toBeTruthy()

    // Expand Review and verify per-item actions exist before clicking Update all.
    await act(async () => { findBtn('Review')!.click() })
    expect(host.textContent).toContain('/ship')
    expect(host.textContent).toContain('Keep mine')
    expect(host.textContent).toContain('Remove')

    // Click Update all -> runs direct sync + sends single batched prompt.
    await act(async () => { findBtn('Update all (2)')!.click() })
    expect(applySpy).toHaveBeenCalledWith('Crew/team-1', 'team-1', 'apply_all', undefined)
    expect(onSendPrompt).toHaveBeenCalledWith('Complete the remaining Team Onboarding items: Connect Linear MCP')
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

    const dismissBtn = host.querySelector<HTMLButtonElement>('button[aria-label="Dismiss onboarding banner"]')
    expect(dismissBtn).toBeTruthy()
    await act(async () => { dismissBtn!.click() })
    expect(dismissSpy).toHaveBeenCalledWith('Crew/team-1', 'team-1', 'dismiss_banner', undefined)
    expect(host.querySelector('[data-testid="legacy-fallback"]')).toBeNull()
    expect(host.textContent).toBe('')
  })
})

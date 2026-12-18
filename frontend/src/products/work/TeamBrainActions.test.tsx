// @vitest-environment happy-dom
import React, { act } from 'react'
import { createRoot } from 'react-dom/client'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { TeamBrainActions } from './TeamBrainActions'
import { normalizeBrainRepo } from './TeamContext'
import { sendToOpenChat } from '../../utils/agentPurposeDraft'
import { teamRequest, type TeamTabState, type TeamTarget } from './teamApi'

const mockState = vi.hoisted(() => ({
  team: {
    target: { project: 'proj-team', connection: 'conn-1' } as TeamTarget | undefined,
    view: {
      panel_kind: 'mac_team' as const,
      team: { on: true, name: 'Storefront', folder: { folders: [] } },
    } as unknown as TeamTabState['view'],
    error: '',
    unbound: false,
  },
  steadyRefusal: false,
}))

vi.mock('./teamApi', () => ({
  useTeamTab: vi.fn(() => ({ ...mockState.team, retry: vi.fn() })),
  teamRequest: vi.fn(),
  teamFailure: (err: unknown) => ({
    code: '',
    reason: '',
    message: err instanceof Error ? err.message : 'Request failed',
  }),
  isSteadyTeamRefusal: () => mockState.steadyRefusal,
}))

vi.mock('../../utils/agentPurposeDraft', () => ({
  sendToOpenChat: vi.fn(() => true),
}))

Object.assign(globalThis, { IS_REACT_ACT_ENVIRONMENT: true })

async function flush() {
  await act(async () => {
    await Promise.resolve()
    await Promise.resolve()
  })
}

describe('TeamBrainActions (#9031)', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    mockState.steadyRefusal = false
    mockState.team = {
      target: { project: 'proj-team', connection: 'conn-1' },
      view: {
        panel_kind: 'mac_team',
        team: { on: true, name: 'Storefront', folder: { folders: [] } },
      } as unknown as TeamTabState['view'],
      error: '',
      unbound: false,
    }
    vi.mocked(sendToOpenChat).mockReturnValue(true)
  })

  it('normalizes GitHub repository identifiers consistently', () => {
    expect(normalizeBrainRepo('https://github.com/Acme/Team-Docs.git')).toBe('acme/team-docs')
    expect(normalizeBrainRepo('  Acme/Team-Docs/ ')).toBe('acme/team-docs')
    expect(normalizeBrainRepo('git@github.com:Acme/Team-Docs.git')).toBe('acme/team-docs')
    expect(normalizeBrainRepo('')).toBe('')
  })

  it('renders nothing when no active Team is attached or access is refused', async () => {
    mockState.team = { target: undefined, view: undefined, error: '', unbound: true }
    const host = document.createElement('div')
    const root = createRoot(host)
    try {
      await act(async () => root.render(<TeamBrainActions projectId="proj-local" />))
      await flush()
      expect(host.innerHTML).toBe('')
      expect(teamRequest).not.toHaveBeenCalled()

      // Steady 403 refusal hides the component quietly without an error banner.
      mockState.team = {
        target: { project: 'proj-revoked' },
        view: { panel_kind: 'mac_team', team: { on: true, name: 'Storefront', folder: { folders: [] } } } as unknown as TeamTabState['view'],
        error: '',
        unbound: false,
      }
      mockState.steadyRefusal = true
      vi.mocked(teamRequest).mockRejectedValueOnce(new Error('Not a Team member'))
      await act(async () => root.render(<TeamBrainActions projectId="proj-revoked" />))
      await flush()
      expect(host.innerHTML).toBe('')
    } finally {
      await act(async () => root.unmount())
    }
  })

  it('supports saved Team links without a Team repo in Brain home and never renders a second repo list', async () => {
    vi.mocked(teamRequest).mockResolvedValueOnce({
      version: 3,
      can_edit: true,
      team_brain_repo: '',
      brain_repos: [
        {
          repo: 'acme/org-handbook',
          local_path: '/tmp/org',
          synced: true,
          github_url: 'https://github.com/acme/org-handbook',
          source: 'organization',
          access: { repo: 'acme/org-handbook', pull: true, push: false },
        },
      ],
      sources: [
        { id: 'legacy-1', kind: 'Team brain', title: 'Old Legacy Page' },
        { id: 'link-1', kind: 'Link', title: 'Release calendar', purpose: 'Launch windows', url: 'https://example.com/calendar' },
      ],
    })
    const host = document.createElement('div')
    const root = createRoot(host)
    const button = (text: string) =>
      [...host.querySelectorAll<HTMLButtonElement>('button')].find(b => b.textContent?.trim() === text)
    try {
      await act(async () => root.render(<TeamBrainActions projectId="proj-team" />))
      await flush()

      expect(teamRequest).toHaveBeenCalledWith(
        expect.objectContaining({ project: 'proj-team', connection: 'conn-1' }),
        '/checklists',
        'POST',
        { action: 'context' },
        false,
        expect.any(AbortSignal),
      )
      expect(host.textContent).toContain('Release calendar')
      expect(host.textContent).not.toContain('Old Legacy Page')
      // Never renders a second Brain repo list.
      expect(host.textContent).not.toContain('acme/org-handbook')
      expect(button('Set up Team Brain')).toBeTruthy()

      await act(async () => button('Save a Team decision')!.click())
      expect(sendToOpenChat).toHaveBeenCalledTimes(1)
      const prompt = vi.mocked(sendToOpenChat).mock.calls[0][1]
      expect(prompt).toContain('Team "Storefront"')
      expect(prompt).toContain('No Team Knowledge Base repository is configured yet')
      expect(prompt).toContain('If unset, keep a draft and stop')
      expect(prompt).toContain('Do not change Team settings')
      expect(prompt).toContain('Never silently fall back to an inherited Organization or personal repository')
      expect(prompt).toContain('pull request for review')
      expect(prompt).toContain('Never include private chats, personal notes, or secret values')
    } finally {
      await act(async () => root.unmount())
    }
  })

  it('preserves read-only Team permissions in Brain home and omits empty unconfigured state for non-editors', async () => {
    vi.mocked(teamRequest).mockResolvedValueOnce({
      version: 1,
      can_edit: false,
      team_brain_repo: '',
      sources: [],
    })
    const host = document.createElement('div')
    const root = createRoot(host)
    try {
      await act(async () => root.render(<TeamBrainActions projectId="proj-team" />))
      await flush()
      expect(host.innerHTML).toBe('')

      // With a configured Team repo and can_edit=false, shows decision proposal (PR review) but hides edit/manage actions.
      vi.mocked(teamRequest).mockResolvedValueOnce({
        version: 2,
        can_edit: false,
        team_brain_repo: 'acme/team-docs',
        sources: [{ id: 's1', kind: 'Link', title: 'Runbook', url: 'https://example.com/runbook' }],
      })
      mockState.team = {
        ...mockState.team,
        target: { project: 'proj-online', connection: 'conn-2' },
        view: { panel_kind: 'online_team', team: { on: false, name: 'Checkout', folder: { folders: [] } } } as unknown as TeamTabState['view'],
      }
      await act(async () => root.render(<TeamBrainActions projectId="proj-online" />))
      await flush()

      expect(host.textContent).toContain('Runbook')
      expect(host.textContent).toContain('Save a Team decision')
      expect(host.textContent).toContain('acme/team-docs')
      expect(host.textContent).not.toContain('Manage Team Brain')
      expect(host.textContent).not.toContain('Add shared links')
    } finally {
      await act(async () => root.unmount())
    }
  })

  it('matches saved Team links in live search mode and returns null on zero matches', async () => {
    vi.mocked(teamRequest).mockResolvedValue({
      version: 4,
      can_edit: true,
      team_brain_repo: 'acme/team-docs',
      brain_repos: [
        {
          repo: 'acme/team-docs',
          local_path: '/tmp/team',
          synced: true,
          github_url: 'https://github.com/acme/team-docs',
          source: 'team',
          access: { repo: 'acme/team-docs', pull: true, push: true },
        },
      ],
      sources: [
        { id: 'l1', kind: 'Link', title: 'Release calendar', purpose: 'Monday launch windows', url: 'https://example.com/cal' },
        { id: 'l2', kind: 'Slack', title: '#checkout-alerts', purpose: 'On-call paging' },
      ],
    })
    const host = document.createElement('div')
    const root = createRoot(host)
    try {
      await act(async () => root.render(<TeamBrainActions projectId="proj-team" query="launch" />))
      await flush()

      expect(host.querySelector('[data-team-brain-mode="search"]')).toBeTruthy()
      expect(host.textContent).toContain('Release calendar')
      expect(host.textContent).not.toContain('#checkout-alerts')
      expect(host.textContent).not.toContain('acme/team-docs')
      expect(host.textContent).not.toContain('Save a Team decision')

      // Non-matching query emits nothing (no "No matches" noise).
      await act(async () => root.render(<TeamBrainActions projectId="proj-team" query="nonexistent-term" />))
      await flush()
      expect(host.innerHTML).toBe('')
    } finally {
      await act(async () => root.unmount())
    }
  })

  it('shows Team detail actions only for an exact accessible Team repo match (never org/other/blocked repos)', async () => {
    vi.mocked(teamRequest).mockResolvedValue({
      version: 5,
      can_edit: true,
      team_brain_repo: 'acme/storefront-brain',
      brain_repos: [
        {
          repo: 'acme/storefront-brain',
          local_path: '/tmp/storefront',
          synced: true,
          github_url: 'https://github.com/acme/storefront-brain',
          source: 'team',
          access: { repo: 'acme/storefront-brain', pull: true, push: true },
        },
        {
          repo: 'acme/org-handbook',
          local_path: '/tmp/org',
          synced: true,
          github_url: 'https://github.com/acme/org-handbook',
          source: 'organization',
          access: { repo: 'acme/org-handbook', pull: true, push: false },
        },
      ],
      sources: [
        { id: 'l1', kind: 'Link', title: 'Release calendar', purpose: 'Schedule', url: 'https://example.com/cal' },
      ],
    })
    const host = document.createElement('div')
    const root = createRoot(host)
    const button = (text: string) =>
      [...host.querySelectorAll<HTMLButtonElement>('button')].find(b => b.textContent?.trim() === text)
    try {
      // Non-matching Organization repo -> renders nothing.
      await act(async () => root.render(<TeamBrainActions projectId="proj-team" repo="acme/org-handbook" />))
      await flush()
      expect(host.innerHTML).toBe('')

      // Exact matching Team repo (normalized case/URL) -> renders Team links + decision + manage actions.
      await act(async () => root.render(<TeamBrainActions projectId="proj-team" repo="https://github.com/Acme/Storefront-Brain.git" />))
      await flush()
      expect(host.querySelector('[data-team-brain-mode="detail"]')).toBeTruthy()
      expect(host.textContent).toContain('Release calendar')
      expect(host.textContent).toContain('acme/storefront-brain')
      expect(host.textContent).not.toContain('acme/org-handbook')
      expect(button('Manage Team Brain with AI')).toBeTruthy()

      // Clicking Save a Team decision names exact destination and PR review.
      await act(async () => button('Save a Team decision')!.click())
      const prompt = vi.mocked(sendToOpenChat).mock.calls[0][1]
      expect(prompt).toContain('Team "Storefront" · acme/storefront-brain')
      expect(prompt).toContain('On Save, recheck team_brain_repo. If it changed, do not write.')
      expect(prompt).toContain('open a GitHub pull request for review against the confirmed Team repository')
      expect(prompt).toContain('Never silently fall back to an inherited Organization or personal repository')

      // Blocked Team repo (access.pull === false) -> renders nothing.
      vi.mocked(teamRequest).mockResolvedValueOnce({
        version: 6,
        can_edit: true,
        team_brain_repo: 'acme/storefront-brain',
        brain_repos: [
          {
            repo: 'acme/storefront-brain',
            local_path: '/tmp/storefront',
            synced: false,
            github_url: 'https://github.com/acme/storefront-brain',
            source: 'team',
            access: { repo: 'acme/storefront-brain', pull: false, push: false, reason: 'no_pull_access' },
          },
        ],
        sources: [{ id: 'l1', kind: 'Link', title: 'Release calendar', url: 'https://example.com/cal' }],
      })
      mockState.team = { ...mockState.team, target: { project: 'proj-blocked' } }
      await act(async () => root.render(<TeamBrainActions projectId="proj-blocked" repo="acme/storefront-brain" />))
      await flush()
      expect(host.innerHTML).toBe('')
    } finally {
      await act(async () => root.unmount())
    }
  })

  it('falls back to onAsk when no open chat is active and respects disabled', async () => {
    vi.mocked(sendToOpenChat).mockReturnValue(false)
    vi.mocked(teamRequest).mockResolvedValue({
      version: 2,
      can_edit: true,
      team_brain_repo: 'acme/storefront-brain',
      sources: [],
    })
    const onAsk = vi.fn()
    const host = document.createElement('div')
    const root = createRoot(host)
    const button = (text: string) =>
      [...host.querySelectorAll<HTMLButtonElement>('button')].find(b => b.textContent?.trim() === text)
    try {
      await act(async () => root.render(<TeamBrainActions projectId="proj-team" onAsk={onAsk} />))
      await flush()

      await act(async () => button('Save a Team decision')!.click())
      expect(onAsk).toHaveBeenCalledTimes(1)
      expect(onAsk.mock.calls[0][0]).toContain('acme/storefront-brain')

      // Disabled hides edit/manage actions and disables decision button.
      await act(async () => root.render(<TeamBrainActions projectId="proj-team" onAsk={onAsk} disabled />))
      await flush()
      expect(button('Save a Team decision')?.disabled).toBe(true)
      expect(button('Manage Team Brain')).toBeUndefined()
      expect(button('Add shared links')).toBeUndefined()
    } finally {
      await act(async () => root.unmount())
    }
  })
})

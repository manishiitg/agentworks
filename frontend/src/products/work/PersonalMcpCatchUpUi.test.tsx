// @vitest-environment happy-dom
import { act } from 'react'
import { createRoot } from 'react-dom/client'
import { afterEach, describe, expect, it, vi } from 'vitest'

const apiMock = vi.hoisted(() => ({
  get: vi.fn(),
  post: vi.fn(),
  patch: vi.fn(),
  delete: vi.fn(),
}))

const onboardingApiMock = vi.hoisted(() => ({
  state: vi.fn(),
  apply: vi.fn(),
  publish: vi.fn(),
}))

vi.mock('../../services/api', async (importOriginal) => {
  const actual = await importOriginal<typeof import('../../services/api')>()
  return {
    ...actual,
    default: apiMock,
    externalSkillApi: {
      downloadSkillZIP: vi.fn(),
      downloadCoworkPlugin: vi.fn(),
      fetchSkillMD: vi.fn(),
    },
    getApiBaseUrl: () => 'https://example.com',
  }
})

vi.mock('../../api/teamOnboarding', () => ({
  teamOnboardingApi: onboardingApiMock,
}))

import { InlineTeamCatchUp } from './InlineTeamCatchUp'
import { CliMcpSetupContent } from '../../components/integrations/CliMcpSetupContent'
import { MCPOAuthConsent } from '../../pages/MCPOAuthConsent'
import { UnifiedTeamOnboardingPanel } from './UnifiedTeamOnboardingPanel'
import { useCompanyPageStore } from './company/companyPageStore'
import { DEFAULT_CATCH_UP_STATE } from './useCatchUpActivity'
import type { TeamTabView } from './teamApi'

Object.assign(globalThis, { IS_REACT_ACT_ENVIRONMENT: true })

afterEach(() => {
  vi.resetAllMocks()
  useCompanyPageStore.setState({ open: false, tab: 'vault' })
})

function makeTabView(personalMcpCatchup?: boolean): TeamTabView {
  return {
    personal_mcp_catchup: personalMcpCatchup,
    reachable: [],
    team: {
      project_id: 'proj-alpha',
      name: 'Alpha Team',
      owner_id: 'owner',
      on: true,
      people: [],
      projects: [],
      folder: { path_ids_version: 1, id: 'f1', folders: ['docs'] },
      revision: 1,
      can_manage: true,
      folder_access: true,
    },
    intro: '',
    people: [{ user_id: 'owner', name: 'Alice', you: true, owner: true, status: 'joined' }],
    live: { project_id: 'proj-alpha', name: 'Alpha Team', working: false, waiting: false, agents: [] },
    agents: [],
    can_switch: true,
    can_leave: false,
    can_add_folder: true,
    can_remove_folder: true,
    asks: {},
    help: [],
  } as unknown as TeamTabView
}

describe('Personal MCP Catch Up UI touch points (#8986 Slice 4)', () => {
  it('InlineTeamCatchUp keeps compactIdle 1-line bar verbatim and puts discovery link inside Customize when flagged on', async () => {
    const host = document.createElement('div')
    const root = createRoot(host)
    const activity = {
      key: 'k1',
      viewer: 'owner',
      people: [],
      fresh: false,
      markSeen: vi.fn(),
      config: DEFAULT_CATCH_UP_STATE,
      savePrompt: vi.fn().mockResolvedValue({ ok: true }),
    }
    try {
      await act(async () => {
        root.render(
          <InlineTeamCatchUp
            view={makeTabView(true)}
            target={{ project: 'proj-alpha' }}
            projectId="proj-alpha"
            activity={activity}
          />,
        )
      })
      // 1-line idle Catch up bar must NOT show extra discovery text while idle.
      expect(host.textContent).toContain('Catch up')
      expect(host.textContent).not.toContain('Also in Claude · Codex · Duet')

      // Opening Customize reveals the quiet discovery link.
      const customizeBtn = [...host.querySelectorAll('button')].find(b => b.textContent === 'Customize')!
      await act(async () => customizeBtn.click())
      expect(host.textContent).toContain('Also in Claude · Codex · Duet →')

      const openBtn = [...host.querySelectorAll('button')].find(b => b.textContent?.includes('Also in Claude'))!
      await act(async () => openBtn.click())
      expect(useCompanyPageStore.getState().open).toBe(true)
      expect(useCompanyPageStore.getState().tab).toBe('endpoint')
    } finally {
      await act(async () => root.unmount())
    }
  })

  it('InlineTeamCatchUp hides discovery link inside Customize when personal_mcp_catchup is off', async () => {
    const host = document.createElement('div')
    const root = createRoot(host)
    try {
      await act(async () => {
        root.render(
          <InlineTeamCatchUp
            view={makeTabView(false)}
            target={{ project: 'proj-alpha' }}
            projectId="proj-alpha"
            activity={{
              key: 'k2',
              viewer: 'owner',
              people: [],
              fresh: false,
              markSeen: vi.fn(),
              config: DEFAULT_CATCH_UP_STATE,
              savePrompt: vi.fn().mockResolvedValue({ ok: true }),
            }}
          />,
        )
      })
      const customizeBtn = [...host.querySelectorAll('button')].find(b => b.textContent === 'Customize')!
      await act(async () => customizeBtn.click())
      expect(host.textContent).not.toContain('Also in Claude · Codex · Duet')
    } finally {
      await act(async () => root.unmount())
    }
  })

  it('CliMcpSetupContent renders Catch up hero, mode cards, and live PATCH mode toggle driven by can_switch_mode', async () => {
    apiMock.get.mockResolvedValue({
      data: {
        personal_mcp_catchup: true,
        connections: [
          { id: 'fam-1', client_name: 'Claude', mode: 'read_act', can_switch_mode: true, scopes: ['crews:read', 'crews:write'], expires_at: '2027-01-01T00:00:00Z', all_workflows: true },
          { id: 'fam-2', client_name: 'Agent: Custom Client', mode: 'read_only', can_switch_mode: true, scopes: ['crews:read', 'mcp:read_only'], expires_at: '2027-01-01T00:00:00Z', all_workflows: true },
          { id: 'fam-3', client_name: 'Bound Agent', mode: 'read_act', can_switch_mode: false, scopes: ['crews:read'], expires_at: '2027-01-01T00:00:00Z', all_workflows: false },
        ],
      },
    })
    apiMock.patch.mockResolvedValue({
      data: { id: 'fam-1', mode: 'read_only', scopes: ['crews:read', 'mcp:read_only'] },
    })

    const host = document.createElement('div')
    const root = createRoot(host)
    try {
      await act(async () => {
        root.render(<CliMcpSetupContent target="agentworks" endpoint="https://example.com/api/external/v1/mcp" />)
      })
      expect(host.textContent).toContain('What your personal agent can do')
      expect(host.textContent).toContain('Read & Act')
      expect(host.textContent).toContain('Current default')
      expect(host.textContent).toContain('Strict Read-only')

      // Only the 2 connections with can_switch_mode=true render a mode switch button (including one named "Agent: ...");
      // the connection with can_switch_mode=false does not.
      const switchButtons = [...host.querySelectorAll('button')].filter(b => b.textContent?.startsWith('Switch to '))
      expect(switchButtons).toHaveLength(2)
      expect(host.innerHTML).not.toContain('amber-')
      expect(host.innerHTML).toContain('text-warning')

      const switchBtn = switchButtons.find(b => b.textContent === 'Switch to Strict Read-only')!
      expect(switchBtn).toBeTruthy()
      await act(async () => switchBtn.click())

      expect(apiMock.patch).toHaveBeenCalledWith('/api/oauth/mcp/connections/fam-1', { mode: 'read_only' })
      expect([...host.querySelectorAll('button')].filter(b => b.textContent === 'Switch to Read & Act')).toHaveLength(2)
    } finally {
      await act(async () => root.unmount())
    }
  })

  it('MCPOAuthConsent defaults to Read & Act and submits mode=read_only when chosen under personal_mcp_catchup', async () => {
    window.history.replaceState({}, '', `/oauth/consent?request=mcp_req_${'b'.repeat(64)}`)
    apiMock.get.mockResolvedValue({
      data: {
        client_name: 'Claude',
        redirect_uri: 'https://claude.ai/callback',
        scopes: ['crews:read', 'crews:write'],
        personal_mcp_catchup: true,
        default_mode: 'read_act',
      },
    })
    apiMock.post.mockImplementation(() => new Promise(() => {}))

    const host = document.createElement('div')
    const root = createRoot(host)
    try {
      await act(async () => {
        root.render(<MCPOAuthConsent />)
      })
      const roRadio = host.querySelector('input[value="read_only"]') as HTMLInputElement
      const actRadio = host.querySelector('input[value="read_act"]') as HTMLInputElement
      expect(actRadio.checked).toBe(true)
      expect(roRadio.checked).toBe(false)

      await act(async () => roRadio.click())
      const allow = [...host.querySelectorAll('button')].find(b => b.textContent === 'Allow access')!
      await act(async () => allow.click())
      expect(apiMock.post).toHaveBeenCalledWith(expect.any(String), { decision: 'approve', workflow_ids: [], mode: 'read_only' })
    } finally {
      await act(async () => root.unmount())
    }
  })

  it('UnifiedTeamOnboardingPanel renders daily-habit Catch up connect banner only when personal_mcp_catchup is true', async () => {
    onboardingApiMock.state.mockResolvedValue({
      enabled: true,
      setup_allowed: true,
      project: 'proj-alpha',
      revision: 3,
      items: [],
      pending_count: 0,
      actionable_count: 0,
      conflict_count: 0,
      removed_count: 0,
      personal_mcp_catchup: true,
    })

    const host = document.createElement('div')
    const root = createRoot(host)
    try {
      await act(async () => {
        root.render(
          <UnifiedTeamOnboardingPanel
            target={{ project: 'proj-alpha' }}
            projectId="proj-alpha"
            workspacePath="Crew/proj-alpha"
            refreshKey={1}
          />,
        )
      })
      expect(host.textContent).toContain('Connect Claude, Duet, Codex, or Muse for 1-ask Catch up across your Teams')
      const openBtn = [...host.querySelectorAll('button')].find(b => b.textContent === 'Open MCP setup')!
      await act(async () => openBtn.click())
      expect(useCompanyPageStore.getState().open).toBe(true)
      expect(useCompanyPageStore.getState().tab).toBe('endpoint')
    } finally {
      await act(async () => root.unmount())
    }
  })
})

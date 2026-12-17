// @vitest-environment happy-dom
import React, { act } from 'react'
import { createRoot } from 'react-dom/client'
import { describe, expect, it, vi } from 'vitest'
import { openOrganizationBrainPanel, useCompanyPageStore } from './companyPageStore'

const mocks = vi.hoisted(() => ({
  local: true,
  brainServers: [{ id: 'org-1', label: 'Acme Network' }] as Array<{ id: string; label: string }>,
  brainLoading: false,
  hasConnectedNetwork: true,
  capturedBrainProps: [] as Array<{ embedded?: boolean; connection?: string; hasSwitcher: boolean }>,
}))

vi.mock('../../productSurfaceConfig', () => ({
  gatewayAdminUrl: () => 'https://vault.example.com',
  isLocalDeployment: () => mocks.local,
  navigationProductSurfaceIDs: () => ['work', 'mcp-gateway'],
}))
vi.mock('./ConnectedBrains', () => ({
  useConnectedBrainServers: () => ({
    servers: mocks.brainServers,
    loading: mocks.brainLoading,
    hasConnectedNetwork: mocks.hasConnectedNetwork,
  }),
}))
vi.mock('../../knowledgebase/KnowledgebaseSurface', () => ({
  KnowledgebaseSurface: (props: { embedded?: boolean; connection?: string; networkSwitcher?: React.ReactNode }) => {
    mocks.capturedBrainProps.push({
      embedded: props.embedded,
      connection: props.connection,
      hasSwitcher: Boolean(props.networkSwitcher),
    })
    return <div data-testid="mock-embedded-brain" data-connection={props.connection || ''}>{props.networkSwitcher}</div>
  },
}))
vi.mock('./CompanyTeamsSection', () => ({ CompanyTeamsSection: () => <div data-testid="mock-teams" /> }))
vi.mock('./CompanySkillsPanel', () => ({ CompanySkillsPanel: () => <div data-testid="mock-skills" /> }))
vi.mock('./OrganizationBotsPanel', () => ({ OrganizationBotsPanel: () => <div data-testid="mock-bots" /> }))
vi.mock('./CompanyAppsPanel', () => ({ CompanyAppsPanel: () => <div data-testid="mock-apps" /> }))
vi.mock('../../mcp-gateway/OrganizationVaultTab', () => ({
  OrganizationVaultTab: () => <div data-testid="mock-vault" />,
  OrganizationMcpEndpointTab: () => <div data-testid="mock-endpoint" />,
}))
vi.mock('../../../hooks/useCanReviewCode', () => ({ useCanReviewCode: () => false }))
vi.mock('../../../stores/useAuthStore', () => ({
  useAuthStore: (select: (state: { user: { brain_available: boolean; allowed_products: string[]; is_admin: boolean } }) => unknown) =>
    select({ user: { brain_available: false, allowed_products: ['work'], is_admin: false } }),
}))
vi.mock('../../../services/api', () => ({ default: { get: vi.fn().mockResolvedValue({ data: {} }) } }))

import CompanyPage from './CompanyPage'

describe('Organization › Brain embedding (#8766)', () => {
  it('opens Organization directly on the Brain tab with optional view, folder, and connection', () => {
    useCompanyPageStore.setState({ open: false, tab: 'teams', brainView: '', brainFolder: '', brainConnection: '' })

    openOrganizationBrainPanel('access', 'engineering', 'org-1')

    const next = useCompanyPageStore.getState()
    expect(next.open).toBe(true)
    expect(next.tab).toBe('brain')
    expect(next.brainView).toBe('access')
    expect(next.brainFolder).toBe('engineering')
    expect(next.brainConnection).toBe('org-1')
  })

  it('embeds the single connected network Brain inside Organization on Mac without a network picker and shows Skills', async () => {
    mocks.local = true
    mocks.brainServers = [{ id: 'org-1', label: 'Acme Network' }]
    mocks.brainLoading = false
    mocks.hasConnectedNetwork = true
    mocks.capturedBrainProps = []
    useCompanyPageStore.setState({ open: true, tab: 'brain', brainView: '', brainFolder: '', brainConnection: '' })

    const host = document.createElement('div')
    const root = createRoot(host)
    try {
      await act(async () => root.render(<CompanyPage />))
      const navButtons = [...host.querySelectorAll('nav[aria-label="Organization"] button')].map(btn => btn.textContent?.trim())
      expect(navButtons[0]).toContain('Vault')
      expect(navButtons.at(-1)).toBe('Brain')
      expect(navButtons).toContain('Plugins')
      expect(navButtons).toContain('MCP endpoint')
      const surface = host.querySelector('[data-testid="mock-embedded-brain"]')
      expect(surface?.getAttribute('data-connection')).toBe('org-1')
      expect(mocks.capturedBrainProps.at(-1)).toEqual({ embedded: true, connection: 'org-1', hasSwitcher: false })
      expect(host.querySelector('select[aria-label="Brain network"]')).toBeNull()
    } finally {
      await act(async () => root.unmount())
    }
  })

  it('hides Brain and Skills on Mac when no connected network is available', async () => {
    mocks.local = true
    mocks.brainServers = []
    mocks.brainLoading = false
    mocks.hasConnectedNetwork = false
    useCompanyPageStore.setState({ open: true, tab: 'brain', brainView: '', brainFolder: '', brainConnection: '' })

    const host = document.createElement('div')
    const root = createRoot(host)
    try {
      await act(async () => root.render(<CompanyPage />))
      const navButtons = [...host.querySelectorAll('nav[aria-label="Organization"] button')].map(btn => btn.textContent?.trim())
      expect(navButtons).not.toContain('Brain')
      expect(navButtons).not.toContain('Plugins')
      expect(navButtons).not.toContain('MCP endpoint')
      expect(host.querySelector('[data-testid="mock-embedded-brain"]')).toBeNull()
    } finally {
      await act(async () => root.unmount())
    }
  })
})

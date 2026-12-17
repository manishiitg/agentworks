// @vitest-environment happy-dom
import { act } from 'react'
import { createRoot } from 'react-dom/client'
import { beforeEach, describe, expect, it, vi } from 'vitest'

const mocks = vi.hoisted(() => ({
  companyBrainRepos: vi.fn(),
}))

vi.mock('../../../services/knowledgebaseApi', () => ({
  knowledgebaseApi: {
    companyBrainRepos: mocks.companyBrainRepos,
  },
  knowledgebaseError: (err: unknown) => (err instanceof Error ? err.message : 'Failed to load'),
}))

import { CompanyBrainPanel } from './CompanyBrainPanel'
import { useCompanyPageStore } from './companyPageStore'

describe('CompanyBrainPanel (#8870)', () => {
  beforeEach(() => {
    ;(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true
    mocks.companyBrainRepos.mockReset()
    useCompanyPageStore.setState({ teamFilter: null })
  })

  it('renders view-only Organization Brain repos with resolved Team names and admin-only Manage via chat', async () => {
    mocks.companyBrainRepos.mockResolvedValue({
      admin: true,
      github_connected: true,
      repos: [
        {
          repo: 'acme/handbook',
          description: 'Company handbook',
          local_path: '/tmp/handbook',
          synced: true,
          github_url: 'https://github.com/acme/handbook',
          source: 'organization',
          sources: ['organization'],
          audience: 'everyone',
          access: { repo: 'acme/handbook', pull: true, push: false },
        },
        {
          repo: 'acme/eng-docs',
          description: 'Engineering docs',
          local_path: '/tmp/eng-docs',
          synced: false,
          github_url: 'https://github.com/acme/eng-docs',
          source: 'organization',
          sources: ['organization'],
          audience: 'teams',
          allowed_teams: ['cteam_eng'],
          allowed_team_names: ['Engineering'],
          access: { repo: 'acme/eng-docs', pull: false, push: false, reason: 'no_access' },
        },
      ],
    })

    const host = document.createElement('div')
    document.body.appendChild(host)
    const root = createRoot(host)

    try {
      await act(async () => { root.render(<CompanyBrainPanel />) })

      expect(host.textContent).toContain('acme/handbook')
      expect(host.textContent).toContain('Everyone')
      expect(host.textContent).toContain('Synced')
      expect(host.textContent).toContain('acme/eng-docs')
      expect(host.textContent).toContain('Engineering')
      expect(host.textContent).toContain('No GitHub access')

      // Pure view-only UI: no add/delete forms
      expect(host.querySelector('form')).toBeNull()
      expect(Array.from(host.querySelectorAll('button')).some(b => /delete|remove/i.test(b.textContent || ''))).toBe(false)

      // Admin sees Manage via chat button and can open prompt guide
      const manageBtn = Array.from(host.querySelectorAll<HTMLButtonElement>('button')).find(b => b.textContent?.includes('Manage via chat'))
      expect(manageBtn).toBeTruthy()
      await act(async () => { manageBtn!.click() })
      expect(host.querySelector('[data-testid="company-brain-chat-guide"]')).toBeTruthy()
      expect(host.textContent).toContain('company_brain')
    } finally {
      await act(async () => { root.unmount() })
      host.remove()
    }
  })

  it('hides Manage via chat for non-admins and respects Team filter', async () => {
    useCompanyPageStore.setState({ teamFilter: { id: 'cteam_eng', name: 'Engineering' } })
    mocks.companyBrainRepos.mockResolvedValue({
      admin: false,
      github_connected: false,
      repos: [
        {
          repo: 'acme/handbook',
          local_path: '',
          synced: false,
          github_url: 'https://github.com/acme/handbook',
          audience: 'everyone',
          access: { repo: 'acme/handbook', pull: true, push: false },
        },
        {
          repo: 'acme/sales-docs',
          local_path: '',
          synced: false,
          github_url: 'https://github.com/acme/sales-docs',
          audience: 'teams',
          allowed_teams: ['cteam_sales'],
          allowed_team_names: ['Sales'],
          access: { repo: 'acme/sales-docs', pull: true, push: false },
        },
      ],
    })

    const host = document.createElement('div')
    document.body.appendChild(host)
    const root = createRoot(host)

    try {
      await act(async () => { root.render(<CompanyBrainPanel />) })

      expect(host.textContent).toContain('Filtered: Engineering')
      expect(host.textContent).toContain('acme/handbook')
      expect(host.textContent).not.toContain('acme/sales-docs')
      expect(host.textContent).toContain('Connect your GitHub account')
      expect(Array.from(host.querySelectorAll('button')).some(b => b.textContent?.includes('Manage via chat'))).toBe(false)
    } finally {
      await act(async () => { root.unmount() })
      host.remove()
    }
  })
})

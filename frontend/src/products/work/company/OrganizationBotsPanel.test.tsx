// @vitest-environment happy-dom
import React, { act } from 'react'
import { createRoot } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import api from '../../../services/api'
import { orgAgentsApi, type OrgSharedBot, type OrgSharedBotsResponse } from '../../../api/orgAgents'
import { OrganizationAgentsPanel } from './OrganizationBotsPanel'
import { ORG_SHARED_PIN_PROJECT, resolveSharedPinScope, useSharedAgentPinsStore } from '../sharedAgentPins'

const state = vi.hoisted(() => ({
  authUserId: 'viewer-1',
  connections: [{ id: 'srv-1', name: 'Company', server: 'https://example.com', kind: 'server', user: { id: 'viewer-1' } }],
}))

vi.mock('../../../stores/useAuthStore', () => ({
  useAuthStore: (select: (s: unknown) => unknown) => select({ user: { id: state.authUserId } }),
}))
vi.mock('../../../stores/useConnectedWorkStore', () => ({
  useConnectedWorkStore: Object.assign(
    (select: (s: unknown) => unknown) => select({ connections: state.connections }),
    { getState: () => ({ connections: state.connections }) },
  ),
}))
vi.mock('../../../stores/useProductSurfaceStore', () => ({
  useProductSurfaceStore: (select: (s: unknown) => unknown) => select({ selectedWorkProjectId: 'proj-1' }),
}))
vi.mock('./companyPageStore', () => ({
  useCompanyPageStore: (select: (s: unknown) => unknown) => select({ setOpen: vi.fn() }),
}))

Object.assign(globalThis, { IS_REACT_ACT_ENVIRONMENT: true })

const sampleBot = (overrides: Partial<OrgSharedBot> = {}): OrgSharedBot => ({
  id: 'bot-1',
  project_id: 'ops',
  project_name: 'Ops',
  chat_key: 'ops:chat:bot-1',
  tab: 'bot-1',
  address: 'agent:ops/bot-1',
  name: 'Deploy helper',
  maker_id: 'maker-1',
  maker_name: 'Sam',
  mine: false,
  can_manage: false,
  online: true,
  audience: 'organization',
  purpose: 'Answers deploy questions',
  examples: ['What shipped?'],
  questions_only: true,
  functions: [],
  connection_id: 'srv-1',
  can_maintain: false,
  pinned: false,
  ...overrides,
})

describe('OrganizationAgentsPanel & orgAgentsApi (#9088)', () => {
  beforeEach(() => {
    localStorage.clear()
    useSharedAgentPinsStore.getState().reset()
  })

  afterEach(() => {
    vi.restoreAllMocks()
    localStorage.clear()
    useSharedAgentPinsStore.getState().reset()
  })

  it('fetches /api/org-agents exactly once on mount even when unified_share flips true, and keeps Pin working under Online Agents v1', async () => {
    const resp: OrgSharedBotsResponse = {
      bots: [sampleBot()],
      can_share_online: true,
      unified_share: true,
      online_agents_v1: true,
      connection_id: 'srv-1',
    }
    const listSpy = vi.spyOn(orgAgentsApi, 'list').mockResolvedValue(resp)
    const pinSpy = vi.spyOn(orgAgentsApi, 'pin').mockResolvedValue(undefined)
    const onFlag = vi.fn()
    const onLoaded = vi.fn()

    const host = document.createElement('div')
    const root = createRoot(host)
    try {
      await act(async () => {
        root.render(<OrganizationAgentsPanel onUnifiedShareChange={onFlag} onLoaded={onLoaded} />)
      })
      expect(listSpy).toHaveBeenCalledTimes(1)
      expect(onFlag).toHaveBeenCalledWith(true)
      expect(onLoaded).toHaveBeenCalledWith(resp)
      expect(host.textContent).toContain('Deploy helper')
      expect(host.textContent).toContain('Shared with you')
      expect(host.textContent).toContain('From Sam')
      expect(host.textContent).not.toContain('Online 24/7')
      expect(host.innerHTML).not.toContain('emerald-')
      expect(host.innerHTML).not.toContain('amber-')

      // Pin button saves server pin under Online Agents v1.
      const pinBtn = host.querySelector<HTMLButtonElement>('button[aria-label="Pin Deploy helper"]')!
      expect(pinBtn.getAttribute('aria-pressed')).toBe('false')
      await act(async () => pinBtn.click())
      expect(pinSpy).toHaveBeenCalledWith('ops', 'ops:chat:bot-1', true, 'srv-1')
      expect(host.querySelector('button[aria-label="Unpin Deploy helper"]')?.getAttribute('aria-pressed')).toBe('true')
    } finally {
      await act(async () => root.unmount())
    }
  })

  it('lists only shared agents, grouped by company, with Stop sharing only on the ones the person manages', async () => {
    const own = { mine: true, can_manage: true, can_maintain: true, audience: 'scoped' as const, server_name: 'Acme' }
    vi.spyOn(orgAgentsApi, 'list').mockResolvedValue({
      bots: [
        sampleBot({ ...own, id: 'private', address: 'agent:ops/private', name: 'Private notes' }),
        sampleBot({ ...own, id: 'shared', address: 'agent:ops/shared', name: 'Design helper', org_ask_teams: [{ team_id: 't', name: 'Design' }] }),
        sampleBot({ id: 'other', address: 'agent:other/1', name: 'Other helper', connection_id: 'srv-2', server_name: 'Beta' }),
      ],
      can_share_online: true, unified_share: true, online_agents_v1: true, unavailable_servers: ['Gamma'],
    })
    const host = document.createElement('div')
    const root = createRoot(host)
    try {
      await act(async () => { root.render(<OrganizationAgentsPanel />) })
      expect(host.textContent).not.toContain('Private notes')
      expect([...host.querySelectorAll('h2,h3')].map(h => h.textContent)).toEqual(['Acme', 'Shared by you', 'Beta', 'Shared with you'])
      expect(host.textContent).toContain('Could not load AI Teammates from Gamma')
      expect([...host.querySelectorAll('button[aria-label^="More for"]')].map(b => b.getAttribute('aria-label'))).toEqual(['More for Design helper'])
    } finally {
      await act(async () => root.unmount())
    }
  })

  it('hydrates from initialData without extra fetches, supports legacy local Pin, and coalesces concurrent orgAgentsApi.list calls', async () => {
    const resp: OrgSharedBotsResponse = {
      bots: [sampleBot()],
      can_share_online: true,
      unified_share: true,
      online_agents_v1: false,
      connection_id: 'srv-1',
    }
    const listSpy = vi.spyOn(orgAgentsApi, 'list').mockResolvedValue(resp)
    const host = document.createElement('div')
    const root = createRoot(host)
    const orgScope = resolveSharedPinScope({ viewer: 'viewer-1', server: 'srv-1', project: ORG_SHARED_PIN_PROJECT })
    try {
      await act(async () => {
        root.render(<OrganizationAgentsPanel initialData={resp} unifiedShare />)
      })
      expect(listSpy).toHaveBeenCalledTimes(0)
      expect(host.textContent).toContain('Deploy helper')

      // Legacy Pin saves in useSharedAgentPinsStore.
      await act(async () => host.querySelector<HTMLButtonElement>('button[aria-label="Pin Deploy helper"]')!.click())
      expect(useSharedAgentPinsStore.getState().isPinned(orgScope, 'bot-1')).toBe(true)

      // Explicit Refresh fetches fresh once.
      const refreshBtn = Array.from(host.querySelectorAll<HTMLButtonElement>('button')).find(b => b.getAttribute('aria-label') === 'Refresh')!
      await act(async () => refreshBtn.click())
      expect(listSpy).toHaveBeenCalledTimes(1)
    } finally {
      await act(async () => root.unmount())
    }

    // Concurrent in-flight orgAgentsApi.list calls coalesce to a single HTTP GET.
    listSpy.mockRestore()
    let resolveGet!: (value: { data: OrgSharedBotsResponse }) => void
    const getSpy = vi.spyOn(api, 'get').mockImplementation(
      () => new Promise(resolve => { resolveGet = resolve as (value: { data: OrgSharedBotsResponse }) => void }),
    )
    const p1 = orgAgentsApi.list()
    const p2 = orgAgentsApi.list()
    expect(getSpy).toHaveBeenCalledTimes(1)
    resolveGet({ data: resp })
    const [r1, r2] = await Promise.all([p1, p2])
    expect(r1.bots).toHaveLength(1)
    expect(r2.bots).toHaveLength(1)
  })
})

// @vitest-environment happy-dom
import { act } from 'react'
import { createRoot } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import {
  formatRemainingMinutes,
  isPairExpired,
  isUnifiedShareEnabled,
  launchDirectAskAgent,
  ORG_SHARED_PIN_PROJECT,
  pairExpiresAtFor,
  resolveSharedPinScope,
  useSharedAgentPins,
  useSharedAgentPinsStore,
  type PinnedAskAgent,
  type SharedPinScope,
} from './sharedAgentPins'
import * as terminalSelection from './terminalConversationSelection'
import type { TeamTabView } from '../../generated/team'

Object.assign(globalThis, { IS_REACT_ACT_ENVIRONMENT: true })

const sampleAgent = (overrides: Partial<PinnedAskAgent> = {}): PinnedAskAgent => ({
  id: 'agent-1',
  address: 'agent:peer/agent-1',
  name: 'Release helper',
  ownerId: 'user-sam',
  ownerName: 'Sam',
  purpose: 'Checks release status',
  examples: ['What shipped today?'],
  online: true,
  source: 'team',
  ...overrides,
})

describe('sharedAgentPins (#8903)', () => {
  beforeEach(() => {
    localStorage.clear()
    useSharedAgentPinsStore.getState().reset()
  })

  afterEach(() => {
    vi.restoreAllMocks()
    localStorage.clear()
    useSharedAgentPinsStore.getState().reset()
  })

  it('scopes pins strictly by viewer, server, and project and fails closed on incomplete scopes', () => {
    const store = useSharedAgentPinsStore.getState()
    const scopeA: SharedPinScope = resolveSharedPinScope({ viewer: 'alice', server: 'srv-1', project: 'proj-1' })
    const scopeOtherViewer = resolveSharedPinScope({ viewer: 'bob', server: 'srv-1', project: 'proj-1' })
    const scopeOtherServer = resolveSharedPinScope({ viewer: 'alice', server: 'srv-2', project: 'proj-1' })
    const scopeOtherProject = resolveSharedPinScope({ viewer: 'alice', server: 'srv-1', project: 'proj-2' })
    const scopeOrg = resolveSharedPinScope({ viewer: 'alice', server: 'srv-1', project: ORG_SHARED_PIN_PROJECT })
    const invalidScope = resolveSharedPinScope({ viewer: '', server: 'srv-1', project: 'proj-1' })

    store.pin(scopeA, sampleAgent())
    store.pin(invalidScope, sampleAgent({ id: 'should-not-save' }))

    expect(store.pinsFor(scopeA).map(p => p.id)).toEqual(['agent-1'])
    expect(store.pinsFor(scopeOtherViewer)).toEqual([])
    expect(store.pinsFor(scopeOtherServer)).toEqual([])
    expect(store.pinsFor(scopeOtherProject)).toEqual([])
    expect(store.pinsFor(scopeOrg)).toEqual([])
    expect(store.pinsFor(invalidScope)).toEqual([])

    // Survives store reset (persisted per viewer/server/project in localStorage) without leaking across scopes.
    store.reset()
    expect(useSharedAgentPinsStore.getState().pinsFor(scopeA).map(p => p.id)).toEqual(['agent-1'])
    expect(useSharedAgentPinsStore.getState().pinsFor(scopeOtherViewer)).toEqual([])
  })

  it('deduplicates pins by id or address and reconciles live removals and metadata updates', () => {
    const store = useSharedAgentPinsStore.getState()
    const scope = resolveSharedPinScope({ viewer: 'alice', server: 'srv-1', project: 'proj-1' })

    store.pin(scope, sampleAgent({ id: 'a1', address: 'agent:sam/a1', name: 'Old name', source: 'team' }))
    store.pin(scope, sampleAgent({ id: 'a1', address: 'agent:sam/a1', name: 'Renamed', source: 'team' }))
    store.pin(scope, sampleAgent({ id: 'a2', address: 'agent:sam/a2', name: 'Revoked agent', source: 'team' }))
    store.pin(scope, sampleAgent({ id: 'org-1', address: 'agent:org/1', name: 'Org bot', source: 'org' }))
    expect(store.pinsFor(scope).map(p => p.id)).toEqual(['a1', 'a2', 'org-1'])
    expect(store.pinsFor(scope)[0].name).toBe('Renamed')

    // Team reconciliation removes revoked 'a2', updates 'a1', and leaves 'org-1' untouched.
    store.reconcile(scope, new Set(['a1']), {
      source: 'team',
      updates: new Map([['a1', { name: 'Updated live', online: false }]]),
    })
    expect(store.pinsFor(scope).map(p => p.id)).toEqual(['a1', 'org-1'])
    expect(store.pinsFor(scope)[0].name).toBe('Updated live')
    expect(store.pinsFor(scope)[0].online).toBe(false)

    // Toggle unpins cleanly.
    expect(store.togglePin(scope, sampleAgent({ id: 'a1', address: 'agent:sam/a1' }))).toBe(false)
    expect(store.isPinned(scope, 'a1')).toBe(false)
  })

  it('reactively updates hook consumers when pins change', async () => {
    const host = document.createElement('div')
    const root = createRoot(host)
    const scope = resolveSharedPinScope({ viewer: 'alice', server: 'srv-1', project: 'proj-1' })

    function Probe() {
      const { pins, togglePin } = useSharedAgentPins(scope)
      return (
        <div>
          <span data-testid="count">{pins.length}</span>
          <button type="button" onClick={() => togglePin(sampleAgent())}>toggle</button>
        </div>
      )
    }

    try {
      await act(async () => root.render(<Probe />))
      expect(host.querySelector('[data-testid="count"]')?.textContent).toBe('0')
      await act(async () => host.querySelector('button')!.click())
      expect(host.querySelector('[data-testid="count"]')?.textContent).toBe('1')
      await act(async () => host.querySelector('button')!.click())
      expect(host.querySelector('[data-testid="count"]')?.textContent).toBe('0')
    } finally {
      await act(async () => root.unmount())
    }
  })

  it('evaluates unified_share flag, pair expiry helpers, and Direct Ask launch fallback', () => {
    expect(isUnifiedShareEnabled(undefined)).toBe(false)
    expect(isUnifiedShareEnabled({} as TeamTabView)).toBe(false)
    expect(isUnifiedShareEnabled({ unified_share: true } as unknown as TeamTabView)).toBe(true)

    const now = Date.parse('2026-12-18T10:00:00Z')
    expect(pairExpiresAtFor({ pair: { expires_at: '2026-12-18T10:28:00Z' } })).toBe('2026-12-18T10:28:00Z')
    expect(isPairExpired('2026-12-18T09:59:00Z', now)).toBe(true)
    expect(isPairExpired('2026-12-18T10:28:00Z', now)).toBe(false)
    expect(formatRemainingMinutes('2026-12-18T10:28:00Z', now)).toBe('28m')
    expect(formatRemainingMinutes('2026-12-18T11:05:00Z', now)).toBe('1h 5m')
    expect(formatRemainingMinutes('2026-12-18T09:59:00Z', now)).toBeNull()

    const spy = vi.spyOn(terminalSelection, 'openAskAgent').mockImplementation(() => {})
    const agent = sampleAgent()
    launchDirectAskAgent('proj-1', { project: 'proj-1', connection: 'srv-1' }, agent)
    expect(spy).toHaveBeenCalledWith(
      'proj-1',
      { project: 'proj-1', connection: 'srv-1' },
      agent,
    )
  })
})

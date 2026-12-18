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
  sharedPinScopeKey,
  TEAMMATE_ACCESS_LABEL,
  teammateAccessLevel,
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

  it('preserves existing v1 pins, isolates machine/folder scopes, supports full-chat-only pins without address, and handles access fallback (#9006)', () => {
    const store = useSharedAgentPinsStore.getState()
    const baseScope = resolveSharedPinScope({ viewer: 'alice', server: 'srv-1', project: 'proj-1' })
    const sshScope = resolveSharedPinScope({ viewer: 'alice', server: 'srv-1', project: 'proj-1', machine: 'ssh-box-1' })
    const folderScope = resolveSharedPinScope({ viewer: 'alice', server: 'srv-1', project: 'proj-1', folder: 'folder-a' })
    const otherFolderScope = resolveSharedPinScope({ viewer: 'alice', server: 'srv-1', project: 'proj-1', folder: 'folder-b' })

    // Exact v1 key preserved when machine & folder are omitted.
    expect(sharedPinScopeKey(baseScope)).toBe('agentworks.sharedAgentPins.v1:["alice","srv-1","proj-1"]')
    localStorage.setItem(
      sharedPinScopeKey(baseScope),
      JSON.stringify([{ id: 'legacy-ask', address: 'agent:sam/legacy', name: 'Legacy Ask', source: 'team' }]),
    )
    expect(store.pinsFor(baseScope).map(p => p.id)).toEqual(['legacy-ask'])

    // Machine and folder scopes stay strictly isolated from base and from each other.
    store.pin(sshScope, { id: 'full-only-1', address: '', watchKey: 'proj-1:chat:1', name: 'Full chat 1', access: 'view', source: 'team' })
    store.pin(sshScope, { id: 'full-only-2', address: '', watchKey: 'proj-1:chat:2', name: 'Full chat 2', access: 'collaborate', source: 'team' })
    store.pin(folderScope, { id: 'inherited-1', address: '', watchKey: 'proj-1:chat:inh', name: 'Co-owner chat', access: 'view', coOwnerRead: true, ownerId: 'bob', source: 'team' })

    expect(store.pinsFor(baseScope).map(p => p.id)).toEqual(['legacy-ask'])
    expect(store.pinsFor(sshScope).map(p => p.id)).toEqual(['full-only-1', 'full-only-2'])
    expect(store.pinsFor(folderScope).map(p => p.id)).toEqual(['inherited-1'])
    expect(store.pinsFor(otherFolderScope)).toEqual([])

    // Dual-access fallback on reconcile: expired pair updates access to 'ask' and clears pairExpiresAt.
    store.pin(baseScope, {
      id: 'dual-1',
      address: 'agent:sam/dual',
      watchKey: 'proj-1:chat:dual',
      name: 'Dual agent',
      access: 'collaborate',
      pairExpiresAt: '2026-12-18T10:30:00Z',
      source: 'team',
    })
    store.reconcile(baseScope, new Set(['legacy-ask', 'dual-1']), {
      source: 'team',
      updates: new Map([['dual-1', { access: 'ask', pairExpiresAt: undefined }]]),
    })
    const dual = store.pinsFor(baseScope).find(p => p.id === 'dual-1')
    expect(dual?.access).toBe('ask')
    expect(dual?.pairExpiresAt).toBeUndefined()

    // teammateAccessLevel precedence + fallbacks.
    const now = Date.parse('2026-12-18T10:00:00Z')
    const future = '2026-12-18T10:30:00Z'
    const past = '2026-12-18T09:30:00Z'
    expect(TEAMMATE_ACCESS_LABEL.collaborate).toBe('Read & reply')
    expect(TEAMMATE_ACCESS_LABEL.view).toBe('View only')
    expect(TEAMMATE_ACCESS_LABEL.ask).toBe('Ask')
    expect(teammateAccessLevel({ mine: true, can_pair_write: true }, now)).toBeNull()
    expect(teammateAccessLevel({ mine: false, can_pair_write: true, chat_invited: true, can_message: true, address: 'a', pair_expires_at: future }, now)).toBe('collaborate')
    expect(teammateAccessLevel({ mine: false, can_pair_write: true, chat_invited: true, can_message: true, address: 'a', pair_expires_at: past }, now)).toBe('ask')
    expect(teammateAccessLevel({ mine: false, can_pair_write: true, chat_invited: true, can_message: false, pair_expires_at: past }, now)).toBeNull()
    expect(teammateAccessLevel({ mine: false, can_pair_write: true, co_owner_read: true, can_message: false, pair_expires_at: past }, now)).toBe('view')
    expect(teammateAccessLevel({ mine: false, chat_invited: true, can_pair_write: false, can_message: false }, now)).toBe('view')
    expect(teammateAccessLevel({ mine: false, shared: false, can_message: true, address: 'agent:sam/named' }, now)).toBe('ask')
    expect(teammateAccessLevel({ mine: false, projectTab: 'tab-1' }, now)).toBe('view')
  })
})

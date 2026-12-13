// @vitest-environment happy-dom
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

const storeState = vi.hoisted(() => ({
  tab: {
    tabId: 'tab-1',
    sessionId: 'sess-1',
    config: { inputText: '', composerRevision: 1 },
  },
  setTabConfig: vi.fn(),
}))

vi.mock('../stores/useChatStore', () => ({
  useChatStore: {
    getState: () => ({
      getTab: (id: string) => (id === storeState.tab.tabId ? storeState.tab : undefined),
      setTabConfig: storeState.setTabConfig,
    }),
  },
}))

import { captureChatDraft, markLiveChatDraftEdited, updateOwnedChatDraft } from './chatDraftOwnership'
import { invalidateChatIdentity } from './chatIdentity'

describe('chatDraftOwnership live revision (#7574)', () => {
  beforeEach(() => {
    storeState.tab = {
      tabId: 'tab-1',
      sessionId: 'sess-1',
      config: { inputText: '', composerRevision: 1 },
    }
    storeState.setTabConfig.mockReset()
    invalidateChatIdentity()
  })

  afterEach(() => {
    invalidateChatIdentity()
  })

  it('rejects stale draft restoration when a keystroke bumps live revision before debounced store sync', () => {
    const captured = captureChatDraft('tab-1')
    expect(captured).toBeDefined()

    // User types a character; only live revision increments (store composerRevision unchanged yet).
    markLiveChatDraftEdited('tab-1')

    expect(updateOwnedChatDraft(captured, { inputText: 'stale failed send' })).toBe(false)
    expect(storeState.setTabConfig).not.toHaveBeenCalled()
  })

  it('allows draft restoration when neither store revision nor live revision changed', () => {
    const captured = captureChatDraft('tab-1')
    expect(updateOwnedChatDraft(captured, { inputText: 'restored draft' })).toBe(true)
    expect(storeState.setTabConfig).toHaveBeenCalledWith('tab-1', { inputText: 'restored draft' })
  })
})

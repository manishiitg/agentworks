// @vitest-environment happy-dom
import { afterEach, describe, expect, it, vi } from 'vitest'
import { useChatStore } from '../../stores/useChatStore'
import { remoteSessionConnection } from '../../utils/remoteSessions'
import * as sessionRestore from '../../utils/sessionRestore'
import { clearRemoteChatPrefetchCache, prefetchRemoteChatHistory } from './remoteWarmup'

describe('prefetchRemoteChatHistory (#7114)', () => {
  afterEach(() => {
    vi.restoreAllMocks()
    clearRemoteChatPrefetchCache()
    useChatStore.setState({ tabHistoryLoaded: {}, tabEvents: {} })
  })

  it('registers the remote session, hydrates compact history once, and dedupes repeat hovers', async () => {
    const hydrateSpy = vi.spyOn(sessionRestore, 'hydrateTabEvents').mockResolvedValue({ status: 'inactive' })

    await prefetchRemoteChatHistory('remote-sess-1', 'srv-1', 'Crew/app')
    expect(remoteSessionConnection('remote-sess-1')).toBe('srv-1')
    expect(hydrateSpy).toHaveBeenCalledTimes(1)
    expect(hydrateSpy).toHaveBeenCalledWith('remote-sess-1', { workspacePath: 'Crew/app', compact: true })

    // Repeat hover within cooldown does not re-fetch.
    await prefetchRemoteChatHistory('remote-sess-1', 'srv-1', 'Crew/app')
    expect(hydrateSpy).toHaveBeenCalledTimes(1)
  })

  it('skips local sessions and already-hydrated remote sessions', async () => {
    const hydrateSpy = vi.spyOn(sessionRestore, 'hydrateTabEvents').mockResolvedValue({ status: 'inactive' })

    // Local active workspace ('local' by default in happy-dom) is skipped.
    await prefetchRemoteChatHistory('local-sess', 'local', 'Crew/local')
    expect(hydrateSpy).not.toHaveBeenCalled()

    // Already-hydrated remote session is skipped.
    useChatStore.setState({ tabHistoryLoaded: { 'remote-sess-2': true } })
    await prefetchRemoteChatHistory('remote-sess-2', 'srv-1', 'Crew/app')
    expect(hydrateSpy).not.toHaveBeenCalled()
  })
})

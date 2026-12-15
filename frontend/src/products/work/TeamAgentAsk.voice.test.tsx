// @vitest-environment happy-dom
import { act } from 'react'
import { createRoot } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

const mocks = vi.hoisted(() => ({
  isMobile: false,
  teammateIdentity: {
    name: 'checkout-api',
    person: 'Alex',
    place: "Alex's Mac",
    online: true,
    working: true,
    hidden: false,
    inTeam: true,
    invited: false,
    terminal: false,
    canPairWrite: true,
    pair: { joined: true, started_at: '2026-12-12T12:00:00Z' },
    sessionId: 'sess-pair',
    agentId: 'agent-1',
    readable: true,
    project: 'proj-1',
    runtime: { cli: 'antigravity', model_id: 'gemini-4-neon-preview' },
    ask: { target: { project: 'proj-1' }, address: 'agent:Alex/checkout-api', enabled: true },
    own: [{ name: 'Helper', address: 'agent:me/helper', runtime: {}, ready: true, used: true }],
  },
  dictationState: 'idle' as 'idle' | 'starting' | 'listening' | 'finishing' | 'error',
  start: vi.fn(async () => {}),
  stop: vi.fn(async () => 'check the retry logs'),
  cancel: vi.fn(),
  clearError: vi.fn(),
  // The real hook re-renders MicButton when dictation state changes; MicButton is memoized (#8291),
  // so re-rendering TeamAgentAsk with the same props no longer reaches it.
  listeners: new Set<() => void>(),
  notify() {
    for (const listener of this.listeners) listener()
  },
}))

vi.mock('../../hooks/useMobileViewport', () => ({
  useMobileViewport: () => mocks.isMobile,
}))

vi.mock('./TeammateChatIdentity', () => ({
  useTeammateChatIdentity: () => mocks.teammateIdentity,
  TeammateComposerActions: () => null,
}))

vi.mock('./teamApi', () => ({
  crewPairAction: vi.fn().mockResolvedValue({}),
  crewPairCancelQueued: vi.fn().mockResolvedValue({}),
  crewPairManage: vi.fn().mockResolvedValue({}),
  crewPairQueue: vi.fn().mockResolvedValue({ messages: [] }),
  crewPairRefs: vi.fn().mockResolvedValue({ projects: [], agents: [], skills: [] }),
  crewPairSend: vi.fn().mockResolvedValue({}),
  teamFailure: () => ({ code: '', message: 'Error' }),
}))

vi.mock('../../components/chat/TodoBar', () => ({
  TodoBar: () => <div />,
}))

vi.mock('../../services/clientEvents', () => ({
  reportClientEvent: vi.fn(),
}))

vi.mock('../../../shared/voice/useVoiceDictation', async () => {
  const { useEffect, useReducer } = await import('react')
  return {
    useVoiceDictation: () => {
      const [, rerender] = useReducer((n: number) => n + 1, 0)
      useEffect(() => {
        const listener = () => rerender()
        mocks.listeners.add(listener)
        return () => {
          mocks.listeners.delete(listener)
        }
      }, [])
      return {
        state: mocks.dictationState,
        error: null,
        level: 0,
        liveText: '',
        transcript: '',
        start: mocks.start,
        stop: mocks.stop,
        cancel: mocks.cancel,
        clearError: mocks.clearError,
      }
    },
  }
})

import { TeamAgentAsk } from './TeamAgentAsk'
import { crewPairSend } from './teamApi'
import { useCapabilitiesStore } from '../../stores/useCapabilitiesStore'
import { useChatDisplayStore } from '../../stores/useChatDisplayStore'

describe('Paired chat voice & queue delivery (#7547)', () => {
  beforeEach(() => {
    mocks.isMobile = false
    mocks.dictationState = 'idle'
    useCapabilitiesStore.setState({
      capabilities: {
        voice: {
          available: true,
          installed: true,
          downloading: false,
          got_bytes: 0,
          total_bytes: 0,
          loading: false,
          ready: true,
          active_streams: 0,
          model_dir: '/tmp/models',
          size_mb: 505,
        },
      } as never,
    })
    useChatDisplayStore.setState({
      showMicrophone: true,
      voiceAutoSendHold: true,
      voiceBusyDelivery: 'steer',
      voiceShortcutTipDismissed: true,
    })
  })

  afterEach(() => {
    mocks.start.mockClear()
    mocks.stop.mockClear()
    vi.mocked(crewPairSend).mockClear()
    useCapabilitiesStore.setState({ capabilities: null })
    vi.useRealTimers()
  })

  it('mounts MicButton in Paired chats and routes Hold ⌥ + ⌘ to crewPairSend queue', async () => {
    vi.useFakeTimers()
    const host = document.createElement('div')
    document.body.append(host)
    const root = createRoot(host)
    try {
      await act(async () => {
        root.render(<TeamAgentAsk tabId="tab-pair" />)
      })

      expect(host.querySelector('[data-testid="chat-input-mic-button"]')).toBeTruthy()

      await act(async () => {
        window.dispatchEvent(new KeyboardEvent('keydown', { key: 'Alt', bubbles: true }))
        vi.advanceTimersByTime(320)
      })
      expect(mocks.start).toHaveBeenCalledTimes(1)

      mocks.dictationState = 'listening'
      await act(async () => {
        mocks.notify()
      })

      await act(async () => {
        window.dispatchEvent(new KeyboardEvent('keydown', { key: 'Meta', metaKey: true, altKey: true, bubbles: true }))
        window.dispatchEvent(new KeyboardEvent('keyup', { key: 'Alt', metaKey: true, bubbles: true }))
      })

      expect(crewPairSend).toHaveBeenCalledWith(
        expect.objectContaining({ project: 'proj-1' }),
        'agent-1',
        'check the retry logs',
        expect.stringMatching(/^pair-/),
        undefined,
        'queue',
      )
    } finally {
      await act(async () => root.unmount())
      host.remove()
    }
  })
})

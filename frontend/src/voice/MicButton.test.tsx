// @vitest-environment happy-dom
import React, { act } from 'react'
import { createRoot } from 'react-dom/client'
import { afterEach, beforeEach, expect, it, vi } from 'vitest'
import { MicButton } from './MicButton'
import { useCapabilitiesStore } from '../stores/useCapabilitiesStore'
import { useChatDisplayStore } from '../stores/useChatDisplayStore'
import type { VoiceEngineStatus } from '../services/api-types'

const fixture = vi.hoisted(() => ({
  fetch: vi.fn(),
  dictationState: 'idle' as 'idle' | 'starting' | 'listening' | 'finishing' | 'error',
  transcript: '',
  start: vi.fn(async () => {}),
  stop: vi.fn(async () => 'spoken text'),
  cancel: vi.fn(),
  clearError: vi.fn(),
}))

vi.mock('../services/api', () => ({
  getApiBaseUrl: () => 'http://127.0.0.1:18743',
  getAuthToken: () => 'tok-123',
}))

vi.mock('../../shared/voice/useVoiceDictation', () => ({
  useVoiceDictation: () => ({
    state: fixture.dictationState,
    error: null,
    level: 0,
    liveText: fixture.transcript,
    transcript: fixture.transcript,
    start: fixture.start,
    stop: fixture.stop,
    cancel: fixture.cancel,
    clearError: fixture.clearError,
  }),
}))

const notInstalled: VoiceEngineStatus = {
  available: true,
  installed: false,
  downloading: false,
  got_bytes: 0,
  total_bytes: 0,
  loading: false,
  ready: false,
  active_streams: 0,
  model_dir: '/tmp/models',
  size_mb: 505,
}

const readyStatus: VoiceEngineStatus = {
  ...notInstalled,
  installed: true,
  ready: true,
}

const downloading: VoiceEngineStatus = {
  ...notInstalled,
  downloading: true,
  got_bytes: 187 * 1024 * 1024,
  total_bytes: 505 * 1024 * 1024,
}

let host: HTMLDivElement
let bannerHost: HTMLDivElement
let root: ReturnType<typeof createRoot>

beforeEach(() => {
  localStorage.clear()
  fixture.dictationState = 'idle'
  fixture.transcript = ''
  useChatDisplayStore.setState({
    showMicrophone: true,
    voiceShortcutTipDismissed: false,
    voiceHoldSpaceEmpty: false,
  })
  useCapabilitiesStore.setState({
    capabilities: { voice: notInstalled } as never,
  })
  vi.stubGlobal('fetch', fixture.fetch)
  host = document.createElement('div')
  bannerHost = document.createElement('div')
  document.body.appendChild(bannerHost)
  document.body.appendChild(host)
  root = createRoot(host)
})

afterEach(() => {
  act(() => root?.unmount())
  host?.remove()
  bannerHost?.remove()
  fixture.fetch.mockReset()
  fixture.start.mockClear()
  fixture.stop.mockClear()
  fixture.cancel.mockClear()
  fixture.clearError.mockClear()
  vi.useRealTimers()
  vi.unstubAllGlobals()
})

it('keeps the single-line download banner mounted in bannerHost when hideButton flips true while typing', async () => {
  fixture.fetch
    .mockResolvedValueOnce({ ok: true, json: async () => notInstalled })
    .mockResolvedValueOnce({ ok: true, json: async () => downloading })

  await act(async () => {
    root.render(
      <MicButton profileId="work" onText={() => {}} bannerHost={bannerHost} hideButton={false} />,
    )
  })

  const micBtn = host.querySelector<HTMLButtonElement>('[data-testid="chat-input-mic-button"]')!
  await act(async () => micBtn.click())
  expect(bannerHost.textContent).toContain('Download voice model (~505MB, one-time)')
  expect(bannerHost.textContent).not.toContain('Setting up')

  const dlBtn = [...bannerHost.querySelectorAll('button')].find(b => b.textContent === 'Download')!
  await act(async () => dlBtn.click())
  expect(bannerHost.textContent).toContain('Downloading voice model · 187 / 505 MB (37%)')
  expect(bannerHost.textContent).not.toContain('Setting up')

  await act(async () => {
    root.render(
      <MicButton profileId="work" onText={() => {}} bannerHost={bannerHost} hideButton={true} />,
    )
  })
  expect(host.querySelector('[data-testid="chat-input-mic-button"]')).toBeNull()
  expect(bannerHost.textContent).toContain('Downloading voice model · 187 / 505 MB (37%)')
})

it('shows the first-click shortcut tip when clicking the mic and dismisses it on Got it', async () => {
  useCapabilitiesStore.setState({ capabilities: { voice: readyStatus } as never })
  fixture.dictationState = 'listening'
  fixture.transcript = 'hello world'

  await act(async () => {
    root.render(<MicButton profileId="work" onText={() => {}} bannerHost={bannerHost} />)
  })

  expect(bannerHost.textContent).toContain('Hold ⌥')
  expect(bannerHost.textContent).toContain('Got it')

  const gotItBtn = [...bannerHost.querySelectorAll('button')].find(b => b.textContent === 'Got it')!
  await act(async () => gotItBtn.click())
  expect(useChatDisplayStore.getState().voiceShortcutTipDismissed).toBe(true)
  expect(bannerHost.textContent).not.toContain('Got it')
})

it('supports Hold ⌥ push-to-talk (auto-dismissing tip), Esc cancel without inserting text, and optional Hold Space', async () => {
  vi.useFakeTimers()
  useCapabilitiesStore.setState({ capabilities: { voice: readyStatus } as never })
  const onText = vi.fn()

  const rerender = async (canHoldSpace = () => true) => {
    await act(async () => {
      root.render(
        <MicButton
          profileId="work"
          onText={onText}
          bannerHost={bannerHost}
          canHoldSpace={canHoldSpace}
        />,
      )
    })
  }

  await rerender()

  // Hold Alt > 300ms starts push-to-talk and marks the tip learned.
  await act(async () => {
    window.dispatchEvent(new KeyboardEvent('keydown', { key: 'Alt', bubbles: true }))
    vi.advanceTimersByTime(320)
  })
  expect(fixture.start).toHaveBeenCalledTimes(1)
  expect(useChatDisplayStore.getState().voiceShortcutTipDismissed).toBe(true)

  // Transition mock to listening, then release Alt -> finishes and delivers text.
  fixture.dictationState = 'listening'
  await rerender()
  expect(bannerHost.textContent).toContain('Release ⌥ to finish')

  await act(async () => {
    window.dispatchEvent(new KeyboardEvent('keyup', { key: 'Alt', bubbles: true }))
  })
  expect(fixture.stop).toHaveBeenCalledTimes(1)
  expect(onText).toHaveBeenCalledWith('spoken text', false)

  // Pressing Esc while listening cancels without delivering text.
  onText.mockClear()
  await act(async () => {
    window.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true, cancelable: true }))
  })
  expect(fixture.cancel).toHaveBeenCalledTimes(1)
  expect(onText).not.toHaveBeenCalled()

  // Optional Hold Space triggers only when enabled and canHoldSpace() returns true.
  fixture.dictationState = 'idle'
  fixture.start.mockClear()
  useChatDisplayStore.setState({ voiceHoldSpaceEmpty: true })
  await rerender(() => true)

  await act(async () => {
    window.dispatchEvent(new KeyboardEvent('keydown', { key: ' ', code: 'Space', bubbles: true, cancelable: true }))
    vi.advanceTimersByTime(300)
  })
  expect(fixture.start).toHaveBeenCalledTimes(1)
})

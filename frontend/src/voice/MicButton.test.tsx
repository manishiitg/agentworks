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
  marks: [] as Array<{ from: string; to: string; start: number; end: number; kind: 'listed' | 'sounds_like' }>,
  keepMark: vi.fn(),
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
    marks: fixture.marks,
    keepMark: fixture.keepMark,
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
  fixture.marks = []
  useChatDisplayStore.setState({
    showMicrophone: true,
    voiceShortcutTipDismissed: false,
    voiceHoldSpaceEmpty: false,
    voiceAutoSendHold: true,
    voiceAutoSendPhone: true,
    voiceBusyDelivery: 'steer',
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
  fixture.keepMark.mockClear()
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

  // Transition mock to listening, then release Alt -> auto-sends by default.
  fixture.dictationState = 'listening'
  await rerender()
  expect(bannerHost.textContent).toContain('Release ⌥ to send')

  await act(async () => {
    window.dispatchEvent(new KeyboardEvent('keyup', { key: 'Alt', bubbles: true }))
  })
  expect(fixture.stop).toHaveBeenCalledTimes(1)
  expect(fixture.stop).toHaveBeenCalledWith({ tailMs: 250 })
  expect(onText).toHaveBeenCalledWith('spoken text', true)

  // Turning off voiceAutoSendHold switches Hold ⌥ back to insert-only (autoSubmit=false).
  fixture.dictationState = 'idle'
  fixture.start.mockClear()
  fixture.stop.mockClear()
  onText.mockClear()
  useChatDisplayStore.setState({ voiceAutoSendHold: false })
  await rerender()

  await act(async () => {
    window.dispatchEvent(new KeyboardEvent('keydown', { key: 'Alt', bubbles: true }))
    vi.advanceTimersByTime(320)
  })
  fixture.dictationState = 'listening'
  await rerender()
  expect(bannerHost.textContent).toContain('Release ⌥ to finish')

  await act(async () => {
    window.dispatchEvent(new KeyboardEvent('keyup', { key: 'Alt', bubbles: true }))
  })
  expect(onText).toHaveBeenCalledWith('spoken text', false)

  // Hands-free Tap ⌥ never auto-sends on desktop even when voiceAutoSendHold is true.
  fixture.dictationState = 'idle'
  fixture.start.mockClear()
  fixture.stop.mockClear()
  onText.mockClear()
  useChatDisplayStore.setState({ voiceAutoSendHold: true })
  await rerender()

  await act(async () => {
    window.dispatchEvent(new KeyboardEvent('keydown', { key: 'Alt', bubbles: true }))
    vi.advanceTimersByTime(80)
    window.dispatchEvent(new KeyboardEvent('keyup', { key: 'Alt', bubbles: true }))
  })
  expect(fixture.start).toHaveBeenCalledTimes(1)

  fixture.dictationState = 'listening'
  await rerender()
  await act(async () => {
    window.dispatchEvent(new KeyboardEvent('keydown', { key: 'Alt', bubbles: true }))
    vi.advanceTimersByTime(80)
    window.dispatchEvent(new KeyboardEvent('keyup', { key: 'Alt', bubbles: true }))
  })
  expect(fixture.stop).toHaveBeenCalledWith(undefined)
  expect(onText).toHaveBeenCalledWith('spoken text', false)

  // Pressing Esc while listening cancels without delivering text.
  onText.mockClear()
  await act(async () => {
    window.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true, cancelable: true }))
  })
  expect(fixture.cancel).toHaveBeenCalledTimes(1)
  expect(onText).not.toHaveBeenCalled()

  // Optional Hold Space triggers only when enabled and canHoldSpace() returns true, and auto-sends on release.
  fixture.dictationState = 'idle'
  fixture.start.mockClear()
  fixture.stop.mockClear()
  onText.mockClear()
  useChatDisplayStore.setState({ voiceHoldSpaceEmpty: true, voiceAutoSendHold: true })
  await rerender(() => true)

  await act(async () => {
    window.dispatchEvent(new KeyboardEvent('keydown', { key: ' ', code: 'Space', bubbles: true, cancelable: true }))
    vi.advanceTimersByTime(300)
  })
  expect(fixture.start).toHaveBeenCalledTimes(1)

  fixture.dictationState = 'listening'
  await rerender(() => true)
  expect(bannerHost.textContent).toContain('Release Space to send')

  await act(async () => {
    window.dispatchEvent(new KeyboardEvent('keyup', { key: ' ', code: 'Space', bubbles: true, cancelable: true }))
  })
  expect(fixture.stop).toHaveBeenCalledWith({ tailMs: 250 })
  expect(onText).toHaveBeenCalledWith('spoken text', true)
})

function stubCompactTouch(matches: boolean) {
  vi.stubGlobal('matchMedia', vi.fn().mockImplementation((query: string) => ({
    matches,
    media: query,
    onchange: null,
    addListener: () => {},
    removeListener: () => {},
    addEventListener: () => {},
    removeEventListener: () => {},
    dispatchEvent: () => false,
  })))
}

it('shows thumb-friendly Cancel and Send/Done buttons on touch devices and switches label with voiceAutoSendPhone', async () => {
  stubCompactTouch(true)
  useCapabilitiesStore.setState({ capabilities: { voice: readyStatus } as never })
  fixture.dictationState = 'listening'
  fixture.transcript = 'check the pull request'
  const onText = vi.fn()

  await act(async () => {
    root.render(<MicButton profileId="work" onText={onText} bannerHost={bannerHost} />)
  })

  const micBtn = host.querySelector<HTMLButtonElement>('[data-testid="chat-input-mic-button"]')!
  expect(micBtn.className).toContain('h-10 w-10')

  const cancelBtn = bannerHost.querySelector<HTMLButtonElement>('[data-testid="voice-cancel-button"]')!
  const finishBtn = bannerHost.querySelector<HTMLButtonElement>('[data-testid="voice-finish-button"]')!
  expect(cancelBtn.textContent).toContain('Cancel')
  expect(finishBtn.textContent).toContain('Send')

  // Clicking Cancel discards without calling onText.
  await act(async () => cancelBtn.click())
  expect(fixture.cancel).toHaveBeenCalledTimes(1)
  expect(onText).not.toHaveBeenCalled()

  // Turning off phone auto-send changes the primary button from Send to Done.
  useChatDisplayStore.setState({ voiceAutoSendPhone: false })
  await act(async () => {
    root.render(<MicButton profileId="work" onText={onText} bannerHost={bannerHost} />)
  })
  const doneBtn = bannerHost.querySelector<HTMLButtonElement>('[data-testid="voice-finish-button"]')!
  expect(doneBtn.textContent).toContain('Done')

  await act(async () => doneBtn.click())
  expect(fixture.stop).toHaveBeenCalledTimes(1)
  expect(onText).toHaveBeenCalledWith('spoken text', false)
})

it('supports WhatsApp-style touch hold-to-talk, slide-left to cancel, and Lock to hands-free', async () => {
  vi.useFakeTimers()
  stubCompactTouch(true)
  useCapabilitiesStore.setState({ capabilities: { voice: readyStatus } as never })
  const onText = vi.fn()

  const rerender = async () => {
    await act(async () => {
      root.render(<MicButton profileId="work" onText={onText} bannerHost={bannerHost} />)
    })
  }
  await rerender()

  const micBtn = host.querySelector<HTMLButtonElement>('[data-testid="chat-input-mic-button"]')!

  // Press and hold > 250ms starts hold-touch recording.
  await act(async () => {
    micBtn.dispatchEvent(new PointerEvent('pointerdown', { pointerId: 1, pointerType: 'touch', clientX: 200, clientY: 500, bubbles: true }))
    vi.advanceTimersByTime(260)
  })
  expect(fixture.start).toHaveBeenCalledTimes(1)

  fixture.dictationState = 'listening'
  await rerender()
  expect(bannerHost.textContent).toContain('Slide left to cancel')

  // Slide left >= 72px switches hint to Release to cancel; releasing cancels without sending.
  await act(async () => {
    micBtn.dispatchEvent(new PointerEvent('pointermove', { pointerId: 1, pointerType: 'touch', clientX: 110, clientY: 500, bubbles: true }))
  })
  expect(bannerHost.textContent).toContain('Release to cancel')

  await act(async () => {
    micBtn.dispatchEvent(new PointerEvent('pointerup', { pointerId: 1, pointerType: 'touch', clientX: 110, clientY: 500, bubbles: true }))
  })
  expect(fixture.cancel).toHaveBeenCalledTimes(1)
  expect(onText).not.toHaveBeenCalled()

  // Second hold: release without sliding finishes and delivers transcript.
  fixture.dictationState = 'idle'
  fixture.start.mockClear()
  fixture.stop.mockClear()
  await rerender()

  await act(async () => {
    micBtn.dispatchEvent(new PointerEvent('pointerdown', { pointerId: 2, pointerType: 'touch', clientX: 200, clientY: 500, bubbles: true }))
    vi.advanceTimersByTime(260)
  })
  expect(fixture.start).toHaveBeenCalledTimes(1)

  fixture.dictationState = 'listening'
  await rerender()

  await act(async () => {
    micBtn.dispatchEvent(new PointerEvent('pointerup', { pointerId: 2, pointerType: 'touch', clientX: 200, clientY: 500, bubbles: true }))
  })
  expect(fixture.stop).toHaveBeenCalledTimes(1)
  expect(fixture.stop).toHaveBeenCalledWith({ tailMs: 250 })
  expect(onText).toHaveBeenCalledWith('spoken text', false)

  // Third hold: sliding up locks into hands-free mode with Cancel/Send buttons.
  fixture.dictationState = 'idle'
  fixture.start.mockClear()
  fixture.stop.mockClear()
  await rerender()

  await act(async () => {
    micBtn.dispatchEvent(new PointerEvent('pointerdown', { pointerId: 3, pointerType: 'touch', clientX: 200, clientY: 500, bubbles: true }))
    vi.advanceTimersByTime(260)
  })
  fixture.dictationState = 'listening'
  await rerender()

  await act(async () => {
    micBtn.dispatchEvent(new PointerEvent('pointermove', { pointerId: 3, pointerType: 'touch', clientX: 200, clientY: 430, bubbles: true }))
    micBtn.dispatchEvent(new PointerEvent('pointerup', { pointerId: 3, pointerType: 'touch', clientX: 200, clientY: 430, bubbles: true }))
  })
  expect(fixture.stop).not.toHaveBeenCalled()
  expect(bannerHost.querySelector('[data-testid="voice-cancel-button"]')).not.toBeNull()
  expect(bannerHost.querySelector('[data-testid="voice-finish-button"]')).not.toBeNull()
})

// #7179: holding the key while a comment box is open also started dictation into the chat beside it.
it('gives the voice keys to an open comment box instead of the chat', async () => {
  useCapabilitiesStore.setState({ capabilities: { voice: readyStatus } as never })
  const chat = vi.fn(), comment = vi.fn()
  const show = (commenting: boolean) => act(async () => root.render(<>
    <MicButton profileId="work" onText={chat} bannerHost={bannerHost} />
    {commenting && <MicButton profileId="" onText={comment} bannerHost={bannerHost} takesShortcuts />}
  </>))
  const press = (type: string) => act(async () => { window.dispatchEvent(new KeyboardEvent(type, { key: 'Alt', bubbles: true })) })
  fixture.dictationState = 'listening'
  await show(true)
  await press('keydown')
  await press('keyup')
  expect(comment).toHaveBeenCalledTimes(1)
  expect(chat).not.toHaveBeenCalled()
  await show(false)
  await press('keydown')
  await press('keyup')
  expect(chat).toHaveBeenCalledTimes(1)
})

it('places the desktop shortcut hint on its own footer row once transcript text arrives', async () => {
  useCapabilitiesStore.setState({ capabilities: { voice: readyStatus } as never })
  useChatDisplayStore.setState({ voiceShortcutTipDismissed: true })
  fixture.dictationState = 'listening'
  fixture.transcript = ''

  await act(async () => {
    root.render(<MicButton profileId="work" onText={() => {}} bannerHost={bannerHost} />)
  })
  // Empty state keeps the hint inline on the single Listening… line.
  expect(bannerHost.querySelector('[data-testid="voice-live-hint-row"]')).toBeNull()
  expect(bannerHost.textContent).toContain('Listening…')
  expect(bannerHost.textContent).toContain('Esc cancels')

  // Once words arrive, the transcript gets the full row and the hint moves below it.
  fixture.transcript = 'This is a longer dictated message that wraps across multiple lines without losing right-side width.'
  await act(async () => {
    root.render(<MicButton profileId="work" onText={() => {}} bannerHost={bannerHost} />)
  })
  const hintRow = bannerHost.querySelector('[data-testid="voice-live-hint-row"]')
  expect(hintRow).not.toBeNull()
  expect(hintRow?.textContent).toContain('Esc cancels')

  // During the finishing phase, the footer row reports Finishing…
  fixture.dictationState = 'finishing'
  await act(async () => {
    root.render(<MicButton profileId="work" onText={() => {}} bannerHost={bannerHost} />)
  })
  expect(bannerHost.querySelector('[data-testid="voice-live-hint-row"]')?.textContent).toBe('Finishing…')
})

it('flips Hold ⌥ between steer and queue with ⌘ on a busy chat and supports ⌘↵ hands-free queueing', async () => {
  vi.useFakeTimers()
  useCapabilitiesStore.setState({ capabilities: { voice: readyStatus } as never })
  useChatDisplayStore.setState({ voiceAutoSendHold: true, voiceBusyDelivery: 'steer', voiceShortcutTipDismissed: true })
  const onText = vi.fn()

  const rerender = async () => {
    await act(async () => {
      root.render(<MicButton profileId="work" onText={onText} bannerHost={bannerHost} chatBusy />)
    })
  }
  await rerender()

  // Hold ⌥ on a busy chat: starts in steer mode; holding ⌘ flips live to queue.
  await act(async () => {
    window.dispatchEvent(new KeyboardEvent('keydown', { key: 'Alt', bubbles: true }))
    vi.advanceTimersByTime(320)
  })
  fixture.dictationState = 'listening'
  fixture.transcript = 'follow up after tests'
  await rerender()
  expect(bannerHost.querySelector('[data-testid="voice-busy-delivery-pill"]')?.textContent).toContain('Release ⌥ to steer')

  await act(async () => {
    window.dispatchEvent(new KeyboardEvent('keydown', { key: 'Meta', metaKey: true, altKey: true, bubbles: true }))
  })
  expect(bannerHost.querySelector('[data-testid="voice-busy-delivery-pill"]')?.textContent).toContain('Release to queue')

  await act(async () => {
    window.dispatchEvent(new KeyboardEvent('keyup', { key: 'Alt', metaKey: true, bubbles: true }))
  })
  expect(onText).toHaveBeenCalledWith('spoken text', true, 'queue')

  // When voiceBusyDelivery is 'queue', Hold ⌥ queues by default and ⌘ flips to steer.
  fixture.dictationState = 'idle'
  onText.mockClear()
  useChatDisplayStore.setState({ voiceBusyDelivery: 'queue' })
  await rerender()

  await act(async () => {
    window.dispatchEvent(new KeyboardEvent('keydown', { key: 'Alt', bubbles: true }))
    vi.advanceTimersByTime(320)
  })
  fixture.dictationState = 'listening'
  await rerender()
  expect(bannerHost.querySelector('[data-testid="voice-busy-delivery-pill"]')?.textContent).toContain('Release ⌥ to queue')

  await act(async () => {
    window.dispatchEvent(new KeyboardEvent('keyup', { key: 'Alt', bubbles: true }))
  })
  expect(onText).toHaveBeenCalledWith('spoken text', true, 'queue')

  // Hands-free recording on a busy chat: ⌘↵ finishes and queues directly.
  fixture.dictationState = 'idle'
  onText.mockClear()
  await rerender()
  await act(async () => {
    window.dispatchEvent(new KeyboardEvent('keydown', { key: 'Alt', bubbles: true }))
    vi.advanceTimersByTime(80)
    window.dispatchEvent(new KeyboardEvent('keyup', { key: 'Alt', bubbles: true }))
  })
  fixture.dictationState = 'listening'
  await rerender()
  expect(bannerHost.querySelector('[data-testid="voice-desktop-queue-button"]')).not.toBeNull()

  await act(async () => {
    window.dispatchEvent(new KeyboardEvent('keydown', { key: 'Enter', metaKey: true, bubbles: true, cancelable: true }))
  })
  expect(onText).toHaveBeenCalledWith('spoken text', true, 'queue')
})

it('shows Queue and Steer buttons in the phone listening bar when chatBusy is true', async () => {
  stubCompactTouch(true)
  useCapabilitiesStore.setState({ capabilities: { voice: readyStatus } as never })
  useChatDisplayStore.setState({ voiceAutoSendPhone: true })
  fixture.dictationState = 'listening'
  fixture.transcript = 'queue this next'
  const onText = vi.fn()

  await act(async () => {
    root.render(<MicButton profileId="work" onText={onText} bannerHost={bannerHost} chatBusy />)
  })

  const queueBtn = bannerHost.querySelector<HTMLButtonElement>('[data-testid="voice-queue-button"]')!
  const steerBtn = bannerHost.querySelector<HTMLButtonElement>('[data-testid="voice-finish-button"]')!
  expect(queueBtn.textContent).toContain('Queue')
  expect(steerBtn.textContent).toContain('Steer')

  await act(async () => queueBtn.click())
  expect(onText).toHaveBeenCalledWith('spoken text', true, 'queue')

  onText.mockClear()
  await act(async () => steerBtn.click())
  expect(onText).toHaveBeenCalledWith('spoken text', true, 'steer')
})

it('keeps Hold ⌥ and Hold Space recording in hands-free mode when another window steals focus (#7793)', async () => {
  vi.useFakeTimers()
  useCapabilitiesStore.setState({ capabilities: { voice: readyStatus } as never })
  useChatDisplayStore.setState({ voiceAutoSendHold: true, voiceHoldSpaceEmpty: true, voiceShortcutTipDismissed: true })
  const onText = vi.fn()

  const rerender = async () => {
    await act(async () => {
      root.render(<MicButton profileId="work" onText={onText} bannerHost={bannerHost} canHoldSpace={() => true} />)
    })
  }
  await rerender()

  // Blur before the 300 ms hold threshold cancels the pending timer cleanly.
  await act(async () => {
    window.dispatchEvent(new KeyboardEvent('keydown', { key: 'Alt', bubbles: true }))
    vi.advanceTimersByTime(100)
    window.dispatchEvent(new Event('blur'))
    vi.advanceTimersByTime(300)
  })
  expect(fixture.start).not.toHaveBeenCalled()

  // Hold ⌥ starts recording, then another browser steals focus (blur): must NOT stop or auto-send.
  await act(async () => {
    window.dispatchEvent(new KeyboardEvent('keydown', { key: 'Alt', bubbles: true }))
    vi.advanceTimersByTime(320)
  })
  expect(fixture.start).toHaveBeenCalledTimes(1)

  fixture.dictationState = 'listening'
  fixture.transcript = 'still speaking while automation runs'
  await rerender()
  expect(bannerHost.textContent).toContain('Release ⌥ to send')

  await act(async () => {
    window.dispatchEvent(new Event('blur'))
  })
  expect(fixture.stop).not.toHaveBeenCalled()
  expect(onText).not.toHaveBeenCalled()
  // Promoted cleanly to hands-free mode so user can finish when ready without losing text.
  expect(bannerHost.textContent).toContain('Enter or ⌥ to finish')

  // Subsequent Tap ⌥ finishes and inserts (never auto-sends a cut-off hold).
  await act(async () => {
    window.dispatchEvent(new KeyboardEvent('keydown', { key: 'Alt', bubbles: true }))
    vi.advanceTimersByTime(80)
    window.dispatchEvent(new KeyboardEvent('keyup', { key: 'Alt', bubbles: true }))
  })
  expect(fixture.stop).toHaveBeenCalledTimes(1)
  expect(onText).toHaveBeenCalledWith('spoken text', false)

  // Same for Hold Space: blur during active recording does not stop or auto-send.
  fixture.dictationState = 'idle'
  fixture.start.mockClear()
  fixture.stop.mockClear()
  onText.mockClear()
  await rerender()

  await act(async () => {
    window.dispatchEvent(new KeyboardEvent('keydown', { key: ' ', code: 'Space', bubbles: true, cancelable: true }))
    vi.advanceTimersByTime(300)
  })
  expect(fixture.start).toHaveBeenCalledTimes(1)

  fixture.dictationState = 'listening'
  await rerender()
  await act(async () => {
    window.dispatchEvent(new Event('blur'))
  })
  expect(fixture.stop).not.toHaveBeenCalled()
  expect(onText).not.toHaveBeenCalled()
  expect(bannerHost.textContent).toContain('Enter or ⌥ to finish')
})

it('lets the person keep what they said for an underlined word, or never change it (#7978)', async () => {
  useCapabilitiesStore.setState({ capabilities: { voice: readyStatus } as never })
  useChatDisplayStore.setState({ voiceShortcutTipDismissed: true })
  fixture.dictationState = 'listening'
  fixture.transcript = 'ask Sorabh today'
  fixture.marks = [{ from: 'sorab', to: 'Sorabh', start: 4, end: 10, kind: 'listed' }]
  fixture.fetch.mockResolvedValue({ ok: true, json: async () => ({ keep: ['sorab'] }) })

  await act(async () => {
    root.render(<MicButton profileId="work" onText={() => {}} bannerHost={bannerHost} />)
  })
  const mark = bannerHost.querySelector('[data-testid="voice-vocab-mark"]') as HTMLButtonElement
  expect(mark.textContent).toBe('Sorabh')
  await act(async () => { mark.click() })
  const actions = bannerHost.querySelector('[data-testid="voice-vocab-mark-actions"]')
  expect(actions?.textContent).toContain('Heard “sorab”')
  const never = Array.from(actions!.querySelectorAll('button')).find(b => b.textContent === 'Never change this')!
  await act(async () => { never.click() })

  expect(fixture.keepMark).toHaveBeenCalledWith(fixture.marks[0], true)
  const save = fixture.fetch.mock.calls.find(([url, init]) => String(url).endsWith('/api/voice/vocabulary') && (init as RequestInit)?.method === 'POST')
  expect(JSON.parse(String((save?.[1] as RequestInit).body))).toMatchObject({ op: 'keep', phrase: 'sorab' })
  expect(bannerHost.querySelector('[data-testid="voice-vocab-mark-actions"]')).toBeNull()
})

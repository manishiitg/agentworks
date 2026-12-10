// @vitest-environment happy-dom
import React, { act } from 'react'
import { createRoot } from 'react-dom/client'
import { afterEach, beforeEach, expect, it, vi } from 'vitest'
import { MicButton } from './MicButton'
import { useCapabilitiesStore } from '../stores/useCapabilitiesStore'
import type { VoiceEngineStatus } from '../services/api-types'

const fixture = vi.hoisted(() => ({
  fetch: vi.fn(),
  start: vi.fn(async () => {}),
  stop: vi.fn(async () => ''),
  clearError: vi.fn(),
}))

vi.mock('../services/api', () => ({
  getApiBaseUrl: () => 'http://127.0.0.1:18743',
  getAuthToken: () => 'tok-123',
}))

vi.mock('../../shared/voice/useVoiceDictation', () => ({
  useVoiceDictation: () => ({
    state: 'idle',
    error: null,
    level: 0,
    liveText: '',
    transcript: '',
    start: fixture.start,
    stop: fixture.stop,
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

  // First click opens the compact single-line download offer.
  const micBtn = host.querySelector<HTMLButtonElement>('[data-testid="chat-input-mic-button"]')!
  await act(async () => micBtn.click())
  expect(bannerHost.textContent).toContain('Download voice model (~505MB, one-time)')
  expect(bannerHost.textContent).not.toContain('Setting up')

  // Clicking Download starts warming and renders the single-line progress bar.
  const dlBtn = [...bannerHost.querySelectorAll('button')].find(b => b.textContent === 'Download')!
  await act(async () => dlBtn.click())
  expect(bannerHost.textContent).toContain('Downloading voice model · 187 / 505 MB (37%)')
  expect(bannerHost.textContent).not.toContain('Setting up')

  // Typing in the compact composer hides the mic button (Send takes its corner),
  // but the download banner must stay visible in bannerHost.
  await act(async () => {
    root.render(
      <MicButton profileId="work" onText={() => {}} bannerHost={bannerHost} hideButton={true} />,
    )
  })
  expect(host.querySelector('[data-testid="chat-input-mic-button"]')).toBeNull()
  expect(bannerHost.textContent).toContain('Downloading voice model · 187 / 505 MB (37%)')
})

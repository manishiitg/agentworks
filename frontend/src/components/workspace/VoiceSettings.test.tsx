// @vitest-environment happy-dom
import React, { act } from 'react'
import { createRoot } from 'react-dom/client'
import { afterEach, beforeEach, expect, it, vi } from 'vitest'
import VoiceSettings from './VoiceSettings'
import { useChatDisplayStore } from '../../stores/useChatDisplayStore'
import { useCapabilitiesStore } from '../../stores/useCapabilitiesStore'
import { buildVoiceStreamUrl } from '../../voice/voiceStreamUrl'
import type { VoiceEngineStatus } from '../../services/api-types'

const fixture = vi.hoisted(() => ({
  fetch: vi.fn(),
  start: vi.fn(async () => {}),
  stop: vi.fn(async () => ''),
  clearError: vi.fn(),
}))

vi.mock('../../services/api', () => ({
  getApiBaseUrl: () => 'http://127.0.0.1:18743/api/connections/remote',
  getLocalApiBaseUrl: () => 'http://127.0.0.1:18743',
  getAuthToken: () => 'tok-123',
}))

vi.mock('../../products/productSurfaceConfig', () => ({
  isLocalDeployment: () => true,
}))

vi.mock('../../../shared/voice/useVoiceDictation', () => ({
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

const cohereReadyStatus: VoiceEngineStatus = {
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
  engine: 'cohere_v2_nano_coreml',
  model_name: 'Cohere Transcribe 2 Nano',
  languages: ['en', 'fr', 'de', 'es', 'it', 'pt', 'nl', 'pl', 'el', 'zh', 'ja', 'ko', 'vi', 'ar'],
  supports_transcript_mode: true,
}

let host: HTMLDivElement
let root: ReturnType<typeof createRoot>

beforeEach(() => {
  localStorage.clear()
  useChatDisplayStore.setState({
    showMicrophone: true,
    voiceLanguage: 'auto',
    voiceTranscriptMode: 'clean',
    voiceHoldSpaceEmpty: false,
    voiceAutoSendHold: true,
    voiceAutoSendPhone: true,
    voiceBusyDelivery: 'steer',
  })
  useCapabilitiesStore.setState({
    capabilities: { voice: cohereReadyStatus } as never,
  })
  vi.stubGlobal('fetch', fixture.fetch)
})

afterEach(() => {
  act(() => root?.unmount())
  host?.remove()
  fixture.fetch.mockReset()
  fixture.start.mockClear()
  fixture.stop.mockClear()
  fixture.clearError.mockClear()
  vi.unstubAllGlobals()
})

function mockJSON(body: unknown) {
  return { ok: true, json: async () => body }
}

it('syncs the microphone toggle with useChatDisplayStore and persists language/cleanup preferences', async () => {
  fixture.fetch.mockResolvedValueOnce(mockJSON(cohereReadyStatus))
  host = document.createElement('div')
  document.body.appendChild(host)
  root = createRoot(host)

  await act(async () => root.render(<VoiceSettings />))

  const toggle = host.querySelector<HTMLButtonElement>('button[role="switch"][aria-label="Show microphone in message box"]')!
  expect(toggle.getAttribute('aria-checked')).toBe('true')

  await act(async () => toggle.click())
  expect(useChatDisplayStore.getState().showMicrophone).toBe(false)
  expect(host.textContent).toContain('Microphone is hidden.')

  await act(async () => toggle.click())
  expect(useChatDisplayStore.getState().showMicrophone).toBe(true)

  const langSelect = host.querySelector<HTMLSelectElement>('select[aria-label="Spoken language"]')!
  await act(async () => {
    langSelect.value = 'fr'
    langSelect.dispatchEvent(new Event('change', { bubbles: true }))
  })
  expect(useChatDisplayStore.getState().voiceLanguage).toBe('fr')

  const verbatimBtn = [...host.querySelectorAll('button')].find(b => b.textContent === 'Verbatim')!
  await act(async () => verbatimBtn.click())
  expect(useChatDisplayStore.getState().voiceTranscriptMode).toBe('verbatim')

  const autoSendHoldSwitch = host.querySelector<HTMLButtonElement>('button[role="switch"][aria-label="Send automatically on hold release"]')!
  expect(autoSendHoldSwitch.getAttribute('aria-checked')).toBe('true')
  expect(host.textContent).toContain('release to send')
  await act(async () => autoSendHoldSwitch.click())
  expect(useChatDisplayStore.getState().voiceAutoSendHold).toBe(false)
  expect(host.textContent).toContain('release to insert')

  const busyGroup = host.querySelector('[role="group"][aria-label="When agent is busy"]')!
  const queueBusyBtn = [...busyGroup.querySelectorAll('button')].find(b => b.textContent === 'Queue')!
  expect(host.textContent).toContain('Flip to queue while agent is busy')
  await act(async () => queueBusyBtn.click())
  expect(useChatDisplayStore.getState().voiceBusyDelivery).toBe('queue')
  expect(host.textContent).toContain('Flip to steer while agent is busy')

  const holdSpaceSwitch = host.querySelector<HTMLButtonElement>('button[role="switch"][aria-label="Hold Space to talk when box is empty"]')!
  expect(holdSpaceSwitch.getAttribute('aria-checked')).toBe('false')
  await act(async () => holdSpaceSwitch.click())
  expect(useChatDisplayStore.getState().voiceHoldSpaceEmpty).toBe(true)

  const autoSendPhoneSwitch = host.querySelector<HTMLButtonElement>('button[role="switch"][aria-label="Send automatically on phone"]')!
  expect(autoSendPhoneSwitch.getAttribute('aria-checked')).toBe('true')
  await act(async () => autoSendPhoneSwitch.click())
  expect(useChatDisplayStore.getState().voiceAutoSendPhone).toBe(false)
  expect(host.textContent).toContain('Cancel & Done buttons')

  // Even with a remote workspace selected, status and audio stay on this device.
  expect(fixture.fetch).toHaveBeenCalledWith('http://127.0.0.1:18743/api/voice/status', expect.anything())
  const wsUrl = buildVoiceStreamUrl()
  expect(wsUrl).toBe('ws://127.0.0.1:18743/api/voice/stream?language=fr&mode=verbatim&token=tok-123')
})

it('shows the backend unavailable reason and disables controls when voice is unavailable', async () => {
  const unavailable: VoiceEngineStatus = {
    ...cohereReadyStatus,
    available: false,
    installed: false,
    ready: false,
    error: 'Voice needs macOS 15.0.0 or later on this Mac.',
  }
  fixture.fetch.mockResolvedValueOnce(mockJSON(unavailable))
  host = document.createElement('div')
  document.body.appendChild(host)
  root = createRoot(host)

  await act(async () => root.render(<VoiceSettings />))

  expect(host.querySelector('[role="alert"]')?.textContent).toContain('Voice needs macOS 15.0.0 or later on this Mac.')
  expect(host.querySelector<HTMLButtonElement>('button[role="switch"]')?.disabled).toBe(true)
  expect(host.querySelector<HTMLSelectElement>('select[aria-label="Spoken language"]')?.disabled).toBe(true)
})

it('triggers warm on Download and unload on Unload from memory, and disables unsupported controls on English-only engines', async () => {
  const notInstalled: VoiceEngineStatus = {
    ...cohereReadyStatus,
    installed: false,
    ready: false,
  }
  const downloadedReady: VoiceEngineStatus = {
    ...cohereReadyStatus,
    installed: true,
    ready: true,
  }
  const unloadedNemotron: VoiceEngineStatus = {
    ...cohereReadyStatus,
    installed: true,
    ready: false,
    size_mb: 691,
    engine: 'nemotron_sherpa',
    model_name: 'Nemotron Streaming EN',
    languages: ['en'],
    supports_transcript_mode: false,
  }

  fixture.fetch
    .mockResolvedValueOnce(mockJSON(notInstalled))
    .mockResolvedValueOnce(mockJSON(downloadedReady))
    .mockResolvedValueOnce(mockJSON(unloadedNemotron))

  host = document.createElement('div')
  document.body.appendChild(host)
  root = createRoot(host)

  await act(async () => root.render(<VoiceSettings />))

  const dlBtn = [...host.querySelectorAll('button')].find(b => b.textContent?.includes('Download speech model'))!
  await act(async () => dlBtn.click())
  expect(fixture.fetch).toHaveBeenCalledWith(
    'http://127.0.0.1:18743/api/voice/warm',
    expect.objectContaining({ method: 'POST' }),
  )

  const unloadBtn = [...host.querySelectorAll('button')].find(b => b.textContent === 'Unload from memory')!
  await act(async () => unloadBtn.click())
  expect(fixture.fetch).toHaveBeenCalledWith(
    'http://127.0.0.1:18743/api/voice/unload',
    expect.objectContaining({ method: 'POST' }),
  )

  expect(host.querySelector<HTMLSelectElement>('select[aria-label="Spoken language"]')?.disabled).toBe(true)
  const cleanBtn = [...host.querySelectorAll('button')].find(b => b.textContent === 'Clean') as HTMLButtonElement
  expect(cleanBtn.disabled).toBe(true)
})

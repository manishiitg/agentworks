// @vitest-environment happy-dom
import { act } from 'react'
import { createRoot } from 'react-dom/client'
import { afterEach, beforeEach, expect, it, vi } from 'vitest'
import { VoiceWordPrompt } from './VoiceWordPrompt'

const fetchMock = vi.fn()

vi.mock('../services/api', () => ({
  getApiBaseUrl: () => 'http://127.0.0.1:18743',
  getAuthToken: () => 'tok-123',
}))
vi.mock('./prepareVoiceWords', () => ({ openPrepareVoiceWords: vi.fn() }))

let host: HTMLDivElement
let root: ReturnType<typeof createRoot>

beforeEach(() => {
  vi.stubGlobal('fetch', fetchMock)
  fetchMock.mockResolvedValue({ ok: true, json: async () => ({ scope: 'personal', added: 1 }) })
  host = document.createElement('div')
  document.body.appendChild(host)
  root = createRoot(host)
})

afterEach(() => {
  act(() => root.unmount())
  host.remove()
  fetchMock.mockReset()
  vi.unstubAllGlobals()
})

// Learn from a fix (#7978): the saved word is what the person typed, and what
// dictation wrote becomes its sounds-like. Only a click saves.
it('saves a hand-fixed dictated word to Just me with what was heard as its sounds-like', async () => {
  const onClose = vi.fn()
  await act(async () => {
    root.render(<VoiceWordPrompt result={{ suggestions: [{ heard: 'flux bored', term: 'Fluxboard' }], can_save_project: false }} source="chip" onClose={onClose} />)
  })
  const buttons = () => Array.from(host.querySelectorAll('button')).map(b => b.textContent)
  expect(host.textContent).toContain('Save “flux bored” → Fluxboard for next time?')
  expect(buttons()).not.toContain('This project')
  expect(fetchMock).not.toHaveBeenCalled()

  const justMe = Array.from(host.querySelectorAll('button')).find(b => b.textContent === 'Just me')!
  await act(async () => { justMe.click() })
  expect(fetchMock).toHaveBeenCalledTimes(1)
  const [url, init] = fetchMock.mock.calls[0]
  expect(url).toBe('http://127.0.0.1:18743/api/voice/vocabulary')
  expect(JSON.parse(init.body)).toEqual({ op: 'add', scope: 'personal', words: [{ text: 'Fluxboard', sounds_like: ['flux bored'] }], source: 'chip' })
  expect(host.textContent).toContain('Saved to Just me')

  // Closing after a save is not a dismissal.
  await act(async () => { (host.querySelector('button[aria-label="Don\'t save"]') as HTMLButtonElement).click() })
  expect(onClose).toHaveBeenCalled()
  expect(fetchMock).toHaveBeenCalledTimes(1)
})

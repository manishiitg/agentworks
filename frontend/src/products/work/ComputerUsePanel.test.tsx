// @vitest-environment happy-dom
import { act } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, expect, it, vi } from 'vitest'

const apiMock = vi.hoisted(() => ({ get: vi.fn(), post: vi.fn() }))
vi.mock('../../services/api', () => ({ default: apiMock }))
vi.mock('../../stores/useAuthStore', () => ({
  useAuthStore: (select: (s: { user?: { id: string } }) => unknown) => select({ user: { id: 'u1' } }),
}))
vi.mock('../../stores/useWorkspaceConnectionStore', () => ({
  getWorkspaceScopedStorageKey: (key: string) => key,
  getRawActiveWorkspaceId: () => 'local',
  getActiveWorkspaceProfile: () => ({ id: 'local', name: 'Local', type: 'local', apiBaseUrl: '' }),
  useWorkspaceConnectionStore: (select: (s: { activeWorkspaceId: string }) => unknown) => select({ activeWorkspaceId: 'local' }),
}))

import { ComputerUsePanel } from './ComputerUsePanel'

Object.assign(globalThis, { IS_REACT_ACT_ENVIRONMENT: true })

let host: HTMLDivElement | null = null
let root: Root | null = null

afterEach(() => {
  if (root) {
    act(() => root!.unmount())
    root = null
  }
  host?.remove()
  host = null
  vi.useRealTimers()
  vi.clearAllMocks()
})

const flush = async () => {
  for (let i = 0; i < 6; i++) {
    await act(async () => { await Promise.resolve() })
  }
}

it('stops 3s interval and focus polling on HTTP 403 until user clicks Retry (#6377)', async () => {
  vi.useFakeTimers()
  apiMock.get.mockRejectedValueOnce({ response: { status: 403, data: { error: { message: 'Only the project owner can use Computer use.' } } } })

  host = document.createElement('div')
  document.body.appendChild(host)
  root = createRoot(host)
  await act(async () => { root!.render(<ComputerUsePanel projectId="proj-1" />) })
  await flush()

  expect(apiMock.get).toHaveBeenCalledTimes(1)
  expect(host.textContent).toContain('Only the project owner can use Computer use.')

  // Advancing 60s and dispatching focus must NOT fire any more 403 polls.
  await act(async () => {
    vi.advanceTimersByTime(60_000)
    window.dispatchEvent(new Event('focus'))
  })
  await flush()
  expect(apiMock.get).toHaveBeenCalledTimes(1)

  // Clicking Retry issues a fresh check.
  apiMock.get.mockResolvedValueOnce({
    data: { enabled: false, installed: true, active: false, version: '1.0', platform: 'linux' },
  })
  const retry = Array.from(host.querySelectorAll('button')).find(b => b.textContent?.includes('Retry'))
  expect(retry).toBeTruthy()
  await act(async () => { retry!.click() })
  await flush()
  expect(apiMock.get).toHaveBeenCalledTimes(2)
  expect(host.textContent).toContain('Off for this project')
})

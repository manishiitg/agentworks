// @vitest-environment happy-dom
import { act } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, expect, it, vi } from 'vitest'

const apiMock = vi.hoisted(() => ({ get: vi.fn() }))
vi.mock('../services/api', () => ({ default: apiMock }))

import { resetUnsupportedSnapshotSessionsForTest, useChatCheckouts } from './chatChangedPaths'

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
  vi.clearAllMocks()
  resetUnsupportedSnapshotSessionsForTest()
})

const flush = async () => {
  for (let i = 0; i < 4; i++) {
    await act(async () => { await Promise.resolve() })
  }
}

function Probe({ workspacePath, sessionId }: { workspacePath: string; sessionId: string }) {
  const data = useChatCheckouts(workspacePath, sessionId)
  return <div data-testid="probe">{data ? String(data.replies) : 'null'}</div>
}

it('stops chat_checkouts polling on snapshots_supported=false and on HTTP 403', async () => {
  apiMock.get.mockResolvedValueOnce({
    data: { snapshots_supported: false, reason: 'paired_mac_session', checkouts: [], outside: { count: 0, paths: [] }, replies: 0, pending: false },
  })
  host = document.createElement('div')
  document.body.appendChild(host)
  root = createRoot(host)

  await act(async () => { root!.render(<Probe workspacePath="Crew/team-a" sessionId="sess-1" />) })
  await flush()
  expect(apiMock.get).toHaveBeenCalledTimes(1)
  expect(host.textContent).toBe('null')

  // Subsequent chat-file-review-changed events must not re-poll.
  await act(async () => { window.dispatchEvent(new Event('chat-file-review-changed')) })
  await flush()
  expect(apiMock.get).toHaveBeenCalledTimes(1)

  // HTTP 403 also stops polling for that (workspacePath, sessionId).
  apiMock.get.mockRejectedValueOnce({ response: { status: 403 } })
  await act(async () => { root!.render(<Probe workspacePath="Crew/team-b" sessionId="sess-2" />) })
  await flush()
  expect(apiMock.get).toHaveBeenCalledTimes(2)

  await act(async () => { window.dispatchEvent(new Event('chat-file-review-changed')) })
  await flush()
  expect(apiMock.get).toHaveBeenCalledTimes(2)

  // A different workspacePath for the same 403 sessionId (e.g. Mac vs server project slug)
  // must also be suppressed immediately without issuing another request (#7364).
  await act(async () => { root!.render(<Probe workspacePath="Crew/mac-slug" sessionId="sess-2" />) })
  await flush()
  expect(apiMock.get).toHaveBeenCalledTimes(2)
})

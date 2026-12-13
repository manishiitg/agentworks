// @vitest-environment happy-dom
import { act } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, expect, it, vi } from 'vitest'

const uiControlMock = vi.hoisted(() => vi.fn())
vi.mock('../../services/api', () => ({ workflowUIControl: uiControlMock }))
vi.mock('../../stores/useChatStore', () => ({
  useChatStore: Object.assign(
    () => null,
    {
      getState: () => ({ chatTabs: {}, activeSessionsCache: [], addToast: vi.fn() }),
      subscribe: () => () => {},
    },
  ),
}))
vi.mock('../../stores/useWorkflowStore', () => ({
  useWorkflowStore: Object.assign(
    () => null,
    {
      getState: () => ({ workflowWorkspaceView: 'chat', lastCanvasView: 'chat', workspaceViewTarget: undefined }),
      subscribe: () => () => {},
    },
  ),
}))
vi.mock('../../services/liveFeed', () => ({
  liveFeed: { getStatus: () => 'live', subscribe: () => () => {} },
}))
vi.mock('../presentations/usePresentationEvents', () => ({
  usePresentationEvents: () => [],
}))

import { useWorkspaceUIControl } from './useWorkspaceUIControl'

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
})

const flush = async () => {
  for (let i = 0; i < 4; i++) {
    await act(async () => { await Promise.resolve() })
  }
}

function Harness({ session }: { session: string }) {
  useWorkspaceUIControl(session)
  return null
}

it('stops retrying permanently after 409 unsupported_surface (#7640)', async () => {
  uiControlMock.mockRejectedValue({ response: { status: 409, data: 'unsupported_surface\n' } })
  host = document.createElement('div')
  document.body.appendChild(host)
  root = createRoot(host)

  await act(async () => { root!.render(<Harness session="paired-mac-proj.conv-1" />) })
  await flush()
  expect(uiControlMock).toHaveBeenCalledTimes(1)

  // Visibility wake must not retry after unsupported_surface.
  await act(async () => { document.dispatchEvent(new Event('visibilitychange')) })
  await flush()
  expect(uiControlMock).toHaveBeenCalledTimes(1)
})

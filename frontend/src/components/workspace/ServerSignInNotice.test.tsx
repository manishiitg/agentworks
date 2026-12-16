// @vitest-environment happy-dom
import { act } from 'react'
import { createRoot } from 'react-dom/client'
import { afterEach, expect, it, vi } from 'vitest'
import { ServerSignInNotice } from './ServerSignInNotice'
import type { DesktopInventory } from '../../services/desktopConnections'

const api = vi.hoisted(() => ({ request: vi.fn(), refresh: vi.fn() }))
vi.mock('../../services/desktopConnections', () => ({ desktopRequest: api.request }))
vi.mock('../../stores/useConnectedWorkStore', () => ({ useConnectedWorkStore: { getState: () => ({ refresh: api.refresh }) } }))

afterEach(() => {
  vi.unstubAllGlobals()
  vi.restoreAllMocks()
  vi.clearAllMocks()
})

it('offers one-click recovery only for a signed-out server, even with no projects, then refreshes', async () => {
  vi.stubGlobal('IS_REACT_ACT_ENVIRONMENT', true)
  const openExternal = vi.fn()
  vi.stubGlobal('electronAPI', { openExternal })
  const host = document.createElement('div')
  const root = createRoot(host)
  const connections = [
    { id: 'local', name: 'Local', server: '' },
    { id: 'ssh', name: 'Machine', server: 'ssh://example.com', kind: 'ssh' },
    { id: 'offline', name: 'Offline', server: 'https://offline.example.com' },
    { id: 'saved', name: 'Design', server: 'https://example.com', user: { id: 'reader', username: 'reader' } },
  ]
  const signedOut: DesktopInventory = { projects: [], status: 'sign_in' }
  const render = (saved: DesktopInventory) => root.render(<ServerSignInNotice model={{ desktop: true, connections,
    inventory: { saved, local: signedOut, ssh: signedOut, offline: { projects: [], status: 'unavailable' } },
  }} />)
  try {
    await act(async () => render(signedOut))
    expect(host.querySelectorAll('button')).toHaveLength(1)
    expect(host.textContent).toContain('Design')
    expect(host.textContent).toContain('reader')
    expect(api.request).not.toHaveBeenCalled()
    api.request.mockResolvedValueOnce({ state: 'pending', url: 'https://example.com/desktop/connect' })
      .mockResolvedValueOnce({ error: 'Choose the correct account' })
    await act(async () => host.querySelector('button')!.click())
    expect(api.request).toHaveBeenCalledWith('', 'POST', { server: 'https://example.com', reconnect_id: 'saved' })
    expect(openExternal).toHaveBeenCalledWith('https://example.com/desktop/connect')
    expect(host.querySelector('[role="alert"]')?.textContent).toContain('correct account')
    expect(api.refresh).not.toHaveBeenCalled()
    api.request.mockResolvedValueOnce({ state: 'retry', url: 'https://example.com/desktop/connect' })
      .mockResolvedValueOnce({ connection_id: 'saved' })
    await act(async () => host.querySelector('button')!.click())
    expect(api.request).toHaveBeenLastCalledWith('/sign-in/retry')
    expect(api.refresh).toHaveBeenCalledWith(true)
    await act(async () => render({ projects: [], status: 'connected' }))
    expect(host.textContent).toBe('')
  } finally {
    await act(async () => root.unmount())
  }
})

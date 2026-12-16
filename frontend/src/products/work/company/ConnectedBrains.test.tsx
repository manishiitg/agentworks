// @vitest-environment happy-dom
import React, { act } from 'react'
import { createRoot } from 'react-dom/client'
import { expect, it, vi } from 'vitest'
import { ConnectedBrains } from './ConnectedBrains'

const fixture = vi.hoisted(() => ({
  connections: [
    { id: 'local' },
    { id: 'first', name: 'First', server: 'https://first.example.com' },
    { id: 'second', name: 'Second', server: 'https://second.example.com' },
  ],
  inventory: { first: { status: 'connected' }, second: { status: 'connected' } },
  get: vi.fn(async (_path: string, options: { connection: string }) => ({
    data: { brain_available: options.connection === 'second' },
  })),
}))
vi.mock('../../../services/api', () => ({ default: { get: fixture.get } }))
vi.mock('../../../stores/useChatStore', () => ({ useChatStore: { getState: () => ({ addToast: vi.fn() }) } }))
vi.mock('../../../stores/useConnectedWorkStore', () => ({
  connectedLocations: () => fixture.connections,
  useConnectedWorkStore: Object.assign((select: (state: typeof fixture) => unknown) => select(fixture), { getState: () => fixture }),
}))

it('opens only the authorized Brain on its website without switching the desktop session', async () => {
  const openExternal = vi.fn()
  const openDesktopConnection = vi.fn()
  vi.stubGlobal('electronAPI', { openExternal, openDesktopConnection })
  const host = document.createElement('div')
  const root = createRoot(host)
  try {
    await act(async () => root.render(<ConnectedBrains className="" />))
    const buttons = host.querySelectorAll('button')
    expect(buttons).toHaveLength(1)
    expect(buttons[0].textContent).toContain('Second')
    await act(async () => buttons[0].click())
    expect(openExternal).toHaveBeenCalledExactlyOnceWith('https://second.example.com/brain')
    expect(openDesktopConnection).not.toHaveBeenCalled()
  } finally {
    await act(async () => root.unmount())
    vi.unstubAllGlobals()
  }
})

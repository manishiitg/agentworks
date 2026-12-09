// @vitest-environment happy-dom
import { act } from 'react'
import { createRoot } from 'react-dom/client'
import { describe, expect, it, vi } from 'vitest'
import { SSHPreviewPortsBar } from './SSHPreviewPortsBar'

Object.assign(globalThis, { IS_REACT_ACT_ENVIRONMENT: true })

describe('SSHPreviewPortsBar (#6716)', () => {
  it('renders detected ports, selects a port, and opens a custom port', async () => {
    const onSelectPort = vi.fn()
    const onRefresh = vi.fn()
    const host = document.createElement('div')
    document.body.appendChild(host)
    const root = createRoot(host)
    try {
      await act(async () => {
        root.render(
          <SSHPreviewPortsBar
            machineName="devbox"
            online
            ports={[
              { port: 5173, process: 'vite' },
              { port: 8080, process: 'go-server' },
            ]}
            activeRemotePort={5173}
            loading={false}
            forwardingPort={null}
            onSelectPort={onSelectPort}
            onRefresh={onRefresh}
          />,
        )
      })

      expect(host.textContent).toContain('Listening on devbox:')
      expect(host.textContent).toContain(':5173')
      expect(host.textContent).toContain('vite')
      expect(host.textContent).toContain('Via SSH · no open ports')

      const btn8080 = [...host.querySelectorAll('button')].find(b => b.textContent?.includes(':8080')) as HTMLButtonElement
      await act(async () => { btn8080.click() })
      expect(onSelectPort).toHaveBeenCalledWith(8080)

      // Open custom port entry
      const addBtn = [...host.querySelectorAll('button')].find(b => b.textContent?.trim() === 'Port') as HTMLButtonElement
      await act(async () => { addBtn.click() })
      const input = host.querySelector('input[aria-label="Remote port number"]') as HTMLInputElement
      await act(async () => {
        Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')?.set?.call(input, '4000')
        input.dispatchEvent(new Event('input', { bubbles: true }))
      })
      const openBtn = [...host.querySelectorAll('button')].find(b => b.textContent?.trim() === 'Open') as HTMLButtonElement
      await act(async () => { openBtn.click() })
      expect(onSelectPort).toHaveBeenCalledWith(4000)

      // Refresh button
      const refreshBtn = host.querySelector('button[aria-label="Scan ports on devbox"]') as HTMLButtonElement
      await act(async () => { refreshBtn.click() })
      expect(onRefresh).toHaveBeenCalledTimes(1)
    } finally {
      await act(async () => root.unmount())
      host.remove()
    }
  })

  it('shows offline state and disables actions when machine is offline', async () => {
    const host = document.createElement('div')
    document.body.appendChild(host)
    const root = createRoot(host)
    try {
      await act(async () => {
        root.render(
          <SSHPreviewPortsBar
            machineName="devbox"
            online={false}
            ports={[]}
            activeRemotePort={null}
            loading={false}
            forwardingPort={null}
            onSelectPort={vi.fn()}
            onRefresh={vi.fn()}
          />,
        )
      })
      expect(host.textContent).toContain('devbox is offline')
      const addBtn = [...host.querySelectorAll('button')].find(b => b.textContent?.trim() === 'Port') as HTMLButtonElement
      expect(addBtn.disabled).toBe(true)
    } finally {
      await act(async () => root.unmount())
      host.remove()
    }
  })
})

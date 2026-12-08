// @vitest-environment happy-dom
import { act } from 'react'
import { createRoot } from 'react-dom/client'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { LinuxSandboxBanner } from './LinuxSandboxBanner'
import { useCapabilitiesStore } from '../stores/useCapabilitiesStore'
import type { CapabilitiesResponse } from '../services/api-types'

Object.assign(globalThis, { IS_REACT_ACT_ENVIRONMENT: true })

function setCapabilities(linuxSandbox?: CapabilitiesResponse['linux_sandbox']) {
  useCapabilitiesStore.setState({
    capabilities: {
      providers: ['claude-code'],
      streaming: true,
      sse: true,
      agent_modes: ['multi-agent'],
      tracing: { enabled: false, provider: '' },
      workspace: {},
      servers: [],
      local_mode: true,
      linux_sandbox: linuxSandbox,
    },
    loading: false,
    error: null,
  })
}

afterEach(() => {
  useCapabilitiesStore.setState({ capabilities: null, loading: false, error: null })
  delete (window as { electronAPI?: unknown }).electronAPI
  document.body.innerHTML = ''
})

describe('LinuxSandboxBanner', () => {
  it('renders nothing when linux_sandbox is absent or not reduced', async () => {
    const host = document.createElement('div')
    document.body.append(host)
    const root = createRoot(host)
    try {
      setCapabilities(undefined)
      await act(async () => {
        root.render(<LinuxSandboxBanner />)
      })
      expect(host.textContent).toBe('')

      setCapabilities({ reduced: false })
      await act(async () => {
        root.render(<LinuxSandboxBanner />)
      })
      expect(host.textContent).toBe('')
    } finally {
      await act(async () => {
        root.unmount()
      })
      host.remove()
    }
  })

  it('shows the calm one-line warning, opens releases via openExternal, and dismisses for the session', async () => {
    const openExternal = vi.fn()
    ;(window as { electronAPI?: { openExternal: (url: string) => void } }).electronAPI = { openExternal }

    setCapabilities({
      reduced: true,
      reason: 'userns_restricted',
      package_kind: 'appimage',
      fix_url: 'https://github.com/manishiitg/agentworks/releases',
    })

    const host = document.createElement('div')
    document.body.append(host)
    const root = createRoot(host)
    try {
      await act(async () => {
        root.render(<LinuxSandboxBanner />)
      })
      const banner = host.querySelector('[role="status"][aria-label="Reduced sandbox warning"]')
      expect(banner).not.toBeNull()
      expect(banner?.textContent).toContain('Reduced sandbox')
      expect(banner?.textContent).toContain('Linux AppImage')
      expect(banner?.textContent).toContain('.deb')

      const link = host.querySelector('a')
      expect(link?.textContent).toBe('Install .deb')
      expect(link?.getAttribute('href')).toBe('https://github.com/manishiitg/agentworks/releases')
      await act(async () => {
        link?.dispatchEvent(new MouseEvent('click', { bubbles: true, cancelable: true }))
      })
      expect(openExternal).toHaveBeenCalledWith('https://github.com/manishiitg/agentworks/releases')

      const dismiss = host.querySelector('button[aria-label="Dismiss reduced sandbox warning"]')
      expect(dismiss).not.toBeNull()
      await act(async () => {
        dismiss?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
      })
      expect(host.querySelector('[role="status"][aria-label="Reduced sandbox warning"]')).toBeNull()
    } finally {
      await act(async () => {
        root.unmount()
      })
      host.remove()
    }
  })
})

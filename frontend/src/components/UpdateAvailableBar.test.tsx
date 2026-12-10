// @vitest-environment happy-dom
import { act } from 'react'
import { createRoot } from 'react-dom/client'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { UpdateAvailableBar } from './UpdateAvailableBar'

Object.assign(globalThis, { IS_REACT_ACT_ENVIRONMENT: true })

describe('UpdateAvailableBar (mobile silent auto-reload + fallback)', () => {
  const originalMatchMedia = window.matchMedia
  const originalFetch = globalThis.fetch

  function setupPhoneEnv() {
    window.matchMedia = vi.fn().mockImplementation((query: string) => ({
      matches: query === '(max-width: 767px)',
      media: query,
      onchange: null,
      addEventListener: vi.fn(),
      removeEventListener: vi.fn(),
      addListener: vi.fn(),
      removeListener: vi.fn(),
      dispatchEvent: vi.fn(),
    }))

    const script = document.createElement('script')
    script.src = 'https://example.com/assets/index-OLDHASH.js'
    document.head.appendChild(script)

    globalThis.fetch = vi.fn(async () => ({
      ok: true,
      text: async () => '<script type="module" src="/assets/index-NEWHASH.js"></script>',
    })) as unknown as typeof fetch
  }

  afterEach(() => {
    window.matchMedia = originalMatchMedia
    globalThis.fetch = originalFetch
    sessionStorage.clear()
    document.body.innerHTML = ''
    document.head.innerHTML = ''
  })

  it('auto-reloads silently on phone resume when idle without showing the Tap to refresh card', async () => {
    setupPhoneEnv()
    const onReload = vi.fn()
    const host = document.createElement('div')
    document.body.appendChild(host)
    const root = createRoot(host)
    try {
      await act(async () => {
        root.render(<UpdateAvailableBar onReload={onReload} />)
      })
      await act(async () => {
        window.dispatchEvent(new Event('focus'))
        await Promise.resolve()
        await Promise.resolve()
      })

      expect(onReload).toHaveBeenCalledTimes(1)
      expect(onReload).toHaveBeenCalledWith('auto')
      expect(host.querySelector('[data-testid="mobile-update-refresh"]')).toBeNull()
      expect(sessionStorage.getItem('agentworks:auto-reload-entry')).toBe('/assets/index-NEWHASH.js')
    } finally {
      await act(async () => root.unmount())
      host.remove()
    }
  })

  it('waits silently while the user has a draft in the composer instead of interrupting', async () => {
    setupPhoneEnv()
    const onReload = vi.fn()
    const main = document.createElement('div')
    main.setAttribute('data-app-main', '')
    const textarea = document.createElement('textarea')
    textarea.value = 'still typing'
    main.appendChild(textarea)
    document.body.appendChild(main)

    const host = document.createElement('div')
    document.body.appendChild(host)
    const root = createRoot(host)
    try {
      await act(async () => {
        root.render(<UpdateAvailableBar onReload={onReload} />)
      })
      await act(async () => {
        window.dispatchEvent(new Event('focus'))
        await Promise.resolve()
        await Promise.resolve()
      })

      expect(onReload).not.toHaveBeenCalled()
      expect(host.querySelector('[data-testid="mobile-update-refresh"]')).toBeNull()
    } finally {
      await act(async () => root.unmount())
      host.remove()
      main.remove()
    }
  })

  it('falls back to the centered Tap to refresh button if auto-reload was already attempted for this bundle', async () => {
    setupPhoneEnv()
    sessionStorage.setItem('agentworks:auto-reload-entry', '/assets/index-NEWHASH.js')
    const onReload = vi.fn()

    const host = document.createElement('div')
    document.body.appendChild(host)
    const root = createRoot(host)
    try {
      await act(async () => {
        root.render(<UpdateAvailableBar onReload={onReload} />)
      })
      await act(async () => {
        window.dispatchEvent(new Event('focus'))
        await Promise.resolve()
        await Promise.resolve()
      })

      expect(onReload).not.toHaveBeenCalled()
      const refreshBtn = host.querySelector('[data-testid="mobile-update-refresh"]') as HTMLButtonElement | null
      expect(refreshBtn).not.toBeNull()
      expect(refreshBtn?.textContent).toContain('Tap to refresh')
      expect(host.textContent).toContain('Update ready')

      await act(async () => {
        refreshBtn!.click()
      })
      expect(onReload).toHaveBeenCalledWith('tap')

      const dismissBtn = host.querySelector('button[aria-label="Dismiss"]') as HTMLButtonElement | null
      expect(dismissBtn).not.toBeNull()
      await act(async () => {
        dismissBtn!.click()
      })
      expect(host.querySelector('[data-testid="mobile-update-refresh"]')).toBeNull()
    } finally {
      await act(async () => root.unmount())
      host.remove()
    }
  })
})

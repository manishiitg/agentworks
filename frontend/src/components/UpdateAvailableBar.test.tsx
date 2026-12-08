// @vitest-environment happy-dom
import { act } from 'react'
import { createRoot } from 'react-dom/client'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { UpdateAvailableBar } from './UpdateAvailableBar'

Object.assign(globalThis, { IS_REACT_ACT_ENVIRONMENT: true })

describe('UpdateAvailableBar (mobile centered refresh)', () => {
  const originalMatchMedia = window.matchMedia
  const originalFetch = globalThis.fetch

  afterEach(() => {
    window.matchMedia = originalMatchMedia
    globalThis.fetch = originalFetch
    document.body.innerHTML = ''
    document.head.innerHTML = ''
  })

  it('renders a centered Tap to refresh button on phones when a newer bundle is served', async () => {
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

    const host = document.createElement('div')
    document.body.appendChild(host)
    const root = createRoot(host)
    try {
      await act(async () => {
        root.render(<UpdateAvailableBar />)
      })
      await act(async () => {
        window.dispatchEvent(new Event('focus'))
        await Promise.resolve()
        await Promise.resolve()
      })

      const refreshBtn = host.querySelector('[data-testid="mobile-update-refresh"]') as HTMLButtonElement | null
      expect(refreshBtn).not.toBeNull()
      expect(refreshBtn?.textContent).toContain('Tap to refresh')
      expect(host.textContent).toContain('Update ready')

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

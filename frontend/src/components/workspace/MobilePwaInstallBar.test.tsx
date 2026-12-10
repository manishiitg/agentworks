// @vitest-environment happy-dom
import { act } from 'react'
import { createRoot } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { MobilePwaInstallBar } from './MobilePwaInstallBar'

Object.assign(globalThis, { IS_REACT_ACT_ENVIRONMENT: true })

function mockMatchMedia(standalone: boolean) {
  Object.defineProperty(window, 'matchMedia', {
    configurable: true,
    writable: true,
    value: vi.fn().mockImplementation((query: string) => ({
      matches: standalone && query.includes('display-mode: standalone'),
      media: query,
      onchange: null,
      addListener: vi.fn(),
      removeListener: vi.fn(),
      addEventListener: vi.fn(),
      removeEventListener: vi.fn(),
      dispatchEvent: vi.fn(),
    })),
  })
}

describe('MobilePwaInstallBar (#6962)', () => {
  beforeEach(() => {
    vi.restoreAllMocks()
    window.localStorage.clear()
    mockMatchMedia(false)
  })

  afterEach(() => {
    document.body.innerHTML = ''
  })

  it('shows install bar in mobile browser, opens the 3-step guide, and snoozes on dismiss', async () => {
    const host = document.createElement('div')
    document.body.appendChild(host)
    const root = createRoot(host)
    try {
      await act(async () => root.render(<MobilePwaInstallBar />))
      const bar = host.querySelector('[data-testid="mobile-pwa-install-bar"]')
      expect(bar).not.toBeNull()
      expect(bar?.textContent).toContain('Add AgentWorks to Home Screen')

      const howBtn = Array.from(bar!.querySelectorAll<HTMLButtonElement>('button'))
        .find(el => el.textContent?.trim() === 'How')!
      await act(async () => { howBtn.click() })
      const dialog = host.querySelector('[role="dialog"]')
      expect(dialog).not.toBeNull()
      expect(dialog?.textContent).toContain('Add to Home Screen')

      const dismissBtn = host.querySelector<HTMLButtonElement>('button[aria-label="Dismiss Home Screen app banner"]')!
      await act(async () => { dismissBtn.click() })
      expect(host.querySelector('[data-testid="mobile-pwa-install-bar"]')).toBeNull()
      expect(window.localStorage.getItem('agentworks:pwa-install-dismissed-at')).not.toBeNull()
    } finally {
      await act(async () => root.unmount())
    }
  })

  it('uses one-tap Install when beforeinstallprompt fires and hides after accepted', async () => {
    const host = document.createElement('div')
    document.body.appendChild(host)
    const root = createRoot(host)
    try {
      await act(async () => root.render(<MobilePwaInstallBar />))

      const promptSpy = vi.fn().mockResolvedValue(undefined)
      const event = new Event('beforeinstallprompt', { cancelable: true }) as Event & {
        prompt: () => Promise<void>
        userChoice: Promise<{ outcome: 'accepted' | 'dismissed'; platform: string }>
      }
      event.prompt = promptSpy
      event.userChoice = Promise.resolve({ outcome: 'accepted', platform: 'web' })

      await act(async () => {
        window.dispatchEvent(event)
      })
      expect(event.defaultPrevented).toBe(true)

      const installBtn = Array.from(host.querySelectorAll<HTMLButtonElement>('button'))
        .find(el => el.textContent?.trim() === 'Install')!
      expect(installBtn).toBeDefined()

      await act(async () => { installBtn.click() })
      expect(promptSpy).toHaveBeenCalledTimes(1)
      expect(host.querySelector('[data-testid="mobile-pwa-install-bar"]')).toBeNull()
    } finally {
      await act(async () => root.unmount())
    }
  })

  it('hides automatically when already opened as a standalone Home Screen app', async () => {
    mockMatchMedia(true)
    const host = document.createElement('div')
    document.body.appendChild(host)
    const root = createRoot(host)
    try {
      await act(async () => root.render(<MobilePwaInstallBar />))
      expect(host.querySelector('[data-testid="mobile-pwa-install-bar"]')).toBeNull()
    } finally {
      await act(async () => root.unmount())
    }
  })

  it('hides on temporary *.trycloudflare.com quick-tunnel links', async () => {
    const host = document.createElement('div')
    document.body.appendChild(host)
    const root = createRoot(host)
    try {
      await act(async () => root.render(<MobilePwaInstallBar hostname="swift-cedar-river.trycloudflare.com" />))
      expect(host.querySelector('[data-testid="mobile-pwa-install-bar"]')).toBeNull()
    } finally {
      await act(async () => root.unmount())
    }
  })
})

// @vitest-environment happy-dom
import { act, useRef } from 'react'
import { createRoot } from 'react-dom/client'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { CHROME_IOS_KEYBOARD_OVERLAY_INSET_PX, isChromeIOSUserAgent, useAppViewport } from './useAppViewport'

Object.assign(globalThis, { IS_REACT_ACT_ENVIRONMENT: true })

function ViewportHarness() {
  const ref = useRef<HTMLDivElement>(null)
  useAppViewport(ref)
  return (
    <div ref={ref} data-testid="shell">
      <textarea data-testid="composer" />
      <button type="button" data-testid="outside">Outside</button>
    </div>
  )
}

const originalUA = navigator.userAgent
const originalMatchMedia = window.matchMedia

afterEach(() => {
  Object.defineProperty(navigator, 'userAgent', { value: originalUA, configurable: true })
  window.matchMedia = originalMatchMedia
  vi.restoreAllMocks()
})

describe('useAppViewport (#6488)', () => {
  it('identifies Chrome on iOS without matching Safari or Android Chrome', () => {
    expect(isChromeIOSUserAgent('Mozilla/5.0 (iPhone; CPU iPhone OS 18_0 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) CriOS/131.0.6778.73 Mobile/15E148 Safari/604.1')).toBe(true)
    expect(isChromeIOSUserAgent('Mozilla/5.0 (iPhone; CPU iPhone OS 18_0 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/18.0 Mobile/15E148 Safari/604.1')).toBe(false)
    expect(isChromeIOSUserAgent('Mozilla/5.0 (Linux; Android 14) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Mobile Safari/537.36')).toBe(false)
  })

  it('adds Chrome iOS bottom overlay clearance and keyboard-open flag only while typing on Chrome iOS', async () => {
    Object.defineProperty(navigator, 'userAgent', {
      value: 'Mozilla/5.0 (iPhone; CPU iPhone OS 18_0 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) CriOS/131.0.6778.73 Mobile/15E148 Safari/604.1',
      configurable: true,
    })
    window.matchMedia = vi.fn().mockReturnValue({
      matches: true,
      addEventListener: vi.fn(),
      removeEventListener: vi.fn(),
    })

    const host = document.createElement('div')
    document.body.appendChild(host)
    const root = createRoot(host)
    try {
      await act(async () => {
        root.render(<ViewportHarness />)
      })

      const shell = host.querySelector('[data-testid="shell"]') as HTMLDivElement
      const composer = host.querySelector('[data-testid="composer"]') as HTMLTextAreaElement
      expect(shell.style.getPropertyValue('--app-keyboard-overlay-inset')).toBe('')
      expect(shell.dataset.keyboardOpen).toBeUndefined()

      await act(async () => {
        composer.focus()
        composer.dispatchEvent(new FocusEvent('focusin', { bubbles: true }))
      })

      expect(shell.style.getPropertyValue('--app-keyboard-overlay-inset')).toBe(`${CHROME_IOS_KEYBOARD_OVERLAY_INSET_PX}px`)
      expect(shell.dataset.keyboardOpen).toBe('true')

      await act(async () => {
        composer.blur()
        composer.dispatchEvent(new FocusEvent('focusout', { bubbles: true }))
        await new Promise(resolve => window.setTimeout(resolve, 10))
      })

      expect(shell.style.getPropertyValue('--app-keyboard-overlay-inset')).toBe('')
      expect(shell.dataset.keyboardOpen).toBeUndefined()
    } finally {
      await act(async () => root.unmount())
      host.remove()
    }
  })

  it('never adds Chrome iOS overlay clearance on Safari PWA', async () => {
    Object.defineProperty(navigator, 'userAgent', {
      value: 'Mozilla/5.0 (iPhone; CPU iPhone OS 18_0 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/18.0 Mobile/15E148 Safari/604.1',
      configurable: true,
    })
    window.matchMedia = vi.fn().mockReturnValue({
      matches: true,
      addEventListener: vi.fn(),
      removeEventListener: vi.fn(),
    })

    const host = document.createElement('div')
    document.body.appendChild(host)
    const root = createRoot(host)
    try {
      await act(async () => {
        root.render(<ViewportHarness />)
      })

      const shell = host.querySelector('[data-testid="shell"]') as HTMLDivElement
      const composer = host.querySelector('[data-testid="composer"]') as HTMLTextAreaElement

      await act(async () => {
        composer.focus()
        composer.dispatchEvent(new FocusEvent('focusin', { bubbles: true }))
      })

      expect(shell.style.getPropertyValue('--app-keyboard-overlay-inset')).toBe('')
    } finally {
      await act(async () => root.unmount())
      host.remove()
    }
  })
})

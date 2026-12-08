// @vitest-environment happy-dom
import { act } from 'react'
import { createRoot } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

vi.mock('../stores/useAuthStore', () => ({ useAuthStore: vi.fn() }))

import { useAuthStore } from '../stores/useAuthStore'
import { Login } from './Login'

Object.assign(globalThis, { IS_REACT_ACT_ENVIRONMENT: true })

function mockAuth(state: Record<string, unknown>) {
  vi.mocked(useAuthStore).mockImplementation(
    // eslint-disable-next-line @typescript-eslint/no-explicit-any
    (selector?: (value: any) => any) => (selector ? selector(state) : (state as ReturnType<typeof useAuthStore>)),
  )
}

function setNativeInputValue(input: HTMLInputElement, value: string) {
  const descriptor = Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')
  descriptor?.set?.call(input, value)
  input.dispatchEvent(new Event('input', { bubbles: true }))
  input.dispatchEvent(new Event('change', { bubbles: true }))
}

describe('Login Mac short pairing code flow', () => {
  let host: HTMLDivElement

  beforeEach(() => {
    host = document.createElement('div')
    document.body.appendChild(host)
    window.history.replaceState(null, '', '/login')
    Object.defineProperty(window, 'matchMedia', {
      writable: true,
      configurable: true,
      value: vi.fn().mockReturnValue({ matches: false }),
    })
  })

  afterEach(() => {
    host.remove()
    vi.clearAllMocks()
  })

  it('expands Mac code sign-in on click, formats input, exchanges normalized code, and navigates to return_to', async () => {
    const exchangePhoneLoginCode = vi.fn().mockResolvedValue('/projects/crew-7?mobile_tab=needs')
    mockAuth({
      login: vi.fn(),
      loginWithOAuth: vi.fn(),
      exchangePhoneLoginCode,
      isLoading: false,
      error: null,
      clearError: vi.fn(),
      providers: [{ name: 'supabase-google', type: 'oauth' }],
      checkAuthMode: vi.fn(),
      isQROnlyMode: false,
      isMultiUserModeChecked: true,
      registrationEnabled: false,
    })

    const root = createRoot(host)
    try {
      await act(async () => { root.render(<Login />) })

      const toggle = host.querySelector('[data-testid="mac-code-signin-toggle"]') as HTMLButtonElement | null
      expect(toggle).not.toBeNull()
      expect(host.querySelector('[data-testid="mac-code-signin-form"]')).toBeNull()

      await act(async () => { toggle?.click() })

      const input = host.querySelector('#mac-signin-code') as HTMLInputElement | null
      expect(input).not.toBeNull()

      await act(async () => { setNativeInputValue(input!, 'k7m9p2w4') })
      expect(input?.value).toBe('K7M9-P2W4')

      const form = host.querySelector('[data-testid="mac-code-signin-form"]') as HTMLFormElement | null
      await act(async () => {
        form?.dispatchEvent(new Event('submit', { bubbles: true, cancelable: true }))
      })

      expect(exchangePhoneLoginCode).toHaveBeenCalledWith('K7M9P2W4')
      expect(window.location.pathname + window.location.search).toBe('/projects/crew-7?mobile_tab=needs')
    } finally {
      await act(async () => { root.unmount() })
    }
  })

  it('auto-expands the Mac code form inside a standalone Home Screen Web App', async () => {
    Object.defineProperty(window, 'matchMedia', {
      writable: true,
      configurable: true,
      value: vi.fn((query: string) => ({ matches: query === '(display-mode: standalone)' })),
    })
    mockAuth({
      login: vi.fn(),
      loginWithOAuth: vi.fn(),
      exchangePhoneLoginCode: vi.fn(),
      isLoading: false,
      error: null,
      clearError: vi.fn(),
      providers: [{ name: 'supabase-google', type: 'oauth' }],
      checkAuthMode: vi.fn(),
      isQROnlyMode: false,
      isMultiUserModeChecked: true,
      registrationEnabled: false,
    })

    const root = createRoot(host)
    try {
      await act(async () => { root.render(<Login />) })
      expect(host.querySelector('[data-testid="mac-code-signin-form"]')).not.toBeNull()
    } finally {
      await act(async () => { root.unmount() })
    }
  })

  it('shows the Mac code form in QR-only mode and stays on that card even when exchange returns an error', async () => {
    const exchangePhoneLoginCode = vi.fn().mockRejectedValue(new Error('This sign-in code expired or was already used.'))
    mockAuth({
      login: vi.fn(),
      loginWithOAuth: vi.fn(),
      exchangePhoneLoginCode,
      isLoading: false,
      error: 'This sign-in code expired or was already used.',
      clearError: vi.fn(),
      providers: [],
      checkAuthMode: vi.fn(),
      isQROnlyMode: true,
      isMultiUserModeChecked: true,
      registrationEnabled: false,
    })

    const root = createRoot(host)
    try {
      await act(async () => { root.render(<Login />) })
      expect(host.textContent).toContain('Sign in from your Mac')
      expect(host.textContent).not.toContain('Configuration Error')
      expect(host.textContent).toContain('This sign-in code expired or was already used.')
      expect(host.querySelector('[data-testid="mac-code-signin-form"]')).not.toBeNull()
    } finally {
      await act(async () => { root.unmount() })
    }
  })
})

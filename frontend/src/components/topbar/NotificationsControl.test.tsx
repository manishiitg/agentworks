// @vitest-environment happy-dom
import { act } from 'react'
import { createRoot } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import NotificationsControl from './NotificationsControl'
import { SettingsMenuContext } from '../workspace/productNavigationContexts'
import { TooltipProvider } from '../ui/tooltip'
import { saveNotificationSoundPrefs } from '../../utils/sound'

const mockLoadNotifySettings = vi.fn()

vi.mock('../../services/notifications', () => ({
  loadNotifySettings: (...args: unknown[]) => mockLoadNotifySettings(...args),
  notifyDeviceId: () => 'device-this',
  notifyDevicesChangedEvent: 'agentworks:notify-devices-changed',
}))

vi.mock('../../stores/useAuthStore', () => ({
  useAuthStore: (select: (state: unknown) => unknown) => select({ user: { id: 'owner-1' } }),
}))

vi.mock('../../stores/useAppStore', () => ({
  useAppStore: (select: (state: unknown) => unknown) => select({ adminPage: null }),
}))

vi.mock('../../utils/workspaceSettingsNavigation', () => ({
  openWorkspaceSettings: vi.fn(),
}))

Object.assign(globalThis, { IS_REACT_ACT_ENVIRONMENT: true })

describe('NotificationsControl', () => {
  let host: HTMLDivElement
  let root: ReturnType<typeof createRoot>

  beforeEach(() => {
    localStorage.clear()
    host = document.createElement('div')
    document.body.appendChild(host)
    root = createRoot(host)
  })

  afterEach(async () => {
    await act(async () => root.unmount())
    host.remove()
    vi.clearAllMocks()
  })

  async function renderInMenu() {
    await act(async () => {
      root.render(
        <TooltipProvider>
          <SettingsMenuContext.Provider value="menu">
            <NotificationsControl />
          </SettingsMenuContext.Provider>
        </TooltipProvider>,
      )
      await Promise.resolve()
      await Promise.resolve()
    })
    return host.querySelector<HTMLButtonElement>('button[role="menuitem"]')!
  }

  it('uses active foreground styling in the account menu and shows On when OS notifications are enabled', async () => {
    mockLoadNotifySettings.mockResolvedValue({
      chats: 'mine',
      needs_me: true,
      vapid_public_key: '',
      devices: [{ id: 'device-this', kind: 'mac', label: 'This Mac app', sound: true, added: '2026-12-01T00:00:00Z' }],
    })
    const btn = await renderInMenu()
    expect(btn.className).toContain('text-foreground')
    expect(btn.className).not.toContain('text-muted-foreground')
    expect(btn.textContent).toContain('Notifications')
    expect(btn.textContent).toContain('On')
  })

  it('shows Sound instead of Off when OS notifications are off but alert sounds are on', async () => {
    saveNotificationSoundPrefs({
      enabled: true,
      style: 'subtle',
      volume: 'medium',
      events: { needs_you: true, finished: false, failed: true },
    })
    mockLoadNotifySettings.mockResolvedValue({
      chats: 'mine',
      needs_me: true,
      vapid_public_key: '',
      devices: [],
    })
    const btn = await renderInMenu()
    expect(btn.textContent).toContain('Sound')
    expect(btn.textContent).not.toContain('Off')
    expect(btn.getAttribute('aria-label')).toBe('Notifications · Alert sounds on')
  })

  it('shows Off only when both OS notifications and alert sounds are disabled', async () => {
    saveNotificationSoundPrefs({
      enabled: false,
      style: 'off',
      volume: 'medium',
      events: { needs_you: true, finished: false, failed: true },
    })
    mockLoadNotifySettings.mockResolvedValue({
      chats: 'mine',
      needs_me: true,
      vapid_public_key: '',
      devices: [],
    })
    const btn = await renderInMenu()
    expect(btn.className).toContain('text-foreground')
    expect(btn.textContent).toContain('Off')
    expect(btn.getAttribute('aria-label')).toBe('Notifications · Off on this device')
  })
})

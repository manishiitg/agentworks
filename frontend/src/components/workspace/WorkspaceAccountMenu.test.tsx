// @vitest-environment happy-dom
import { act } from 'react'
import { createRoot } from 'react-dom/client'
import { afterEach, expect, it, vi } from 'vitest'
import { WorkspaceAccountMenu } from './WorkspaceAccountMenu'
import { UpdateProgressToast } from '../UpdateProgressToast'
import { AgentHeaderLine } from '../chat/AgentCard'
import { useProductNavigationToolbarStore } from '../../stores/useProductNavigationToolbarStore'
import { useAppUpdateStore } from '../../stores/useAppUpdateStore'
import { TID } from '../../testids'

const f = vi.hoisted(() => ({
  signInNeeded: vi.fn(async () => 0),
  openLimits: vi.fn(),
  user: { id: 'owner', username: 'Owner', email: 'owner@example.com', allowed_products: ['work'] } as { id: string; username?: string; email?: string; allowed_products?: string[] } | null,
}))

vi.mock('../../services/llm-config-api', () => ({ llmConfigService: { getSignInNeeded: f.signInNeeded } }))
vi.mock('../../hooks/useLiveRefetch', () => ({ useLiveRefetch: () => {} }))
vi.mock('../../utils/subscriptionLimitsNavigation', () => ({ openSubscriptionLimits: f.openLimits }))
vi.mock('../../utils/workspaceSettingsNavigation', () => ({ openWorkspaceSettings: vi.fn() }))
vi.mock('../../utils/productWorkspaceNavigation', () => ({ openProductWorkspace: vi.fn() }))
vi.mock('../../stores/useAuthStore', async importOriginal => ({
  ...await importOriginal<typeof import('../../stores/useAuthStore')>(),
  useAuthStore: Object.assign((select?: (state: unknown) => unknown) => {
    const state = { user: f.user, experienceMode: '', setExperienceMode: vi.fn(), isMultiUserMode: false, providers: [], logout: vi.fn() }
    return select ? select(state) : state
  }, {
    getState: () => ({ user: f.user, experienceMode: '', setExperienceMode: vi.fn(), isMultiUserMode: false, providers: [], logout: vi.fn() }),
    subscribe: () => () => {},
  }),
}))
vi.mock('../../stores/useConnectedWorkStore', () => ({
  connectedLocations: () => [],
  useConnectedWorkPolling: () => {},
  useConnectedWorkStore: (select: (state: unknown) => unknown) => select({}),
}))
vi.mock('../../stores/useWorkspaceConnectionStore', async importOriginal => ({
  ...await importOriginal<typeof import('../../stores/useWorkspaceConnectionStore')>(),
  useWorkspaceConnectionStore: Object.assign((select: (state: unknown) => unknown) => select({ activeWorkspaceId: 'local', profiles: [] }), {
    getState: () => ({ activeWorkspaceId: 'local', profiles: [] }),
  }),
}))
vi.mock('./AppearanceControl', () => ({ default: () => null }))
vi.mock('./GetApp', () => ({ GetApp: () => null }))
vi.mock('../topbar/NotificationsControl', () => ({ default: () => null }))
vi.mock('../UpdateAvailableBar', () => ({ reloadWebApp: vi.fn() }))

Object.assign(globalThis, { IS_REACT_ACT_ENVIRONMENT: true })

afterEach(() => {
  useProductNavigationToolbarStore.setState({ sidebarSettingsTarget: null, compactSettingsTarget: null, settingsTarget: null })
  useAppUpdateStore.getState().clearUpdate()
  delete (window as { electronAPI?: unknown }).electronAPI
  vi.clearAllMocks()
})

it('shows the sign-in alert on the sidebar Account & settings trigger and menu item, and opens Accounts and usage', async () => {
  f.signInNeeded.mockResolvedValue(2)
  const host = document.createElement('div')
  const footer = document.createElement('div')
  document.body.append(host, footer)
  useProductNavigationToolbarStore.setState({ sidebarSettingsTarget: footer })
  const root = createRoot(host)
  try {
    await act(async () => { root.render(<WorkspaceAccountMenu />); await Promise.resolve() })
    const trigger = footer.querySelector<HTMLButtonElement>('[data-product-settings-trigger]')!
    expect(trigger.getAttribute('aria-label')).toBe('Account & settings — 2 accounts need sign-in')
    expect(trigger.querySelector('[data-account-sign-in-dot]')?.textContent).toBe('2')

    await act(async () => trigger.click())
    const item = [...footer.querySelectorAll<HTMLButtonElement>('[role="menuitem"]')].find(b => b.textContent?.includes('2 accounts need sign-in'))
    expect(item).toBeTruthy()
    expect(footer.querySelector('[data-testid="account-experience-mode"]')).toBeTruthy()
    expect(footer.querySelector('[data-testid="account-mode-expert"]')?.getAttribute('aria-checked')).toBe('true')
    await act(async () => item!.click())
    expect(f.openLimits).toHaveBeenCalledOnce()
  } finally {
    await act(async () => root.unmount())
    host.remove()
    footer.remove()
  }
})

it('shows a dot on the compact Account & settings trigger when collapsed, and hides it when all accounts are signed in', async () => {
  f.signInNeeded.mockResolvedValue(1)
  const host = document.createElement('div')
  const compact = document.createElement('div')
  document.body.append(host, compact)
  useProductNavigationToolbarStore.setState({ compactSettingsTarget: compact })
  const root = createRoot(host)
  try {
    await act(async () => { root.render(<WorkspaceAccountMenu />); await Promise.resolve() })
    const trigger = compact.querySelector<HTMLButtonElement>('[data-product-settings-trigger]')!
    expect(trigger.getAttribute('aria-label')).toBe('Account & settings — 1 account needs sign-in')
    expect(trigger.querySelector('[data-account-sign-in-dot]')).toBeTruthy()
  } finally {
    await act(async () => root.unmount())
    host.remove()
    compact.remove()
  }

  f.signInNeeded.mockResolvedValue(0)
  const host2 = document.createElement('div')
  const footer2 = document.createElement('div')
  document.body.append(host2, footer2)
  useProductNavigationToolbarStore.setState({ sidebarSettingsTarget: footer2 })
  const root2 = createRoot(host2)
  try {
    await act(async () => { root2.render(<WorkspaceAccountMenu />); await Promise.resolve() })
    const trigger = footer2.querySelector<HTMLButtonElement>('[data-product-settings-trigger]')!
    expect(trigger.getAttribute('aria-label')).toBe('Account & settings')
    expect(trigger.querySelector('[data-account-sign-in-dot]')).toBeNull()
  } finally {
    await act(async () => root2.unmount())
    host2.remove()
    footer2.remove()
  }
})

it('allows longer agent names in the desktop Crew header before truncating', async () => {
  const host = document.createElement('div')
  document.body.append(host)
  const root = createRoot(host)
  try {
    await act(async () => root.render(<AgentHeaderLine crewName="ai-work" agent={{ key: 'a', name: 'Skills: add and share across teams', tabId: 't1', isDefault: false }} />))
    const label = host.querySelector('[data-agent-header] span[title="Skills: add and share across teams"]')!
    expect(label.className).toContain('md:max-w-[28rem]')
    expect(label.className).toContain('lg:max-w-[36rem]')
  } finally {
    await act(async () => root.unmount())
    host.remove()
  }
})

it('shows desktop update pill and menu actions across available, downloading, ready, and error states', async () => {
  f.signInNeeded.mockResolvedValue(1)
  let listener: ((p: ElectronUpdateProgress) => void) | undefined
  const downloadUpdate = vi.fn()
  const restartToInstall = vi.fn()
  const openExternal = vi.fn()
  window.electronAPI = {
    getUpdateState: vi.fn(async () => ({
      status: 'available' as const,
      version: '0.9.42',
      releaseUrl: 'https://example.com/releases/v0.9.42',
    })),
    onUpdateProgress: vi.fn((cb: (p: ElectronUpdateProgress) => void) => {
      listener = cb
      return () => { listener = undefined }
    }),
    downloadUpdate,
    restartToInstall,
    openExternal,
  }

  const host = document.createElement('div')
  const footer = document.createElement('div')
  document.body.append(host, footer)
  useProductNavigationToolbarStore.setState({ sidebarSettingsTarget: footer })
  const root = createRoot(host)
  try {
    await act(async () => {
      root.render(<WorkspaceAccountMenu />)
      await Promise.resolve()
      await Promise.resolve()
    })
    const trigger = footer.querySelector<HTMLButtonElement>('[data-product-settings-trigger]')!
    const pill = trigger.querySelector(`[data-testid="${TID.SIDEBAR_UPDATE_PILL}"]`)!
    expect(pill.textContent).toBe('Update')
    expect(pill.getAttribute('data-status')).toBe('available')
    expect(trigger.querySelector('[data-account-sign-in-dot]')?.textContent).toBe('1')
    expect(trigger.getAttribute('aria-label')).toBe('Account & settings — 1 account needs sign-in · Update available (v0.9.42)')

    await act(async () => trigger.click())
    const row = footer.querySelector(`[data-testid="${TID.SIDEBAR_UPDATE_ROW}"]`)!
    expect(row.textContent).toContain('Update available · v0.9.42')
    const notesBtn = [...row.querySelectorAll<HTMLButtonElement>('button')].find(b => b.textContent?.includes('What’s new'))!
    await act(async () => notesBtn.click())
    expect(openExternal).toHaveBeenCalledWith('https://example.com/releases/v0.9.42')

    const downloadBtn = row.querySelector<HTMLButtonElement>('[role="menuitem"]')!
    await act(async () => downloadBtn.click())
    expect(downloadUpdate).toHaveBeenCalledWith('0.9.42')

    await act(async () => {
      listener?.({ status: 'downloading', version: '0.9.42', percent: 0.48, transferred: 48, total: 100 })
    })
    expect(trigger.querySelector(`[data-testid="${TID.SIDEBAR_UPDATE_PILL}"]`)?.textContent).toBe('48%')
    expect(footer.querySelector(`[data-testid="${TID.SIDEBAR_UPDATE_ROW}"]`)?.textContent).toContain('Downloading v0.9.42 · 48%')

    await act(async () => {
      listener?.({ status: 'ready', version: '0.9.42', percent: 1 })
    })
    expect(trigger.querySelector(`[data-testid="${TID.SIDEBAR_UPDATE_PILL}"]`)?.textContent).toBe('Restart')
    const restartBtn = footer.querySelector<HTMLButtonElement>(`[data-testid="${TID.SIDEBAR_UPDATE_ROW}"]`)!
    expect(restartBtn.textContent).toContain('Restart to update · v0.9.42')
    await act(async () => restartBtn.click())
    expect(restartToInstall).toHaveBeenCalledOnce()

    await act(async () => {
      listener?.({ status: 'error', version: '0.9.42', message: 'Network timeout' })
    })
    expect(trigger.querySelector(`[data-testid="${TID.SIDEBAR_UPDATE_PILL}"]`)?.textContent).toBe('Retry')
    const retryBtn = footer.querySelector<HTMLButtonElement>(`[data-testid="${TID.SIDEBAR_UPDATE_ROW}"]`)!
    expect(retryBtn.textContent).toContain('Update failed · Retry')
    await act(async () => retryBtn.click())
    expect(downloadUpdate).toHaveBeenCalledTimes(2)
  } finally {
    await act(async () => root.unmount())
    host.remove()
    footer.remove()
  }
})

it('shows primary dot on compact trigger and Reload action for web updates', async () => {
  f.signInNeeded.mockResolvedValue(0)
  useAppUpdateStore.getState().setWebUpdateReady()
  const host = document.createElement('div')
  const compact = document.createElement('div')
  document.body.append(host, compact)
  useProductNavigationToolbarStore.setState({ compactSettingsTarget: compact })
  const root = createRoot(host)
  try {
    await act(async () => { root.render(<WorkspaceAccountMenu />); await Promise.resolve() })
    const trigger = compact.querySelector<HTMLButtonElement>('[data-product-settings-trigger]')!
    expect(trigger.getAttribute('aria-label')).toBe('Account & settings — Update ready to reload')
    expect(trigger.querySelector('[data-update-dot]')).toBeTruthy()
    expect(trigger.querySelector('[data-account-sign-in-dot]')).toBeNull()

    await act(async () => trigger.click())
    const row = compact.querySelector<HTMLButtonElement>(`[data-testid="${TID.SIDEBAR_UPDATE_ROW}"]`)!
    expect(row.getAttribute('data-source')).toBe('web')
    expect(row.textContent).toContain('Update ready · Reload')
  } finally {
    await act(async () => root.unmount())
    host.remove()
    compact.remove()
  }
})

it('keeps UpdateProgressToast hidden for quiet available/idle events and shows it for downloading/ready', async () => {
  let listener: ((p: ElectronUpdateProgress) => void) | undefined
  window.electronAPI = {
    onUpdateProgress: vi.fn((cb: (p: ElectronUpdateProgress) => void) => {
      listener = cb
      return () => { listener = undefined }
    }),
  }
  const host = document.createElement('div')
  document.body.append(host)
  const root = createRoot(host)
  try {
    await act(async () => root.render(<UpdateProgressToast />))
    await act(async () => { listener?.({ status: 'available', version: '0.9.42' }) })
    expect(host.textContent).toBe('')
    await act(async () => { listener?.({ status: 'downloading', version: '0.9.42', percent: 0.25 }) })
    expect(host.textContent).toContain('Downloading update v0.9.42')
    await act(async () => { listener?.({ status: 'idle' }) })
    expect(host.textContent).toBe('')
  } finally {
    await act(async () => root.unmount())
    host.remove()
  }
})

// @vitest-environment happy-dom
import React, { act, useEffect } from 'react'
import { createRoot } from 'react-dom/client'
import { afterEach, describe, expect, it, vi } from 'vitest'

const mocks = vi.hoisted(() => ({ member: vi.fn(), resolve: vi.fn(), observe: vi.fn(() => vi.fn()), cancel: vi.fn(), authValid: false, checkAuth: vi.fn().mockResolvedValue(undefined), apiPost: vi.fn().mockResolvedValue({ data: { message: 'Signed in.' } }) }))
vi.mock('../services/api', () => ({ default: { post: mocks.apiPost } }))
vi.mock('../services/desktopConnections', () => ({ desktopRequest: mocks.member }))
vi.mock('../stores/useAuthStore', () => ({ useAuthStore: { getState: () => ({ checkAuth: mocks.checkAuth, isAuthenticated: mocks.authValid }) } }))
vi.mock('../services/workspaceState', () => ({ workspaceStateApi: { get: vi.fn().mockResolvedValue({ version: 1, revision: 0, last: null, recent: [], destination: { surface: 'bullpen' } }) } }))
vi.mock('../utils/restoreWorkspaceChat', () => ({ restoreWorkspaceChat: vi.fn().mockResolvedValue(undefined) }))
vi.mock('../hooks/useWorkspaceReturn', () => ({ installWorkspaceStateFlush: () => () => {}, queueWorkspaceState: vi.fn() }))
vi.mock('../utils/resolveProductRoute', () => ({ ProductUnavailable: class extends Error {}, resolveProductRoute: mocks.resolve }))
vi.mock('../utils/workspaceSettingsNavigation', () => ({ syncWorkspaceSettings: vi.fn() }))
vi.mock('../utils/workflowNavigation', () => ({ cancelPendingWorkflowNavigation: mocks.cancel }))
vi.mock('../utils/productUrlNavigation', () => ({ observeProductHistory: mocks.observe, readProductNavigation: () => ({ surface: 'bullpen' }) }))
vi.mock('../stores/useChatStore', () => ({ waitForChatStoreHydration: () => Promise.resolve() }))
vi.mock('../stores/useProductSurfaceStore', () => ({ useProductSurfaceStore: { getState: () => ({ productSurface: 'bullpen', setProductSurface: vi.fn() }) } }))
import { ProductRouteBoundary } from './ProductRouteBoundary'
import { OAuthReturnCompletion } from './integrations/OAuthReturnCompletion'
Object.assign(globalThis, { IS_REACT_ACT_ENVIRONMENT: true })

afterEach(() => { vi.clearAllMocks(); mocks.authValid = false; window.history.replaceState({}, '', '/'); delete window.electronAPI })
describe('protected deep-link boundary', () => {
  it('sends an old Goals overview address to the root', async () => {
    // Goals were removed; /goals and /workflows used to open an empty page.
    window.__APP_RUNTIME_CONFIG__ = { enabledProductSurfaces: ['work', 'agentworks'] }
    for (const path of ['/goals', '/workflows']) {
      window.history.replaceState({}, '', path)
      const host = document.createElement('div'); document.body.append(host)
      const root = createRoot(host)
      try {
        await act(async () => root.render(<ProductRouteBoundary account="owner" allowedProducts={['work', 'agentworks']}>Workspace</ProductRouteBoundary>))
        expect(window.location.pathname).not.toBe(path)
      } finally { await act(async () => root.unmount()); host.remove() }
    }
  })

  it('opens a server Crew link in its member Mac copy before admitting the server workspace', async () => {
    // PLAT-746-820: notification and saved server links opened the unusable duplicate Crew.
    window.__APP_RUNTIME_CONFIG__ = { enabledProductSurfaces: ['work'] }
    const open = vi.fn().mockResolvedValue(undefined)
    window.electronAPI = { getDesktopConnection: () => 'saved', openDesktopConnection: open } as unknown as typeof window.electronAPI
    mocks.member.mockResolvedValue({ project_id: 'member-local' })
    window.history.replaceState({}, '', '/projects/team-online?agent=agent-stable&view=files')
    const host = document.createElement('div'); document.body.append(host)
    const root = createRoot(host)
    try {
      await act(async () => root.render(<ProductRouteBoundary account="member" allowedProducts={['work']}>Server workspace</ProductRouteBoundary>))
      expect(mocks.member).toHaveBeenCalledWith('/saved/member-crew/team-online')
      expect(open).toHaveBeenCalledWith('local', '/projects/member-local?view=files&agent=agent-stable')
      expect(mocks.resolve).not.toHaveBeenCalled()
      expect(host.textContent).not.toContain('Server workspace')
    } finally { await act(async () => root.unmount()); host.remove() }
  })

  it('switches a window on this Mac to the member Mac copy without reloading it', async () => {
    // Opening a Team project from the Team monitor reloaded the whole app window (#5030).
    window.__APP_RUNTIME_CONFIG__ = { enabledProductSurfaces: ['work'] }
    const open = vi.fn().mockResolvedValue(undefined)
    window.electronAPI = { getDesktopConnection: () => 'local', openDesktopConnection: open } as unknown as typeof window.electronAPI
    mocks.member.mockResolvedValue({ project_id: 'member-local' })
    mocks.resolve.mockResolvedValue(vi.fn())
    window.history.replaceState({}, '', '/projects/team-online')
    const host = document.createElement('div'); document.body.append(host)
    const root = createRoot(host)
    try {
      await act(async () => root.render(<ProductRouteBoundary account="member" allowedProducts={['work']}>Mac copy</ProductRouteBoundary>))
      expect(open).not.toHaveBeenCalled()
      expect(window.location.pathname).toBe('/projects/member-local')
    } finally { await act(async () => root.unmount()); host.remove() }
  })

  it('falls through a failed member lookup but still requires ordinary route admission', async () => {
    // PLAT-746-865: a local lookup failure must not block an otherwise available Crew.
    window.__APP_RUNTIME_CONFIG__ = { enabledProductSurfaces: ['work'] }
    const open = vi.fn()
    window.electronAPI = { getDesktopConnection: () => 'saved', openDesktopConnection: open } as unknown as typeof window.electronAPI
    mocks.member.mockRejectedValue(new Error('Local lookup unavailable'))
    const activate = vi.fn()
    mocks.resolve.mockResolvedValue(activate)
    const { useWorkspaceReturnStore } = await import('../stores/useWorkspaceReturnStore')
    useWorkspaceReturnStore.setState({ account: undefined, ready: false, record: null })
    window.history.replaceState({}, '', '/projects/team-online')
    const host = document.createElement('div'); document.body.append(host)
    const root = createRoot(host)
    try {
      await act(async () => root.render(<ProductRouteBoundary account="member" allowedProducts={['work']}>Admitted Crew</ProductRouteBoundary>))
      expect(mocks.member).toHaveBeenCalledOnce()
      expect(activate).toHaveBeenCalledOnce()
      expect(open).not.toHaveBeenCalled()
      expect(host.textContent).toContain('Admitted Crew')
      mocks.resolve.mockRejectedValueOnce({ response: { status: 403 } })
      await act(async () => {
        window.history.pushState({}, '', '/projects/denied')
        window.dispatchEvent(new PopStateEvent('popstate'))
      })
      expect(host.textContent).not.toContain('Admitted Crew')
      expect(host.textContent).toContain('not available')
    } finally { await act(async () => root.unmount()); host.remove() }
  })

  it('keeps the admitted workspace mounted during a Crew lookup, but removes it on refusal or account change', async () => {
    // PLAT-746: every sidebar navigation used to unmount the chat for Opening link.
    window.__APP_RUNTIME_CONFIG__ = { enabledProductSurfaces: ['work'] }
    const { useWorkspaceReturnStore } = await import('../stores/useWorkspaceReturnStore')
    useWorkspaceReturnStore.setState({ account: undefined, ready: false, record: null })
    const host = document.createElement('div'); document.body.append(host)
    const root = createRoot(host)
    let mounts = 0
    const Workspace = () => { useEffect(() => { mounts++ }, []); return <button>Admitted workspace</button> }
    const render = (account: string) => root.render(<ProductRouteBoundary account={account} allowedProducts={['work']}><Workspace /></ProductRouteBoundary>)
    let complete: (activate: () => void) => void = () => {}
    const go = (path: string) => { window.history.pushState({}, '', path); window.dispatchEvent(new PopStateEvent('popstate')) }
    try {
      window.history.replaceState({}, '', '/projects/first')
      mocks.resolve.mockResolvedValue(vi.fn())
      await act(async () => render('owner'))
      const workspace = host.querySelector('button')
      const activate = vi.fn()
      mocks.resolve.mockImplementationOnce(() => new Promise(resolve => { complete = resolve }))
      await act(async () => go('/projects/second'))
      expect(host.querySelector('button')).toBe(workspace)
      expect(host.querySelector('[inert]')).not.toBeNull()
      expect(activate).not.toHaveBeenCalled()
      await act(async () => complete(activate))
      expect(activate).toHaveBeenCalledOnce()
      expect(mounts).toBe(1)
      expect(host.querySelector('[inert]')).toBeNull()

      mocks.resolve.mockRejectedValueOnce({ response: { status: 403 } })
      await act(async () => go('/projects/denied'))
      expect(host.textContent).not.toContain('Admitted workspace')
      mocks.resolve.mockResolvedValueOnce(vi.fn())
      await act(async () => go('/projects/first'))
      mocks.resolve.mockImplementationOnce(() => new Promise(() => {}))
      await act(async () => render('another-account'))
      expect(host.textContent).not.toContain('Admitted workspace')
    } finally { await act(async () => root.unmount()); host.remove() }
  })

  it('opens the default product for safe legacy bookmarks and re-checks expired sessions at the requested URL', async () => {
    window.__APP_RUNTIME_CONFIG__ = { enabledProductSurfaces: ['bullpen', 'work'], defaultProductSurface: 'bullpen' }
    const host = document.createElement('div'); document.body.append(host)
    const root = createRoot(host)
    const activate = vi.fn()
    mocks.resolve.mockResolvedValue(activate)
    try {
      window.history.replaceState({}, '', '/settings')
      await act(async () => root.render(<ProductRouteBoundary account="reader" allowedProducts={['bullpen', 'work']}>Workspace</ProductRouteBoundary>))
      expect(activate).toHaveBeenCalledOnce()
      expect(host.textContent).toBe('Workspace')
      expect(window.location.pathname).toBe('/agentbridge')
      mocks.resolve.mockRejectedValue({ response: { status: 401 } })
      window.history.replaceState({}, '', '/projects/example')
      await act(async () => window.dispatchEvent(new PopStateEvent('popstate')))
      expect(mocks.checkAuth).toHaveBeenCalledOnce()
      expect(window.location.pathname).toBe('/projects/example')
      expect(host.textContent).not.toContain('not available')
      mocks.authValid = true
      await act(async () => window.dispatchEvent(new PopStateEvent('popstate')))
      expect(host.textContent).toContain('Could not open this link')
      expect(host.querySelector('button')?.textContent).toBe('Retry')
      const lookups = mocks.resolve.mock.calls.length
      await act(async () => root.render(<ProductRouteBoundary account="reader" allowedProducts={['bullpen', 'work']}>Workspace</ProductRouteBoundary>))
      expect(mocks.resolve).toHaveBeenCalledTimes(lookups)
    } finally { await act(async () => root.unmount()); host.remove() }
  })
  it('does not mount a denied/disabled/missing target or overwrite its URL', async () => {
    window.__APP_RUNTIME_CONFIG__ = { enabledProductSurfaces: ['bullpen', 'work'] }
    const host = document.createElement('div'); document.body.append(host)
    const root = createRoot(host)
    const mounted = vi.fn()
    const PrivateView = () => { mounted(); return <div>Private project data</div> }
    try {
      window.history.replaceState({}, '', '/agentbridge/connect')
      await act(async () => root.render(<ProductRouteBoundary account="reader" allowedProducts={['work']}><PrivateView /></ProductRouteBoundary>))
      const deniedText = host.querySelector('[role=alert]')?.textContent
      expect(deniedText).toContain('not available')
      expect(mocks.resolve).not.toHaveBeenCalled()
      expect(window.location.pathname).toBe('/agentbridge/connect')

      mocks.resolve.mockRejectedValue({ response: { status: 404 } })
      window.history.replaceState({}, '', '/projects/missing')
      await act(async () => window.dispatchEvent(new PopStateEvent('popstate')))
      expect(host.querySelector('[role=alert]')?.textContent).toBe(deniedText)
      expect(window.location.pathname).toBe('/projects/missing')

      window.history.replaceState({}, '', '/no-such-place')
      await act(async () => window.dispatchEvent(new PopStateEvent('popstate')))
      expect(host.querySelector('[role=alert]')?.textContent).toContain('not available')
      expect(host.querySelector('a')?.textContent).toBe('Return to workspace')
      expect(window.location.pathname).toBe('/no-such-place')
      expect(mounted).not.toHaveBeenCalled()

      window.history.replaceState({}, '', '/example-app')
      await act(async () => window.dispatchEvent(new PopStateEvent('popstate')))
      expect(host.textContent).toContain('not available')
      expect(mounted).not.toHaveBeenCalled()
      expect(mocks.observe).not.toHaveBeenCalled()
    } finally { await act(async () => root.unmount()); host.remove() }
  })
})

describe('server workspace return', () => {
  it('opens the saved workspace from an old /home link, with normal permissions', async () => {
    const { workspaceStateApi } = await import('../services/workspaceState')
    const { useWorkspaceReturnStore } = await import('../stores/useWorkspaceReturnStore')
    useWorkspaceReturnStore.setState({ account: undefined, ready: false, record: null })
    const saved = { surface: 'work' as const, id: 'last', session_id: 'chat-1' }
    vi.mocked(workspaceStateApi.get).mockResolvedValueOnce({ version: 1, revision: 3, last: saved, recent: [saved] })
    window.__APP_RUNTIME_CONFIG__ = { enabledProductSurfaces: ['work'] }
    window.history.replaceState({}, '', '/home')
    mocks.resolve.mockResolvedValue(vi.fn())
    const host = document.createElement('div'); document.body.append(host); const root = createRoot(host)
    try {
      await act(async () => root.render(<ProductRouteBoundary account="alice">Workspace</ProductRouteBoundary>))
      expect(window.location.pathname).toBe('/projects/last')
      expect(workspaceStateApi.get).toHaveBeenCalled()
    } finally { await act(async () => root.unmount()); host.remove() }
  })

  it.each([true, false])('opens existing work, or the product root (which shows Projects) for an empty account (existing work: %s)', async existing => {
    const { workspaceStateApi } = await import('../services/workspaceState')
    const { useWorkspaceReturnStore } = await import('../stores/useWorkspaceReturnStore')
    useWorkspaceReturnStore.setState({ account: undefined, ready: false, record: null })
    vi.mocked(workspaceStateApi.get).mockResolvedValueOnce({ version: 1, revision: 0, last: null, recent: [], destination: existing ? { surface: 'work', id: 'existing', workspace_path: 'Code/existing' } : { surface: 'work' } })
    window.__APP_RUNTIME_CONFIG__ = { enabledProductSurfaces: ['work'] }
    // PLAT-856-434: the packaged app adds this query on every initial launch.
    window.history.replaceState({}, '', '/?runloop_version=1.2.3')
    mocks.resolve.mockResolvedValue(vi.fn())
    const host = document.createElement('div'); document.body.append(host); const root = createRoot(host)
    try {
      await act(async () => root.render(<ProductRouteBoundary account="new-user">Workspace</ProductRouteBoundary>))
      expect(window.location.pathname).toBe(existing ? '/projects/existing' : '/projects')
    } finally { await act(async () => root.unmount()); host.remove() }
  })

  it('restores the server destination and chat at root, preserving an explicit different link', async () => {
    const { workspaceStateApi } = await import('../services/workspaceState')
    const { useWorkspaceReturnStore } = await import('../stores/useWorkspaceReturnStore')
    const { restoreWorkspaceChat } = await import('../utils/restoreWorkspaceChat')
    useWorkspaceReturnStore.setState({ account: undefined, ready: false, record: null, restore: null })
    const saved = { surface: 'work' as const, id: 'last', view: 'files', session_id: 'chat-1', layout: { chat_open: true, panel_open: false, split_ratio: 0.4, navigation_mode: 'fixed' as const, focused_pane: 'chat' as const } }
    vi.mocked(workspaceStateApi.get).mockResolvedValueOnce({ version: 1, revision: 3, last: saved, recent: [saved] })
    window.__APP_RUNTIME_CONFIG__ = { enabledProductSurfaces: ['work', 'bullpen'] }
    window.history.replaceState({}, '', '/')
    mocks.resolve.mockResolvedValue(vi.fn())
    const host = document.createElement('div'); document.body.append(host); const root = createRoot(host)
    try {
      await act(async () => root.render(<ProductRouteBoundary account="alice" allowedProducts={['work', 'bullpen']}>Workspace</ProductRouteBoundary>))
      expect(mocks.resolve).toHaveBeenCalledWith(saved, expect.any(AbortSignal))
      expect(restoreWorkspaceChat).toHaveBeenCalledWith(saved, expect.any(AbortSignal))
      expect(window.location.pathname).toBe('/projects/last')
      window.history.replaceState({}, '', '/projects/last?view=dashboard')
      await act(async () => window.dispatchEvent(new PopStateEvent('popstate')))
      expect(useWorkspaceReturnStore.getState().restore?.view).toBe('dashboard')
      expect(useWorkspaceReturnStore.getState().restore?.layout).toMatchObject({ panel_open: true, focused_pane: 'preview', split_ratio: 0.4 })
      vi.mocked(restoreWorkspaceChat).mockClear()
      window.history.replaceState({}, '', '/bullpen/connect')
      await act(async () => window.dispatchEvent(new PopStateEvent('popstate')))
      expect(mocks.resolve).toHaveBeenLastCalledWith({ surface: 'bullpen', view: 'setup' }, expect.any(AbortSignal))
      expect(restoreWorkspaceChat).not.toHaveBeenCalled()
      expect(useWorkspaceReturnStore.getState().restore).toBeNull()
      expect(window.location.pathname).toBe('/agentbridge/connect')
    } finally { await act(async () => root.unmount()); host.remove() }
  })
  it('opens the allowed product with a plain note after saved access is removed', async () => {
    const { workspaceStateApi } = await import('../services/workspaceState')
    const { useWorkspaceReturnStore } = await import('../stores/useWorkspaceReturnStore')
    useWorkspaceReturnStore.setState({ account: undefined, ready: false, record: null })
    vi.mocked(workspaceStateApi.get).mockResolvedValueOnce({ version: 1, revision: 3, last: null, recent: [], destination: {surface:'work'}, note: 'Your last workspace is no longer available.' })
    window.__APP_RUNTIME_CONFIG__ = { enabledProductSurfaces: ['work'] }
    const host = document.createElement('div'); document.body.append(host); const root = createRoot(host)
    try {
      await act(async () => root.render(<ProductRouteBoundary account="bob" allowedProducts={['work']}>Workspace</ProductRouteBoundary>))
      expect(window.location.pathname).toBe('/projects')
      expect(useWorkspaceReturnStore.getState().note).toContain('no longer available')
      expect(mocks.resolve).toHaveBeenCalledWith({ surface: 'work' }, expect.any(AbortSignal))
    } finally { await act(async () => root.unmount()); host.remove() }
  })
})


it('opens every account settings deep link without selecting a private workspace or mounting twice', async () => {
  window.__APP_RUNTIME_CONFIG__ = { enabledProductSurfaces: ['work'] }
  const host = document.createElement('div'); document.body.append(host)
  const root = createRoot(host)
  let mounts = 0
  const Page = () => { useEffect(() => { mounts++ }, []); return <div>Account settings</div> }
  try {
    window.history.replaceState({}, '', '/settings/people')
    await act(async () => root.render(<ProductRouteBoundary account="member" allowedProducts={[]}><Page /></ProductRouteBoundary>))
    for (const path of ['/settings/ai-accounts', '/settings/notifications', '/settings/people']) {
      window.history.pushState({}, '', path)
      await act(async () => window.dispatchEvent(new PopStateEvent('popstate')))
      expect(window.location.pathname).toBe(path)
      expect(host.textContent).toBe('Account settings')
    }
    expect(mocks.resolve).not.toHaveBeenCalled()
    expect(mounts).toBe(1)
  } finally { await act(async () => root.unmount()); host.remove() }
})

it('keeps ?oauth_connect and ?github_connect across root redirects so sign-in completion runs (#5222)', async () => {
  const { workspaceStateApi } = await import('../services/workspaceState')
  const { useWorkspaceReturnStore } = await import('../stores/useWorkspaceReturnStore')
  useWorkspaceReturnStore.setState({ account: undefined, ready: false, record: null })
  const saved = { surface: 'work' as const, id: 'last', view: 'files' }
  vi.mocked(workspaceStateApi.get).mockResolvedValueOnce({ version: 1, revision: 3, last: saved, recent: [saved] })
  window.__APP_RUNTIME_CONFIG__ = { enabledProductSurfaces: ['work'] }
  window.history.replaceState({}, '', '/?oauth_connect=ret_nonce_123')
  mocks.resolve.mockResolvedValue(vi.fn())
  const host = document.createElement('div'); document.body.append(host); const root = createRoot(host)
  try {
    await act(async () => root.render(<ProductRouteBoundary account="alice" allowedProducts={['work']}><OAuthReturnCompletion /></ProductRouteBoundary>))
    expect(window.location.pathname).toBe('/projects/last')
    expect(mocks.apiPost).toHaveBeenCalledWith('/api/oauth/complete', { state: 'ret_nonce_123' })
    expect(new URLSearchParams(window.location.search).get('oauth_connect')).toBeNull()
    expect(new URLSearchParams(window.location.search).get('view')).toBe('files')
  } finally { await act(async () => root.unmount()); host.remove() }

  // Fallback to defaultDestination when saved project is unavailable must preserve github_connect too.
  useWorkspaceReturnStore.setState({ account: undefined, ready: false, record: null })
  vi.mocked(workspaceStateApi.get).mockResolvedValueOnce({ version: 1, revision: 4, last: { surface: 'work', id: 'gone' }, recent: [], destination: { surface: 'work', id: 'fallback' } })
  window.history.replaceState({}, '', '/?github_connect=gh_state_456')
  mocks.resolve.mockRejectedValueOnce({ response: { status: 404 } }).mockResolvedValueOnce(vi.fn())
  const host2 = document.createElement('div'); document.body.append(host2); const root2 = createRoot(host2)
  try {
    await act(async () => root2.render(<ProductRouteBoundary account="alice" allowedProducts={['work']}>Workspace</ProductRouteBoundary>))
    expect(window.location.pathname).toBe('/projects/fallback')
    expect(new URLSearchParams(window.location.search).get('github_connect')).toBe('gh_state_456')
  } finally { await act(async () => root2.unmount()); host2.remove() }
})

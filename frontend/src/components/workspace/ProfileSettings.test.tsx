// @vitest-environment happy-dom
import React, { act } from 'react'
import { createRoot } from 'react-dom/client'
import { afterEach, expect, it, vi } from 'vitest'
import ProfileSettings from './ProfileSettings'

const state = vi.hoisted(() => ({
  get: vi.fn(),
  put: vi.fn(),
  set: vi.fn(),
  setExperienceMode: vi.fn(),
  experienceMode: '' as '' | 'basic' | 'expert',
  multiUser: true,
  username: 'Example',
  connections: [] as Array<{ id: string; name: string; server: string; user?: { id?: string; username?: string; email?: string } }>,
  activeWorkspaceId: 'local',
  avatarProps: null as Record<string, unknown> | null,
}))

vi.mock('../../services/api', () => ({
  default: { get: state.get, put: state.put },
  getAuthToken: () => 'tok',
  getDesktopApiBaseUrl: () => 'http://127.0.0.1:8000',
}))
vi.mock('../../stores/useAuthStore', () => ({
  useAuthStore: Object.assign(
    (select: (s: unknown) => unknown) => select({
      user: { id: 'owner', username: state.username, experience_mode: state.experienceMode },
      experienceMode: state.experienceMode,
      isMultiUserMode: state.multiUser,
      setExperienceMode: state.setExperienceMode,
    }),
    {
      setState: state.set,
      getState: () => ({
        user: { id: 'owner', username: state.username, experience_mode: state.experienceMode },
        experienceMode: state.experienceMode,
        setExperienceMode: state.setExperienceMode,
      }),
    },
  ),
}))
vi.mock('../../stores/useConnectedWorkStore', () => ({
  connectedLocations: (s: { connections: typeof state.connections }) => s.connections,
  useConnectedWorkStore: (select: (s: { connections: typeof state.connections }) => unknown) => select({ connections: state.connections }),
}))
vi.mock('../../stores/useWorkspaceConnectionStore', () => ({
  useWorkspaceConnectionStore: (select: (s: { activeWorkspaceId: string }) => unknown) => select({ activeWorkspaceId: state.activeWorkspaceId }),
}))
vi.mock('../ui/Avatar', () => ({
  Avatar: (props: Record<string, unknown>) => {
    if (props.className === 'h-14 w-14 text-xl') state.avatarProps = props
    return <span />
  },
}))

let root: ReturnType<typeof createRoot>, host: HTMLDivElement
Object.assign(globalThis, { IS_REACT_ACT_ENVIRONMENT: true })
afterEach(() => {
  act(() => root?.unmount())
  host?.remove()
  vi.clearAllMocks()
  state.multiUser = true
  state.experienceMode = ''
  state.username = 'Example'
  state.connections = []
  state.activeWorkspaceId = 'local'
  state.avatarProps = null
})

// The settings screen and chat change the caller's account through the same
// service; the screen never chooses another person or mutates Team access.
it('saves an offered icon and removes it without a target user or project', async () => {
  state.get.mockResolvedValue({ data: {} }); state.put.mockResolvedValue({ data: { avatar_icon: 'rocket', avatar_color: 'blue' } })
  host = document.createElement('div'); document.body.append(host); root = createRoot(host)
  await act(async () => root.render(<ProfileSettings />))
  await act(async () => host.querySelector<HTMLButtonElement>('[aria-label="Use rocket icon"]')!.click())
  await act(async () => [...host.querySelectorAll('button')].find(button => button.textContent === 'Save picture')!.click())
  expect(state.put.mock.calls[0]).toEqual(['/api/account/avatar', { operation: 'set', icon: 'rocket', color: 'blue' }, { skipSessionContext: true }])
  await act(async () => [...host.querySelectorAll('button')].find(button => button.textContent === 'Remove picture')!.click())
  expect(state.put.mock.calls[1][1]).toEqual({ operation: 'remove' }); expect(state.set).toHaveBeenCalled()
})

it('shows the connected server display name and avatar fallback in local single-user mode', async () => {
  state.multiUser = false
  state.username = 'user'
  state.connections = [
    { id: 'local', name: 'Local', server: '' },
    { id: 'srv-1', name: 'Example Server', server: 'https://example.com', user: { id: 'u-1', username: 'Alex Rivera' } },
  ]
  state.get.mockResolvedValue({ data: {} })
  const fetchSpy = vi.spyOn(globalThis, 'fetch').mockResolvedValueOnce({
    ok: true,
    json: async () => ({ avatar_url: '/api/account/avatars/u-1?revision=abc123' }),
  } as Response)

  host = document.createElement('div'); document.body.append(host); root = createRoot(host)
  await act(async () => root.render(<ProfileSettings />))

  expect(host.querySelector('span.font-medium')?.textContent).toBe('Alex Rivera')
  expect(fetchSpy).toHaveBeenCalledWith(
    'http://127.0.0.1:8000/api/connections/srv-1/api/account/avatar',
    expect.objectContaining({ method: 'GET' }),
  )
  expect(state.avatarProps?.avatar_url).toBe('/api/account/avatars/u-1?revision=abc123')
  expect(state.avatarProps?.connection).toBe('srv-1')
  fetchSpy.mockRestore()
})

it('saves user workspace mode (basic/expert, no auto) via /api/account/profile', async () => {
  state.get.mockResolvedValue({ data: { experience_mode: '' } })
  state.put.mockResolvedValue({ data: { experience_mode: 'basic' } })
  host = document.createElement('div'); document.body.append(host); root = createRoot(host)
  await act(async () => root.render(<ProfileSettings />))
  const expertBtn = host.querySelector<HTMLButtonElement>('[data-testid="profile-experience-mode-expert"]')!
  const basicBtn = host.querySelector<HTMLButtonElement>('[data-testid="profile-experience-mode-basic"]')!
  expect(expertBtn.getAttribute('aria-checked')).toBe('true')
  expect(host.querySelector('[data-testid="profile-experience-mode-auto"]')).toBeNull()
  await act(async () => basicBtn.click())
  expect(state.put).toHaveBeenCalledWith('/api/account/profile', { experience_mode: 'basic' }, { skipSessionContext: true })
  expect(basicBtn.getAttribute('aria-checked')).toBe('true')
  expect(state.setExperienceMode).toHaveBeenCalledWith('basic')
})

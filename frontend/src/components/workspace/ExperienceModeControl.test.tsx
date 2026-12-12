// @vitest-environment happy-dom
import { act } from 'react'
import { createRoot } from 'react-dom/client'
import { afterEach, expect, it, vi } from 'vitest'
import ExperienceModeControl from './ExperienceModeControl'
import { DEVELOPER_TOOLS_CHANGED_EVENT } from '../../services/workspaceGit'

const state = vi.hoisted(() => ({
  put: vi.fn(),
  mode: '' as '' | 'basic' | 'expert',
  listeners: new Set<() => void>(),
}))

vi.mock('../../services/api', () => ({
  default: { get: vi.fn(), put: state.put },
  getAuthToken: () => 'tok',
  getDesktopApiBaseUrl: () => 'http://127.0.0.1:8000',
}))

vi.mock('../../stores/useAuthStore', () => {
  const setExperienceMode = (next: '' | 'basic' | 'expert') => {
    state.mode = next
    state.listeners.forEach(fn => fn())
  }
  return {
    useAuthStore: Object.assign(
      (select: (s: unknown) => unknown) => select({
        user: { id: 'owner', experience_mode: state.mode },
        experienceMode: state.mode,
        setExperienceMode,
      }),
      {
        getState: () => ({
          user: { id: 'owner', experience_mode: state.mode },
          experienceMode: state.mode,
          setExperienceMode,
        }),
      },
    ),
  }
})

Object.assign(globalThis, { IS_REACT_ACT_ENVIRONMENT: true })

let host: HTMLDivElement | undefined
let root: ReturnType<typeof createRoot> | undefined

afterEach(() => {
  act(() => root?.unmount())
  host?.remove()
  state.mode = ''
  state.listeners.clear()
  vi.clearAllMocks()
})

it('defaults to Expert and switches to Basic via /api/account/profile', async () => {
  state.put.mockResolvedValueOnce({ data: { experience_mode: 'basic' } })
  const onChanged = vi.fn()
  window.addEventListener(DEVELOPER_TOOLS_CHANGED_EVENT, onChanged)
  host = document.createElement('div')
  document.body.append(host)
  root = createRoot(host)
  try {
    await act(async () => root!.render(<ExperienceModeControl compact />))
    expect(host.querySelector('[data-testid="account-mode-expert"]')?.getAttribute('aria-checked')).toBe('true')
    const basicBtn = host.querySelector<HTMLButtonElement>('[data-testid="account-mode-basic"]')!
    await act(async () => basicBtn.click())
    expect(state.put).toHaveBeenCalledWith('/api/account/profile', { experience_mode: 'basic' }, { skipSessionContext: true })
    expect(state.mode).toBe('basic')
    expect(onChanged).toHaveBeenCalled()
  } finally {
    window.removeEventListener(DEVELOPER_TOOLS_CHANGED_EVENT, onChanged)
  }
})

it('keeps local Basic switch active when older local server returns 404', async () => {
  state.put.mockRejectedValueOnce({ response: { status: 404 } })
  host = document.createElement('div')
  document.body.append(host)
  root = createRoot(host)
  await act(async () => root!.render(<ExperienceModeControl compact />))
  const basicBtn = host.querySelector<HTMLButtonElement>('[data-testid="account-mode-basic"]')!
  await act(async () => basicBtn.click())
  expect(state.mode).toBe('basic')
  expect(host.querySelector('[role="alert"]')).toBeNull()
})

it('reverts and shows an alert on non-404 save failure', async () => {
  state.put.mockRejectedValueOnce({ response: { status: 500 } })
  host = document.createElement('div')
  document.body.append(host)
  root = createRoot(host)
  await act(async () => root!.render(<ExperienceModeControl compact />))
  const basicBtn = host.querySelector<HTMLButtonElement>('[data-testid="account-mode-basic"]')!
  await act(async () => basicBtn.click())
  expect(state.mode).toBe('')
  expect(host.querySelector('[role="alert"]')?.textContent).toContain('Could not save mode.')
})

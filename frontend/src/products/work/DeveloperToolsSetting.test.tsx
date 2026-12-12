// @vitest-environment happy-dom
import { act } from 'react'
import { createRoot } from 'react-dom/client'
import { describe, expect, it, vi } from 'vitest'
import { DeveloperToolsSetting } from './DeveloperToolsSetting'
import { resolveDeveloperToolsActive, type DeveloperToolsState } from './useDeveloperTools'

;(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true

describe('resolveDeveloperToolsActive', () => {
  it('defaults to Expert when profile is unset and lets per-project override win (#6607)', () => {
    expect(resolveDeveloperToolsActive('auto', false)).toBe(true)
    expect(resolveDeveloperToolsActive('auto', undefined)).toBe(true)
    expect(resolveDeveloperToolsActive('on', false)).toBe(true)
    expect(resolveDeveloperToolsActive('off', true)).toBe(false)
  })

  it('follows user Basic/Expert profile when project is Follow profile, and respects per-project overrides', () => {
    expect(resolveDeveloperToolsActive('auto', true, 'basic')).toBe(false)
    expect(resolveDeveloperToolsActive('on', false, 'basic')).toBe(true)
    expect(resolveDeveloperToolsActive('off', true, 'basic')).toBe(false)
    expect(resolveDeveloperToolsActive('auto', false, 'expert')).toBe(true)
    expect(resolveDeveloperToolsActive('off', true, 'expert')).toBe(false)
  })
})

function makeState(overrides: Partial<DeveloperToolsState> = {}): DeveloperToolsState {
  return {
    mode: 'auto',
    profileMode: 'expert',
    active: true,
    loading: false,
    status: {
      detected: false,
      reason: 'No Git repository or code project files detected',
      has_git_repo: false,
      has_running_server: false,
    },
    refresh: async () => {},
    ...overrides,
  }
}

describe('DeveloperToolsSetting', () => {
  it('follows Expert profile by default and lets owner override project to Basic', async () => {
    const host = document.createElement('div')
    const root = createRoot(host)
    const onChange = vi.fn().mockResolvedValue(undefined)
    act(() => root.render(<DeveloperToolsSetting state={makeState()} onChange={onChange} />))

    expect(host.querySelector('[data-testid="developer-tools-status-badge"]')?.textContent).toBe('Expert')
    expect(host.querySelector('[data-testid="developer-tools-reason"]')?.textContent).toContain('Following your Expert profile.')

    const basicBtn = host.querySelector('[data-testid="developer-tools-mode-off"]') as HTMLButtonElement
    await act(async () => { basicBtn.click() })
    expect(onChange).toHaveBeenCalledWith('off')
    act(() => root.unmount())
  })

  it('shows refusal note and disables the three radio controls for shared non-owners', () => {
    const host = document.createElement('div')
    const root = createRoot(host)
    act(() => root.render(<DeveloperToolsSetting state={makeState()} shared />))

    expect(host.textContent).toContain('Only the project owner can change Project mode.')
    const buttons = Array.from(host.querySelectorAll('button[role="radio"]')) as HTMLButtonElement[]
    expect(buttons.length).toBe(3)
    expect(buttons.every(b => b.disabled)).toBe(true)
    act(() => root.unmount())
  })

  it('shows save error banner with Retry when saving fails', async () => {
    const host = document.createElement('div')
    const root = createRoot(host)
    const onChange = vi.fn()
      .mockRejectedValueOnce(new Error('Disk full'))
      .mockResolvedValueOnce(undefined)
    act(() => root.render(<DeveloperToolsSetting state={makeState()} onChange={onChange} />))

    const basicBtn = host.querySelector('[data-testid="developer-tools-mode-off"]') as HTMLButtonElement
    await act(async () => { basicBtn.click() })
    expect(host.textContent).toContain('Could not save project mode.')
    expect(host.textContent).toContain('Disk full')

    const retryBtn = Array.from(host.querySelectorAll('button')).find(b => b.textContent?.includes('Retry')) as HTMLButtonElement
    expect(retryBtn).toBeDefined()
    await act(async () => { retryBtn.click() })
    expect(onChange).toHaveBeenCalledTimes(2)
    expect(host.textContent).not.toContain('Disk full')
    act(() => root.unmount())
  })

  it('allows overriding a single project to Expert even when global profile is Basic', async () => {
    const host = document.createElement('div')
    const root = createRoot(host)
    const onChange = vi.fn().mockResolvedValue(undefined)
    act(() => root.render(<DeveloperToolsSetting state={makeState({ profileMode: 'basic', mode: 'auto', active: false })} onChange={onChange} />))
    expect(host.querySelector('[data-testid="developer-tools-status-badge"]')?.textContent).toBe('Basic')
    expect(host.querySelector('[data-testid="developer-tools-reason"]')?.textContent).toContain('Following your Basic profile.')
    const expertBtn = host.querySelector('[data-testid="developer-tools-mode-on"]') as HTMLButtonElement
    expect(expertBtn.disabled).toBe(false)
    await act(async () => { expertBtn.click() })
    expect(onChange).toHaveBeenCalledWith('on')
    act(() => root.unmount())
  })
})

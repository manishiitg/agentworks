// @vitest-environment happy-dom
import { act } from 'react'
import { createRoot } from 'react-dom/client'
import { describe, expect, it, vi } from 'vitest'
import { DeveloperToolsSetting } from './DeveloperToolsSetting'
import { resolveDeveloperToolsActive, type DeveloperToolsState } from './useDeveloperTools'

;(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true

describe('resolveDeveloperToolsActive', () => {
  it('resolves auto from backend detection and respects explicit overrides', () => {
    expect(resolveDeveloperToolsActive('auto', false)).toBe(false)
    expect(resolveDeveloperToolsActive('auto', true)).toBe(true)
    expect(resolveDeveloperToolsActive('auto', undefined)).toBe(false)
    expect(resolveDeveloperToolsActive('on', false)).toBe(true)
    expect(resolveDeveloperToolsActive('off', true)).toBe(false)
  })
})

function makeState(overrides: Partial<DeveloperToolsState> = {}): DeveloperToolsState {
  return {
    mode: 'auto',
    active: false,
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
  it('displays Standard by default on non-code projects and lets owner switch to Developer', async () => {
    const host = document.createElement('div')
    const root = createRoot(host)
    const onChange = vi.fn().mockResolvedValue(undefined)
    act(() => root.render(<DeveloperToolsSetting state={makeState()} onChange={onChange} />))

    expect(host.querySelector('[data-testid="developer-tools-status-badge"]')?.textContent).toBe('Standard')
    expect(host.querySelector('[data-testid="developer-tools-reason"]')?.textContent).toContain('Defaulted to Standard')

    const devBtn = host.querySelector('[data-testid="developer-tools-mode-on"]') as HTMLButtonElement
    await act(async () => { devBtn.click() })
    expect(onChange).toHaveBeenCalledWith('on')
    act(() => root.unmount())
  })

  it('shows refusal note and disables the two radio controls for shared non-owners', () => {
    const host = document.createElement('div')
    const root = createRoot(host)
    act(() => root.render(<DeveloperToolsSetting state={makeState()} shared />))

    expect(host.textContent).toContain('Only the project owner can change Project mode.')
    const buttons = Array.from(host.querySelectorAll('button[role="radio"]')) as HTMLButtonElement[]
    expect(buttons.length).toBe(2)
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

    const devBtn = host.querySelector('[data-testid="developer-tools-mode-on"]') as HTMLButtonElement
    await act(async () => { devBtn.click() })
    expect(host.textContent).toContain('Could not save project mode.')
    expect(host.textContent).toContain('Disk full')

    const retryBtn = Array.from(host.querySelectorAll('button')).find(b => b.textContent?.includes('Retry')) as HTMLButtonElement
    expect(retryBtn).toBeDefined()
    await act(async () => { retryBtn.click() })
    expect(onChange).toHaveBeenCalledTimes(2)
    expect(host.textContent).not.toContain('Disk full')
    act(() => root.unmount())
  })
})

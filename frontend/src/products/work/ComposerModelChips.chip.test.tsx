// @vitest-environment happy-dom
import { act } from 'react'
import { createRoot } from 'react-dom/client'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { Chip } from './ComposerModelChips'

Object.assign(globalThis, { IS_REACT_ACT_ENVIRONMENT: true })

let root: ReturnType<typeof createRoot> | undefined
afterEach(async () => {
  await act(async () => root?.unmount())
  root = undefined
  document.body.innerHTML = ''
  vi.useRealTimers()
})

describe('Chip dropdown trigger', () => {
  it('stays open on a single real pointer click even when click fires >150ms after pointerdown', async () => {
    vi.useFakeTimers()
    const onOpenChange = vi.fn()
    const host = document.createElement('div')
    document.body.appendChild(host)
    root = createRoot(host)
    await act(async () => {
      root!.render(
        <Chip label="Sonnet" ariaLabel="Model: Sonnet" disabled={false} onOpenChange={onOpenChange} testId="chip-btn">
          <div>Model option</div>
        </Chip>,
      )
    })
    const trigger = host.querySelector('[data-testid="chip-btn"]') as HTMLButtonElement
    await act(async () => {
      trigger.dispatchEvent(new PointerEvent('pointerdown', { bubbles: true, button: 0, pointerType: 'mouse' }))
    })
    expect(trigger.getAttribute('aria-expanded')).toBe('true')
    vi.advanceTimersByTime(300)
    await act(async () => {
      trigger.dispatchEvent(new MouseEvent('click', { bubbles: true, detail: 1 }))
    })
    expect(trigger.getAttribute('aria-expanded')).toBe('true')
    expect(onOpenChange).toHaveBeenCalledTimes(1)
    expect(onOpenChange).toHaveBeenLastCalledWith(true)
  })

  it('still toggles open and closed on synthetic element.click() without pointerdown', async () => {
    const host = document.createElement('div')
    document.body.appendChild(host)
    root = createRoot(host)
    await act(async () => {
      root!.render(
        <Chip label="High" ariaLabel="Effort: High" disabled={false} testId="effort-btn">
          <div>High</div>
        </Chip>,
      )
    })
    const trigger = host.querySelector('[data-testid="effort-btn"]') as HTMLButtonElement
    expect(trigger.getAttribute('aria-expanded')).toBe('false')
    await act(async () => { trigger.click() })
    expect(trigger.getAttribute('aria-expanded')).toBe('true')
    await act(async () => { trigger.click() })
    expect(trigger.getAttribute('aria-expanded')).toBe('false')
  })
})

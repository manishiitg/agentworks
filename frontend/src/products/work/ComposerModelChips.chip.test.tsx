// @vitest-environment happy-dom
import { act } from 'react'
import { createRoot } from 'react-dom/client'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { Chip, ChoiceItems } from './ComposerModelChips'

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

  it('renders a Free badge only on free choices in ChoiceItems', async () => {
    const host = document.createElement('div')
    document.body.appendChild(host)
    root = createRoot(host)
    await act(async () => {
      root!.render(
        <Chip label="Model" ariaLabel="Model" disabled={false} open={true}>
          <ChoiceItems
            choices={[
              { id: 'openrouter/nvidia/nemotron-3-ultra-550b-a55b:free', label: 'Nemotron 3 Ultra (free)', isFree: true },
              { id: 'openrouter/anthropic/claude-4.8-opus', label: 'Claude 4.8 Opus', isFree: false },
            ]}
            value="openrouter/nvidia/nemotron-3-ultra-550b-a55b:free"
            onPick={() => undefined}
          />
        </Chip>,
      )
    })
    const items = Array.from(document.body.querySelectorAll('[role="menuitemradio"]'))
    expect(items).toHaveLength(2)
    expect(items[0].textContent).toContain('Free')
    expect(items[1].textContent).not.toContain('Free')
  })

  it('uses a taller max-height when Chip renders tall content (e.g. switch confirmation panel)', async () => {
    const host = document.createElement('div')
    document.body.appendChild(host)
    root = createRoot(host)
    await act(async () => {
      root!.render(
        <Chip label="Model" ariaLabel="Model" disabled={false} open={true} wide tall menuTestId="tall-menu">
          <div>Switch confirmation</div>
        </Chip>,
      )
    })
    const menu = document.body.querySelector('[data-testid="tall-menu"]')
    expect(menu).not.toBeNull()
    expect(menu?.className).toContain('min(640px,')
    expect(menu?.className).not.toContain('min(360px,')
  })
})

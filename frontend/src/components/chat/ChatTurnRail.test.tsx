// @vitest-environment happy-dom
import React, { act } from 'react'
import { createRoot } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { TID } from '../../testids'
import type { ChatTurnRailEntry } from '../../utils/chatTurnRail'
import { resetCaptureModeForTest } from '../../utils/captureMode'
import { ChatTurnRail } from './ChatTurnRail'

Object.assign(globalThis, { IS_REACT_ACT_ENVIRONMENT: true })

const SAMPLE_TURNS: ChatTurnRailEntry[] = [
  {
    key: 'u1',
    eventId: 'ev-1',
    savedKey: 'ev-1',
    canFork: true,
    startListIndex: 0,
    endListIndex: 1,
    turnNumber: 1,
    prompt: 'Review the sidebar footer layout',
    replyPreview: 'Checked the footer and aligned the pill beside Settings.',
    timestamp: '09:01',
  },
  {
    key: 'u2',
    eventId: 'ev-2',
    savedKey: 'ev-2',
    canFork: true,
    startListIndex: 2,
    endListIndex: 4,
    turnNumber: 2,
    prompt: 'Add recovery controls for stuck messages',
    replyPreview: 'Added Send again, Edit, and Remove after the idle grace window.',
    timestamp: '10:15',
  },
  {
    key: 'u3',
    eventId: 'ev-3',
    savedKey: 'ev-3',
    canFork: false,
    startListIndex: 5,
    endListIndex: 6,
    turnNumber: 3,
    prompt: 'Build the left-gutter turn rail',
    replyPreview: 'Hover ticks to preview turns, bookmark key points, or click to jump.',
    timestamp: '21:43',
  },
]

describe('ChatTurnRail', () => {
  let host: HTMLDivElement
  let root: ReturnType<typeof createRoot>

  beforeEach(() => {
    host = document.createElement('div')
    document.body.appendChild(host)
    root = createRoot(host)
  })

  afterEach(() => {
    act(() => {
      root.unmount()
    })
    host.remove()
    window.localStorage.clear()
    resetCaptureModeForTest()
  })

  const renderRail = (element: React.ReactElement) => {
    act(() => {
      root.render(element)
    })
  }

  it('renders ticks with viewport state, previews on hover, jumps on click, and toggles saved points', () => {
    const onJumpToTurn = vi.fn()
    renderRail(
      <ChatTurnRail
        turns={SAMPLE_TURNS}
        visibleRange={{ startIndex: 2, endIndex: 4 }}
        scopeKey="session-rail-1"
        onJumpToTurn={onJumpToTurn}
      />,
    )

    const ticks = Array.from(host.querySelectorAll<HTMLButtonElement>(`[data-testid="${TID.CHAT_TURN_RAIL_TICK}"]`))
    expect(ticks).toHaveLength(3)
    expect(ticks[0].getAttribute('data-active')).toBe('false')
    expect(ticks[1].getAttribute('data-active')).toBe('true')
    expect(ticks[2].getAttribute('data-active')).toBe('false')

    // Hover second tick -> preview popover shows prompt + reply preview.
    act(() => {
      ticks[1].dispatchEvent(new MouseEvent('mouseover', { bubbles: true }))
    })
    const popover = host.querySelector(`[data-testid="${TID.CHAT_TURN_RAIL_POPOVER}"]`)
    expect(popover).not.toBeNull()
    expect(popover?.textContent).toContain('Add recovery controls for stuck messages')
    expect(popover?.textContent).toContain('Added Send again, Edit, and Remove')

    // Save point button toggles bookmark state and marks the tick.
    const saveButton = host.querySelector<HTMLButtonElement>(`[data-testid="${TID.CHAT_TURN_RAIL_SAVE}"]`)
    expect(saveButton).not.toBeNull()
    expect(saveButton?.getAttribute('aria-pressed')).toBe('false')
    act(() => {
      saveButton?.click()
    })
    expect(saveButton?.getAttribute('aria-pressed')).toBe('true')
    expect(ticks[1].getAttribute('data-saved')).toBe('true')

    // Clicking a tick jumps to that turn and closes the popover.
    act(() => {
      ticks[0].click()
    })
    expect(onJumpToTurn).toHaveBeenCalledWith(SAMPLE_TURNS[0])
    expect(host.querySelector(`[data-testid="${TID.CHAT_TURN_RAIL_POPOVER}"]`)).toBeNull()
  })

  it('shows the top load-older button when older history exists', () => {
    const onLoadOlder = vi.fn()
    renderRail(
      <ChatTurnRail
        turns={SAMPLE_TURNS}
        visibleRange={{ startIndex: 0, endIndex: 2 }}
        scopeKey="session-rail-2"
        hasOlder
        onLoadOlder={onLoadOlder}
        onJumpToTurn={vi.fn()}
      />,
    )

    const olderButton = host.querySelector<HTMLButtonElement>(`[data-testid="${TID.CHAT_TURN_RAIL_OLDER}"]`)
    expect(olderButton).not.toBeNull()
    act(() => {
      olderButton?.click()
    })
    expect(onLoadOlder).toHaveBeenCalledTimes(1)
  })

  it('supports ArrowDown / Escape keyboard navigation', () => {
    renderRail(
      <ChatTurnRail
        turns={SAMPLE_TURNS}
        visibleRange={{ startIndex: 0, endIndex: 6 }}
        scopeKey="session-rail-3"
        onJumpToTurn={vi.fn()}
      />,
    )

    const ticks = Array.from(host.querySelectorAll<HTMLButtonElement>(`[data-testid="${TID.CHAT_TURN_RAIL_TICK}"]`))
    act(() => {
      ticks[0].focus()
    })
    expect(host.querySelector(`[data-testid="${TID.CHAT_TURN_RAIL_POPOVER}"]`)?.textContent).toContain('Review the sidebar footer layout')

    act(() => {
      ticks[0].dispatchEvent(new KeyboardEvent('keydown', { key: 'ArrowDown', bubbles: true }))
    })
    expect(host.querySelector(`[data-testid="${TID.CHAT_TURN_RAIL_POPOVER}"]`)?.textContent).toContain('Add recovery controls for stuck messages')

    act(() => {
      ticks[1].dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true }))
    })
    expect(host.querySelector(`[data-testid="${TID.CHAT_TURN_RAIL_POPOVER}"]`)).toBeNull()
  })

  it('shows Fork from here for forkable turns and hides it for non-forkable turns', () => {
    const onForkFromTurn = vi.fn()
    renderRail(
      <ChatTurnRail
        turns={SAMPLE_TURNS}
        visibleRange={{ startIndex: 0, endIndex: 6 }}
        scopeKey="session-rail-4"
        onJumpToTurn={vi.fn()}
        onForkFromTurn={onForkFromTurn}
      />,
    )

    const ticks = Array.from(host.querySelectorAll<HTMLButtonElement>(`[data-testid="${TID.CHAT_TURN_RAIL_TICK}"]`))
    // Turn 2 is forkable (canFork: true).
    act(() => {
      ticks[1].dispatchEvent(new MouseEvent('mouseover', { bubbles: true }))
    })
    const forkButton = host.querySelector<HTMLButtonElement>(`[data-testid="${TID.CHAT_TURN_RAIL_FORK}"]`)
    expect(forkButton).not.toBeNull()
    act(() => {
      forkButton?.click()
    })
    expect(onForkFromTurn).toHaveBeenCalledWith(SAMPLE_TURNS[1])

    // Turn 3 is provisional / non-forkable (canFork: false).
    act(() => {
      ticks[2].dispatchEvent(new MouseEvent('mouseover', { bubbles: true }))
    })
    expect(host.querySelector(`[data-testid="${TID.CHAT_TURN_RAIL_FORK}"]`)).toBeNull()
  })

  it('stays hidden at rest and reveals on revealed prop, focus, or hover', () => {
    renderRail(
      <ChatTurnRail
        turns={SAMPLE_TURNS}
        visibleRange={{ startIndex: 0, endIndex: 6 }}
        scopeKey="session-rail-5"
        onJumpToTurn={vi.fn()}
      />,
    )

    const rail = host.querySelector(`[data-testid="${TID.CHAT_TURN_RAIL}"]`)
    expect(rail?.getAttribute('data-revealed')).toBe('false')

    renderRail(
      <ChatTurnRail
        turns={SAMPLE_TURNS}
        visibleRange={{ startIndex: 0, endIndex: 6 }}
        scopeKey="session-rail-5"
        revealed
        onJumpToTurn={vi.fn()}
      />,
    )
    expect(rail?.getAttribute('data-revealed')).toBe('true')

    renderRail(
      <ChatTurnRail
        turns={SAMPLE_TURNS}
        visibleRange={{ startIndex: 0, endIndex: 6 }}
        scopeKey="session-rail-5"
        revealed={false}
        onJumpToTurn={vi.fn()}
      />,
    )
    expect(rail?.getAttribute('data-revealed')).toBe('false')

    const ticks = Array.from(host.querySelectorAll<HTMLButtonElement>(`[data-testid="${TID.CHAT_TURN_RAIL_TICK}"]`))
    act(() => {
      ticks[0].focus()
    })
    expect(rail?.getAttribute('data-revealed')).toBe('true')
  })

  it('uses controlled savedPoints and delegates Save toggles when provided', () => {
    const onToggleSavePoint = vi.fn()
    renderRail(
      <ChatTurnRail
        turns={SAMPLE_TURNS}
        visibleRange={{ startIndex: 0, endIndex: 6 }}
        scopeKey="session-rail-6"
        savedPoints={new Set(['evt-u1'])}
        onToggleSavePoint={onToggleSavePoint}
        onJumpToTurn={vi.fn()}
      />,
    )

    const ticks = Array.from(host.querySelectorAll<HTMLButtonElement>(`[data-testid="${TID.CHAT_TURN_RAIL_TICK}"]`))
    expect(ticks[0].getAttribute('data-saved')).toBe('true')
    expect(ticks[1].getAttribute('data-saved')).toBe('false')

    act(() => {
      ticks[1].dispatchEvent(new MouseEvent('mouseover', { bubbles: true }))
    })
    const saveButton = host.querySelector<HTMLButtonElement>(`[data-testid="${TID.CHAT_TURN_RAIL_SAVE}"]`)
    act(() => {
      saveButton?.click()
    })
    expect(onToggleSavePoint).toHaveBeenCalledWith('evt-u2')
  })
})

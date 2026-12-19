// @vitest-environment happy-dom
import { Profiler, act } from 'react'
import { createRoot } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { AgentHoverCard } from './AgentCard'
import { useChatStore } from '../../stores/useChatStore'

Object.assign(globalThis, { IS_REACT_ACT_ENVIRONMENT: true })

let host: HTMLDivElement
let root: ReturnType<typeof createRoot>

beforeEach(() => {
  host = document.createElement('div')
  document.body.appendChild(host)
  root = createRoot(host)
  useChatStore.setState({ activeTabId: 'tab-0' })
})

afterEach(async () => {
  await act(async () => root.unmount())
  host.remove()
  vi.restoreAllMocks()
})

describe('AgentHoverCard tab-switch isolation (#8300)', () => {
  it('does not re-render closed hover cards or attach capture scroll listeners on activeTabId switches', async () => {
    const addListenerSpy = vi.spyOn(window, 'addEventListener')
    const renderCounts = Array.from({ length: 8 }, () => 0)

    await act(async () => {
      root.render(
        <div>
          {renderCounts.map((_, idx) => (
            <Profiler
              key={idx}
              id={`hover-card-${idx}`}
              onRender={() => { renderCounts[idx] += 1 }}
            >
              <AgentHoverCard
                clickToOpen
                info={{ name: `Agent ${idx}`, purpose: `Handles area ${idx}.` }}
              >
                <button type="button" data-testid={`agent-trigger-${idx}`}>
                  Agent {idx}
                </button>
              </AgentHoverCard>
            </Profiler>
          ))}
        </div>,
      )
    })

    // None of the closed hover cards should attach capture scroll listeners.
    const scrollCaptureListeners = addListenerSpy.mock.calls.filter(
      call => call[0] === 'scroll' && call[2] === true,
    )
    expect(scrollCaptureListeners).toHaveLength(0)

    // Reset counts after initial mount, then switch activeTabId 5 times.
    renderCounts.fill(0)
    for (let i = 1; i <= 5; i += 1) {
      await act(async () => {
        useChatStore.setState({ activeTabId: `tab-${i}` })
      })
    }
    expect(renderCounts).toEqual([0, 0, 0, 0, 0, 0, 0, 0])

    // Opening card 0 shows its dialog; switching activeTabId dismisses ONLY card 0.
    const trigger0 = host.querySelector<HTMLButtonElement>('[data-testid="agent-trigger-0"]')!
    await act(async () => { trigger0.click() })
    expect(document.querySelector('[role="dialog"][aria-label="Agent 0"]')).not.toBeNull()

    renderCounts.fill(0)
    await act(async () => {
      useChatStore.setState({ activeTabId: 'tab-after-open' })
    })
    expect(document.querySelector('[role="dialog"][aria-label="Agent 0"]')).toBeNull()
    expect(renderCounts[0]).toBeGreaterThan(0)
    expect(renderCounts.slice(1)).toEqual([0, 0, 0, 0, 0, 0, 0])
  })
})

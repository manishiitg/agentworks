// @vitest-environment happy-dom
import { Profiler, act, useRef } from 'react'
import { createRoot } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { HeaderIconHint } from './HeaderIconHint'
import { WorkspaceTopToolbar } from '../workspace/WorkspaceTopToolbar'
import { useProductNavigationToolbarStore } from '../../stores/useProductNavigationToolbarStore'

vi.mock('../workspace/WorkspacePanelToggle', () => ({
  WorkspacePanelToggle: () => null,
}))
vi.mock('../workspace/MobileWorkspaceNavigation', () => ({
  MobileWorkspaceNavigation: () => null,
}))

let host: HTMLDivElement
let root: ReturnType<typeof createRoot>

beforeEach(() => {
  host = document.createElement('div')
  document.body.appendChild(host)
  root = createRoot(host)
  useProductNavigationToolbarStore.setState({
    target: null,
    targetKind: null,
    leadingTarget: null,
    pageTarget: null,
    pageHeaders: 0,
    phoneHeaderHidden: false,
  })
})

afterEach(async () => {
  await act(async () => root.unmount())
  host.remove()
  vi.restoreAllMocks()
})

describe('HeaderIconHint & WorkspaceTopToolbar render performance (#9106)', () => {
  it('re-renders HeaderIconHint with a ref-bearing child without nested-update commits or ref churn', async () => {
    const phases: string[] = []
    const observedNodes: Array<HTMLButtonElement | null> = []
    let latestRefNode: HTMLButtonElement | null = null

    function Harness({ tick }: { tick: number }) {
      const btnRef = useRef<HTMLButtonElement>(null)
      latestRefNode = btnRef.current
      return (
        <Profiler id="header" onRender={(_id, phase) => phases.push(phase)}>
          <HeaderIconHint
            label={`Share · ${tick}`}
            heading="Share"
            description="Let your Team ask this agent questions."
          >
            <button
              ref={btnRef}
              type="button"
              data-testid="hint-btn"
              className="text-muted-foreground"
              onClick={() => {}}
            >
              <svg aria-hidden="true" />
            </button>
          </HeaderIconHint>
        </Profiler>
      )
    }

    await act(async () => root.render(<Harness tick={0} />))
    const btn = host.querySelector<HTMLButtonElement>('[data-testid="hint-btn"]')!
    expect(btn.getAttribute('aria-label')).toBe('Share · 0')

    phases.length = 0
    for (let i = 1; i <= 15; i += 1) {
      await act(async () => root.render(<Harness tick={i} />))
      observedNodes.push(latestRefNode)
    }

    expect(phases.filter(p => p === 'nested-update')).toHaveLength(0)
    expect(observedNodes.every(node => node === btn)).toBe(true)

    // Focus opens accessible tooltip immediately; blur & Escape dismiss it.
    await act(async () => btn.focus())
    const tooltip = document.querySelector('[role="tooltip"]')
    expect(tooltip?.textContent).toContain('Share')
    expect(tooltip?.textContent).toContain('Let your Team ask this agent questions.')
    expect(btn.getAttribute('aria-describedby')).toBe(tooltip?.id)

    await act(async () => {
      btn.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true }))
    })
    expect(document.querySelector('[role="tooltip"]')).toBeNull()
  })

  it('skips offsetHeight layout reads on desktop WorkspaceTopToolbar renders and measures only when hidden', async () => {
    const phases: string[] = []
    let offsetHeightReads = 0
    const origDesc = Object.getOwnPropertyDescriptor(HTMLElement.prototype, 'offsetHeight')
    Object.defineProperty(HTMLElement.prototype, 'offsetHeight', {
      configurable: true,
      get() {
        offsetHeightReads += 1
        return 44
      },
    })

    try {
      function Harness({ count }: { count: number }) {
        return (
          <Profiler id="header" onRender={(_id, phase) => phases.push(phase)}>
            <WorkspaceTopToolbar navigationActive={false}>
              <span>tick {count}</span>
            </WorkspaceTopToolbar>
          </Profiler>
        )
      }

      await act(async () => root.render(<Harness count={0} />))
      for (let i = 1; i <= 15; i += 1) {
        await act(async () => root.render(<Harness count={i} />))
      }

      expect(offsetHeightReads).toBe(0)
      expect(phases.filter(p => p === 'nested-update')).toHaveLength(0)

      // Mobile hide triggers one measurement and collapses marginBottom.
      await act(async () => {
        useProductNavigationToolbarStore.setState({ phoneHeaderHidden: true })
      })
      const toolbar = host.querySelector<HTMLDivElement>('[data-terminal-focus-chrome="toolbar"]')!
      expect(offsetHeightReads).toBe(1)
      expect(toolbar.style.marginBottom).toBe('-44px')

      await act(async () => {
        useProductNavigationToolbarStore.setState({ phoneHeaderHidden: false })
      })
      expect(toolbar.style.marginBottom).toBe('')
    } finally {
      if (origDesc) {
        Object.defineProperty(HTMLElement.prototype, 'offsetHeight', origDesc)
      }
    }
  })
})

// @vitest-environment happy-dom
import { act, createElement } from 'react'
import { createRoot } from 'react-dom/client'
import { describe, expect, it } from 'vitest'
import { ChatComposerTextarea, resizeChatComposerTextarea } from './ChatComposer'
import { sameTabOutsideDraft } from '../../utils/chatTabDraftStability'
import type { ChatTab } from '../../stores/useChatStore'

function makeTrackedTextarea(initial: { height: string; clientHeight: number; scrollHeight: number; scrollTop?: number; parentHeight?: number }) {
  const parent = document.createElement('div')
  const textarea = document.createElement('textarea')
  parent.appendChild(textarea)
  document.body.appendChild(parent)

  const heightWrites: string[] = []
  const parentHeightsDuringAuto: string[] = []
  let heightValue = initial.height
  let scrollHeightValue = initial.scrollHeight
  let clientHeightValue = initial.clientHeight
  let scrollTopValue = initial.scrollTop ?? 0

  Object.defineProperty(parent, 'getBoundingClientRect', {
    value: () => ({ height: initial.parentHeight ?? clientHeightValue, width: 400, top: 0, left: 0, bottom: clientHeightValue, right: 400, x: 0, y: 0, toJSON: () => ({}) }),
  })
  Object.defineProperty(textarea, 'clientHeight', { get: () => clientHeightValue })
  Object.defineProperty(textarea, 'scrollHeight', { get: () => scrollHeightValue })
  Object.defineProperty(textarea, 'scrollTop', {
    get: () => scrollTopValue,
    set: (v: number) => { scrollTopValue = v },
  })
  Object.defineProperty(textarea.style, 'height', {
    configurable: true,
    get: () => heightValue,
    set: (v: string) => {
      heightValue = v
      heightWrites.push(v)
      if (v === 'auto') {
        parentHeightsDuringAuto.push(parent.style.height)
        scrollTopValue = 0
      }
    },
  })

  return {
    parent,
    textarea,
    heightWrites,
    parentHeightsDuringAuto,
    setMetrics(metrics: { clientHeight?: number; scrollHeight?: number }) {
      if (metrics.clientHeight !== undefined) clientHeightValue = metrics.clientHeight
      if (metrics.scrollHeight !== undefined) scrollHeightValue = metrics.scrollHeight
    },
    cleanup() { parent.remove() },
  }
}

describe('resizeChatComposerTextarea (#7023)', () => {
  it('skips height=auto and DOM writes when capped at 100px with overflowing multi-line content', () => {
    const tracked = makeTrackedTextarea({ height: '100px', clientHeight: 100, scrollHeight: 148, scrollTop: 42 })
    try {
      resizeChatComposerTextarea(tracked.textarea, true, { allowShrink: false })
      resizeChatComposerTextarea(tracked.textarea, true, { allowShrink: true })
      expect(tracked.heightWrites).toEqual([])
      expect(tracked.textarea.style.height).toBe('100px')
      expect(tracked.textarea.scrollTop).toBe(42)
    } finally {
      tracked.cleanup()
    }
  })

  it('grows directly without collapsing to auto when multi-line text wraps below the cap', () => {
    const tracked = makeTrackedTextarea({ height: '54px', clientHeight: 54, scrollHeight: 76 })
    try {
      resizeChatComposerTextarea(tracked.textarea, true, { allowShrink: false })
      expect(tracked.heightWrites).toEqual(['76px'])
      expect(tracked.textarea.style.height).toBe('76px')
    } finally {
      tracked.cleanup()
    }
  })

  it('skips re-measuring when typing forward on lines 2–4 without wrapping', () => {
    const tracked = makeTrackedTextarea({ height: '54px', clientHeight: 54, scrollHeight: 54 })
    try {
      resizeChatComposerTextarea(tracked.textarea, true, { allowShrink: false })
      expect(tracked.heightWrites).toEqual([])
    } finally {
      tracked.cleanup()
    }
  })

  it('locks parent wrapper height and restores scrollTop when shrinking', () => {
    const tracked = makeTrackedTextarea({ height: '100px', clientHeight: 100, scrollHeight: 68, scrollTop: 12, parentHeight: 100 })
    try {
      resizeChatComposerTextarea(tracked.textarea, true, { allowShrink: true })
      expect(tracked.heightWrites).toEqual(['auto', '68px'])
      expect(tracked.parentHeightsDuringAuto).toEqual(['100px'])
      expect(tracked.parent.style.height).toBe('')
      expect(tracked.parent.style.overflow).toBe('')
      expect(tracked.textarea.scrollTop).toBe(12)
    } finally {
      tracked.cleanup()
    }
  })
})

describe('sameTabOutsideDraft (#7023)', () => {
  const baseTab = {
    tabId: 'tab-1',
    name: 'Agent',
    sessionId: 'sess-1',
    isStreaming: true,
    isCompleted: false,
    hasRunningBgAgents: false,
    isSyntheticTurn: false,
    canSteer: true,
    hideToolCalls: false,
    viewMode: 'summary',
    createdAt: 1,
    lastViewedEventCount: 0,
    lastViewedEventCounts: { summary: 0, detailed: 0, debug: 0 },
    config: {
      inputText: 'hello',
      composerRevision: 1,
      fileContext: [],
      queuedMessages: [],
      selectedServers: [],
      selectedTools: [],
      enableContextSummarization: false,
      enableBrowserAccess: false,
      enableCamofoxHeadless: false,
      enableContextEditing: false,
      enableWorkspaceAccess: true,
      enableGitSync: false,
    },
  } as unknown as ChatTab

  it('treats inputText and composerRevision edits as equal so ChatArea skips keystroke re-renders', () => {
    const afterKeystroke: ChatTab = {
      ...baseTab,
      config: { ...baseTab.config, inputText: 'hello world', composerRevision: 2 },
    }
    expect(sameTabOutsideDraft(baseTab, afterKeystroke)).toBe(true)
  })

  it('detects non-draft tab and config changes', () => {
    expect(sameTabOutsideDraft(baseTab, { ...baseTab, isStreaming: false })).toBe(false)
    expect(sameTabOutsideDraft(baseTab, { ...baseTab, config: { ...baseTab.config, queuedMessages: ['next'] } })).toBe(false)
    expect(sameTabOutsideDraft(baseTab, { ...baseTab, config: { ...baseTab.config, planMode: true } })).toBe(false)
    expect(sameTabOutsideDraft(baseTab, undefined)).toBe(false)
  })
})

describe('ChatComposerTextarea theme hooks (#7199)', () => {
  it('omits data-theme-control and suppresses focus-visible outline so only the outer composer card shows focus', () => {
    Object.assign(globalThis, { IS_REACT_ACT_ENVIRONMENT: true })
    const host = document.createElement('div')
    document.body.appendChild(host)
    const root = createRoot(host)
    try {
      act(() => root.render(createElement(ChatComposerTextarea, { product: true })))
      const textarea = host.querySelector('textarea')
      expect(textarea).not.toBeNull()
      expect(textarea?.hasAttribute('data-theme-control')).toBe(false)
      expect(textarea?.className).toContain('focus-visible:!outline-none')
    } finally {
      act(() => root.unmount())
      host.remove()
    }
  })
})

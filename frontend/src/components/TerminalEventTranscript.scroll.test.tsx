// @vitest-environment happy-dom
import React, { act, useRef } from 'react'
import { createRoot } from 'react-dom/client'
import { afterEach, expect, it, vi } from 'vitest'
import type { VirtuosoHandle } from 'react-virtuoso'
import type { PollingEvent } from '../services/api-types'
import { TerminalEventTranscript } from './TerminalEventTranscript'
import { transcriptReadingState, followTranscriptLatest, type TranscriptReadingState } from './useTranscriptScroll'

const scroll = vi.hoisted(() => ({
  jump: vi.fn(),
  scrollerRef: vi.fn(),
  rows: [] as { key: string }[],
  scrollerRefs: [] as unknown[],
  rangeChangedRefs: [] as unknown[],
}))
vi.mock('react-virtuoso', () => ({
  Virtuoso: ({ data, scrollerRef, rangeChanged }: { data: { key: string }[]; scrollerRef?: unknown; rangeChanged?: unknown }) => {
    scroll.rows = data
    scroll.scrollerRefs.push(scrollerRef)
    scroll.rangeChangedRefs.push(rangeChanged)
    return <div />
  },
}))
vi.mock('./useTranscriptScroll', async original => ({
  ...await original<typeof import('./useTranscriptScroll')>(),
  useTranscriptScroll: () => ({ following: false, settled: true, scrollerRef: scroll.scrollerRef, layoutChanged: vi.fn(), heightChanged: vi.fn(), jumpToLatest: scroll.jump, jumpToKey: vi.fn(), preserveDisclosure: vi.fn(), preserveReadingPosition: vi.fn() }),
}))
// Rendering rich row bodies is independent of deciding whether history may scroll.
vi.mock('./events/EventDispatcher', () => ({ EventDispatcher: () => null }))
vi.mock('./ui/MarkdownRenderer', () => ({ ConversationMarkdownRenderer: () => null }))

const host = document.createElement('div')
const root = createRoot(host)
afterEach(() => {
  act(() => root.render(null))
  scroll.jump.mockClear()
  scroll.scrollerRef.mockClear()
  scroll.scrollerRefs = []
  scroll.rangeChangedRefs = []
})
const message = (id: string, sequence: number): PollingEvent => ({
  id, type: 'user_message', session_id: 'cached-chat', sequence,
  timestamp: '2026-11-14T04:00:00Z', data: { type: 'user_message', data: { content: id } },
} as PollingEvent)

// PLAT-746: reopening a cached chat refreshes its tail; a newly discovered
// historical user row must not be mistaken for the reader pressing Send.
it('keeps the reading position when cached history gains newer messages', async () => {
  const key = 'cached-chat-scroll-regression'
  const saved = transcriptReadingState(key)
  saved.following = false
  saved.deliberate = true
  saved.anchor = { key: 'previous-question', offset: 18 }
  const cached = [message('previous-question', 1)]
  await act(async () => root.render(<TerminalEventTranscript terminal={null} events={cached} scrollKey={key} />))
  expect(scroll.rows.some(row => row.key === 'previous-question')).toBe(true)
  await act(async () => root.render(<TerminalEventTranscript terminal={null} events={[...cached, message('unread-question', 2)]} scrollKey={key} />))
  expect(scroll.rows.some(row => row.key === 'unread-question')).toBe(true)
  expect(scroll.jump).not.toHaveBeenCalled()
  expect(saved.anchor).toEqual({ key: 'previous-question', offset: 18 })
  expect(saved.following).toBe(false)
})

it('still follows an explicit composer send only in its own conversation', async () => {
  const actual = await vi.importActual<typeof import('./useTranscriptScroll')>('./useTranscriptScroll')
  const saved: TranscriptReadingState = { following: false, deliberate: true, anchor: { key: 'old', offset: 18 }, disclosures: new Map() }
  function Reader() {
    const ref = useRef<VirtuosoHandle | null>(null)
    const view = actual.useTranscriptScroll(['old'], saved, ref, 'composer-chat')
    return <div data-following={String(view.following)} />
  }
  await act(async () => root.render(<Reader />))
  await act(async () => followTranscriptLatest('another-chat'))
  expect(host.firstElementChild?.getAttribute('data-following')).toBe('false')
  await act(async () => followTranscriptLatest('composer-chat'))
  expect(host.firstElementChild?.getAttribute('data-following')).toBe('true')
  expect(saved.anchor).toBeUndefined()
})

// PLAT-527: a chat opened before its history was loaded was drawn at the top
// and then jumped to the end in steps. It stays invisible until it rests there.
it('shows a newly opened transcript only once it rests at its starting position', async () => {
  const actual = await vi.importActual<typeof import('./useTranscriptScroll')>('./useTranscriptScroll')
  if (!('ResizeObserver' in window)) vi.stubGlobal('ResizeObserver', class { observe() {} disconnect() {} })
  const saved: TranscriptReadingState = { following: true, disclosures: new Map() }
  const scroller = document.createElement('div')
  let top = 0, height = 500
  Object.defineProperty(scroller, 'scrollTop', { get: () => top, set: (value: number) => { top = value } })
  Object.defineProperty(scroller, 'scrollHeight', { get: () => height })
  Object.defineProperty(scroller, 'clientHeight', { get: () => 500 })
  scroller.getBoundingClientRect = () => new DOMRect(0, 0, 480, 500)
  function Reader() {
    const ref = useRef<VirtuosoHandle | null>(null)
    const view = actual.useTranscriptScroll(['a', 'b'], saved, ref)
    const attach = view.scrollerRef
    return <div ref={() => attach(scroller)} data-positioned={String(view.positioned)} />
  }
  const wait = (ms: number) => act(async () => { await new Promise(resolve => setTimeout(resolve, ms)) })
  await act(async () => root.render(<Reader />))
  await wait(150)
  // No rows have been measured yet. An apparent bottom at 0 is not ready.
  expect(host.firstElementChild?.getAttribute('data-positioned')).toBe('false')
  height = 1500
  const row = document.createElement('div')
  row.dataset.transcriptKey = 'b'
  row.getBoundingClientRect = () => new DOMRect(0, 1200 - top, 480, 200)
  scroller.append(row)
  await wait(100)
  expect(host.firstElementChild?.getAttribute('data-positioned')).toBe('false')
  top = 1000
  await wait(150)
  expect(host.firstElementChild?.getAttribute('data-positioned')).toBe('true')
})

// #4255: raw scrollTo(bottom) must not fight Virtuoso's initialTopMostItemIndex
// while mounting, blank recovery must not be starved by streaming updates, and
// a timed-out blank reveal must kick scrollToIndex('LAST') immediately.
it('loads one earlier page on upward scroll, not opening, layout changes or an in-flight burst', async () => {
  const actual = await vi.importActual<typeof import('./useTranscriptScroll')>('./useTranscriptScroll')
  const saved: TranscriptReadingState = { following: true, disclosures: new Map() }
  const load = vi.fn()
  const keys = ['first']
  function Reader({ enabled }: { enabled: boolean }) {
    const ref = useRef<VirtuosoHandle | null>(null)
    const view = actual.useTranscriptScroll(keys, saved, ref, 'chat', enabled ? load : undefined)
    return <div ref={view.scrollerRef}><div data-transcript-key="first" /></div>
  }
  await act(async () => root.render(<Reader enabled />))
  const el = host.firstElementChild as HTMLElement
  Object.defineProperties(el, { scrollHeight: { value: 1400 }, clientHeight: { value: 400 } })
  el.firstElementChild!.getBoundingClientRect = () => new DOMRect(0, 0, 400, 100)
  const move = (top: number) => { el.scrollTop = top; el.dispatchEvent(new Event('scroll')) }
  const up = () => el.dispatchEvent(new WheelEvent('wheel', { deltaY: -100 }))
  await act(async () => { move(1000); await new Promise(resolve => setTimeout(resolve, 160)) })
  await act(async () => { move(10); move(500); up(); move(350) })
  expect(load).not.toHaveBeenCalled()
  await act(async () => { move(80); move(0); up() })
  expect(load).toHaveBeenCalledTimes(1)
  expect(saved.following).toBe(false)
  await act(async () => root.render(<Reader enabled={false} />))
  await act(async () => { up() })
  expect(load).toHaveBeenCalledTimes(1)
  await act(async () => root.render(<Reader enabled />))
  expect(load).toHaveBeenCalledTimes(1)
  await act(async () => { up() })
  expect(load).toHaveBeenCalledTimes(2)
})

it('does not interrupt initial positioning with scrollTo and recovers if reveal times out blank', async () => {
  const actual = await vi.importActual<typeof import('./useTranscriptScroll')>('./useTranscriptScroll')
  if (!('ResizeObserver' in window)) vi.stubGlobal('ResizeObserver', class { observe() {} disconnect() {} })
  const saved: TranscriptReadingState = { following: true, disclosures: new Map() }
  const scrollTo = vi.fn()
  const scrollToIndex = vi.fn()
  const scroller = document.createElement('div')
  let top = 0, height = 2000
  Object.defineProperty(scroller, 'scrollTop', { get: () => top, set: (value: number) => { top = value } })
  Object.defineProperty(scroller, 'scrollHeight', { get: () => height })
  Object.defineProperty(scroller, 'clientHeight', { get: () => 500 })
  scroller.getBoundingClientRect = () => new DOMRect(0, 0, 480, 500)
  let triggerLayout: (() => void) | null = null
  function Reader() {
    const ref = useRef<VirtuosoHandle | null>({ scrollTo, scrollToIndex } as unknown as VirtuosoHandle)
    const view = actual.useTranscriptScroll(['a', 'b'], saved, ref)
    triggerLayout = view.layoutChanged
    const attach = view.scrollerRef
    return <div ref={() => attach(scroller)} data-positioned={String(view.positioned)} />
  }
  const wait = (ms: number) => act(async () => { await new Promise(resolve => setTimeout(resolve, ms)) })
  await act(async () => root.render(<Reader />))
  await act(async () => triggerLayout?.())
  await wait(80)
  // Still positioning: raw scrollTo must not override Virtuoso's initialTopMostItemIndex.
  expect(host.firstElementChild?.getAttribute('data-positioned')).toBe('false')
  expect(scrollTo).not.toHaveBeenCalled()

  // Past the 600ms cap while still blank: reveal kicks scrollToIndex('LAST') and
  // suppresses raw scrollTo during the brief recovery grace window.
  await wait(600)
  expect(host.firstElementChild?.getAttribute('data-positioned')).toBe('true')
  expect(scrollToIndex).toHaveBeenCalledWith({ index: 'LAST', align: 'end', behavior: 'auto' })
  await act(async () => triggerLayout?.())
  await wait(40)
  expect(scrollTo).not.toHaveBeenCalled()

  // After the recovery grace window, streaming layout updates while still blank
  // must not starve the 350ms blankCheck recovery timer.
  scrollToIndex.mockClear()
  await wait(260)
  await act(async () => triggerLayout?.())
  await wait(120)
  await act(async () => triggerLayout?.())
  await wait(120)
  await act(async () => triggerLayout?.())
  await wait(180)
  expect(scrollToIndex).toHaveBeenCalledWith({ index: 'LAST', align: 'end', behavior: 'auto' })
})

it('pins scrollTop synchronously on heightChanged and uses scrollToIndex when more than a viewport away', async () => {
  const actual = await vi.importActual<typeof import('./useTranscriptScroll')>('./useTranscriptScroll')
  if (!('ResizeObserver' in window)) vi.stubGlobal('ResizeObserver', class { observe() {} disconnect() {} })
  const saved: TranscriptReadingState = { following: true, disclosures: new Map() }
  const scrollTo = vi.fn()
  const scrollToIndex = vi.fn()
  const scroller = document.createElement('div')
  let top = 1000, height = 1500
  Object.defineProperty(scroller, 'scrollTop', { get: () => top, set: (value: number) => { top = value } })
  Object.defineProperty(scroller, 'scrollHeight', { get: () => height })
  Object.defineProperty(scroller, 'clientHeight', { get: () => 500 })
  scroller.getBoundingClientRect = () => new DOMRect(0, 0, 480, 500)
  const row = document.createElement('div')
  row.dataset.transcriptKey = 'b'
  row.getBoundingClientRect = () => new DOMRect(0, 1200 - top, 480, 200)
  scroller.append(row)
  let triggerHeight: (() => void) | null = null
  function Reader() {
    const ref = useRef<VirtuosoHandle | null>({ scrollTo, scrollToIndex } as unknown as VirtuosoHandle)
    const view = actual.useTranscriptScroll(['a', 'b'], saved, ref)
    triggerHeight = view.heightChanged
    const attach = view.scrollerRef
    return <div ref={() => attach(scroller)} data-positioned={String(view.positioned)} />
  }
  const wait = (ms: number) => act(async () => { await new Promise(resolve => setTimeout(resolve, ms)) })
  await act(async () => root.render(<Reader />))
  await wait(150)
  expect(host.firstElementChild?.getAttribute('data-positioned')).toBe('true')

  // Small row/footer growth while following: pin scrollTop synchronously before
  // paint without queuing an async Virtuoso scrollTo.
  height = 1720
  await act(async () => triggerHeight?.())
  expect(top).toBe(1220)
  expect(scrollTo).not.toHaveBeenCalled()
  expect(scrollToIndex).not.toHaveBeenCalled()

  // Large jump (> 1 viewport away on an unmeasured large history): delegate to
  // scrollToIndex('LAST') instead of snapping raw scrollTop into blank space.
  height = 5000
  await act(async () => triggerHeight?.())
  expect(top).toBe(1220)
  expect(scrollToIndex).toHaveBeenCalledWith({ index: 'LAST', align: 'end', behavior: 'auto' })
})

// #7150: react-virtuoso puts scrollerRef in its scroll-listener useEffect deps;
// changing scrollerRef or rangeChanged on every event tore down and re-attached
// the scroller during running turns.
it('keeps Virtuoso scrollerRef and rangeChanged referentially stable as events arrive', async () => {
  const reply = (id: string, sequence: number): PollingEvent => ({
    id, type: 'agent_end', session_id: 'cached-chat', sequence,
    timestamp: '2026-11-14T04:01:00Z', data: { type: 'agent_end', data: { result: `Reply ${id}` } },
  } as PollingEvent)
  const initial: PollingEvent[] = [
    message('turn-1', 1), reply('r-1', 2),
    message('turn-2', 3), reply('r-2', 4),
    message('turn-3', 5), reply('r-3', 6),
    message('turn-4', 7),
  ]
  await act(async () => root.render(<TerminalEventTranscript searchable terminal={null} events={initial} scrollKey="stable-scroller-ref" />))
  const firstScrollerRef = scroll.scrollerRefs.at(-1)
  const firstRangeChanged = scroll.rangeChangedRefs.at(-1)
  expect(typeof firstScrollerRef).toBe('function')
  expect(typeof firstRangeChanged).toBe('function')

  await act(async () => root.render(<TerminalEventTranscript searchable terminal={null} events={[...initial, reply('r-4', 8), message('turn-5', 9)]} scrollKey="stable-scroller-ref" />))
  expect(scroll.scrollerRefs.at(-1)).toBe(firstScrollerRef)
  expect(scroll.rangeChangedRefs.at(-1)).toBe(firstRangeChanged)
})

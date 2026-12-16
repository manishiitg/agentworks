// @vitest-environment happy-dom
import React, { act } from 'react'
import { createRoot } from 'react-dom/client'
import { afterEach, describe, expect, it, vi } from 'vitest'
import {
  describeSafeTarget,
  FrontendPerfCollector,
  isPassiveHoverEvent,
  scrubAttributionName,
  scrubRoute,
  type FrontendPerfRecord,
} from './frontendPerfCore'
import {
  isFrontendPerfLogEnabled,
  PerfProfiler,
  startFrontendPerfLogger,
  stopFrontendPerfLoggerForTest,
} from './frontendPerf'

Object.assign(globalThis, { IS_REACT_ACT_ENVIRONMENT: true })

describe('frontendPerfCore', () => {
  afterEach(() => {
    vi.useRealTimers()
    vi.restoreAllMocks()
    vi.unstubAllEnvs()
    stopFrontendPerfLoggerForTest()
    delete window.electronAPI
  })

  it('aggregates React Profiler renders per area and resets each window (#7420)', () => {
    const batches: Array<ReadonlyArray<Record<string, unknown>>> = []
    let clock = 1000
    const collector = new FrontendPerfCollector({
      flushIntervalMs: 30_000,
      flush: entries => batches.push(entries),
      getRoute: () => '/work/proj-1?secret=token123#draft',
      nowIso: () => '2026-12-12T10:00:00.000Z',
      perfNow: () => clock,
    })

    collector.recordRender('chat_area', 'mount', 12.4, 20.0)
    collector.recordRender('chat_area', 'update', 4.2, 10.0)
    collector.recordRender('chat_area', 'nested-update', 28.6, 30.0)
    collector.recordRender('chat_input', 'update', 1.5, 3.0)

    clock = 31_000
    const drained = collector.flush(false)
    expect(batches).toHaveLength(1)

    const chatArea = drained.find(r => r.kind === 'render_window' && r.area === 'chat_area')
    expect(chatArea).toEqual({
      ts: '2026-12-12T10:00:00.000Z',
      kind: 'render_window',
      window_ms: 30_000,
      route: '/work/proj-1',
      area: 'chat_area',
      renders: 3,
      mounts: 1,
      updates: 1,
      nested_updates: 1,
      actual_ms_total: 45.2,
      actual_ms_p95: 28.6,
      actual_ms_max: 28.6,
      base_ms_total: 60,
    })

    const chatInput = drained.find(r => r.kind === 'render_window' && r.area === 'chat_input')
    expect(chatInput).toMatchObject({
      area: 'chat_input',
      renders: 1,
      updates: 1,
      actual_ms_total: 1.5,
    })

    // Next flush with no new renders emits no render_window rows.
    expect(collector.flush(false)).toEqual([])
  })

  it('scrubs routes, event targets, and long-task attribution so no PII or secrets leak', () => {
    expect(scrubRoute('http://127.0.0.1:51733/work/abc?token=supersecret#hash')).toBe('/work/abc')
    expect(scrubRoute('/auth/eyJhbGciOiJIUzI1NiIsInR5cCI6IkpXVCJ9_payload_secret')).toBe('/auth/{id}')
    expect(scrubAttributionName('https://example.com/secret/file.js?k=1')).toBe('script')
    expect(scrubAttributionName('self')).toBe('self')

    const btn = document.createElement('button')
    btn.textContent = 'Send private prompt text with secret API key'
    btn.setAttribute('aria-label', 'Private filename report.pdf')
    btn.setAttribute('data-perf-id', 'composer-send')
    expect(describeSafeTarget(btn)).toBe('button[data-perf-id=composer-send]')

    const textarea = document.createElement('textarea')
    textarea.value = 'User secret prompt content'
    textarea.setAttribute('role', 'textbox')
    textarea.setAttribute('title', 'Confidential chat title')
    expect(describeSafeTarget(textarea)).toBe('textarea[role=textbox]')

    const plainDiv = document.createElement('div')
    plainDiv.textContent = 'Sensitive chat message'
    expect(describeSafeTarget(plainDiv)).toBe('div')

    const collector = new FrontendPerfCollector({
      getRoute: () => '/work/proj-1?auth=topsecret',
      nowIso: () => '2026-12-12T10:00:00.000Z',
    })
    collector.recordLongTask(125.4, 'https://internal.local/chunk.js?token=abc')
    collector.recordLongTask(20, 'self') // below 50ms threshold -> ignored
    collector.recordSlowInteraction({
      eventType: 'click',
      target: btn,
      durationMs: 74.2,
      processingMs: 51.1,
      presentationDelayMs: 20.4,
    })
    collector.recordSlowInteraction({
      eventType: 'keydown',
      target: textarea,
      durationMs: 12, // below 40ms threshold -> ignored
    })
    for (const hoverEvent of [
      'pointerenter',
      'pointerleave',
      'pointerover',
      'pointerout',
      'mouseover',
      'mouseout',
      'dragover',
      'dragenter',
      'dragleave',
    ]) {
      expect(isPassiveHoverEvent(hoverEvent)).toBe(true)
      collector.recordSlowInteraction({
        eventType: hoverEvent,
        target: plainDiv,
        durationMs: 1200, // passive hover / continuous dragover -> ignored (#7593, #8513)
      })
    }
    expect(isPassiveHoverEvent('pointerdown')).toBe(false)
    expect(isPassiveHoverEvent('click')).toBe(false)
    expect(isPassiveHoverEvent('keydown')).toBe(false)
    expect(isPassiveHoverEvent('drop')).toBe(false)
    expect(isPassiveHoverEvent('dragstart')).toBe(false)
    expect(isPassiveHoverEvent('dragend')).toBe(false)

    collector.recordSlowInteraction({
      eventType: 'drop',
      target: btn,
      durationMs: 65.5,
      processingMs: 42.3,
      presentationDelayMs: 18.1,
    })

    const infoSpy = vi.spyOn(console, 'info').mockImplementation(() => {})
    const records = collector.drain(false)
    expect(infoSpy).toHaveBeenCalledWith(
      '[FRONTEND_PERF] event=filtered_passive_interactions count=9 route=/work/proj-1',
    )
    infoSpy.mockRestore()
    const serialized = JSON.stringify(records)
    expect(serialized).not.toContain('topsecret')
    expect(serialized).not.toContain('private prompt')
    expect(serialized).not.toContain('report.pdf')
    expect(serialized).not.toContain('token=abc')

    expect(records).toEqual([
      {
        ts: '2026-12-12T10:00:00.000Z',
        kind: 'longtask',
        route: '/work/proj-1',
        duration_ms: 125.4,
        attribution: 'script',
      },
      {
        ts: '2026-12-12T10:00:00.000Z',
        kind: 'slow_interaction',
        route: '/work/proj-1',
        event_type: 'click',
        target: 'button[data-perf-id=composer-send]',
        duration_ms: 74.2,
        processing_ms: 51.1,
        presentation_delay_ms: 20.4,
      },
      {
        ts: '2026-12-12T10:00:00.000Z',
        kind: 'slow_interaction',
        route: '/work/proj-1',
        event_type: 'drop',
        target: 'button[data-perf-id=composer-send]',
        duration_ms: 65.5,
        processing_ms: 42.3,
        presentation_delay_ms: 18.1,
      },
    ])
  })

  it('tracks rAF frame drops only while visible & focused and collects dom_heap snapshots', () => {
    let focused = true
    let visibility: DocumentVisibilityState = 'visible'
    vi.spyOn(document, 'hasFocus').mockImplementation(() => focused)
    vi.spyOn(document, 'visibilityState', 'get').mockImplementation(() => visibility)

    const rafQueue: Array<FrameRequestCallback> = []
    let nextRafId = 1
    const rafSpy = vi.spyOn(window, 'requestAnimationFrame').mockImplementation(cb => {
      rafQueue.push(cb)
      return nextRafId++
    })
    const cancelSpy = vi.spyOn(window, 'cancelAnimationFrame').mockImplementation(() => {
      rafQueue.length = 0
    })

    const flushed: FrontendPerfRecord[] = []
    const collector = new FrontendPerfCollector({
      flushIntervalMs: 0,
      flush: entries => flushed.push(...(entries as unknown as FrontendPerfRecord[])),
      nowIso: () => '2026-12-12T10:00:00.000Z',
    })
    const stop = collector.start()

    try {
      expect(rafSpy).toHaveBeenCalledTimes(1)
      // Simulate frames: 0 -> 16ms (ok) -> 60ms (+44ms >32) -> 185ms (+125ms >100)
      rafQueue.shift()?.(100)
      rafQueue.shift()?.(116)
      rafQueue.shift()?.(160)
      rafQueue.shift()?.(285)

      // Blur stops rAF loop completely so idle CPU stays near 0.
      focused = false
      window.dispatchEvent(new Event('blur'))
      expect(cancelSpy).toHaveBeenCalledTimes(1)
      expect(rafQueue).toHaveLength(0)

      // Re-focusing resets lastFrameTs so the long idle gap is not logged as jank.
      focused = true
      visibility = 'visible'
      window.dispatchEvent(new Event('focus'))
      expect(rafQueue).toHaveLength(1)
      rafQueue.shift()?.(50_000)
      rafQueue.shift()?.(50_016)

      collector.flush(true)
      const frameRec = flushed.find(r => r.kind === 'frame_jank')
      expect(frameRec).toMatchObject({
        kind: 'frame_jank',
        frames_total: 4,
        frames_gt_32ms: 2,
        frames_gt_100ms: 1,
        max_gap_ms: 125,
      })

      const domRec = flushed.find(r => r.kind === 'dom_heap')
      expect(domRec).toMatchObject({
        kind: 'dom_heap',
        visible: true,
        focused: true,
      })
      expect(domRec && domRec.kind === 'dom_heap' ? domRec.dom_nodes : 0).toBeGreaterThan(0)
    } finally {
      stop()
    }
  })

  it('stays completely off when VITE_FRONTEND_PERF_LOG is unset and activates when set to 1', async () => {
    const flushMock = vi.fn()
    window.electronAPI = { flushFrontendPerf: flushMock }

    // Default (unset): strictly off.
    vi.stubEnv('VITE_FRONTEND_PERF_LOG', '')
    expect(isFrontendPerfLogEnabled()).toBe(false)

    const rafSpy = vi.spyOn(window, 'requestAnimationFrame')
    const stopOff = startFrontendPerfLogger()
    expect(rafSpy).not.toHaveBeenCalled()

    const host = document.createElement('div')
    const root = createRoot(host)
    try {
      await act(async () => {
        root.render(
          <PerfProfiler id="chat_area">
            <span data-testid="child">hello</span>
          </PerfProfiler>,
        )
      })
      expect(host.querySelector('[data-testid="child"]')?.textContent).toBe('hello')
      stopOff()
      expect(flushMock).not.toHaveBeenCalled()

      // Enabled in dev when VITE_FRONTEND_PERF_LOG=1: flushes on pagehide.
      vi.stubEnv('VITE_FRONTEND_PERF_LOG', '1')
      expect(isFrontendPerfLogEnabled()).toBe(true)
      const stopOn = startFrontendPerfLogger()
      await act(async () => {
        root.render(
          <PerfProfiler id="chat_area">
            <span data-testid="child">updated</span>
          </PerfProfiler>,
        )
      })
      window.dispatchEvent(new Event('pagehide'))
      stopOn()

      expect(flushMock).toHaveBeenCalledTimes(1)
      const records = flushMock.mock.calls[0][0] as Array<Record<string, unknown>>
      expect(records.some(r => r.kind === 'render_window' && r.area === 'chat_area')).toBe(true)
      expect(records.some(r => r.kind === 'dom_heap')).toBe(true)
    } finally {
      await act(async () => root.unmount())
    }
  })
})

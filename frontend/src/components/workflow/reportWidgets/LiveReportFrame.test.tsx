// @vitest-environment happy-dom
import { act } from 'react'
import { createRoot } from 'react-dom/client'
import { expect, it, vi } from 'vitest'

// The sandboxed page itself is the only stand-in: what it answers, and when it says it has drawn.
const page = vi.hoisted(() => ({ inUse: false, settle: undefined as (() => void) | undefined }))
vi.mock('./HtmlWidgetFrame', async () => {
  const { useEffect } = await import('react')
  return { HtmlReportFrame: ({ html, onFrame, onSettled }: { html: string; onFrame: (frame: unknown) => void; onSettled?: () => void }) => {
    useEffect(() => { onFrame({ request: async () => ({ inUse: page.inUse }) }); return () => onFrame(null) }, [])
    useEffect(() => { if (onSettled) page.settle = onSettled })
    return <p>{html}</p>
  } }
})
import { LiveReportFrame } from './LiveReportFrame'

// #7153: an open page kept showing the old version, and a refresh blanked it.
it('keeps the open version until the new one is drawn, and only offers it to someone using the page', async () => {
  const container = document.createElement('div')
  const root = createRoot(container)
  const show = (html: string) => act(async () => { root.render(<LiveReportFrame html={html} title="Plan" className="" />) })
  const open = () => container.querySelector('div:not([aria-hidden]) > p')?.textContent
  try {
    await show('one')
    await show('two')
    expect(open()).toBe('one')
    await act(async () => page.settle?.())
    expect(open()).toBe('two')

    page.inUse = true
    await show('three')
    expect(container.querySelectorAll('p')).toHaveLength(1)
    expect(open()).toBe('two')
    await act(async () => container.querySelector('button')?.click())
    await act(async () => page.settle?.())
    expect(open()).toBe('three')
    expect(container.querySelector('button')).toBeNull()
  } finally {
    act(() => root.unmount())
  }
})

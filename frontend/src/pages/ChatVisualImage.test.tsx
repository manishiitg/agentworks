// @vitest-environment happy-dom
import { act } from 'react'
import { createRoot } from 'react-dom/client'
import { afterEach, expect, it, vi } from 'vitest'
import ChatVisualImage from './ChatVisualImage'

const host = document.createElement('div')
document.body.append(host)
const root = createRoot(host)
afterEach(() => act(() => root.render(null)))

// The fragment the server writes for this chart (chat_visual_tool_test.go pins the same string), including non-ASCII text.
const serverLink = '/render/chat-visual#eyJjaGFydCI6eyJkYXRhIjpbeyJsYWJlbCI6Ik1vbiIsInZhbHVlIjoxMn1dLCJzdHlsZSI6ImJhciIsInRpdGxlIjoiQ2Fmw6kg4oaSIHZpc2l0cyJ9fQ'

it('draws the visual from the server link and marks the page ready for a screenshot (#4984)', async () => {
  window.history.replaceState(null, '', serverLink)
  await act(async () => root.render(<ChatVisualImage />))
  await vi.waitFor(() => expect(document.documentElement.dataset.chatVisualReady).toBe('true'), { timeout: 5000 })
  expect(host.querySelector('[data-chat-element="chart"]')?.textContent).toContain('Café → visits')
  expect(document.documentElement.classList.contains('dark')).toBe(false)
})

it('reports an unreadable link instead of a blank picture', async () => {
  window.history.replaceState(null, '', '/render/chat-visual#not*valid')
  await act(async () => root.render(<ChatVisualImage />))
  expect(document.documentElement.dataset.chatVisualReady).toBe('error')
  expect(host.querySelector('[role="alert"]')?.textContent).toContain('incomplete')
})

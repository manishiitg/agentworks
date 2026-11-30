// @vitest-environment happy-dom
import { act } from 'react'
import { createRoot } from 'react-dom/client'
import { afterEach, expect, it, vi } from 'vitest'
import ChatVisualImage from './ChatVisualImage'

const host = document.createElement('div')
document.body.append(host)
const root = createRoot(host)
afterEach(() => act(() => root.render(null)))

// {visual, theme} as chat_visual_tool.go writes it: a chart with non-ASCII text and a dark look with its own background.
const serverLink = '/render/chat-visual#eyJ2aXN1YWwiOnsiY2hhcnQiOnsiZGF0YSI6W3sibGFiZWwiOiJNb24iLCJ2YWx1ZSI6MTJ9XSwic3R5bGUiOiJiYXIiLCJ0aXRsZSI6IkNhZsOpIOKGkiB2aXNpdHMifX0sInRoZW1lIjp7Im5hbWUiOiJOaWdodCIsIm1vZGUiOiJkYXJrIiwiaW50ZXJmYWNlX2ZvbnQiOiJzeXN0ZW0iLCJjb2RlX2ZvbnQiOiJzeXN0ZW0tbW9ubyIsImludGVyZmFjZV9zaXplIjoxNCwiY29kZV9zaXplIjoxMiwiY29sb3JzIjp7ImRhcmsiOnsiYmFja2dyb3VuZCI6IiMxMDIwMzAifX0sImNzcyI6IiJ9fQ'

it('draws the visual in the person\'s look and marks the page ready for a screenshot (#4984)', async () => {
  window.history.replaceState(null, '', serverLink)
  await act(async () => root.render(<ChatVisualImage />))
  await vi.waitFor(() => expect(document.documentElement.dataset.chatVisualReady).toBe('true'), { timeout: 5000 })
  expect(host.querySelector('[data-chat-element="chart"]')?.textContent).toContain('Café → visits')
  expect(document.documentElement.classList.contains('dark')).toBe(true)
  expect(document.documentElement.style.getPropertyValue('--background')).not.toBe('')
})

it('reports an unreadable link instead of a blank picture', async () => {
  window.history.replaceState(null, '', '/render/chat-visual#not*valid')
  await act(async () => root.render(<ChatVisualImage />))
  expect(document.documentElement.dataset.chatVisualReady).toBe('error')
  expect(host.querySelector('[role="alert"]')?.textContent).toContain('incomplete')
})

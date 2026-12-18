// @vitest-environment happy-dom
import React, { act } from 'react'
import { createRoot } from 'react-dom/client'
import { beforeEach, expect, it, vi } from 'vitest'
import { AgentMessageIdentity, clearAgentMessageIdentityCache } from './AgentMessageIdentity'

const { get } = vi.hoisted(() => ({ get: vi.fn() }))
vi.mock('../services/api', () => ({ default: { get } }))
beforeEach(() => {
  get.mockReset()
  clearAgentMessageIdentityCache()
})
Object.assign(globalThis, { IS_REACT_ACT_ENVIRONMENT: true })

// The row must never use its raw address/transport as a visible name; resolving
// again when the chat is shown picks up a renamed agent without sending to it.
it('shows current server names and keeps raw addresses in the tooltip', async () => {
  get.mockResolvedValueOnce({ data: { label: 'Example Person · Reviewer', address: 'agent:app-opaque' } })
    .mockResolvedValueOnce({ data: { label: 'Example Person · Updated reviewer', address: 'agent:app-opaque' } })
  const host = document.createElement('div'), root = createRoot(host)
  try {
    await act(async () => root.render(<AgentMessageIdentity inboxID="inbox-example" messageID="message" sent />))
    expect(host.querySelector('.truncate')?.textContent).toBe('You → Reviewer')
    expect(host.textContent).not.toContain('app-opaque')
    await act(async () => { window.dispatchEvent(new Event('focus')) })
    expect(host.querySelector('.truncate')?.textContent).toBe('You → Updated reviewer')
    expect(host.querySelector('[title="agent:app-opaque"]')).not.toBeNull()
    // The person is the photo (name on hover), not written out (#8880).
    expect(host.querySelector('[title="Example Person"]')).not.toBeNull()
    expect(get).toHaveBeenCalledTimes(2)
  } finally { await act(async () => root.unmount()) }
})

// A teammate's chat watched from another computer: the lookup can't answer there, so the row shows the sender name
// the server stamped on the message, not "Person · Agent".
it('shows the delivered sender name when the lookup cannot answer', async () => {
  get.mockRejectedValueOnce(new Error('not found'))
  const host = document.createElement('div'), root = createRoot(host)
  try {
    await act(async () => root.render(<AgentMessageIdentity inboxID="inbox-example" messageID="message" fallback="Example Person" />))
    expect(host.querySelector('.truncate')?.textContent).toBe('Example Person')
  } finally { await act(async () => root.unmount()) }
})

it('deduplicates concurrent mounts, reuses cache on remount, and coalesces focus refresh', async () => {
  get
    .mockResolvedValueOnce({ data: { label: 'Example Person · Perf', address: 'agent:perf' } })
    .mockResolvedValueOnce({ data: { label: 'Example Person · Perf v2', address: 'agent:perf' } })
  const host = document.createElement('div'), root = createRoot(host)
  try {
    await act(async () => root.render(
      <>
        <AgentMessageIdentity inboxID="inbox-shared" messageID="m1" />
        <AgentMessageIdentity inboxID="inbox-shared" messageID="m1" />
        <AgentMessageIdentity inboxID="inbox-shared" messageID="m1" />
      </>,
    ))
    expect(get).toHaveBeenCalledTimes(1)
    expect(Array.from(host.querySelectorAll('.truncate')).map((n) => n.textContent)).toEqual([
      'Perf',
      'Perf',
      'Perf',
    ])

    // Unmount and remount within TTL should hit cache with zero extra requests.
    await act(async () => root.render(<></>))
    await act(async () => root.render(
      <>
        <AgentMessageIdentity inboxID="inbox-shared" messageID="m1" />
        <AgentMessageIdentity inboxID="inbox-shared" messageID="m1" />
      </>,
    ))
    expect(get).toHaveBeenCalledTimes(1)

    // Focus refreshes the shared key once and updates all mounted bubbles.
    await act(async () => { window.dispatchEvent(new Event('focus')) })
    expect(get).toHaveBeenCalledTimes(2)
    expect(Array.from(host.querySelectorAll('.truncate')).map((n) => n.textContent)).toEqual([
      'Perf v2',
      'Perf v2',
    ])
  } finally { await act(async () => root.unmount()) }
})

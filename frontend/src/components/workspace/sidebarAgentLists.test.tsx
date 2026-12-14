// @vitest-environment happy-dom
import { act } from 'react'
import { createRoot } from 'react-dom/client'
import { expect, it, vi } from 'vitest'
import { admitted, reading, unavailable, SidebarListNotice } from './sidebarData'
import { sidebarAgentLists } from './sidebarAgentLists'

vi.mock('../../services/clientEvents', () => ({ reportClientEvent: vi.fn() }))

it('shows a retry beside own agents on first Team failure and drops teammates on a bad request', async () => {
  const host = document.createElement('div')
  const root = createRoot(host)
  const retry = vi.fn()
  const own = admitted([{ conversation_key: 'mine' }])
  const team = admitted([{ conversation_key: 'theirs' }])
  const first = sidebarAgentLists(own, unavailable(reading<{conversation_key: string}>(), { status: 503 }))
  try {
    await act(async () => root.render(<>
      {first.chats.map(row => <span key={row.conversation_key}>{row.conversation_key}</span>)}
      <SidebarListNotice lists={first.lists} retry={retry} />
    </>))
    expect(host.textContent).toContain('mine')
    host.querySelector<HTMLButtonElement>('[role="alert"] button')!.click()
    expect(retry).toHaveBeenCalledOnce()
    expect(sidebarAgentLists(own, unavailable(team, { status: 503 })).chats).toEqual([...own.rows, ...team.rows])
    expect(sidebarAgentLists(own, unavailable(team, { status: 400 })).chats).toEqual(own.rows)
    expect(sidebarAgentLists(own, unavailable(team, { status: 403 })).chats).toEqual(own.rows)
  } finally {
    await act(async () => root.unmount())
  }
})

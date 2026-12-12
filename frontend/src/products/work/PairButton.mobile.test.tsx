// @vitest-environment happy-dom
import React, { act } from 'react'
import { createRoot } from 'react-dom/client'
import { afterEach, describe, expect, it, vi } from 'vitest'

vi.mock('../../components/ui/Avatar', () => ({
  Avatar: ({ name }: { name: string }) => <span>{name}</span>,
}))
vi.mock('../../stores/useChatStore', () => ({
  useChatStore: { getState: () => ({ addToast: vi.fn() }) },
}))
vi.mock('./MacSharedAgents', () => ({
  openCrewAccess: vi.fn(),
}))
vi.mock('./teamApi', () => ({
  crewPairManage: vi.fn().mockResolvedValue({}),
  crewPairRequest: vi.fn().mockResolvedValue({}),
  teamAgentForTab: vi.fn(),
  teamError: (e: unknown) => String(e),
  useTeamTab: () => ({}),
}))

import { crewPairManage } from './teamApi'
import { ChatShareButton } from './PairButton'

Object.assign(globalThis, { IS_REACT_ACT_ENVIRONMENT: true })

afterEach(() => {
  vi.clearAllMocks()
})

describe('ChatShareButton on phones (#6909)', () => {
  it.each([
    ['Invite someone', 'Send invite', 'view'],
    ['Pair with someone', 'Allow pairing', 'participate'],
  ])('keeps %s scoped to one teammate and requires an explicit send', async (action, confirm, level) => {
    const host = document.createElement('div')
    document.body.appendChild(host)
    const root = createRoot(host)
    try {
      await act(async () => {
        root.render(
          <ChatShareButton
            projectId="proj-1"
            agent={{ id: 'agent-1', key: 'agent-1', name: 'Builder', mine: true, in_team: true, chat_access: level === 'participate' ? { '*': 'view' } : {} } as never}
            state={{ target: { project: 'proj-1', connection: 'local' }, error: '', view: {team:{on:true}, people:[
              { user_id: 'u1', name: 'Alex Chen', active: true },
              { user_id: 'me', name: 'Owner', you: true },
            ]} as never }}
          />,
        )
      })

      const btn = host.querySelector('[data-testid="chat-share-button"]') as HTMLButtonElement | null
      expect(btn).toBeTruthy()
      expect(btn!.getAttribute('aria-label')).toBe(level === 'view' ? 'Share this chat' : 'Manage chat access')

      await act(async () => {
        btn!.click()
      })

      const box = document.querySelector<HTMLElement>('[role="dialog"][aria-label="Chat access"]')!
      const click = async (label: string) => {
        const button = [...box.querySelectorAll('button')].find(b => b.textContent === label || b.getAttribute('aria-label') === label)!
        await act(async () => { button.click() })
      }
      expect(box.querySelector('input')).toBeNull()
      await click(action)
      expect(box.querySelector('[aria-label="Owner"]')).toBeNull()
      if (level === 'participate') expect(box.querySelector('[aria-label="Everyone on the Team"]')).toBeNull()
      await click('Alex Chen')
      expect(crewPairManage).not.toHaveBeenCalled()
      await click(confirm)
      expect(crewPairManage).toHaveBeenCalledWith({project:'proj-1',connection:'local'}, {agent_id:'agent-1',action:level,scope:'chosen',people:['u1']})
      expect(box.isConnected).toBe(false)
    } finally {
      await act(async () => root.unmount())
      host.remove()
    }
  })
})

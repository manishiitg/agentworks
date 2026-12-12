// @vitest-environment happy-dom
import React, { act } from 'react'
import { createRoot } from 'react-dom/client'
import { afterEach, describe, expect, it, vi } from 'vitest'

const mocks = vi.hoisted(() => ({
  phone: true,
}))

vi.mock('../../hooks/useMobileViewport', () => ({
  useMobileViewport: () => mocks.phone,
}))
vi.mock('../../components/ui/Avatar', () => ({
  Avatar: ({ name }: { name: string }) => <span>{name}</span>,
}))
vi.mock('../../components/chat/agentForkApi', () => ({
  actOnAgentFork: vi.fn(),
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
  mocks.phone = true
  vi.clearAllMocks()
})

describe('ChatShareButton on phones (#6909)', () => {
  it('opens from the header and defaults an individual invitation to view', async () => {
    const host = document.createElement('div')
    document.body.appendChild(host)
    const root = createRoot(host)
    try {
      await act(async () => {
        root.render(
          <ChatShareButton
            projectId="proj-1"
            agent={{ id: 'agent-1', key: 'agent-1', name: 'Builder', mine: true, in_team: true } as never}
            state={{ target: { project: 'proj-1', connection: 'local' }, error: '', view: {team:{on:true}, people:[
              { user_id: 'u1', name: 'Alex Chen', active: true },
              { user_id: 'me', name: 'Owner', you: true },
            ]} as never }}
          />,
        )
      })

      const btn = host.querySelector('[data-testid="chat-share-button"]') as HTMLButtonElement | null
      expect(btn).toBeTruthy()
      expect(btn!.getAttribute('aria-label')).toBe('Share this chat')

      await act(async () => {
        btn!.click()
      })

      const sheet = document.body.querySelector('[data-testid="mobile-share-sheet"]')
      expect(sheet).toBeTruthy()
      expect(sheet!.closest('[data-mobile-sheet]')).not.toBeNull()
      expect(sheet!.textContent).toContain('Everyone on the Team')
      const who = sheet!.querySelector<HTMLSelectElement>('[aria-label="Invite to this chat"]')!
      expect(who.value).toBe('')
      await act(async () => { who.value='u1'; who.dispatchEvent(new Event('change',{bubbles:true})) })
      await act(async () => [...sheet!.querySelectorAll('button')].find(b => b.textContent === 'Send invite')!.click())
      expect(crewPairManage).toHaveBeenCalledWith({project:'proj-1',connection:'local'}, {agent_id:'agent-1',action:'view',scope:'chosen',people:['u1']})
      expect(document.body.querySelector('[data-mobile-sheet]')).toBeNull()
    } finally {
      await act(async () => root.unmount())
      host.remove()
    }
  })
})

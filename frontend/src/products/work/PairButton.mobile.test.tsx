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

import { OwnerPairButton } from './PairButton'

Object.assign(globalThis, { IS_REACT_ACT_ENVIRONMENT: true })

afterEach(() => {
  mocks.phone = true
  vi.clearAllMocks()
})

describe('OwnerPairButton on phones (#6909)', () => {
  it('renders the composer Pair pill and opens a full-width mobile bottom sheet on phones', async () => {
    const host = document.createElement('div')
    document.body.appendChild(host)
    const root = createRoot(host)
    try {
      await act(async () => {
        root.render(
          <OwnerPairButton
            target={{ project: 'proj-1', connection: 'local' }}
            projectId="proj-1"
            agent={{ id: 'agent-1', key: 'agent-1', name: 'Builder', mine: true, in_team: true } as never}
            people={[
              { user_id: 'u1', name: 'Alex Chen', active: true },
              { user_id: 'me', name: 'Owner', you: true },
            ] as never}
            teamOn
            variant="composer"
            placement="top"
          />,
        )
      })

      const btn = host.querySelector('[data-testid="chat-pair-button"]') as HTMLButtonElement | null
      expect(btn).toBeTruthy()
      expect(btn!.textContent).toContain('Share chat')

      await act(async () => {
        btn!.click()
      })

      const sheet = document.body.querySelector('[data-testid="mobile-pair-sheet"]')
      expect(sheet).toBeTruthy()
      expect(sheet!.closest('[data-mobile-sheet]')).not.toBeNull()
      expect(sheet!.textContent).toContain('Everyone on the Team')
      expect(sheet!.textContent).toContain('Alex Chen')
    } finally {
      await act(async () => root.unmount())
      host.remove()
    }
  })
})

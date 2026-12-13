// @vitest-environment happy-dom
import React, { act } from 'react'
import { createRoot } from 'react-dom/client'
import { expect, it, vi } from 'vitest'
import { TeamSharedPlugins } from './TeamSharedPlugins'
import { skillsApi } from '../../api/skills'
import { teamRequest } from './teamApi'
import { fillOwnTabDraft } from '../../utils/agentPurposeDraft'

vi.mock('./teamApi', () => ({ teamRequest: vi.fn() }))
vi.mock('../../api/skills', () => ({ skillsApi: { packages: vi.fn() } }))
vi.mock('../../stores/useChatStore', () => ({ useChatStore: { getState: () => ({ activeTabId: 'current' }) } }))
vi.mock('../../utils/agentPurposeDraft', () => ({
  ownWritableTabs: () => [{ tabId: 'other' }, { tabId: 'current' }],
  fillOwnTabDraft: vi.fn(() => true),
}))

it('rechecks a Team share before drafting in the current chat and drops a revoked share', async () => {
  Object.assign(globalThis, { IS_REACT_ACT_ENVIRONMENT: true })
  const host = document.createElement('div')
  const root = createRoot(host)
  const plugins = [{ id: 'company:guide', digest: 'abc', name: 'Guide' }]
  vi.mocked(teamRequest).mockResolvedValue({ plugins })
  await act(async () => root.render(<TeamSharedPlugins projectId="local" target={{ project: 'team' }} setup />))
  expect(fillOwnTabDraft).not.toHaveBeenCalled()
  await act(async () => host.querySelector('button')!.click())
  expect(fillOwnTabDraft).toHaveBeenCalledWith('current', expect.stringContaining('company:guide'))
  vi.mocked(teamRequest).mockResolvedValue({ plugins: [] })
  await act(async () => host.querySelector('button')!.click())
  expect(fillOwnTabDraft).toHaveBeenCalledTimes(1)
  expect(host.textContent).not.toContain('Guide')
  vi.mocked(teamRequest).mockResolvedValue({plugins:[{id:'company-plugin:guide',digest:'abc',name:'Bundle'}]})
  vi.mocked(skillsApi.packages).mockResolvedValue({plugins:[{id:'company:guide',digest:'abc',name:'Guide',state:'available'}]} as Awaited<ReturnType<typeof skillsApi.packages>>)
  await act(async () => root.render(<TeamSharedPlugins projectId="local" workspacePath="Crew/local" target={{project:'team'}} setup />))
  expect(host.textContent).toContain('Update AgentWorks')
  expect(host.textContent).not.toContain('Install in chat')
  await act(async () => root.unmount())
})

vi.mock('./terminalConversationSelection',()=>({currentConversationOverlay:()=>undefined,useShownTerminalConversation:()=>undefined}))

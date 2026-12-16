// @vitest-environment happy-dom
import { act, type ComponentProps } from 'react'
import { createRoot } from 'react-dom/client'
import { expect, it, vi } from 'vitest'
import { CoOwnerWelcome } from './CoOwnerWelcome'
import { teamRequest } from './teamApi'
import { workspaceGitApi } from '../../services/workspaceGit'
import { openTeammateAgent } from './openTeammateAgent'

vi.mock('./teamApi', () => ({ teamRequest: vi.fn(), teamFailure: (error: unknown) => error }))
vi.mock('../../services/workspaceGit', () => ({ workspaceGitApi: { status: vi.fn() } }))
vi.mock('./openTeammateAgent', () => ({ openTeammateAgent: vi.fn() }))

it('guides one co-owner once, reopens on demand, and never starts a chat just for visiting', async () => {
  Object.assign(globalThis, { IS_REACT_ACT_ENVIRONMENT: true })
  const host = document.createElement('div')
  const root = createRoot(host)
  const personal = vi.fn()
  const peer = { tab_owner_id: 'owner', conversation_key: 'p:chat:fork-other', worker: true, forked_from: 'p:chat:source', name: 'Reports', can_write: false }
  const mine = { conversation_key: 'p:chat:mine', name: 'My helper', can_write: true, is_default_agent: true }
  const props = {
    project: { id: 'p', workspacePath: 'Crew/p', selectedServers: [] }, name: 'Example',
    target: { project: 'p' }, view: { team: { owner_id: 'owner' }, co_owner_read_ids: ['owner'], agents: [] },
    loaded: true, listed: [peer, mine], onPersonalChat: personal, storageKey: 'first'
  } as unknown as ComponentProps<typeof CoOwnerWelcome>
  const render = (key: string) => act(async () => root.render(<CoOwnerWelcome key={key} {...props} storageKey={key} />))
  const click = (label: string) => act(async () => {
    const buttons = [...host.querySelectorAll('button'), ...document.querySelectorAll('dialog button')]
    buttons.find(b => b.textContent?.includes(label))!.dispatchEvent(new MouseEvent('click', { bubbles: true }))
  })
  const dialog = () => document.querySelector('dialog')
  vi.mocked(teamRequest).mockResolvedValue({ enabled: true, owner: 'Owner', author: 'Builder', github: null, schedules: null })
  vi.mocked(workspaceGitApi.status).mockResolvedValue([])
  try {
    await render('first')
    expect(dialog()?.textContent).toContain('You can read this chat')
    expect(dialog()?.textContent).toContain('Couldn’t check schedules')
    expect(personal).not.toHaveBeenCalled()
    await click('Open project')
    expect(dialog()).toBeNull()
    await act(async () => root.render(null))
    await render('first')
    expect(dialog()).toBeNull()
    expect(workspaceGitApi.status).toHaveBeenCalledTimes(1)
    await click('Co-owner')
    await click('Resume my chat')
    expect(personal).toHaveBeenCalledWith(mine)
    await render('second')
    await click('Reports')
    expect(openTeammateAgent).toHaveBeenCalledWith('p', peer.conversation_key, 'owner')
    expect(dialog()).toBeNull()
    vi.mocked(teamRequest).mockRejectedValueOnce({ status: 403 })
    await click('Co-owner')
    expect(host.textContent).toBe('')
    expect(dialog()).toBeNull()
  } finally {
    await act(async () => root.unmount())
    localStorage.removeItem('first')
    localStorage.removeItem('second')
  }
})

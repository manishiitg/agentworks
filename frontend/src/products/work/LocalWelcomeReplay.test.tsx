// @vitest-environment happy-dom
import { act } from 'react'
import { createRoot } from 'react-dom/client'
import { expect, it, vi } from 'vitest'
import LocalWelcomeReplay from './LocalWelcomeReplay'
import { teamRequest } from './teamApi'
import { workspaceGitApi } from '../../services/workspaceGit'
import { openTeammateAgent } from './openTeammateAgent'

vi.mock('./teamApi', () => ({ teamRequest: vi.fn() }))
vi.mock('../../services/workspaceGit', () => ({ workspaceGitApi: { status: vi.fn() } }))
vi.mock('./openTeammateAgent', () => ({ openTeammateAgent: vi.fn() }))
vi.mock('../../stores/useChatStore', () => ({ useChatStore: {} }))
vi.mock('../../utils/agentPurposeDraft', () => ({ sendToOpenChat: vi.fn() }))

it('replays both first visits with no account, chat, Git or first-visit state changes', async () => {
  Object.assign(globalThis, { IS_REACT_ACT_ENVIRONMENT: true })
  const root = createRoot(document.body.appendChild(document.createElement('div')))
  const click = (label: string) => act(async () => {
    const button = Array.from(document.querySelectorAll('button')).find(b =>
      b.getAttribute('aria-label') === label || b.textContent?.includes(label))
    expect(button).toBeDefined()
    button!.click()
  })
  const content = () => document.querySelector('dialog')?.textContent
  const before = localStorage.length
  try {
    await act(async () => root.render(<LocalWelcomeReplay />))
    await click('Try Team welcome')
    expect(content()).toContain('Nothing is sent or saved')
    expect(content()).toContain('Alex invited you')
    expect(content()).toContain('Project files are ready')
    expect(content()).toContain('Slack isn’t connected')
    expect(content()).not.toMatch(/Agents to meet|Ask through your agent|Read and reply|Release review/)
    expect(content()).not.toContain('Example reply')
    await click('Start with my agent')
    expect(content()).toContain('Two tasks still need an owner')
    await click('Hide example reply')
    expect(content()).not.toContain('Two tasks still need an owner')
    await click('Start with my agent')
    await click('Close welcome')
    await click('Try Team welcome')
    expect(content()).not.toContain('Example reply')
    await click('Close welcome')
    await click('Try co-owner welcome')
    expect(content()).toContain('You both edit the same files')
    expect(content()).toContain('Read only: 1 · Read and reply: 1')
    await click('Release review')
    expect(content()).toContain('would open for reading only')
    await click('Open project')
    await click('Try co-owner welcome')
    expect(content()).not.toContain('would open for reading only')
    await click('Close welcome')
    expect(document.querySelector('[aria-label="Try onboarding"]')?.textContent).not.toContain('Try Team changes')
    await click('Hide previews until reload')
    expect(document.querySelector('[aria-label="Try Team welcome"]')).toBeNull()
    expect(teamRequest).not.toHaveBeenCalled()
    expect(workspaceGitApi.status).not.toHaveBeenCalled()
    expect(openTeammateAgent).not.toHaveBeenCalled()
    expect(localStorage.length).toBe(before)
  } finally { await act(async () => root.unmount()) }
})

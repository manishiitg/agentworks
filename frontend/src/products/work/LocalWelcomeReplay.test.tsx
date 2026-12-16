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
    expect(content()).toContain('Ask through your agent')
    await click('Start with my agent')
    expect(content()).toContain('would start the first task')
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
    await click('Share')
    expect(content()).toContain('Share with Slack')
    await click('TeamOff')
    expect(content()).not.toContain('Advanced')
    await click('Turn on')
    await click('Advanced')
    expect(content()).toContain('Question rules')
    await click('Ask Launch guide')
    await click('Preview reply')
    expect(content()).toContain('Example reply')
    await click('Close Team preview')
    await click('Catch up')
    expect(content()).not.toContain('Approved the launch checklist')
    await click('Catch up on Alex')
    expect(content()).toContain('Approved the launch checklist')
    await click('Catch up on everyone')
    expect(content()).toContain('All caught up')
    await click('Close Team preview')
    await click('Knowledge')
    await click('Start Team Knowledge')
    await click('Skip')
    expect(content()).toContain('Skipped')
    await act(async () => document.querySelector<HTMLInputElement>('dialog input[type=checkbox]')!.click())
    await click('Approve')
    expect(content()).toContain('Approved')
    await click('Reset')
    expect(content()).not.toContain('Approved')
    await click('Close Team preview')
    await click('Hide previews until reload')
    expect(document.querySelector('[aria-label="Try Team welcome"]')).toBeNull()
    expect(teamRequest).not.toHaveBeenCalled()
    expect(workspaceGitApi.status).not.toHaveBeenCalled()
    expect(openTeammateAgent).not.toHaveBeenCalled()
    expect(localStorage.length).toBe(before)
  } finally { await act(async () => root.unmount()) }
})

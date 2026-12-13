// @vitest-environment happy-dom
import { act } from 'react'
import { createRoot } from 'react-dom/client'
import { expect, it, vi } from 'vitest'
import { PluginCommandPanel } from './PluginCommandPanel'
import { usePanelSessions } from '../../commands/panelCommands'

const { post } = vi.hoisted(() => ({ post: vi.fn() }))
vi.mock('../../services/api', () => ({ default: { post } }))
vi.mock('../../stores/useAuthStore', () => ({ useAuthStore: () => 'owner' }))
vi.mock('../../stores/useChatStore', () => ({ useChatStore: () => 'chat' }))
vi.mock('../../stores/useWorkspaceConnectionStore', () => ({ getWorkspaceScopedStorageKey: (key: string) => key }))
vi.mock('../../products/work/useWorkModelChoices', () => ({ useWorkModelSources: () => ({ accounts: [{ id: 'a' }, { id: 'b' }] }) }))
vi.mock('../../utils/chatDiscuss', () => ({ buildDiscussModelChoices: () => ({ choices: [{ engine: 'cli', label: 'CLI', modelId: 'model' }] }) }))

it('renders a new declaration, preserves partial results and drafts only selected findings', async () => {
  Object.assign(globalThis, { IS_REACT_ACT_ENVIRONMENT: true })
  const host = document.createElement('div')
  const root = createRoot(host)
  const draft = vi.fn()
  usePanelSessions.setState({ t: { command: 'example', conversation: 'chat', task: 'Check this', panel: {
    version: 1, input: 'Task', context: 'task_project_read', output: 'findings', roles: ['First', 'Second'],
  } } })
  post.mockResolvedValueOnce({ data: { discussion: { id: 'result', status: 'done', panelists: [
    { id: 'p1', alias: 'First', status: 'done', rounds: [{ answer: 'Keep this\nSkip that' }] },
    { id: 'p2', alias: 'Second', status: 'failed' },
  ] } } })
  await act(async () => root.render(<PluginCommandPanel tabId="t" workspacePath="Crew/a" onDraft={draft} />))
  const click = async (text: string) => {
    await act(async () => { Array.from(host.querySelectorAll('button')).find(x => x.textContent === text)!.click() })
  }
  const selects = host.querySelectorAll('select')
  expect(selects[1].value).toBe('')
  for (const [index, select] of Array.from(selects).entries()) {
    await act(async () => { select.selectedIndex = index + 1; select.dispatchEvent(new Event('change', { bubbles: true })) })
  }
  await click('Start')
  expect(post.mock.calls[0][1].models.map((m: { connection_id: string }) => m.connection_id)).toEqual(['a', 'b'])
  expect(host.textContent).toContain('failed')
  expect(draft).not.toHaveBeenCalled()
  await act(async () => { host.querySelector<HTMLInputElement>('input[type=checkbox]')!.click() })
  await click('Add to draft')
  expect(draft).toHaveBeenCalledWith('Keep this')
  await act(async () => root.unmount())
})

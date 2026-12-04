// @vitest-environment happy-dom
import { act } from 'react'
import { createRoot } from 'react-dom/client'
import { afterEach, expect, it, vi } from 'vitest'
import { FolderAccessOffer, folderAlias, type FolderAccessOfferData } from './FolderAccessOffer'

const api = vi.hoisted(() => ({ listWorkFolders: vi.fn(), addWorkFolder: vi.fn(), deleteWorkFolder: vi.fn() }))
vi.mock('../../services/api', () => ({ workFolderApi: api }))
vi.mock('../../products/work/ChatContextItems', () => ({ chatSendMessageEvent: 'agentworks:chat-send-message' }))
Object.assign(globalThis, { IS_REACT_ACT_ENVIRONMENT: true })

const worktreeOffer: FolderAccessOfferData = {
  kind: 'offer', blocked_path: '/Users/me/docs/proj/billing-fix/.git', suggested_path: '/Users/me/docs/proj/billing',
  repository_path: '/Users/me/docs/proj/billing', worktree_path: '/Users/me/docs/proj/billing-fix', worktree: true, reason: 'closed_repository',
}

let host: HTMLDivElement | null = null
afterEach(() => { host?.remove(); host = null; vi.clearAllMocks(); window.localStorage.clear() })
async function render(offer: FolderAccessOfferData) {
  host = document.createElement('div')
  document.body.appendChild(host)
  const root = createRoot(host)
  await act(async () => root.render(<FolderAccessOffer offer={offer} sessionId="chat-1" />))
  return host
}
const button = (view: HTMLElement, text: string) => [...view.querySelectorAll('button')].find(item => item.textContent === text)!

it('allows the whole repository read & write by default and sends the retry message', async () => {
  api.listWorkFolders.mockResolvedValue({ folders: [], roots: [] })
  api.addWorkFolder.mockResolvedValue({ folder: { id: 'g1', alias: 'BILLING', path: '/Users/me/docs/proj/billing', access: 'read_write' } })
  const sent = vi.fn()
  window.addEventListener('agentworks:chat-send-message', sent)
  const view = await render(worktreeOffer)
  expect(view.textContent).toContain('The Mac\'s sandbox blocked ~/docs/proj/billing-fix/.git')
  await act(async () => button(view, 'Allow and retry').click())
  expect(api.addWorkFolder).toHaveBeenCalledWith(expect.objectContaining({ path: '/Users/me/docs/proj/billing', alias: 'BILLING', access: 'read_write' }))
  expect((sent.mock.calls[0][0] as CustomEvent).detail).toEqual({ sessionId: 'chat-1', text: 'Folder allowed (Read & write): /Users/me/docs/proj/billing. Try again.' })
  expect(view.textContent).toContain('Allowed ~/docs/proj/billing · Read & write')
  window.removeEventListener('agentworks:chat-send-message', sent)
})

it('can allow only the worktree, read only, and retries a taken alias', async () => {
  api.listWorkFolders.mockResolvedValue({ folders: [], roots: [] })
  api.addWorkFolder.mockRejectedValueOnce({ response: { status: 409 } }).mockResolvedValue({ folder: { id: 'g2', alias: 'BILLING_FIX_2', path: '/Users/me/docs/proj/billing-fix', access: 'read_only' } })
  const view = await render(worktreeOffer)
  await act(async () => button(view, 'billing-fix only').click())
  await act(async () => button(view, 'Read only').click())
  await act(async () => button(view, 'Allow').click())
  expect(api.addWorkFolder.mock.calls.map(call => call[0].alias)).toEqual(['BILLING_FIX', 'BILLING_FIX_2'])
  expect(api.addWorkFolder).toHaveBeenLastCalledWith(expect.objectContaining({ path: '/Users/me/docs/proj/billing-fix', access: 'read_only' }))
  expect(view.textContent).toContain('Applies from your next message')
})

it('shows an existing grant as allowed and Not now folds the card', async () => {
  api.listWorkFolders.mockResolvedValue({ folders: [{ id: 'g1', alias: 'BILLING', path: '/Users/me/docs/proj/billing', access: 'read_write' }], roots: [] })
  const allowed = await render({ ...worktreeOffer, worktree: false, worktree_path: undefined, blocked_path: '/Users/me/docs/proj/billing/src' })
  expect(allowed.textContent).toContain('Allowed ~/docs/proj/billing')
  host?.remove()
  api.listWorkFolders.mockResolvedValue({ folders: [], roots: [] })
  const view = await render(worktreeOffer)
  await act(async () => button(view, 'Not now').click())
  expect(view.textContent).toContain('Not allowed: ~/docs/proj/billing-fix/.git')
  expect(api.addWorkFolder).not.toHaveBeenCalled()
})

it('explains folders AgentWorks keeps closed, with no Allow', async () => {
  const view = await render({ kind: 'protected', blocked_path: '/Users/me/docs/notes/todo.md', suggested_path: '/Users/me/docs', reason: 'not_a_repository' })
  expect(view.textContent).toContain('This folder can\'t be opened to agents')
  expect(view.textContent).toContain('Settings → Folders')
  expect(view.querySelectorAll('button')).toHaveLength(0)
  expect(api.listWorkFolders).not.toHaveBeenCalled()
})

it('makes an alias from the folder name', () => {
  expect(folderAlias('/a/billing-api')).toBe('BILLING_API')
  expect(folderAlias('/a/billing-api', 2)).toBe('BILLING_API_3')
})

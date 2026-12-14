// @vitest-environment happy-dom
import { act } from 'react'
import { createRoot } from 'react-dom/client'
import { expect, it, vi } from 'vitest'
import { RemoveArchived } from './ArchivedRemovalDialog'

const f = vi.hoisted(() => ({ preview: vi.fn(), remove: vi.fn(), toast: vi.fn() }))
vi.mock('../../services/api', () => ({ agentApi: { previewAgentRemoval: f.preview, closeAgentProfileSideChat: f.remove } }))
vi.mock('../../stores/useChatStore', () => ({ useChatStore: { getState: () => ({ chatTabs: {}, addToast: f.toast }) } }))
vi.mock('../../utils/closeWorkspaceChatTab', () => ({ finishRemovedTab: vi.fn() }))
vi.mock('../../utils/desktopConnection', () => ({ getRawActiveWorkspaceId: () => 'local' }))
vi.mock('../../utils/chatIdentity', () => ({
  captureChatIdentity: () => 1, isChatIdentityCurrent: () => true, onChatIdentityInvalidate: () => () => {},
}))
Object.assign(globalThis, { IS_REACT_ACT_ENVIRONMENT: true })

it('shows each checked archive effect once before confirming only reviewed agents', async () => {
  const host = document.createElement('div')
  document.body.append(host)
  const root = createRoot(host)
  const rows = ['p:chat:a', 'p:chat:b', 'else:chat:c', 'p:chat:a', 'p:chat:unchecked'].map(key => ({ key, name: key }))
  const common = ['Remove settings and shared listing', 'Delete saved chats and queued messages', 'Keep project files and other agents']
  const schedule = 'Its 2 schedules will run in their own chat'
  f.preview.mockImplementation(async (_profile, key) => ({
    confirmation: key === 'p:chat:unchecked' ? '' : key,
    effects: key === 'p:chat:unchecked' ? ['Unchecked effect'] : key === 'p:chat:a' ? [schedule, ...common] : common,
    destinations: [{ key: 'p:chat:b', name: 'Also archived' }],
    dependencies: key === 'p:chat:a' ? [{ id: 'dep', kind: 'Channel', name: 'Example', can_reassign: true }] : [],
  }))
  f.remove.mockResolvedValueOnce(undefined).mockRejectedValueOnce(new Error('restored'))
  const click = async (label: string) => {
    const button = [...document.querySelectorAll('button')].find(b => b.textContent === label)!
    await act(async () => button.click())
  }
  try {
    await act(async () => root.render(<RemoveArchived project="p" rows={rows}/>))
    await click('Remove all…')
    expect(f.preview).toHaveBeenCalledTimes(3)
    await click('Cancel')
    expect(f.remove).not.toHaveBeenCalled()
    await click('Remove all…')
    const dialog = document.querySelector('dialog')!
    expect(dialog.textContent).not.toContain('Also archived')
    expect(dialog.textContent).not.toContain('Unchecked effect')
    expect(dialog.querySelector('[role="alert"]')?.textContent).toContain('1')
    for (const effect of [...common, schedule]) {
      expect(dialog.textContent!.split(effect)).toHaveLength(2)
      expect(dialog.querySelector('details')?.textContent).not.toContain(effect)
    }
    expect([...dialog.querySelectorAll('li')].find(row => row.textContent?.includes(schedule))?.textContent).toContain('p:chat:a')
    await click('Remove 2 agents')
    expect(f.remove).not.toHaveBeenCalled()
    const select = document.querySelector<HTMLSelectElement>('dialog select')!
    act(() => { select.value = 'remove'; select.dispatchEvent(new Event('change', { bubbles: true })) })
    await click('Remove 2 agents')
    expect(f.remove).toHaveBeenCalledTimes(2)
    expect(f.remove).toHaveBeenCalledWith('work', 'p:chat:a', 'p:chat:a', { dep: 'remove' }, undefined, 'p')
    expect(f.toast).toHaveBeenCalledWith(expect.stringContaining('Could not remove 2'), 'error')
  } finally { act(() => root.unmount()); host.remove() }
})

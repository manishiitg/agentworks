// @vitest-environment happy-dom
import { act } from 'react'
import { createRoot } from 'react-dom/client'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { ComposerReviewChip } from './ComposerReviewChip'
import { useDiffReviewBatchStore } from '../../stores/useDiffReviewBatchStore'
import { diffReviewBatchKey } from '../../utils/diffReviewBatch'

const sendMock = vi.fn()
const draftMock = vi.fn()
const openFilesMock = vi.fn()

vi.mock('../../services/api', () => ({ default: { get: vi.fn() } }))
vi.mock('../workspace/chatFileNavigation', () => ({ openChatFiles: (...args: unknown[]) => openFilesMock(...args) }))
vi.mock('../../utils/workspacePaneChat', () => ({
  sendWorkspacePaneMessageToChat: (...args: unknown[]) => sendMock(...args),
  openWorkspacePaneChatWithDraft: (...args: unknown[]) => draftMock(...args),
}))
vi.mock('../../stores/useChatStore', () => ({
  useChatStore: Object.assign(
    (selector: (s: { chatTabs: Record<string, { sessionId: string; isStreaming: boolean }> }) => unknown) =>
      selector({ chatTabs: { 'tab-1': { sessionId: 'sess-1', isStreaming: false } } }),
    { getState: () => ({ chatTabs: { 'tab-1': { sessionId: 'sess-1', isStreaming: false } }, addToast: vi.fn() }) },
  ),
}))

Object.assign(globalThis, { IS_REACT_ACT_ENVIRONMENT: true })

const key = diffReviewBatchKey('tab-1', 'sess-1')
const addComment = (filePath: string, body: string) => useDiffReviewBatchStore.getState().addComment(key, {
  filePath, scopeLabel: 'changes in this chat', side: 'after', startLine: 3, endLine: 3, body,
})

function mount(canSend = true) {
  const host = document.createElement('div')
  document.body.appendChild(host)
  const root = createRoot(host)
  act(() => root.render(<ComposerReviewChip tabId="tab-1" sessionId="sess-1" canSend={canSend} />))
  return { host, root }
}
const button = (host: HTMLElement, label: string) => [...host.querySelectorAll('button')].find(item => item.textContent?.includes(label))

describe('ComposerReviewChip', () => {
  afterEach(() => {
    useDiffReviewBatchStore.getState().clearBatch(key)
    sendMock.mockReset(); draftMock.mockReset(); openFilesMock.mockReset()
    document.body.innerHTML = ''
  })

  it('shows nothing when no review comments are waiting', () => {
    const { host } = mount()
    expect(host.textContent).toBe('')
  })

  it('counts pending comments and files, and Show opens the chat changes', () => {
    addComment('src/a.ts', 'one'); addComment('src/a.ts', 'two'); addComment('src/b.ts', 'three')
    const { host } = mount()
    expect(host.textContent).toContain('3 review comments not sent')
    expect(host.textContent).toContain('on 2 files')
    act(() => button(host, 'Show')!.click())
    expect(openFilesMock).toHaveBeenCalledWith('sess-1')
  })

  it('Send review sends one message and clears the pending list', async () => {
    sendMock.mockResolvedValue({ queuedBehindRunningTurn: false })
    addComment('src/a.ts', 'Use the shared error type')
    const { host } = mount()
    await act(async () => { button(host, 'Send review')!.click() })
    expect(sendMock).toHaveBeenCalledTimes(1)
    expect(sendMock.mock.calls[0][0].message).toContain('Use the shared error type')
    expect(useDiffReviewBatchStore.getState().batches[key]).toBeUndefined()
  })

  it('without send rights only offers Show', () => {
    addComment('src/a.ts', 'one')
    const { host } = mount(false)
    expect(button(host, 'Send review')).toBeUndefined()
    expect(button(host, 'Add to message')).toBeUndefined()
    expect(button(host, 'Show')).toBeDefined()
  })
})

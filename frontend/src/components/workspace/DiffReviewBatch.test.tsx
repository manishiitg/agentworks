// @vitest-environment happy-dom
import React, { act } from 'react'
import { createRoot } from 'react-dom/client'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { DiffReviewBatchTray } from './DiffReviewBatch'
import { useDiffReviewBatchStore } from '../../stores/useDiffReviewBatchStore'
import { diffReviewBatchKey } from '../../utils/diffReviewBatch'

const sendMock = vi.fn()
const draftMock = vi.fn()

vi.mock('../../services/api', () => ({ default: { get: vi.fn() } }))

vi.mock('../../utils/workspacePaneChat', () => ({
  sendWorkspacePaneMessageToChat: (...args: unknown[]) => sendMock(...args),
  openWorkspacePaneChatWithDraft: (...args: unknown[]) => draftMock(...args),
}))

vi.mock('../../stores/useChatStore', () => ({
  useChatStore: Object.assign(
    (selector: (s: { chatTabs: Record<string, { sessionId: string; isStreaming: boolean }> }) => unknown) =>
      selector({ chatTabs: { 'tab-1': { sessionId: 'sess-1', isStreaming: false } } }),
    {
      getState: () => ({
        chatTabs: { 'tab-1': { sessionId: 'sess-1', isStreaming: false } },
        addToast: vi.fn(),
      }),
    },
  ),
}))

Object.assign(globalThis, { IS_REACT_ACT_ENVIRONMENT: true })

describe('DiffReviewBatchTray', () => {
  const key = diffReviewBatchKey('tab-1', 'sess-1')

  afterEach(() => {
    useDiffReviewBatchStore.getState().clearBatch(key)
    sendMock.mockReset()
    draftMock.mockReset()
  })

  it('accumulates comments across files, edits/removes, and sends one batched message', async () => {
    sendMock.mockResolvedValue({ tabId: 'tab-1', reused: true, queuedBehindRunningTurn: false })
    const store = useDiffReviewBatchStore.getState()
    store.addComment(key, {
      filePath: 'src/api/checkout.ts',
      scopeLabel: 'not committed yet',
      side: 'after',
      startLine: 22,
      endLine: 22,
      snippet: 'headers: { "Content-Type": "application/json" }',
      body: 'Add Idempotency-Key header.',
    })
    store.addComment(key, {
      filePath: 'src/hooks/useCart.ts',
      scopeLabel: 'not committed yet',
      side: 'after',
      startLine: 45,
      endLine: 47,
      snippet: 'setStatus("done")',
      body: 'Reset error state before done.',
    })

    const host = document.createElement('div')
    const root = createRoot(host)
    try {
      await act(async () => {
        root.render(<DiffReviewBatchTray tabId="tab-1" sessionId="sess-1" />)
      })
      expect(host.textContent).toContain('2 comments · 2 files')

      const sendBtn = Array.from(host.querySelectorAll('button')).find((b) => b.textContent?.includes('Send to chat (2)'))!
      await act(async () => {
        sendBtn.click()
      })

      expect(sendMock).toHaveBeenCalledTimes(1)
      const payload = sendMock.mock.calls[0][0] as { tabId: string; message: string }
      expect(payload.tabId).toBe('tab-1')
      expect(payload.message).toContain('Please address these 2 review comments (not committed yet):')
      expect(payload.message).toContain('`src/api/checkout.ts:22`')
      expect(payload.message).toContain('`src/hooks/useCart.ts:45-47`')
      expect(useDiffReviewBatchStore.getState().batches[key]).toBeUndefined()
    } finally {
      await act(async () => root.unmount())
    }
  })

  it('preserves pending comments and shows retry when delivery fails', async () => {
    sendMock.mockRejectedValue(new Error('Chat unavailable'))
    useDiffReviewBatchStore.getState().addComment(key, {
      filePath: 'src/api/checkout.ts',
      scopeLabel: 'not committed yet',
      side: 'after',
      startLine: 25,
      endLine: 25,
      body: 'Do not retry 4xx.',
    })

    const host = document.createElement('div')
    const root = createRoot(host)
    try {
      await act(async () => {
        root.render(<DiffReviewBatchTray tabId="tab-1" sessionId="sess-1" />)
      })
      const sendBtn = Array.from(host.querySelectorAll('button')).find((b) => b.textContent?.includes('Send to chat (1)'))!
      await act(async () => {
        sendBtn.click()
      })

      expect(host.querySelector('[role="alert"]')?.textContent).toContain('Chat unavailable')
      expect(useDiffReviewBatchStore.getState().batches[key]?.comments).toHaveLength(1)
    } finally {
      await act(async () => root.unmount())
    }
  })
})

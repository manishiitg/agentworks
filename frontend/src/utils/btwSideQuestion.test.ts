import { describe, expect, it, vi } from 'vitest'
const mockState = vi.hoisted(() => ({ chatTabs: {} as Record<string, unknown>, addToast: vi.fn() }))
vi.mock('../services/api', () => ({ default: {}, agentApi: {} }))
vi.mock('../stores/useChatStore', () => ({ useChatStore: { getState: () => mockState } }))
vi.mock('./forkChatTab', () => ({ forkChatTab: async () => true }))
import { btwChatNote, btwView, mergeBtwItems, openBtwCompose, showBtwHistory, useBtwStore, type BtwItem, type ServerBtwItem } from './btwSideQuestion'

describe('/btw side questions', () => {
  // #5351: the panel stayed on "Answering…" after the copy finished, and a reload lost the question. The server now
  // decides each state; the panel takes it and rebuilds from it.
  it('takes the server\'s state and brings side questions back after a reload', () => {
    const server: ServerBtwItem[] = [
      { conversation_key: 'p::btw-1', session_id: 's1', name: 'btw: is the retry safe?', question: 'is the retry safe?', status: 'done', answer: 'Yes.', asked_at: '2026-12-02T05:40:00Z' },
    ]
    const asked: BtwItem = { id: 'local', question: 'is the retry safe?', status: 'answering', answer: '', at: 1, conversationKey: 'p::btw-1', sessionId: 's1' }
    expect(mergeBtwItems({ items: [asked], open: 'local' }, server).items[0]).toMatchObject({ id: 'local', status: 'done', answer: 'Yes.' })
    expect(mergeBtwItems({ items: [], open: null }, server).items[0]).toMatchObject({ id: 'p::btw-1', question: 'is the retry safe?', status: 'done', conversationKey: 'p::btw-1' })
    expect(mergeBtwItems({ items: [asked], open: null }, []).items[0]).toMatchObject({ status: 'failed' })
  })

  it('preserves teammate requester attribution (asked_by / asked_by_name) from server items', () => {
    const server: ServerBtwItem[] = [
      { conversation_key: 'p::btw-team', session_id: 's2', name: 'btw: merged?', question: 'merged?', status: 'done', answer: 'Yes.', asked_at: '2026-12-12T10:00:00Z', asked_by: 'u-priya', asked_by_name: 'Priya' },
    ]
    expect(mergeBtwItems({ items: [], open: null }, server).items[0]).toMatchObject({
      id: 'p::btw-team',
      askedBy: 'u-priya',
      askedByName: 'Priya',
    })
  })

  it('adds the question and answer to the chat as quoted text', () => {
    expect(btwChatNote({ question: 'why?', answer: 'because\nof this' })).toBe('By the way, I asked this on the side:\n> why?\n\nThe answer was:\n> because\n> of this')
  })

  it('lists earlier side questions only when there are some', () => {
    expect(showBtwHistory('tab-a')).toBe(false)
    useBtwStore.setState({ byTab: { 'tab-a': { items: [{ id: 'x', question: 'q', status: 'done', answer: 'a', at: 1 }], open: null } } })
    expect(showBtwHistory('tab-a')).toBe(true)
    expect(btwView(useBtwStore.getState().byTab['tab-a'])?.kind).toBe('history')
  })

  it('opens the quick compose view only for a started writable project chat', () => {
    mockState.addToast.mockReset()
    mockState.chatTabs = {
      unstarted: { sessionId: '', metadata: { agentProfileId: 'work', agentProfileConversationKey: 'k1' } },
      readonly: { sessionId: 's2', metadata: { agentProfileId: 'work', agentProfileConversationKey: 'k2', isViewOnly: true } },
      ready: { sessionId: 's3', metadata: { agentProfileId: 'work', agentProfileConversationKey: 'k3' } },
    }
    expect(openBtwCompose('unstarted')).toBe(false)
    expect(mockState.addToast).toHaveBeenCalledWith('Send a message first to start this chat.', 'info')
    expect(openBtwCompose('readonly')).toBe(false)
    expect(mockState.addToast).toHaveBeenCalledWith('Open one of your own project chats to ask a side question.', 'info')
    expect(openBtwCompose('ready')).toBe(true)
    expect(btwView(useBtwStore.getState().byTab.ready)).toEqual({ kind: 'compose', items: [] })
  })
})

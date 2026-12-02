import { describe, expect, it, vi } from 'vitest'
vi.mock('../services/api', () => ({ default: {}, agentApi: {} }))
vi.mock('../stores/useChatStore', () => ({ useChatStore: { getState: () => ({ chatTabs: {}, addToast: () => {} }) } }))
vi.mock('./forkChatTab', () => ({ forkChatTab: async () => true }))
import { btwChatNote, btwView, mergeBtwItems, showBtwHistory, useBtwStore, type BtwItem, type ServerBtwItem } from './btwSideQuestion'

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

  it('adds the question and answer to the chat as quoted text', () => {
    expect(btwChatNote({ question: 'why?', answer: 'because\nof this' })).toBe('By the way, I asked this on the side:\n> why?\n\nThe answer was:\n> because\n> of this')
  })

  it('lists earlier side questions only when there are some', () => {
    expect(showBtwHistory('tab-a')).toBe(false)
    useBtwStore.setState({ byTab: { 'tab-a': { items: [{ id: 'x', question: 'q', status: 'done', answer: 'a', at: 1 }], open: null } } })
    expect(showBtwHistory('tab-a')).toBe(true)
    expect(btwView(useBtwStore.getState().byTab['tab-a'])?.kind).toBe('history')
  })
})

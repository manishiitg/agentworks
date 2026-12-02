import { describe, expect, it } from 'vitest'
import type { PollingEvent } from '../services/api-types'
import { replyFileChangesByMessage } from './replyFileChanges'

const reply = { id: 'reply-1', type: 'llm_generation_end', session_id: 's1', sequence: 5 } as PollingEvent
const card = (data: Record<string, unknown>) => ({
  id: 'file-snapshot:snap-1', type: 'reply_file_changes', session_id: 's1', sequence: 9,
  data: { data: { snapshot_id: 'snap-1', workspace_path: 'p', start_sequence: 1, end_sequence: 6, summary: { files: 1, added: 2, removed: 1, groups: [] }, ...data } },
}) as unknown as PollingEvent

describe('replyFileChangesByMessage other chats', () => {
  it('keeps files other chats changed apart from the card', () => {
    const refs = replyFileChangesByMessage([reply, card({ attribution: { mine: ['a.py'], others: ['deployments/t.md'], others_count: 3 } })], new Set(['reply-1']))
    expect(refs.get('reply-1')?.others).toEqual({ paths: ['deployments/t.md'], count: 3 })
    expect(refs.get('reply-1')?.summary?.files).toBe(1)
  })

  it('shows nothing extra for a card with no other chats or saved before attribution', () => {
    expect(replyFileChangesByMessage([reply, card({ attribution: { mine: ['a.py'], others: [], others_count: 0 } })], new Set(['reply-1'])).get('reply-1')?.others).toBeUndefined()
    expect(replyFileChangesByMessage([reply, card({})], new Set(['reply-1'])).get('reply-1')?.others).toBeUndefined()
  })
})

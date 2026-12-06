import { describe, expect, it } from 'vitest'
import type { PollingEvent } from '../services/api-types'
import { replyFileChangesByMessage, replyPullRequestsByMessage } from './replyFileChanges'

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

describe('replyPullRequestsByMessage', () => {
  it('propagates workspace_path and PR diff counts onto linked PR items', () => {
    const prEvent = {
      id: 'reply-prs:exec-1',
      type: 'reply_pull_requests',
      session_id: 's1',
      sequence: 8,
      data: {
        data: {
          workspace_path: 'Crew/example',
          start_sequence: 1,
          end_sequence: 6,
          pull_requests: [
            { repository: 'example/app', number: 42, url: 'https://github.com/example/app/pull/42', state: 'merged', files: 5, additions: 120, deletions: 14 },
          ],
        },
      },
    } as unknown as PollingEvent
    const map = replyPullRequestsByMessage([reply, prEvent], new Set(['reply-1']))
    expect(map.get('reply-1')).toEqual([
      {
        repository: 'example/app',
        number: 42,
        url: 'https://github.com/example/app/pull/42',
        state: 'merged',
        workspace_path: 'Crew/example',
        files: 5,
        additions: 120,
        deletions: 14,
      },
    ])
  })
})

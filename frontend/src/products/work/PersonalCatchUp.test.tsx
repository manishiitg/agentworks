// @vitest-environment happy-dom
import React, { act } from 'react'
import { createRoot } from 'react-dom/client'
import { it, expect, vi } from 'vitest'
import PersonalCatchUp from './PersonalCatchUp'
import { teamRequest } from './teamApi'
import { windowStart } from './personalBrief'

vi.mock('./teamApi', () => ({ teamRequest: vi.fn() }))
vi.mock('../../stores/useAuthStore', () => ({ useAuthStore: () => 'member' }))
vi.mock('../../utils/chatIdentity', () => ({
  captureChatIdentity: () => 1,
  isChatIdentityCurrent: () => true,
  onChatIdentityInvalidate: () => () => {},
  getAccountScopedStorageKey: (key: string) => key,
}))
vi.mock('../../components/workspace/TeamMonitor', () => ({
  useTeamCrews: () => ({
    sources: [
      {
        connectionId: 'local',
        networkId: 'example',
        crews: ['Design', 'Review'].map((name) => ({ id: name, name, team_live: { name, project_id: name } })),
      },
    ],
  }),
}))
Object.assign(globalThis, { IS_REACT_ACT_ENVIRONMENT: true })

it('keeps restricted text out, groups matching PRs and retries without marking an unavailable Team read (#7394)', async () => {
  const root = createRoot(document.createElement('div'))
  const request = vi.mocked(teamRequest)
  const now = Date.now()
  const at = new Date(now).toISOString()
  const reply = (project_id: string) => ({
    project_id,
    generated_at: at,
    visibility: {},
    chats: [
      { at, reply: 'Not for display', chat_share: 'summaries_only' },
      { at, reply: 'Personal note', chat_share: 'own' },
      { at: '2001-01-01T12:00:00Z', reply: 'Old note', chat_share: 'whole_chat' },
      { at, reply: project_id + ' update https://example.com/org/repo/pull/12', chat_share: 'whole_chat' },
    ],
  })
  request.mockResolvedValueOnce(reply('Design')).mockRejectedValueOnce(Error('Offline'))
  try {
    await act(async () => root.render(<PersonalCatchUp onClose={() => {}} />))
    const panel = document.querySelector('dialog')!
    expect(panel.textContent).toContain('Review unavailable')
    expect(panel.textContent).not.toMatch(/Personal note|Old note|Not for display/)
    expect(localStorage.length).toBe(1)
    request.mockResolvedValueOnce(reply('Design')).mockResolvedValueOnce(reply('Review'))
    await act(async () =>
      Array.from(panel.querySelectorAll('button'))
        .find((b) => b.textContent === 'Retry')!
        .click(),
    )
    expect(panel.querySelectorAll('article')).toHaveLength(1)
    expect(panel.querySelector('article')?.textContent).toContain('Review update')
    expect(localStorage.length).toBe(2)
    const since = request.mock.calls[0][1]
    await act(async () => panel.querySelector<HTMLButtonElement>('button[aria-expanded]')!.click())
    await act(async () => panel.querySelectorAll<HTMLInputElement>('input[type=checkbox]')[1].click())
    request.mockResolvedValueOnce(reply('Design'))
    await act(async () =>
      Array.from(panel.querySelectorAll('button'))
        .find((b) => b.textContent === 'Show briefing')!
        .click(),
    )
    expect(panel.querySelector('article')?.textContent).not.toContain('Review update')
    expect(panel.querySelector('article')?.textContent).toContain('Design update')
    expect(request.mock.calls.at(-1)?.[1]?.split('&')[0]).toBe(since?.split('&')[0])
  } finally {
    await act(async () => root.unmount())
    localStorage.clear()
  }
})

it('uses local midnight for Today and individual cursors for since last catch-up', () => {
  const noon = new Date(2026, 11, 12, 12).getTime()
  expect(windowStart('today', noon, noon - 1000)).toBe(new Date(2026, 11, 12).getTime())
  expect(windowStart('last', noon, noon - 1000)).toBe(noon - 1000)
})

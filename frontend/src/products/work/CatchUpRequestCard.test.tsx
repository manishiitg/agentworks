// @vitest-environment happy-dom
import { act } from 'react'
import { createRoot } from 'react-dom/client'
import { expect, it } from 'vitest'
import { UserMessageEventDisplay } from '../../components/events/system/UserMessageEvent'
import { catchUpPrompt } from './catchUpDraft'

Object.assign(globalThis, { IS_REACT_ACT_ENVIRONMENT: true })

// #8102: a Catch me up request shows in the chat as its short label, with the whole request one click away.
it('shows a catch-up request as its label, not the whole request', async () => {
  const content = catchUpPrompt({ kind: 'others', teams: [], allTeams: false, people: ['Teammate'], since: 'today', extra: '', button: { id: 'did', kind: 'others', name: 'What they did', prompt: 'what they finished' } })
  const host = document.createElement('div'); document.body.append(host); const root = createRoot(host)
  try {
    await act(async () => root.render(<UserMessageEventDisplay event={{ content, session_id: 'chat-1' }} />))
    expect(host.querySelector('[data-testid="catch-up-request"] p')?.textContent).toBe('Catch me up on Teammate')
    expect(host.textContent).not.toContain('team_sync')
    await act(async () => host.querySelector<HTMLButtonElement>('[data-testid="catch-up-request"] button')!.click())
    expect(host.textContent).toContain('team_sync')
  } finally { await act(async () => root.unmount()); host.remove() }
})

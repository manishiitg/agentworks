// @vitest-environment happy-dom
import { act } from 'react'
import { createRoot } from 'react-dom/client'
import { afterEach, describe, expect, it } from 'vitest'
import type { ConditionTrigger } from '../../api/conditionTriggers'
import { indexActiveWatches } from '../../utils/slackWaits'
import { AgentRowLine } from './SidebarAgentRowLine'

Object.assign(globalThis, { IS_REACT_ACT_ENVIRONMENT: true })
let host: HTMLDivElement | null = null
afterEach(() => { host?.remove(); host = null })

function makeTrigger(partial: Partial<ConditionTrigger>): ConditionTrigger {
  return {
    id: 'w-1',
    name: 'Watch',
    enabled: true,
    cron_expression: '* * * * *',
    timezone: '',
    script: '',
    sha256: '',
    revision: 'rev-1',
    target: { kind: 'agent', chat_id: 'chat-a' },
    ...partial,
  }
}

describe('Left-menu active watch icons (#5723)', () => {
  it('deduplicates watches by app, caps visible icons at 3 + +N, and surfaces error state', async () => {
    const triggers: ConditionTrigger[] = [
      makeTrigger({ id: 'w-s1', slack_thread: { session_id: 's1', chat_key: 'p:chat:chat-a', server: 'slack', channel_id: 'C1', thread_ts: '1.0', sent_ts: '1.0', label: '#launch', expires_at: 9999999999 } }),
      makeTrigger({ id: 'w-s2', slack_thread: { session_id: 's1', chat_key: 'p:chat:chat-a', server: 'slack', channel_id: 'C2', thread_ts: '2.0', sent_ts: '2.0', label: '#ops', expires_at: 9999999999 } }),
      makeTrigger({ id: 'w-g1', last_status: 'error', reply_wait: { source: 'gmail', session_id: 's1', chat_key: 'p:chat:chat-a', target_id: 't1', label: 'Q4 pricing', expires_at: 9999999999 } }),
      makeTrigger({ id: 'w-d1', reply_wait: { source: 'google_drive', session_id: 's1', chat_key: 'p:chat:chat-a', target_id: 'f1', label: 'Launch brief', expires_at: 9999999999 } }),
      makeTrigger({ id: 'w-c1', reply_wait: { source: 'google_calendar', session_id: 's1', chat_key: 'p:chat:chat-a', target_id: 'e1', label: 'Design review', expires_at: 9999999999 } }),
      makeTrigger({ id: 'w-pr', github_pr: { session_id: 's1', chat_key: 'p:chat:chat-a', repository: 'acme/app', number: 412, mode: 'ready' } }),
      // Disabled/completed watches must not show in the left menu.
      makeTrigger({ id: 'w-off', enabled: false, slack_thread: { session_id: 's2', server: 'slack', channel_id: 'C3', thread_ts: '3.0', sent_ts: '3.0', label: '#old', expires_at: 9999999999 } }),
    ]
    const indexed = indexActiveWatches(triggers)
    const s1 = indexed.bySession.get('s1')!
    expect(s1).toBeTruthy()
    expect(s1.marks.map(m => m.source)).toEqual(['slack', 'gmail', 'google_drive', 'google_calendar', 'github'])
    expect(s1.hasError).toBe(true)
    expect(s1.tooltip).toContain('Slack · Message in #launch')
    expect(s1.tooltip).toContain('Gmail · Q4 pricing (can’t read)')
    expect(indexed.bySession.get('s2')).toBeUndefined()

    host = document.createElement('div')
    document.body.appendChild(host)
    const root = createRoot(host)
    await act(async () => root.render(<AgentRowLine name="Q4 pricing & launch" watches={s1} state={null} onClick={() => {}} />))
    const pill = host.querySelector('[data-testid="sidebar-watch-marks"]')!
    expect(pill).toBeTruthy()
    expect(pill.className).not.toContain('hidden')
    expect(pill.querySelectorAll('[data-watch-icon]')).toHaveLength(3)
    expect(pill.textContent).toContain('+2')
  })
})

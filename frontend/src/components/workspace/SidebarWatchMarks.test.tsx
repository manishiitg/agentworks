// @vitest-environment happy-dom
import { act } from 'react'
import { createRoot } from 'react-dom/client'
import { afterEach, describe, expect, it } from 'vitest'
import type { ConditionTrigger, HeldReplyDraft } from '../../api/conditionTriggers'
import { indexActiveWatches } from '../../utils/slackWaits'
import { AgentRowLine } from './SidebarAgentRowLine'
import { indexPendingDrafts } from './SidebarWatchMarks'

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

describe('Left-menu active watch icons (#5723, #5798, #5802)', () => {
  it('deduplicates watches by app (Slack and GitHub), uses calm unbordered icons, includes Slack preview in tooltip, and surfaces error state', async () => {
    const triggers: ConditionTrigger[] = [
      makeTrigger({ id: 'w-s1', reply_wait: { source: 'slack', session_id: 's1', chat_key: 'p:chat:chat-a', connection_id: 'slack', target_id: 'C1', thread_id: '1.0', sent_id: '1.0', label: '#launch', preview: 'Can you check preview-4?', expires_at: 9999999999 } }),
      makeTrigger({ id: 'w-s2', reply_wait: { source: 'slack', session_id: 's1', chat_key: 'p:chat:chat-a', connection_id: 'slack', target_id: 'C2', thread_id: '2.0', sent_id: '2.0', label: '#ops', expires_at: 9999999999 } }),
      makeTrigger({ id: 'w-issue', last_status: 'error', reply_wait: { source: 'github_issue', session_id: 's1', chat_key: 'p:chat:chat-a', target_id: 'acme/app#42', label: 'acme/app #42', expires_at: 9999999999 } }),
      makeTrigger({ id: 'w-pr', github_pr: { session_id: 's1', chat_key: 'p:chat:chat-a', repository: 'acme/app', number: 412, mode: 'ready' } }),
      // Disabled/completed watches must not show in the left menu.
      makeTrigger({ id: 'w-off', enabled: false, reply_wait: { source: 'slack', session_id: 's2', connection_id: 'slack', target_id: 'C3', thread_id: '3.0', sent_id: '3.0', label: '#old', expires_at: 9999999999 } }),
    ]
    const indexed = indexActiveWatches(triggers)
    const s1 = indexed.bySession.get('s1')!
    expect(s1).toBeTruthy()
    expect(s1.marks.map(m => m.source)).toEqual(['slack', 'github'])
    expect(s1.hasError).toBe(true)
    expect(s1.tooltip).toContain('Slack · Message in #launch — Can you check preview-4?')
    expect(s1.tooltip).toContain('GitHub · acme/app #42 (can’t read)')
    expect(s1.tooltip).toContain('GitHub · acme/app #412')
    expect(indexed.bySession.get('s2')).toBeUndefined()

    host = document.createElement('div')
    document.body.appendChild(host)
    const root = createRoot(host)
    await act(async () => root.render(<AgentRowLine name="Release & PR watch" watches={s1} state={null} onClick={() => {}} />))
    const marks = host.querySelector('[data-testid="sidebar-watch-marks"]')!
    expect(marks).toBeTruthy()
    expect(marks.className).not.toContain('hidden')
    expect(marks.className).not.toContain('border')
    expect(marks.innerHTML).not.toContain('text-pink-')
    expect(marks.querySelectorAll('[data-watch-icon]')).toHaveLength(2)
  })

  it('indexes pending held reply drafts by session and renders Draft + Needs-you mark on left-menu rows (#7102)', async () => {
    const drafts: HeldReplyDraft[] = [
      { id: 'd1', project_id: 'p1', session_id: 's1', source: 'slack', server: 'slack', tool: 'slack_send_message', target_id: 'U01', label: 'Alex Rivera', text: 'On it', status: 'pending', created_at: 1 },
      { id: 'd2', project_id: 'p1', session_id: 's1', source: 'slack', server: 'slack', tool: 'slack_send_message', target_id: 'C02', label: '#ops', text: 'Done', status: 'pending', created_at: 2 },
      { id: 'd3', project_id: 'p1', session_id: 's2', source: 'slack', server: 'slack', tool: 'slack_send_message', target_id: 'U03', label: 'Sam', text: 'Sent', status: 'sent', created_at: 3 },
    ]
    const indexed = indexPendingDrafts(drafts)
    expect(indexed.get('s1')).toEqual({ count: 2, label: 'Alex Rivera' })
    expect(indexed.get('s2')).toBeUndefined()

    host = document.createElement('div')
    document.body.appendChild(host)
    const root = createRoot(host)
    await act(async () => root.render(
      <AgentRowLine name="Slack triage" pendingDraftCount={2} pendingDraftLabel="Alex Rivera" nextPick state="waiting" onClick={() => {}} />,
    ))
    const badge = host.querySelector('[data-testid="sidebar-pending-draft"]')
    expect(badge?.textContent).toBe('2 drafts')
    expect(badge?.getAttribute('title')).toContain('Alex Rivera')
    expect(host.querySelector('[data-testid="sidebar-next-pick"]')).toBeNull()
    expect(host.querySelector('[data-theme-agent-state="waiting"]')).not.toBeNull()
  })
})

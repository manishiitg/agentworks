// @vitest-environment happy-dom
import React, { act } from 'react'
import { createRoot } from 'react-dom/client'
import { expect, it, vi } from 'vitest'
import { TeamOnlineSchedules } from './TeamOnlineSchedules'
import { changeTeamOnlineSchedule } from './teamApi'

const schedule = (over: object) => ({ id: 'a', job_id: 'job-a', name: 'Check staging', online_project_id: 'ops', online_project: 'Ops online', cadence: 'Weekdays 09:30', cron_expression: '30 9 * * 1-5', enabled: true, running: false, can_run: true, can_edit: true, message: 'Open staging.', ...over })
vi.mock('./teamApi', () => ({
  teamOnlineSchedules: vi.fn(async () => ({ project_id: 'team', scheduler_paused: false, schedules: [
    schedule({}),
    schedule({ id: 'b', job_id: 'job-b', name: 'Someone else’s', can_edit: false, message: undefined }),
    schedule({ id: 'sum', job_id: 'job-sum', name: 'Daily team digest', can_edit: false, team_summary: true }),
  ] })),
  changeTeamOnlineSchedule: vi.fn(async () => ({})),
  runTeamOnlineSchedule: vi.fn(),
  isSteadyTeamRefusal: () => false,
  teamFailure: (error: Error) => ({ message: error.message }),
}))
Object.assign(globalThis, { IS_REACT_ACT_ENVIRONMENT: true })

it('omits retired digests and keeps regular schedule controls', async () => {
  const host = document.createElement('div')
  document.body.append(host)
  const root = createRoot(host)
  try {
    await act(async () => root.render(<TeamOnlineSchedules target={{ project: 'team' }} view={{ team: { name: 'Acme' }, online_projects: [{ id: 'project:ops', project_id: 'ops', name: 'Ops online', line: '' }] } as any} onOpenProject={() => {}} onNote={() => {}} />))
    expect(host.textContent).not.toContain('Daily team digest')
    expect([...host.querySelectorAll('[role="switch"]')].map(item => item.getAttribute('aria-label'))).toEqual(['Check staging: on'])
    await act(async () => { host.querySelectorAll<HTMLButtonElement>('[role="switch"]')[0].click(); await new Promise(done => setTimeout(done, 0)) })
    expect(changeTeamOnlineSchedule).toHaveBeenCalledWith({ project: 'team' }, 'ops', 'a', { enabled: false })
  } finally {
    await act(async () => root.unmount())
    host.remove()
  }
})

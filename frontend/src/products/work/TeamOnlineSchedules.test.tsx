// @vitest-environment happy-dom
import React, { act } from 'react'
import { createRoot } from 'react-dom/client'
import { expect, it, vi } from 'vitest'
import { TeamOnlineSchedules } from './TeamOnlineSchedules'
import { openTeamSummarySchedule } from './teamSummarySchedule'
import { changeTeamOnlineSchedule, saveTeamDigestSchedule } from './teamApi'

const schedule = (over: object) => ({ id: 'a', job_id: 'job-a', name: 'Check staging', online_project_id: 'ops', online_project: 'Ops online', cadence: 'Weekdays 09:30', cron_expression: '30 9 * * 1-5', enabled: true, running: false, can_run: true, can_edit: true, message: 'Open staging.', ...over })
vi.mock('./teamApi', () => ({
  teamOnlineSchedules: vi.fn(async () => ({ project_id: 'team', scheduler_paused: false, schedules: [
    schedule({}),
    schedule({ id: 'b', job_id: 'job-b', name: 'Someone else’s', can_edit: false, message: undefined }),
    schedule({ id: 'sum', job_id: 'job-sum', name: 'Daily team digest', can_edit: false, team_summary: true }),
  ] })),
  teamRequest: vi.fn(async () => ({
    team_name: 'Acme', counts: {}, available_dates: [{ date: '2026-12-10', path: '' }], instructions: { exists: false },
    config: { enabled: true, cadence: 'daily', time: '08:00', timezone: Intl.DateTimeFormat().resolvedOptions().timeZone, updated_at: '2026-12-01T00:00:00Z', schedule_job_id: 'job-sum' },
    placement: { where: 'online_project', where_line: '', paid_by: '', has_online_project: true },
  })),
  changeTeamOnlineSchedule: vi.fn(async () => ({})),
  saveTeamDigestSchedule: vi.fn(async () => ({})),
  saveTeamDigestInstructions: vi.fn(),
  runTeamOnlineSchedule: vi.fn(),
  isSteadyTeamRefusal: () => false,
  teamFailure: (error: Error) => ({ message: error.message }),
}))
Object.assign(globalThis, { IS_REACT_ACT_ENVIRONMENT: true })

// #6979: Team summary is one row of the same list (never twice), opened by its gear; a schedule that isn't yours has
// no switch or Edit.
it('manages Team summary and online schedules in one list', async () => {
  const host = document.createElement('div')
  document.body.append(host)
  const root = createRoot(host)
  try {
    openTeamSummarySchedule('one')
    await act(async () => root.render(<TeamOnlineSchedules target={{ project: 'team' }} projectId="one" view={{ team: { name: 'Acme' }, online_projects: [{ id: 'project:ops', project_id: 'ops', name: 'Ops online', line: '' }] } as any} onOpenProject={() => {}} onOpenSummary={() => {}} onNote={() => {}} />))
    expect(host.textContent).not.toContain('Daily team digest')
    expect(host.textContent).toContain('Every day at 8:00 AM')
    expect([...host.querySelectorAll('[role="switch"]')].map(item => item.getAttribute('aria-label'))).toEqual(['Team summary: on', 'Check staging: on'])
    const form = host.querySelector('form')!
    const time = form.querySelector<HTMLInputElement>('input[type="time"]')!
    expect(time.value).toBe('08:00')
    await act(async () => { Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')!.set!.call(time, '07:15'); time.dispatchEvent(new Event('input', { bubbles: true })) })
    await act(async () => { form.dispatchEvent(new Event('submit', { bubbles: true, cancelable: true })); await new Promise(done => setTimeout(done, 0)) })
    expect(saveTeamDigestSchedule).toHaveBeenCalledWith({ project: 'team' }, 'one', expect.objectContaining({ enabled: true, cadence: 'daily', time: '07:15', where: 'online' }))
    expect(host.querySelector('form')).toBeNull()
    await act(async () => { host.querySelectorAll<HTMLButtonElement>('[role="switch"]')[1].click(); await new Promise(done => setTimeout(done, 0)) })
    expect(changeTeamOnlineSchedule).toHaveBeenCalledWith({ project: 'team' }, 'ops', 'a', { enabled: false })
  } finally {
    await act(async () => root.unmount())
    host.remove()
  }
})

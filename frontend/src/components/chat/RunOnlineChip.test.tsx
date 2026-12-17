// @vitest-environment happy-dom
import { act } from 'react'
import { createRoot } from 'react-dom/client'
import { afterEach, beforeEach, expect, it, vi } from 'vitest'
import { ContinueDestinationDialog } from './ContinueDestinationDialog'
import { RunOnlineChip } from './RunOnlineChip'
import { usePublishContinueOnlineStatus } from './useContinueOnlineStatus'

let host: HTMLDivElement
let root: ReturnType<typeof createRoot>
const { request, send } = vi.hoisted(() => ({ request: vi.fn(), send: vi.fn() }))
vi.mock('../../products/work/teamApi', () => ({
  teamRequest: request, teamFailure: (cause: Error) => ({ message: cause.message }),
}))
vi.mock('../../utils/agentPurposeDraft', () => ({ sendToTab: send }))

const mine = { kind: 'server', space: 'mine', name: 'Just me', connection: 'cloud', project: 'private', project_name: 'My project' }
const team = { ...mine, space: 'team', name: 'Team', project: 'shared', project_name: 'Launch' }
const machine = { kind: 'ssh', name: 'Build box', connection: 'box', project: 'folder', project_name: 'Source folder' }
const source = { tabId: 'my-chat', chatKey: 'local-chat', project: 'local' }
const dialogButton = (label: string) => Array.from(document.querySelectorAll<HTMLButtonElement>('dialog button')).find(b => b.textContent?.startsWith(label))
const click = async (label: string) => act(async () => { dialogButton(label)!.click() })
const dialogText = () => document.querySelector('dialog')?.textContent
const open = async () => {
  await act(async () => root.render(chip(true)))
  await act(async () => button().click())
}

beforeEach(() => {
  request.mockReset().mockImplementation(async (_target, _path, method) =>
    method === 'GET' ? { places: [mine] } : { ref: 'pick:example' })
  send.mockReset().mockReturnValue(true)
  host = document.createElement('div')
  document.body.appendChild(host)
  root = createRoot(host)
})
afterEach(async () => {
  await act(async () => root.unmount())
  host.remove()
})

const button = () => host.querySelector<HTMLButtonElement>('[data-testid="run-online"]')!
const chip = (started: boolean) => <RunOnlineChip {...source} sessionId={null} started={started} />

it('needs no Team, leaves blank placement alone and starts only after confirmation', async () => {
  await act(async () => root.render(chip(false)))
  expect(button()).toBeNull()
  await act(async () => root.render(chip(true)))
  expect(button().getAttribute('aria-label')).toBe('Run online')
  expect(button().classList.contains('text-muted-foreground')).toBe(true)
  expect(button().textContent).toBe('')
  expect(button().querySelector('svg')).not.toBeNull()
  await act(async () => button().focus())
  expect(document.querySelector('[role="tooltip"]')?.textContent).toContain('Run online')
  expect(document.querySelector('[role="tooltip"]')?.textContent).toContain('separate chat')
  expect(document.querySelector('dialog')).toBeNull()
  expect(request).not.toHaveBeenCalled()
  await act(async () => button().click())
  expect(dialogText()).toContain('separate chat')
  expect(dialogText()).toContain('Just me')
  expect(dialogButton('Change')).toBeUndefined()
  await click('Not now')
  expect(request.mock.calls.map(call => call[2])).toEqual(['GET'])
  expect(send).not.toHaveBeenCalled()
  expect(document.querySelector('dialog')).toBeNull()
  await act(async () => button().click())
  await click('Run online')
  expect(request.mock.calls.map(call => call[2])).toEqual(['GET', 'GET', 'POST'])
  expect(request.mock.calls[2][3]).toEqual({ key: source.chatKey, place: mine })
  expect(send).toHaveBeenCalledTimes(1)
  expect(send).toHaveBeenCalledWith(source.tabId, expect.stringContaining('pick:example'))
  expect(document.querySelector('dialog')).toBeNull()
})

it('prefers the private cloud regardless of order and shows shared access before submitting', async () => {
  request.mockResolvedValueOnce({ places: [machine, team, mine] })
  await open()
  expect(dialogText()).toContain('Just me')
  await click('Change')
  await click('Launch')
  expect(dialogText()).toContain('co-owners')
  expect(dialogText()).toContain('copied context')
  expect(request).toHaveBeenCalledTimes(1)
  await click('Run online')
  expect(request.mock.calls[1][3]).toEqual({ key: source.chatKey, place: team })
})

it('reviews the linked machine before sending and never substitutes another destination on refusal', async () => {
  request.mockResolvedValueOnce({ places: [mine, machine] }).mockRejectedValueOnce(new Error('No longer available'))
  await open()
  await click('Change')
  await click('Build box')
  await click('Review setup')
  expect(dialogText()).toContain('Source folder')
  expect(dialogText()).toContain('AI account')
  expect(request).toHaveBeenCalledTimes(1)
  await click('Run online')
  expect(request.mock.calls[1][3]).toEqual({ key: source.chatKey, place: machine })
  expect(send).not.toHaveBeenCalled()
  expect(document.querySelector('[role="alert"]')?.textContent).toContain('No longer available')
  await click('Try again')
  expect(request.mock.calls[2][3]).toEqual({ key: source.chatKey, place: machine })
  expect(send).toHaveBeenCalledTimes(1)
  expect(send).toHaveBeenCalledWith(source.tabId, expect.stringContaining('dev box'))
})

it('retries unavailable destinations and asks when no private default is available', async () => {
  const blocked = { ...mine, problem: 'Not connected' }
  request.mockResolvedValueOnce({ places: [blocked] }).mockResolvedValueOnce({ places: [blocked, team, machine] })
  await open()
  expect(dialogText()).toContain('Not connected')
  await click('Try again')
  expect(dialogButton('Run online')).toBeUndefined()
  expect(dialogButton('Company cloud')).toBeUndefined()
  await click('Launch')
  expect(dialogText()).toContain('co-owners')
  expect(request.mock.calls.map(call => call[2])).toEqual(['GET', 'GET'])
})

it('preserves the app menu’s direct personal move', async () => {
  const close = vi.fn()
  await act(async () => root.render(<ContinueDestinationDialog {...source} app={{ id: 'dashboard', title: 'Dashboard' }} close={close} />))
  expect(request.mock.calls[1][3]).toEqual({ key: source.chatKey, place: mine, app: 'dashboard' })
  expect(send).toHaveBeenCalledWith(source.tabId, expect.stringContaining('Dashboard'))
  expect(close).toHaveBeenCalledTimes(1)
})

it('points to this tab’s plan instead of starting a second transfer or claiming readiness', async () => {
  function WithPlan({ phase }: { phase: 'moving' | 'failed' | 'moved' }) {
    usePublishContinueOnlineStatus('my-chat', phase)
    return <>{chip(true)}<section id="online-plan-my-chat" tabIndex={-1} /></>
  }
  for (const phase of ['moving', 'failed', 'moved'] as const) {
    await act(async () => root.render(<WithPlan phase={phase} />))
    expect(button().getAttribute('aria-label')).toBe({
      moving: 'Transferring…', failed: 'Transfer stopped', moved: 'View transfer',
    }[phase])
    const tone = { moving: 'text-primary', failed: 'text-destructive', moved: 'text-muted-foreground' }[phase]
    expect(button().classList.contains(tone)).toBe(true)
    expect(button().textContent).toBe('')
    await act(async () => button().click())
    expect(document.activeElement?.id).toBe('online-plan-my-chat')
    expect(document.querySelector('dialog')).toBeNull()
    expect(request).not.toHaveBeenCalled()
  }
})

// @vitest-environment happy-dom
import { act } from 'react'
import { createRoot } from 'react-dom/client'
import { afterEach, beforeEach, expect, it, vi } from 'vitest'
import { ContinueDestinationDialog } from './ContinueDestinationDialog'
import { RunOnlineChip } from './RunOnlineChip'
import { usePublishContinueOnlineStatus } from './useContinueOnlineStatus'

let host: HTMLDivElement
let root: ReturnType<typeof createRoot>
const { request, send, enqueue } = vi.hoisted(() => ({ request: vi.fn(), send: vi.fn(), enqueue: vi.fn() }))
vi.mock('../../utils/workspacePaneChat', async importOriginal => ({
  ...await importOriginal<typeof import('../../utils/workspacePaneChat')>(), sendWorkspacePaneMessageToChat: enqueue,
}))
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
  enqueue.mockReset().mockResolvedValue({ tabId: source.tabId })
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

const supported = { access_supported: true, places: [team, mine, machine] }
const radio = (mode: string) => document.querySelector<HTMLInputElement>(`dialog input[value="${mode}"]`)!
const postBodies = () => request.mock.calls.filter(call => call[2] === 'POST').map(call => call[3])
const describeAccess = async () => {
  await click('Customize with my agent')
  const field = document.querySelector('dialog textarea')!
  await act(async () => {
    Object.getOwnPropertyDescriptor(HTMLTextAreaElement.prototype, 'value')!.set!.call(field, 'Let the release lead reply, and everyone else ask.')
    field.dispatchEvent(new Event('input', { bubbles: true }))
  })
  await click('Review access')
}
const ready = { status: 'ready', default_level: 'ask', draft_ref: 'review:current', exceptions: [
  { name: 'Release lead', level: 'reply' }, { name: 'Reviewer', level: 'read' }, { name: 'External', level: 'none' },
] }

it('combines the cloud choices, defaults to private and never carries cloud rights to a machine', async () => {
  request.mockResolvedValueOnce(supported)
  await open()
  expect(radio('mine').checked).toBe(true)
  await act(async () => radio('collaborate').click())
  await click('Change')
  expect(document.querySelectorAll('dialog [aria-pressed]')).toHaveLength(2)
  expect(dialogButton('Launch')).toBeUndefined()
  await click('Build box')
  expect(radio('ask')).toBeNull()
  await click('Review setup')
  await click('Run online')
  expect(postBodies()).toEqual([{ key: source.chatKey, place: machine }])
})

it.each(['mine', 'ask', 'collaborate'])('commits only the explicitly reviewed %s scope', async mode => {
  request.mockResolvedValueOnce(supported)
  await open()
  await act(async () => radio('ask').click())
  await act(async () => radio(mode).click())
  expect(postBodies()).toEqual([])
  expect(dialogText()?.includes('co-owners')).toBe(mode !== 'mine')
  await click('Run online')
  expect(postBodies()).toEqual([mode === 'mine'
    ? { key: source.chatKey, place: mine }
    : { key: source.chatKey, place: team, access: { mode } }])
  expect(enqueue).not.toHaveBeenCalled()
})

it('asks the source agent for a draft and submits only its reviewed server reference', async () => {
  request.mockResolvedValueOnce(supported).mockResolvedValueOnce(ready)
  await open()
  await describeAccess()
  expect(enqueue).toHaveBeenCalledWith({ tabId: source.tabId, message: expect.stringContaining('continue_access_draft') })
  const query = new URL(request.mock.calls[1][1], 'https://example.com').searchParams
  expect(query.get('key')).toBe(source.chatKey)
  expect(query.get('request_id')).toBeTruthy()
  expect(enqueue.mock.calls[0][0].message).toContain(query.get('request_id'))
  expect(postBodies()).toEqual([])
  expect(send).not.toHaveBeenCalled()
  for (const label of ['Ask only', 'Read and reply', 'Read and ask', 'No access', 'co-owners']) expect(dialogText()).toContain(label)
  await click('Run online')
  expect(postBodies()).toEqual([{ key: source.chatKey, place: team, access: { mode: 'custom', draft_ref: ready.draft_ref } }])
  expect(send).toHaveBeenCalledTimes(1)
})

it('invalidates a previously reviewed scope after editing and refuses unknown people without a fallback', async () => {
  request.mockResolvedValueOnce(supported).mockResolvedValueOnce(ready).mockResolvedValueOnce({ status: 'error', error: 'Ambiguous name' })
  await open()
  await describeAccess()
  await click('Edit request')
  expect(dialogButton('Run online')).toBeUndefined()
  await click('Review access')
  expect(document.querySelector('[role="alert"]')?.textContent).toContain('Ambiguous name')
  expect(dialogButton('Run online')).toBeUndefined()
  await click('Back')
  await click('Not now')
  expect(postBodies()).toEqual([])
  expect(send).not.toHaveBeenCalled()
})

it('ignores a late draft after Back and does not move or share', async () => {
  let finish!: (value: typeof ready) => void
  request.mockResolvedValueOnce(supported).mockReturnValueOnce(new Promise(resolve => { finish = resolve }))
  await open()
  await describeAccess()
  expect(dialogText()).toContain('Waiting')
  await click('Back')
  await act(async () => finish(ready))
  expect(radio('mine').checked).toBe(true)
  expect(dialogText()).not.toContain('Release lead')
  expect(postBodies()).toEqual([])
})

it('uses the linked machine without a Team or a working company connection', async () => {
  request.mockResolvedValueOnce({ places: [{ ...mine, problem: 'No binding' }, machine] })
  await open()
  expect(dialogText()).toContain('Build box')
  expect(dialogText()).not.toContain('No binding')
  await click('Review setup')
  expect(request).toHaveBeenCalledTimes(1)
  await click('Run online')
  expect(request.mock.calls[1][3]).toEqual({ key: source.chatKey, place: machine })
})

it('does not pick a company by list order for an unbound private chat', async () => {
  const first = { ...mine, name: 'Studio', team: '', connection: 'studio' }
  const second = { ...mine, name: 'Design', team: '', connection: 'design' }
  request.mockResolvedValueOnce({ places: [first, second] })
  await open()
  expect(dialogButton('Run online')).toBeUndefined()
  expect(dialogText()).toContain('Studio')
  await click('Company cloud · Design')
  expect(dialogText()).toContain('Company cloud · Design')
  expect(dialogText()).toContain('Just me')
  expect(request).toHaveBeenCalledTimes(1)
  await click('Run online')
  expect(request.mock.calls[1][3]).toEqual({ key: source.chatKey, place: second })
})

it('shows a linked machine failure rather than sending the user to start a Team', async () => {
  request.mockResolvedValueOnce({ places: [{ ...mine, problem: 'Missing binding' }, { ...machine, problem: 'Offline' }] })
  await open()
  expect(dialogText()).toContain('Build box: Offline')
  expect(dialogText()).not.toContain('Missing binding')
  expect(send).not.toHaveBeenCalled()
})

it('uses a fixed cloud title and shows the App name separately', async () => {
  request.mockResolvedValueOnce({ places: [mine, team] })
  await act(async () => root.render(<ContinueDestinationDialog {...source} app={{ id: 'items', title: 'Move inventory' }} close={vi.fn()} />))
  expect(document.querySelector('#continue-title')?.textContent).toBe('Move to cloud')
  expect(dialogText()).toContain('Move inventory')
  expect(send).not.toHaveBeenCalled()
})

it('runs online with one click when the server decides the place (#9057)', async () => {
  request.mockReset().mockImplementation(async (_target, path, method) =>
    method === 'GET' ? { places: [mine, team], one_click: true } : path === '/continue-online/run' ? { status: 'moving' } : { ref: 'unused' })
  const preparing = vi.fn()
  window.addEventListener('agentworks:continue-preparing', preparing)
  await open()
  expect(request.mock.calls.map(call => [call[1], call[2]])).toEqual([['/continue-online/destinations', 'GET'], ['/continue-online/run', 'POST']])
  expect(request.mock.calls[1][3]).toEqual({ key: source.chatKey })
  expect(send).not.toHaveBeenCalled()
  expect(preparing).toHaveBeenCalledTimes(1)
  expect(document.querySelector('dialog')).toBeNull()
  window.removeEventListener('agentworks:continue-preparing', preparing)
})

it('asks which server once when several could take the chat, then starts the move (#9057)', async () => {
  const first = { ...mine, name: 'Studio', team: '', connection: 'studio' }
  const second = { ...mine, name: 'Design', team: '', connection: 'design' }
  request.mockReset().mockImplementation(async (_target, path, method) =>
    method === 'GET' ? { places: [first, second], one_click: true, choose_server: true } : path === '/continue-online/run' ? { status: 'moving' } : { ref: 'unused' })
  await open()
  expect(request).toHaveBeenCalledTimes(1)
  await click('Company cloud · Design')
  await click('Run online')
  expect(request.mock.calls[1].slice(1, 4)).toEqual(['/continue-online/run', 'POST', { key: source.chatKey, place: second }])
  expect(send).not.toHaveBeenCalled()
  expect(document.querySelector('dialog')).toBeNull()
})

it('says why one click could not start and offers no destination picker (#9057)', async () => {
  request.mockReset().mockImplementation(async (_target, path, method) => {
    if (method === 'GET') return { places: [mine, team], one_click: true }
    throw new Error('Ask the owner to keep one Team online project.')
  })
  await open()
  expect(dialogText()).toContain('Ask the owner to keep one Team online project.')
  expect(dialogButton('Just me')).toBeUndefined()
})

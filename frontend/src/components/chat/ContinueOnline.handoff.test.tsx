// @vitest-environment happy-dom
import React, { act } from 'react'
import { createRoot } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { useContinueOnlineStatus } from './useContinueOnlineStatus'
import { ContinueOnlinePlanCard, HandOffCard } from './ContinueOnline'

const mockTeamRequest = vi.fn()
const mockOpenAppProduct = vi.fn()
const mockOpenProjectInPlace = vi.fn()

vi.mock('../../products/work/teamApi', () => ({
  teamRequest: (...args: unknown[]) => mockTeamRequest(...args),
  teamFailure: (cause: unknown) => ({ message: String(cause) }),
  forgetOnlineProjects: () => undefined,
  teamChanged: () => undefined,
}))

vi.mock('../../products/work/openOwnOnlineAgent', () => ({
  openOwnOnlineAgent: () => false,
}))

vi.mock('../../utils/appNavigation', () => ({
  openAppProduct: (...args: unknown[]) => mockOpenAppProduct(...args),
}))

vi.mock('../../utils/openProjectInPlace', () => ({
  openProjectInPlace: (...args: unknown[]) => mockOpenProjectInPlace(...args),
}))

vi.mock('../../stores/useConnectedWorkStore', () => ({
  hasDesktopConnections: () => false,
  useConnectedWorkStore: { getState: () => ({ connections: [] }) },
}))

vi.mock('../../utils/agentPurposeDraft', () => ({
  sendToTab: () => undefined,
}))

Object.assign(globalThis, { IS_REACT_ACT_ENVIRONMENT: true })

describe('HandOffCard (#6900)', () => {
  beforeEach(() => {
    mockTeamRequest.mockReset()
  })

  afterEach(() => {
    vi.restoreAllMocks()
  })

  it('uses items_only=1 for background checks and requests full preview only when compose opens', async () => {
    mockTeamRequest.mockImplementation((_target: unknown, path: string) => {
      if (path.includes('items_only=1')) {
        return Promise.resolve({ ready: false, repos: [], items: [] })
      }
      return Promise.resolve({
        ready: true,
        server: 'example.com',
        online_project_name: 'Online',
        repos: [{ name: 'app', remote: 'org/app', default_branch: 'main', dirty_count: 0, unpushed: 0, fetch: 'ok' }],
        items: [],
      })
    })

    const host = document.createElement('div')
    const root = createRoot(host)
    try {
      await act(async () => {
        root.render(<HandOffCard project="proj-1" chatKey="chat-1" streaming={false} />)
      })

      expect(mockTeamRequest).toHaveBeenCalledTimes(1)
      expect(mockTeamRequest).toHaveBeenLastCalledWith({ project: 'proj-1' }, '/hand-offs?key=chat-1&items_only=1')

      // Opening the Hand-off compose UI triggers the full preview (without items_only=1).
      await act(async () => {
        window.dispatchEvent(new CustomEvent('agentworks:hand-off-open', { detail: { project: 'proj-1', chatKey: 'chat-1' } }))
      })

      expect(mockTeamRequest).toHaveBeenCalledTimes(2)
      expect(mockTeamRequest).toHaveBeenLastCalledWith({ project: 'proj-1' }, '/hand-offs?key=chat-1')
    } finally {
      await act(async () => root.unmount())
    }
  })
})

it('mirrors only the mounted plan across retries and tab switches without another read', async () => {
  const host = document.createElement('div')
  const root = createRoot(host)
  function Header() {
    const first = useContinueOnlineStatus('first')
    const second = useContinueOnlineStatus('second')
    return <output>{first ?? '-'}:{second ?? '-'}</output>
  }
  const show = (tab: string) => act(async () => {
    root.render(<><Header />{tab && <ContinueOnlinePlanCard project="project" chatKey={'chat:' + tab} tabId={tab} streaming={false} />}</>)
  })
  const status = () => host.querySelector('output')?.textContent
  const plan = { id: 'one', files: [], setup: [], repos: [], skipped: [], ready: true }
  mockTeamRequest.mockReset()
    .mockResolvedValueOnce({ ...plan, status: 'failed' })
    .mockResolvedValueOnce({ ...plan, id: 'two', status: 'moving' })
  try {
    await show('first')
    expect(status()).toBe('failed:-')
    expect(host.querySelector('#online-plan-first')).toBeTruthy()
    await act(async () => {
      window.dispatchEvent(new CustomEvent('agentworks:continue-preparing', { detail: { tabId: 'first' } }))
    })
    expect(status()).toBe('preparing:-')
    expect(host.querySelector('#online-plan-first')).toBeTruthy()
    await show('second')
    expect(status()).toBe('-:moving')
    expect(host.querySelector('#online-plan-first')).toBeNull()
    await show('')
    expect(status()).toBe('-:-')
    expect(mockTeamRequest).toHaveBeenCalledTimes(2)
  } finally {
    await act(async () => root.unmount())
  }
})

it('shows unresolved setup first and updates the task summary without transferring anything', async () => {
  const host = document.createElement('div')
  const root = createRoot(host)
  mockTeamRequest.mockReset().mockResolvedValue({
    status: 'proposed', id: 'proposal', project_name: 'Demo', space: 'team', messages: 4, files: [], setup: [], skipped: [],
    notices: ['Check GitHub access'],
    repos: [{ name: 'service', branch: 'main', head: '0123456789abcdef', files: [{ path: 'ui.ts' }], changed: 1, unpushed: 0, fetch: 'ok' }],
    review: [
      { id: 'one', label: 'Slack', group: 'Apps & MCPs', selected: true, project_wide: true },
      { id: 'two', label: 'Google Apps', group: 'Apps & MCPs', selected: false, agent_skipped: true },
      { id: 'job', label: 'Daily', group: 'Schedules', selected: false },
    ],
  })
  try {
    await act(async () => { root.render(<ContinueOnlinePlanCard project="demo" chatKey="source" tabId="proposal" streaming={false} />) })
    const summaries = () => [...host.querySelectorAll('summary')].map(node => node.textContent).join(' ')
    expect(host.textContent!.indexOf('Check GitHub access')).toBeGreaterThanOrEqual(0)
    expect(host.textContent!.indexOf('Check GitHub access')).toBeLessThan(host.textContent!.indexOf('Chat & files'))
    expect(summaries()).toContain('service / main · 01234567 · push new branch')
    await act(async () => { host.querySelector<HTMLInputElement>('[aria-label="Send service/ui.ts"]')!.click() })
    expect(summaries()).toContain('01234567 · no push')
    expect(summaries()).not.toContain('code change')
    expect(summaries()).toContain('Slack')
    expect(summaries()).not.toContain('Google Apps')
    expect(host.textContent).toContain('People working in this project')
    const boxes = host.querySelectorAll<HTMLInputElement>('label input[type=checkbox]')
    expect(boxes[2].checked).toBe(false)
    await act(async () => { boxes[0].click(); boxes[1].click() })
    expect(summaries()).toContain('Google Apps')
    expect(summaries()).not.toContain('Slack')
    expect(host.textContent).not.toContain('People working in this project')
    expect(mockTeamRequest).toHaveBeenCalledTimes(1)
  } finally {
    await act(async () => root.unmount())
  }
})

it('opens a private Just me online sibling directly in its own online project on web (#8958)', async () => {
  const host = document.createElement('div')
  const root = createRoot(host)
  mockOpenAppProduct.mockReset()
  mockTeamRequest.mockReset().mockResolvedValue({
    status: 'moved',
    id: 'moved-1',
    project_name: 'Demo · Just me',
    space: 'mine',
    messages: 4,
    files: [],
    setup: [],
    skipped: [],
    repos: [],
    done: { project: 'online-mine-1', project_name: 'Demo · Just me', agent: 'Remember Mango', chat_id: '22300ce8', setup_state: 'ready' },
  })
  try {
    await act(async () => { root.render(<ContinueOnlinePlanCard project="mac-1" chatKey="mac-1:chat:c1" tabId="tab-1" streaming={false} />) })
    const btn = [...host.querySelectorAll('button')].find(el => el.textContent?.includes('Open the online chat'))
    expect(btn).toBeTruthy()
    await act(async () => { btn!.click() })
    expect(mockOpenAppProduct).toHaveBeenCalledWith({ surface: 'work', id: 'online-mine-1', agent: '22300ce8' })
  } finally {
    await act(async () => root.unmount())
  }
})

it('settles an App proposal moved in another view and stays settled after reload', async () => {
  const host = document.createElement('div')
  const root = createRoot(host)
  const plan = { id: 'app-plan', app: 'items', ready: true, files: [], setup: [], repos: [], skipped: [], project_name: 'Project' }
  const moved = { ...plan, status: 'moved', done: { project: 'online', chat_id: 'agent', setup_state: 'ready' } }
  mockTeamRequest.mockReset().mockResolvedValueOnce({ ...plan, status: 'proposed' }).mockResolvedValue(moved)
  const show = (key: string) => act(async () => root.render(<ContinueOnlinePlanCard key={key} project="local" chatKey="app-chat" tabId="tab" streaming={false} />))
  try {
    await show('first')
    expect(host.textContent).toContain('Move online')
    await act(async () => { document.dispatchEvent(new Event('visibilitychange')) })
    expect(host.textContent).toContain('Open the online chat')
    await show('second')
    expect(host.textContent).not.toMatch(/Move online|Cancel/)
    expect(mockTeamRequest.mock.calls.every(call => !call[2])).toBe(true)
  } finally { await act(async () => root.unmount()) }
})

it('retains retry on failure and clears the App choice on cancellation', async () => {
  const rootNode = document.createElement('div')
  const root = createRoot(rootNode)
  const plan = { id: 'one', app: 'items', ready: true, files: [], setup: [], repos: [], skipped: [], project_name: 'Project' }
  mockTeamRequest.mockReset().mockResolvedValueOnce({ ...plan, status: 'failed' })
    .mockResolvedValueOnce({ ...plan, status: 'failed' }).mockResolvedValueOnce({})
  const click = (label: string) => act(async () => { [...rootNode.querySelectorAll('button')].find(b => b.textContent === label)!.click() })
  try {
    await act(async () => root.render(<ContinueOnlinePlanCard project="local" chatKey="app-chat" tabId="tab" streaming={false} />))
    await click('Try again')
    expect(rootNode.textContent).toContain('Try again')
    await click('Cancel')
    expect(rootNode.textContent).not.toMatch(/Try again|Cancel/)
    expect(mockTeamRequest.mock.calls.slice(1).map(call => call[3].action)).toEqual(['move', 'cancel'])
  } finally { await act(async () => root.unmount()) }
})

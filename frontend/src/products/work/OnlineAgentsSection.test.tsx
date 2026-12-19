// @vitest-environment happy-dom
import { act } from 'react'
import { createRoot } from 'react-dom/client'
import { afterEach, describe, expect, it, vi } from 'vitest'
import type { OrgSharedBot, OrgSharedBotsResponse } from '../../api/orgAgents'

const state = vi.hoisted(() => ({ resp: { bots: [], can_share_online: true } as OrgSharedBotsResponse }))

vi.mock('../../api/orgAgents', async importOriginal => ({
  ...await importOriginal<typeof import('../../api/orgAgents')>(),
  orgAgentsApi: { list: vi.fn(async () => state.resp), pin: vi.fn(async () => undefined) },
}))
const nav = vi.hoisted(() => ({ open: vi.fn() }))
vi.mock('../../utils/appNavigation', async importOriginal => ({
  ...await importOriginal<typeof import('../../utils/appNavigation')>(),
  openAppProduct: nav.open,
}))
vi.mock('../../components/workspace/SidebarPinnedOrgAgents', () => ({ SidebarPinnedOrgAgents: () => <div data-testid="old-pins" /> }))

import { orgAgentsApi } from '../../api/orgAgents'
import { TeamRoutes } from './TeamRoutes'
import type { TeamPanelAgent } from './TeamPanel'
import { OnlineAgentsSection, SidebarPinnedAgents } from './OnlineAgentsSection'

const bot = (id: string, extra: Partial<OrgSharedBot>): OrgSharedBot => ({
  id, project_id: 'p', project_name: 'Space', chat_key: `p::${id}`, tab: id, address: `addr-${id}`, name: id, maker_id: 'm', maker_name: 'Maker',
  mine: false, can_manage: false, online: true, purpose: '', examples: [], questions_only: false, functions: [], ...extra,
})

async function render(node = <OnlineAgentsSection />) {
  const host = document.createElement('div')
  document.body.appendChild(host)
  const root = createRoot(host)
  await act(async () => root.render(node))
  await act(async () => { await Promise.resolve() })
  return { host, root }
}

afterEach(() => { document.body.innerHTML = ''; localStorage.clear() })

describe('OnlineAgentsSection', () => {
  it('shows maintained then pinned; no space rows', async () => {
    state.resp = { bots: [bot('pinned', { pinned: true }), bot('other', {}), bot('mine', { can_maintain: true })], can_share_online: true, online_agents_v1: true }
    const { host, root } = await render()
    const rows = [...host.querySelectorAll('[data-testid="team-agent-row"]')].map(el => el.textContent || '')
    expect(rows).toHaveLength(2)
    expect(rows[0]).toContain('mine')
    expect(rows[1]).toContain('pinned')
    expect(host.textContent).not.toContain('Space')
    act(() => root.unmount())
  })

  it('shows the first eight and opens the rest on request', async () => {
    state.resp = { bots: Array.from({ length: 10 }, (_, i) => bot(`a${i}`, { can_maintain: true })), can_share_online: true, online_agents_v1: true }
    const { host, root } = await render()
    const rows = () => host.querySelectorAll('[data-testid="team-agent-row"]').length
    expect(rows()).toBe(8)
    const more = [...host.querySelectorAll('button')].find(b => b.textContent === 'Show all 10')!
    act(() => more.click())
    expect(rows()).toBe(10)
    act(() => root.unmount())
  })

  it('shows the most recently used first, and says so when loading fails', async () => {
    const own = { can_maintain: true }
    state.resp = { bots: [bot('old', { ...own, last_active_at: '2026-01-01T00:00:00Z' }), bot('new', { ...own, last_active_at: '2026-02-01T00:00:00Z' })], can_share_online: true, online_agents_v1: true }
    let r = await render()
    expect([...r.host.querySelectorAll('[data-testid="team-agent-row"]')].map(el => el.textContent)).toEqual([expect.stringContaining('new'), expect.stringContaining('old')])
    act(() => r.root.unmount())
    vi.mocked(orgAgentsApi.list).mockRejectedValueOnce(new Error('offline'))
    r = await render()
    expect(r.host.textContent).toContain('Could not load online agents.')
    act(() => r.root.unmount())
  })

  it('shows chats with the same name in one project once, and opens the own one as a normal chat', async () => {
    const own = { can_maintain: true, mine: true, name: 'Helper' }
    state.resp = { bots: [bot('old', { ...own, chat_key: 'p:chat:old', last_active_at: '2026-01-01T00:00:00Z' }), bot('new', { ...own, chat_key: 'p:chat:new', last_active_at: '2026-02-01T00:00:00Z' })], can_share_online: true, online_agents_v1: true }
    const { host, root } = await render()
    expect(host.querySelectorAll('[data-testid="team-agent-row"]')).toHaveLength(1)
    act(() => host.querySelector<HTMLButtonElement>('[aria-label="Open Helper"]')!.click())
    expect(nav.open).toHaveBeenCalledWith({ surface: 'work', id: 'p', agent: 'new' })
    act(() => root.unmount())
  })

  it('lists Team agents first, each agent once, and says when a Mac is off', async () => {
    state.resp = { bots: [
      bot('elsewhere', { can_maintain: true, last_active_at: '2026-02-01T00:00:00Z' }),
      bot('here', { can_maintain: true, project_id: 'team-space' }),
      bot('both', { pinned: true, chat_key: 'team-space:chat:both' }),
    ], can_share_online: true, online_agents_v1: true }
    const base = { person: 'Maker', mine: false, can_message: true, shared: true }
    const agents = [
      { ...base, id: 'x', watch_key: 'team-space:chat:both', name: 'both', address: 'agent:x', online: true, place: 'server' },
      { ...base, id: 'y', name: 'laptop', address: 'agent:y', online: false, place: 'mac' },
    ] as TeamPanelAgent[]
    const { host, root } = await render(<TeamRoutes agents={agents} target={{ project: 'here' }} scope="t" openOwn={() => undefined} unifiedShare teamProjects={['team-space']} />)
    const rows = [...host.querySelectorAll('[data-testid="team-agent-row"]')]
    expect(rows.map(row => row.querySelector('.font-medium')?.textContent)).toEqual(['both', 'laptop', 'here', 'elsewhere'])
    expect(rows[1].textContent).toContain('Mac is off')
    expect(rows.map(row => row.querySelector('[data-testid="agent-place"]')?.getAttribute('data-place'))).toEqual(['online', 'mac', 'online', 'online'])
    expect(host.querySelector('[aria-label="Unpin both"]')).not.toBeNull()
    act(() => host.querySelector<HTMLButtonElement>('[aria-label="Pin elsewhere"]')!.click())
    expect(orgAgentsApi.pin).toHaveBeenCalledWith('p', 'p::elsewhere', true, undefined)
    act(() => root.unmount())
  })

  it('shows pinned online agents in the left menu', async () => {
    state.resp = { bots: [bot('kept', { pinned: true }), bot('mine', { can_maintain: true })], can_share_online: true, online_agents_v1: true }
    const { host, root } = await render(<SidebarPinnedAgents activeServer="srv-1" />)
    expect([...host.querySelectorAll('[data-testid="sidebar-pinned-online-agent"]')].map(el => el.textContent)).toEqual([expect.stringContaining('kept')])
    act(() => root.unmount())
  })

  it('says how to add one when empty, and keeps the old section with the flag off', async () => {
    state.resp = { bots: [], can_share_online: true, online_agents_v1: true }
    let r = await render()
    expect(r.host.textContent).toContain('None yet. Use the cloud icon on a chat to put it online.')
    act(() => r.root.unmount())
    r = await render(<SidebarPinnedAgents activeServer="srv-1" />)
    expect(r.host.innerHTML).toBe('')
    act(() => r.root.unmount())
    state.resp = { bots: [], can_share_online: true }
    r = await render()
    expect(r.host.innerHTML).toBe('')
    act(() => r.root.unmount())
    r = await render(<SidebarPinnedAgents activeServer="srv-1" />)
    expect(r.host.querySelector('[data-testid="old-pins"]')).not.toBeNull()
    act(() => r.root.unmount())
  })
})

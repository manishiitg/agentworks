// @vitest-environment happy-dom
import React, { act } from 'react'
import { createRoot } from 'react-dom/client'
import { expect, it, vi } from 'vitest'
import { rowDropMode, SidebarCrewAgents, type SidebarLoadedAgents } from './SidebarCrewAgents'
import { workConversationAgent, workConversationKey } from '../../utils/workConversationKey'
import { useTerminalConversationSelection } from '../../products/work/terminalConversationSelection'
import { captureChatIdentity } from '../../utils/chatIdentity'
import { getRawActiveWorkspaceId } from '../../utils/desktopConnection'
vi.mock('../../services/clientEvents', () => ({ reportClientEvent: vi.fn() }))
const f = vi.hoisted(() => ({ remove: vi.fn(), select: vi.fn(), open: vi.fn(), markUnread: vi.fn(), copy: vi.fn(), fork: vi.fn(), setSidebarHidden: vi.fn(), hidden: new Set<string>(), active: 'a', chatTabsExtra: {} as Record<string, unknown>, tabEvents: {} as Record<string, unknown[]>, canHide: false, extra: [] as Record<string, unknown>[], closedExtra: [] as Record<string, unknown>[], groups: {} as Record<string, string>, edit: vi.fn(async (..._args: unknown[]) => {}), moveGroupUnder: vi.fn(async (..._args: unknown[]) => ({ groups: {}, moved: [], skipped: [] })), team: {} as Record<string, unknown>, teamAgent: undefined as Record<string, unknown> | undefined, teamAgentsByKey: {} as Record<string, Record<string, unknown>>, watches: { bySession: new Map(), byChatKey: new Map(), byChatId: new Map() }, pendingDrafts: new Map<string, { count: number; label: string }>() }))
vi.mock('../chat/AgentCard', async importOriginal => ({
 ...await importOriginal<typeof import('../chat/AgentCard')>(),
 useCrewAgentsStore: () => ({ projectId: 'crew', agents: [
  { tabId: 'b', name: 'Second', sidebarOrder: 0, sidebarHidden: f.hidden.has('b'), actions: { forkTo: f.copy, fork: f.fork, ...(f.canHide ? { setSidebarHidden: f.setSidebarHidden } : {}) }, info: { name: 'Second', onRemove: f.remove } },
  { tabId: 'a', name: 'First', sidebarOrder: 1 }, { tabId: 'h', name: 'Third', sidebarOrder: 3, sidebarHidden: f.hidden.has('h') }, ...f.extra,
 ], closed: [{ key: 'closed', name: 'Closed fixture', sidebarOrder: 2, sidebarHidden: f.hidden.has('closed'), open: f.open }, ...f.closedExtra] }),
 AgentHoverCard: ({ children }: { children: React.ReactNode }) => <span data-details-card>{children}</span>,
}))
vi.mock('../../stores/useChatStore', () => ({ useChatStore: (select: (s: unknown) => unknown) => select({ activeTabId: f.active, chatTabs: {b:{sessionId:'second-session'}, ...f.chatTabsExtra}, tabEvents: f.tabEvents, activeSessionsCache: f.hidden.size ? [{session_id:'second-session',last_activity:new Date(Date.now()-41*60_000).toISOString()}] : [], markTabUnread: f.markUnread }) }))
vi.mock('../../stores/useLLMStore', () => ({ useLLMStore: (select: (s: unknown) => unknown) => select({ providerManifest: [] }) }))
vi.mock('../../stores/useAuthStore', () => ({ useAuthStore: (select: (s: unknown) => unknown) => select({ user: { id: 'sidebar-owner' } }) }))
vi.mock('../../products/work/teamApi', () => ({ useTeamTab: () => f.team, teamAgentFor: (_agents: unknown, key?: string) => (key ? f.teamAgentsByKey[key] : undefined) ?? f.teamAgent, teamAgentForTab: () => f.teamAgent, agentSetupForTab: () => undefined, crewPairManage: vi.fn().mockResolvedValue({ ok: true }) }))
vi.mock('./SidebarWatchMarks', async importOriginal => ({ ...await importOriginal<typeof import('./SidebarWatchMarks')>(), useProjectActiveWatches: () => f.watches, useProjectPendingDrafts: () => f.pendingDrafts }))
vi.mock('../../products/work/OwnTerminalAgents', () => ({ OwnTerminalAgents: () => null }))
vi.mock('../chat/agentMenuState', () => ({ useAgentMenuState: (_tab: string, activity?: string) => activity || null }))
vi.mock('./agentGroups', async importOriginal => ({ ...await importOriginal<typeof import('./agentGroups')>(), useAgentGroups: () => f.groups, useAgentGroupsStore: { getState: () => ({ edit: (_project: string, change: unknown) => f.edit(change), moveGroupUnder: (project: string, group: string, target: string, makeWorker?: boolean) => f.moveGroupUnder(project, group, target, makeWorker) }) } }))
Object.assign(globalThis, { IS_REACT_ACT_ENVIRONMENT: true })

const drag = (type: string, target: Element) => {
 const event = new Event(type, { bubbles: true, cancelable: true })
 Object.defineProperty(event, 'dataTransfer', { value: { setData: () => {}, effectAllowed: '', dropEffect: '' } })
 target.dispatchEvent(event)
}

// #8418: the old path attempted to reorder tabs across projects and refused the drop.
it('drags a linked agent before a local one without groups and keeps that order on reopening', async () => {
 const host = document.createElement('div'), root = createRoot(host)
 const moveTab = vi.fn()
 f.extra = [
  { key: 'crew:chat:a', tabId: 'local', name: 'Local task', actions: { orderKey: 'crew:chat:a', dropHere: moveTab } },
  { key: 'other:chat:b', tabId: 'remote', name: 'Linked task', place: 'server' },
 ]
 const render = () => root.render(<SidebarCrewAgents projectId="crew" />)
 try {
  await act(async () => render())
  const row = host.querySelector('[data-sidebar-agent-row="other:chat:b"][draggable="true"]')!
  await act(async () => drag('dragstart', row))
  const gap = host.querySelector('[data-sidebar-drop-before="agent:crew:chat:a"]')!
  await act(async () => drag('drop', gap))
  await act(async () => root.render(null))
  await act(async () => render())
  const rows = Array.from(host.querySelectorAll('[data-sidebar-agent-row]'), r => r.getAttribute('data-sidebar-agent-row'))
  expect(rows.filter(key => key?.includes(':chat:'))).toEqual(['other:chat:b', 'crew:chat:a'])
  expect(moveTab).not.toHaveBeenCalled()
 } finally { f.extra = []; localStorage.clear(); await act(async () => root.unmount()) }
})

it('lets a person put an agent above a group and move the whole group back', async () => {
 const host = document.createElement('div'), root = createRoot(host)
 f.groups = { member: 'CLI agents' }
 f.extra = [
  { tabId: 'member', key: 'member', name: 'Tools', actions: { orderKey: 'member' } },
  { tabId: 'lead', key: 'lead', name: 'Lead', actions: { orderKey: 'lead' } },
 ]
 const live = () => root.render(<SidebarCrewAgents projectId="crew" />)
 const group = () => host.querySelector('[aria-label="Group CLI agents"]')!
 try {
  f.edit.mockClear()
  localStorage.clear()
  await act(async () => live())
  const lead = host.querySelector('[aria-label="More for Lead"]')!.closest('[draggable="true"]')!
  await act(async () => drag('dragstart', lead))
  const gap = host.querySelector('[data-sidebar-drop-before="group:CLI agents"]')!
  expect(gap).toBeTruthy()
  // Drop strip must not shift rows below it during dragstart (zero-height overlay).
  expect(gap.parentElement?.className).toContain('h-0')
  expect(gap.className).toContain('absolute')
  await act(async () => { drag('dragover', gap); drag('drop', gap) })
  expect(host.textContent!.indexOf('Lead')).toBeLessThan(host.textContent!.indexOf('CLI agents'))
  expect(group().textContent).toContain('Tools')
  expect(group().textContent).not.toContain('Lead')
  expect(f.edit).not.toHaveBeenCalled()

  await act(async () => root.render(<SidebarCrewAgents projectId="crew" loaded={{
   local: true,
   closed: [],
   agents: [
    { tabId: 'member', key: 'member', name: 'member', isDefault: false },
    { tabId: 'lead', key: 'lead', name: 'lead', isDefault: false },
   ],
  }} />))
  expect(host.textContent!.indexOf('lead')).toBeLessThan(host.textContent!.indexOf('CLI agents'))
  await act(async () => live())
  await act(async () => drag('dragstart', group().querySelector('[draggable="true"]')!))
  const aboveLead = host.querySelector('[data-sidebar-drop-before="agent:lead"]')!
  await act(async () => drag('drop', aboveLead))
  expect(host.textContent!.indexOf('CLI agents')).toBeLessThan(host.textContent!.indexOf('Lead'))
  expect(group().textContent).toContain('Tools')

  const leadAgain = host.querySelector('[aria-label="More for Lead"]')!.closest('[draggable="true"]')!
  await act(async () => drag('dragstart', leadAgain))
  await act(async () => drag('drop', group().querySelector('[draggable="true"]')!))
  expect(f.edit).toHaveBeenCalledWith({ op: 'move', key: 'lead', group: 'CLI agents' })
 } finally { f.groups = {}; f.extra = []; f.edit.mockClear(); localStorage.clear(); await act(async () => root.unmount()) }
})

// #7988: the source is context, not a worker parent, even with the original Mac chat absent.
it('shows a continued agent at the top level without a second origin line', async () => {
 const host = document.createElement('div'), root = createRoot(host)
 f.extra = [{ key: 'continued', tabId: 'continued', name: 'Report', place: 'server', continuedFromMac: 'Maker' }]
 try {
  await act(async () => root.render(<SidebarCrewAgents projectId="crew" />))
  const row = host.querySelector('[data-id="continued"]')
  expect(row?.textContent).not.toContain('Continued from Maker’s Mac')
  expect(row?.hasAttribute('data-nested')).toBe(false)
 } finally { f.extra = []; await act(async () => root.unmount()) }
})

// #2952: flattening preserves the existing order, selected agent and closed access.
it('lists own agents directly in their normal order without group controls', async () => {
 const host = document.createElement('div'), root = createRoot(host)
 try {
  await act(async () => root.render(<SidebarCrewAgents projectId="crew" onSelect={f.select}/>))
  expect([...host.querySelectorAll('[role="listitem"]')].map(row => row.textContent)).toEqual(['Second', 'First', 'Third'])
  expect(host.querySelector('[aria-current="page"]')?.textContent).toBe('First')
  await act(async () => host.querySelector<HTMLButtonElement>('[aria-current="page"]')!.click())
  expect(f.select).toHaveBeenCalledWith('a')
  expect(host.querySelector('select, form, [data-details-card]')).toBeNull()
  await act(async () => [...host.querySelectorAll('button')].find(row => row.textContent?.includes('Closed agents'))!.click())
  await act(async () => [...host.querySelectorAll('button')].find(row => row.textContent==='Closed fixture')!.click())
  expect(f.open).toHaveBeenCalledOnce()
 } finally { await act(async () => root.unmount()) }
})

// #6242: with an app chat active, opening a native chat left both rows looking selected. Only the shown chat's row may.
it('selects no app agent row while a native chat is shown, and an app row click closes the native chat', async () => {
 const host = document.createElement('div'), root = createRoot(host)
 f.select.mockClear()
 useTerminalConversationSelection.setState({ selection: { projectId: 'crew', target: { project: 'crew', connection: 'local' }, agent: { id: 'native', name: 'Native' }, owner: true, kind: 'terminal', identity: captureChatIdentity(), workspace: getRawActiveWorkspaceId() } })
 try {
  await act(async () => root.render(<SidebarCrewAgents projectId="crew" onSelect={f.select}/>))
  expect(host.querySelector('[aria-current="page"]')).toBeNull()
  await act(async () => [...host.querySelectorAll<HTMLButtonElement>('[role="listitem"]')].find(row => row.textContent === 'First')!.click())
  expect(useTerminalConversationSelection.getState().selection).toBeUndefined()
  expect(f.select).toHaveBeenCalledWith('a')
  expect(host.querySelector('[aria-current="page"]')?.textContent).toBe('First')
 } finally { useTerminalConversationSelection.setState({ selection: undefined }); await act(async () => root.unmount()) }
})

it('shows sharing marks only on shared agents and leaves private agents clean', async () => {
 const host = document.createElement('div'), root = createRoot(host)
 f.extra = Array.from({ length: 5 }, (_, index) => ({
  tabId: `shared-${index}`, name: `Shared agent ${index}`,
  teamShare: { paired: false, shared: true, tooltip: 'The Team can ask it' },
 }))
 try {
  await act(async () => root.render(<SidebarCrewAgents projectId="crew" />))
  const privateRow = host.querySelector('[aria-current="page"]')!
  const shared = [...host.querySelectorAll('button[role="listitem"]')].filter(row => row.textContent?.includes('Shared agent'))
  expect(shared).toHaveLength(f.extra.length)
  expect(privateRow.querySelector('[aria-label="The Team can ask it"]')).toBeNull()
  for (const row of shared) {
   expect(row.querySelector('[aria-label="The Team can ask it"]')).not.toBeNull()
   expect(row.getAttribute('title')).toContain('The Team can ask it')
   expect(row.querySelector('[aria-label^="Paired"]')).toBeNull()
  }
 } finally { f.extra = []; await act(async () => root.unmount()) }
})

it('marks an agent unread from its actions menu without opening the chat', async () => {
 const host = document.createElement('div'), root = createRoot(host)
 f.select.mockClear()
 try {
  await act(async () => root.render(<SidebarCrewAgents projectId="crew" onSelect={f.select}/>))
  expect(host.querySelector('[title="Mark as unread"]')).toBeNull()
  await act(async () => host.querySelector<HTMLButtonElement>('[aria-label="More for Second"]')!.click())
  // "Remove agent…" lives here, last, not in the agent's top menu (owner, 20 Nov).
  expect([...host.querySelectorAll('[role="menuitem"]')].map(item => item.textContent)).toEqual(['Mark as unread', 'Fork chat', 'Remove agent…'])
  const unread = host.querySelector<HTMLButtonElement>('[role="menuitem"]')!
  expect(unread.textContent).toBe('Mark as unread')
  await act(async () => unread.click())
  expect(f.markUnread).toHaveBeenCalledWith('b')
  expect(f.select).not.toHaveBeenCalled()
  expect(host.querySelector('[role="menu"]')).toBeNull()
  await act(async () => host.querySelector<HTMLButtonElement>('[aria-label="More for Second"]')!.click())
  await act(async () => [...host.querySelectorAll<HTMLButtonElement>('[role="menuitem"]')].find(item => item.textContent === 'Remove agent…')!.click())
  expect(f.remove).toHaveBeenCalledOnce()
  expect(f.select).not.toHaveBeenCalled()
 } finally { await act(async () => root.unmount()) }
})


// #3092: a shown-again agent returns to the list, and selection doesn't promote hidden rows.
it('hides and shows own agents without moving or clearing the active chat or its time', async () => {
 const host = document.createElement('div'), root = createRoot(host)
 f.canHide = true
 f.hidden = new Set(['closed','h'])
 f.active = 'b'
 const select = vi.fn((tabId: string) => { f.active = tabId })
 const render = () => root.render(<SidebarCrewAgents projectId="crew" onSelect={select} beforeArchive={<span>Project apps</span>}/>)
 const click = async (label: string) => await act(async () => {
  const target = [...host.querySelectorAll('button')].find(row => row.getAttribute('aria-label') === label || row.textContent === label)
  expect(target, label).toBeTruthy()
  target!.click()
  render()
 })
 const hiddenRows = () => [...host.querySelectorAll('[aria-label="Archived agents"] [role="listitem"]')].map(row => row.textContent)
 f.setSidebarHidden.mockImplementation((hidden: boolean) => { if (hidden) f.hidden.add('b'); else f.hidden.delete('b') })
 try {
  await act(async () => render())
  await click('More for Second')
  await click('Archive')
  expect(select).not.toHaveBeenCalled()
  expect([...host.querySelectorAll('[role="listitem"]')].map(row => row.textContent)).toEqual(['First'])
  expect(hiddenRows()).toEqual([])
  expect(host.textContent).toMatch(/Project apps.*Archived · 3/)
  await click('Archived · 3')
  expect(hiddenRows()).toEqual(['Second41m','Closed fixture','Third'])
  expect(host.querySelector('[aria-current="page"]')?.textContent).toBe('Second41m')
  expect(host.querySelector('[aria-current="page"]')?.getAttribute('title')).toContain('last active 41m ago')
  await click('Third')
  expect(select).toHaveBeenCalledWith('h')
  expect(hiddenRows()).toEqual(['Second41m','Closed fixture','Third'])
  await click('More for Second')
  await click('Unarchive')
  expect(f.setSidebarHidden.mock.calls).toEqual([[true],[false]])
  expect([...host.querySelectorAll('[role="listitem"]')].map(row => row.textContent)).toContain('Second41m')
  expect(hiddenRows()).toEqual(['Closed fixture','Third'])
  expect(host.querySelector('[aria-current="page"]')?.textContent).toBe('Third')
 } finally {
  f.hidden.clear()
  f.active = 'a'
  f.canHide = false
  f.setSidebarHidden.mockReset()
  await act(async () => root.unmount())
 }
})


// #3288, #6037: your own groups come first, forks sit under their parent, only paired teammate chats appear (with a calm Pair icon instead of a blue initial), and manual teammate adding is removed.
it('shows groups with own agents and paired teammates only, hides non-paired teammates, and omits manual add', async () => {
 const host = document.createElement('div'), root = createRoot(host)
 f.hidden = new Set(); f.active = 'a'; f.canHide = false
 f.teamAgentsByKey = {
  'crew:chat:theirs': { id: 'a1', can_pair_write: true },
  'crew:chat:gone': { id: 'a2', can_pair_write: true },
 }
 f.extra = [
  { tabId: 'p', key: 'crew:chat:parent', name: 'Parent', sidebarOrder: 4 },
  { tabId: 'c', key: 'crew:chat:fork', forkedFrom: 'crew:chat:parent', worker: true, name: 'Parent (fork)', sidebarOrder: 5 },
  { tabId: 't', key: 'crew:chat:theirs', name: 'Their agent', ownerId: 'teammate', owner: 'Ana' },
  { tabId: 'np', key: 'crew:chat:unpaired', name: 'Manual mate', ownerId: 'teammate', owner: 'Ana' },
  { tabId: 'u', key: 'crew:chat:other', name: 'Other agent', ownerId: 'user', owner: 'Bo' },
 ]
 f.groups = { 'crew:chat:parent': 'Design', 'crew:chat:theirs': 'Design', 'crew:chat:unpaired': 'Design', 'crew:chat:gone': 'Design' }
 const names = (selector: string) => [...host.querySelectorAll(`${selector} [role="listitem"]`)].map(row => row.textContent)
 const click = async (label: string) => await act(async () => {
  const target = [...host.querySelectorAll('button')].find(button => button.getAttribute('aria-label') === label || button.textContent === label)
  expect(target, label).toBeTruthy()
  target!.click()
 })
 try {
  vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout', 'Date'] })
  await act(async () => root.render(<SidebarCrewAgents projectId="crew" onSelect={f.select}/>))
  // Parent fork/worker trees stay open by default (#7297) unless explicitly folded by the user.
  expect(names('[aria-label="Group Design"]')).toEqual(['Parent', 'Parent (fork)', 'Their agentJoin'])
  expect(host.querySelector('[data-id="crew:chat:fork"]')?.getAttribute('data-nested')).toBe('true')
  expect(host.textContent).not.toContain('Manual mate')
  // Paired teammate rows show the calm Pair icon with owner label instead of a blue initial circle (#6037).
  expect(host.querySelector('[role="img"][aria-label="Paired with Ana"]')).toBeTruthy()
  // Worker status lives in the row tooltip and chat header instead of a repeated sidebar gear icon (owner, 8 Dec).
  expect(host.querySelector('[aria-label^="Worker for"]')).toBeNull()
  expect(host.querySelector('[data-id="crew:chat:fork"]')?.getAttribute('title')).toContain('Worker for Parent')
  expect(host.querySelector('[data-id="crew:chat:parent"]')?.getAttribute('title')).not.toContain('Worker for')
  // Ungrouped non-paired teammates' chats live in the Team panel on both Mac Teams and online server projects (owner, 30 Nov).
  expect(names('[aria-label="Agents"] > div:not([aria-label^="Group"])')).toEqual(['Second', 'First', 'Third'])
  expect(host.textContent).not.toContain('Teammates’ chats')
  // #3389: even a prolonged roster gap does not prove sharing was revoked.
  expect(host.textContent).not.toContain('no longer shared with you')
  await act(async () => { vi.advanceTimersByTime(3000) })
  vi.useRealTimers()
  expect(host.textContent).not.toContain('no longer shared with you')
  expect(host.textContent).not.toContain('Remove from group')
  f.extra.push({ tabId: 'late', key: 'crew:chat:gone', name: 'Late agent', ownerId: 'teammate', owner: 'Ana' })
  await act(async () => root.render(<SidebarCrewAgents projectId="crew" onSelect={f.select}/>))
  expect(names('[aria-label="Group Design"]')).toContain('Late agentJoin')
  await click('Hide forks of Parent')
  expect(names('[aria-label="Group Design"]')).toEqual(['Parent', 'Their agentJoin', 'Late agentJoin'])
  const forkCount = host.querySelector<HTMLSpanElement>('span[title="1 fork"]')
  expect(forkCount?.textContent).toBe('1')
  await click('More for Parent')
  expect([...host.querySelectorAll('[role="menuitem"]')].map(item => item.textContent)).toEqual(expect.arrayContaining(['New group…', 'Take out of Design']))
  await click('Take out of Design')
  expect(f.edit).toHaveBeenLastCalledWith({ op: 'move', key: 'crew:chat:parent', group: '' })
  // Manual teammate adding is removed from the group menu (#6037).
  await click('More for group Design')
  const groupItems = [...host.querySelectorAll('[role="menuitem"]')].map(item => item.textContent)
  expect(groupItems).not.toContain('Add a teammate’s agent…')
  expect(host.querySelector('[role="dialog"]')).toBeNull()
 } finally { vi.useRealTimers(); f.extra = []; f.groups = {}; f.teamAgentsByKey = {}; window.localStorage.clear(); await act(async () => root.unmount()) }
})

// #5744: switching to another project renders through the same SidebarCrewAgents list (read-only),
// keeping groups, fork trees, worker wrenches, active watches, activity states, and last-active time.
it('keeps groups, forks, worker wrenches, watches and activity states for a project that is not the open one', async () => {
 const host = document.createElement('div'), root = createRoot(host)
 const onOpen = vi.fn()
 f.groups = { 'k:parent': 'Design', 'k:theirs': 'Design', 'k:gone': 'Empty', 'k:team:k:chat:mate': 'Mates' }
 f.teamAgentsByKey = { 'k:theirs': { id: 'k1', can_pair_write: true } }
 f.watches = {
  bySession: new Map(),
  byChatKey: new Map([['k:parent', { marks: [{ source: 'slack' }], hasError: false, tooltip: 'Waiting on Slack' }]]),
  byChatId: new Map(),
 }
 const loaded: SidebarLoadedAgents = {
  local: true,
  closed: [],
  agents: [
   { tabId: 'k:parent', key: 'k:parent', name: 'Parent', isDefault: false, sessionId: 'sess-parent', onOpen },
   { tabId: 'k:fork', key: 'k:fork', name: 'Parent (fork)', isDefault: false, forkedFrom: 'k:parent', worker: true, sessionId: 'sess-fork', onOpen },
   { tabId: 'k:theirs', key: 'k:theirs', name: 'Their agent', isDefault: false, ownerId: 'ana', owner: 'Ana', onOpen },
   { tabId: 'k:other', key: 'k:other', name: 'Ungrouped teammate', isDefault: false, ownerId: 'bo', owner: 'Bo', onOpen },
   { tabId: 'k:solo', key: 'k:solo', name: 'Solo', isDefault: false, sessionId: 'sess-solo', provider: 'claude-code', lastMessageAt: new Date(Date.now() - 5 * 60_000).toISOString(), onOpen },
  ],
 }
 try {
  vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout', 'Date'] })
  await act(async () => root.render(<SidebarCrewAgents projectId="crew" loaded={loaded} />))
  await act(async () => { vi.advanceTimersByTime(3000) })
  vi.useRealTimers()
  // Loaded fork/worker trees stay open by default (#7297).
  expect([...host.querySelectorAll('[aria-label="Group Design"] [role="listitem"]')].map(row => row.textContent)).toEqual(['Parent', 'Parent (fork)', 'Their agentJoin'])
  expect(host.querySelector('[aria-label^="Worker for"]')).toBeNull()
  expect(host.querySelector('[data-id="k:fork"]')?.getAttribute('title')).toContain('Worker for Parent')
  expect(host.querySelector('[data-testid="sidebar-watch-marks"]')).not.toBeNull()
  expect(host.textContent).toContain('Solo')
  expect(host.textContent).toContain('5m')
  expect(host.querySelector('[aria-label="Claude Code"]')?.className).toContain('group-hover:inline-flex')
  expect([...host.querySelectorAll('button[role="listitem"]')].some(row => /Claude Code · last active 5m ago/.test(row.getAttribute('title') || ''))).toBe(true)
  // Read-only when not the open project: no row/group action menus or drag handles, clicking opens the chat.
  expect(host.querySelector('[aria-label^="More for"]')).toBeNull()
  expect(host.querySelector('[draggable="true"]')).toBeNull()
  await act(async () => host.querySelector<HTMLButtonElement>('[data-id="k:solo"]')!.click())
  expect(onOpen).toHaveBeenCalledOnce()
  // Preserve the group without inventing a reason why its saved entry is missing.
  expect(host.querySelector('[aria-label="Group Empty"]')?.textContent).toContain('Open the project')
  expect(host.textContent).not.toContain('Remove from group')
  expect(host.textContent).not.toContain('Ungrouped teammate')
  expect(host.querySelector('[aria-label="Group Mates"]')?.textContent).not.toContain('no longer shared')

  // Local and remote loaded rows both show running/waiting marks and offline status text cleanly.
  for (const local of [true, false]) {
   await act(async () => root.render(<SidebarCrewAgents projectId="crew" loaded={{ local, closed: [], agents: [{ tabId: 'h', key: 'h', name: 'Helper', isDefault: false, sessionId: 'unopened', remote: !local, activity: 'running' }] }} />))
   expect(host.querySelector('[aria-label="Working"][data-theme-agent-state="running"]')).not.toBeNull()
   await act(async () => root.render(<SidebarCrewAgents projectId="crew" loaded={{ local, closed: [], agents: [{ tabId: 'h', key: 'h', name: 'Helper', isDefault: false, sessionId: 'unopened', remote: !local, activity: 'waiting' }] }} />))
   expect(host.querySelector('[aria-label="Needs you"]')).not.toBeNull()
   expect(host.querySelector('[data-testid="sidebar-forward-countdown"]')).toBeNull()
   // #6139: a worker's question counting down to its parent shows the minutes left on its row.
   const forwardAt = new Date(Date.now() + 12 * 60_000 - 1000).toISOString()
   const session = { session_id: 'unopened', runtime_state: { forward_at: forwardAt } } as unknown as NonNullable<SidebarLoadedAgents['agents'][number]['session']>
   await act(async () => root.render(<SidebarCrewAgents projectId="crew" loaded={{ local, closed: [], agents: [{ tabId: 'h', key: 'h', name: 'Helper', isDefault: false, sessionId: 'unopened', remote: !local, activity: 'waiting', session }] }} />))
   expect(host.querySelector('[data-testid="sidebar-forward-countdown"]')?.textContent).toBe('→ 12m')
   expect(host.querySelector('[data-testid="sidebar-next-pick"]')).toBeNull()
   const picking = {
     session_id: 'unopened',
     runtime_state: {
       next_card: { event_id: 'ev-pick', summary: 'Done', question: 'Deploy?', options: [{ text: 'Yes' }, { text: 'No' }] },
       next_card_waiting: true,
       observed_at: '2026-12-12T10:00:00Z',
     },
   } as unknown as NonNullable<SidebarLoadedAgents['agents'][number]['session']>
   await act(async () => root.render(<SidebarCrewAgents projectId="crew" loaded={{ local, closed: [], agents: [{ tabId: 'h', key: 'h', name: 'Helper', isDefault: false, sessionId: 'unopened', remote: !local, session: picking }] }} />))
   expect(host.querySelector('[data-testid="sidebar-next-pick"]')).toBeTruthy()
   // Clearing next_card on the backend runtime_state removes the Pick badge.
   const cleared = { session_id: 'unopened', runtime_state: { next_card_waiting: false, observed_at: '2026-12-12T10:01:00Z' } } as unknown as NonNullable<SidebarLoadedAgents['agents'][number]['session']>
   await act(async () => root.render(<SidebarCrewAgents projectId="crew" loaded={{ local, closed: [], agents: [{ tabId: 'h', key: 'h', name: 'Helper', isDefault: false, sessionId: 'unopened', remote: !local, session: cleared }] }} />))
   expect(host.querySelector('[data-testid="sidebar-next-pick"]')).toBeNull()
   f.teamAgent = { status_label: 'Mac off' }
   await act(async () => root.render(<SidebarCrewAgents projectId="crew" loaded={{ local, closed: [], agents: [{ tabId: 'h', key: 'h', name: 'Helper', isDefault: false, sessionId: 'unopened', remote: !local }] }} />))
   expect(host.querySelector('[aria-label="Working"]')).toBeNull()
   expect(host.textContent).toContain('Mac off')
   f.teamAgent = undefined
  }

  // Error state still shows cleanly in the unified list.
  await act(async () => root.render(<SidebarCrewAgents projectId="crew" loaded={{ local: true, closed: [], agents: [], error: true }} />))
  expect(host.textContent).toContain('Could not load agents')
 } finally {
  vi.useRealTimers()
  f.groups = {}
  f.teamAgent = undefined
  f.teamAgentsByKey = {}
  f.watches = { bySession: new Map(), byChatKey: new Map(), byChatId: new Map() }
  window.localStorage.clear()
  await act(async () => root.unmount())
 }
})

it('keeps the server chat identity when opening a teammate from a different local Crew', () => {
 const key = 'local-crew:team:server-crew:chat:mac-person-agent'
 expect(workConversationKey('local-crew', workConversationAgent(key))).toBe(key)
 expect(workConversationKey('crew', workConversationAgent('crew:chat:ordinary'))).toBe('crew:chat:ordinary')
})


// A teammate's grouped paired agent stays in its group when its tab is not open; non-paired ones stay hidden (#6037).
it("keeps a teammate's grouped paired agent in its group when its tab is not open", async () => {
 const host = document.createElement('div'), root = createRoot(host)
 f.teamAgentsByKey = { 'crew:team:m': { id: 'm1', can_pair_write: true } }
 f.closedExtra = [
  { key: 'crew:team:m', owner: 'Maya', name: 'native agents', open: f.open },
  { key: 'crew:team:manual', owner: 'Maya', name: 'manual only', open: f.open },
 ]
 f.groups = { 'crew:team:m': 'cliagents', 'crew:team:manual': 'cliagents' }
 try {
  await act(async () => root.render(<SidebarCrewAgents projectId="crew" onSelect={f.select}/>))
  const group = host.querySelector('[role="list"][aria-label="cliagents"]')!
  expect(group.textContent).toContain('native agents')
  expect(group.textContent).not.toContain('manual only')
  expect(group.querySelector('[role="img"][aria-label="Paired with Maya"]')).toBeTruthy()
  expect([...host.querySelectorAll('button')].find(row => row.textContent?.includes('Closed agents'))?.textContent).toBe('Closed agents (1)')
 } finally { f.closedExtra = []; f.groups = {}; f.teamAgentsByKey = {}; await act(async () => root.unmount()) }
})

// #7839: a paired teammate chat listed under this project's Team key is not added again as a shared-with-you row.
it('lists a paired teammate chat once when the Team also lists it as shared', async () => {
 const host = document.createElement('div'), root = createRoot(host)
 f.teamAgentsByKey = { 'crew:team:m': { id: 'm1', can_pair_write: true } }
 f.team = { view: { agents: [{ id: 'm1', key: 'm', name: 'native agents', chat_invited: true, owner_id: 'teammate' }] } }
 f.extra = [{ tabId: 't', key: 'crew:team:m', name: 'native agents', ownerId: 'teammate', owner: 'Maya' }]
 try {
  await act(async () => root.render(<SidebarCrewAgents projectId="crew" onSelect={f.select}/>))
  expect(host.textContent?.split('native agents').length).toBe(2)
  // #8384: after switching projects the tab is closed, but the Pair is still live.
  f.extra = []
  f.closedExtra = [{ key: 'crew:team:m', owner: 'Maya', name: 'native agents', open: f.open }]
  await act(async () => root.render(<SidebarCrewAgents projectId="crew" onSelect={f.select}/>))
  expect(host.textContent?.split('native agents').length).toBe(2)
 } finally { f.closedExtra = []; f.extra = []; f.team = {}; f.teamAgentsByKey = {}; await act(async () => root.unmount()) }
})

// #3504: the person moves a fork out from under its agent from its menu or by dragging it out; a note offers putting it
// back, and a refused move says so with Try again.
it('moves a fork out of its agent from the menu or by dragging, and puts it back', async () => {
 const host = document.createElement('div'), root = createRoot(host)
 const forkParent = vi.fn(async (_parent: string) => {})
 const setWorker = vi.fn(async (_on: boolean) => {})
 f.hidden = new Set(); f.active = 'a'; f.canHide = false; f.groups = {}
 f.extra = [
  { tabId: 'p', key: 'crew:chat:parent', name: 'Parent', sidebarOrder: 4, actions: { orderKey: 'crew:chat:parent' } },
  { tabId: 'c', key: 'crew:chat:fork', forkedFrom: 'crew:chat:parent', name: 'Parent (fork)', sidebarOrder: 5, actions: { orderKey: 'crew:chat:fork', forkParent, setWorker } },
 ]
 const click = async (label: string) => await act(async () => {
  const target = [...host.querySelectorAll('button')].find(button => button.getAttribute('aria-label') === label || button.textContent === label)
  expect(target, label).toBeTruthy()
  target!.click()
 })
 const drag = (type: string, target: Element) => {
  const event = new Event(type, { bubbles: true, cancelable: true })
  Object.defineProperty(event, 'dataTransfer', { value: { setData: () => {}, effectAllowed: '', dropEffect: '' } })
  target.dispatchEvent(event)
 }
 try {
  await act(async () => root.render(<SidebarCrewAgents projectId="crew" onSelect={f.select}/>))
  await click('More for Parent (fork)')
  await click('Make worker for Parent')
  expect(setWorker).toHaveBeenLastCalledWith(true)
  await click('More for Parent (fork)')
  await click('Move out of Parent')
  expect(forkParent).toHaveBeenLastCalledWith('')
  expect(host.querySelector('[role="status"]')).toBeNull()

  forkParent.mockRejectedValueOnce(new Error('offline'))
  await click('More for Parent (fork)')
  await click('Move out of Parent')
  expect(host.querySelector('[role="alert"]')?.textContent).toContain('Couldn’t move Parent (fork) out. It’s still under Parent.')
  await click('Try again')
  expect(forkParent).toHaveBeenLastCalledWith('')
  expect(host.querySelector('[role="status"]')).toBeNull()

  forkParent.mockClear()
  const forkRow = [...host.querySelectorAll('[draggable="true"]')].find(row => row.textContent?.includes('Parent (fork)'))!
  await act(async () => drag('dragstart', forkRow))
  const zone = [...host.querySelectorAll('div')].find(div => div.textContent === 'Drop here to move it out of Parent')
  expect(zone).toBeTruthy()
  await act(async () => { drag('dragover', zone!); drag('drop', zone!) })
  expect(forkParent).toHaveBeenCalledWith('')
 } finally { f.extra = []; window.localStorage.clear(); await act(async () => root.unmount()) }
})

// #4152: drag onto the middle of another chat (or Main) to nest it as a sub-chat, drag onto the top edge to reorder,
// refuse nesting under its own sub-chat, and also allow nesting via the ⋯ menu (Move under…).
it('nests a chat under another chat by dragging or via Move under…, while top-edge drop still reorders', async () => {
 const host = document.createElement('div'), root = createRoot(host)
 const childForkParent = vi.fn(async (_parent: string, _makeWorker?: boolean) => {})
 const parentForkParent = vi.fn(async (_parent: string, _makeWorker?: boolean) => {})
 const targetDropHere = vi.fn()
 f.hidden = new Set(); f.active = 'a'; f.canHide = false; f.groups = {}
 f.extra = [
  { tabId: 'm', key: 'crew', isDefault: true, name: 'Agent', sidebarOrder: 0, actions: {} },
  { tabId: 'p', key: 'crew:chat:parent', name: 'Parent', sidebarOrder: 4, actions: { orderKey: 'crew:chat:parent', forkParent: parentForkParent, dropHere: targetDropHere } },
  { tabId: 'sub', key: 'crew:chat:sub', forkedFrom: 'crew:chat:parent', name: 'Child', sidebarOrder: 5, actions: { orderKey: 'crew:chat:sub', forkParent: vi.fn(async () => {}) } },
  { tabId: 't', key: 'crew:chat:topic', name: 'Topic', sidebarOrder: 6, actions: { orderKey: 'crew:chat:topic', forkParent: childForkParent } },
 ]
 const rect = (el: Element) => {
  Object.defineProperty(el, 'getBoundingClientRect', { configurable: true, value: () => ({ top: 100, bottom: 130, height: 30, left: 0, right: 200, width: 200 }) })
 }
 const drag = (type: string, target: Element, clientY = 118) => {
  const event = new MouseEvent(type, { bubbles: true, cancelable: true, clientY })
  Object.defineProperty(event, 'dataTransfer', { value: { setData: () => {}, effectAllowed: '', dropEffect: '' } })
  target.dispatchEvent(event)
 }
 const rowByKey = (key: string) => host.querySelector(`[data-sidebar-agent-row="${key}"]`)!
 const click = async (label: string, selector = 'button') => await act(async () => {
  const target = [...host.querySelectorAll(selector)].find(button => button.getAttribute('aria-label') === label || button.textContent?.trim() === label)
  expect(target, label).toBeTruthy()
  ;(target as HTMLElement).click()
 })
 try {
  await act(async () => root.render(<SidebarCrewAgents projectId="crew" onSelect={f.select}/>))
  const topicRow = rowByKey('crew:chat:topic')
  const parentRow = rowByKey('crew:chat:parent')
  const mainRow = rowByKey('crew')
  const subRow = rowByKey('crew:chat:sub')
  rect(parentRow); rect(mainRow); rect(subRow)

  // Drag Topic onto middle of Parent -> opens Move under dialog with "Make worker" checked by default (#5816).
  await act(async () => drag('dragstart', topicRow))
  await act(async () => drag('dragover', parentRow, 118))
  expect(parentRow.textContent).toContain('Make sub-chat')
  await act(async () => drag('drop', parentRow, 118))
  expect(childForkParent).not.toHaveBeenCalled()
  let moveDialog = document.querySelector<HTMLElement>('[role="dialog"][aria-label="Move Topic under Parent"]')!
  expect(moveDialog).toBeTruthy()
  // Escape cancels without moving; a new drag starts a fresh confirmation.
  await act(async () => { document.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape' })) })
  expect(moveDialog.isConnected).toBe(false)
  expect(childForkParent).not.toHaveBeenCalled()
  await act(async () => drag('dragstart', topicRow))
  await act(async () => drag('dragover', parentRow, 118))
  await act(async () => drag('drop', parentRow, 118))
  moveDialog = document.querySelector<HTMLElement>('[role="dialog"][aria-label="Move Topic under Parent"]')!
  let makeWorkerBox = moveDialog.querySelector<HTMLInputElement>('input[type="checkbox"]')!
  expect(makeWorkerBox.checked).toBe(true)
  expect(moveDialog.textContent).toContain('Make worker')
  expect(moveDialog.textContent).toContain('can change its CLI, model, and effort.')
  await act(async () => {
    ;[...moveDialog.querySelectorAll<HTMLButtonElement>('button')].find(b => b.textContent?.trim() === 'Move under Parent')!.click()
  })
  expect(childForkParent).toHaveBeenLastCalledWith('crew:chat:parent', true)
  expect(targetDropHere).not.toHaveBeenCalled()
  expect(host.querySelector('[role="status"]')).toBeNull()

  // Drag Topic onto top edge of Parent -> reorder immediately instead of nesting.
  childForkParent.mockClear()
  await act(async () => drag('dragstart', topicRow))
  await act(async () => drag('dragover', parentRow, 102))
  await act(async () => drag('drop', parentRow, 102))
  expect(targetDropHere).toHaveBeenCalledWith('crew:chat:topic')
  expect(childForkParent).not.toHaveBeenCalled()

  // Drag Topic onto the default agent -> uncheck "Make worker" to keep it independent (makeWorker=false).
  await act(async () => drag('dragstart', topicRow))
  await act(async () => drag('dragover', mainRow, 115))
  await act(async () => drag('drop', mainRow, 115))
  moveDialog = document.querySelector<HTMLElement>('[role="dialog"][aria-label="Move Topic under Agent"]')!
  expect(moveDialog).toBeTruthy()
  makeWorkerBox = moveDialog.querySelector<HTMLInputElement>('input[type="checkbox"]')!
  expect(makeWorkerBox.checked).toBe(true)
  await act(async () => makeWorkerBox.click())
  expect(makeWorkerBox.checked).toBe(false)
  await act(async () => {
    ;[...moveDialog.querySelectorAll<HTMLButtonElement>('button')].find(b => b.textContent?.trim() === 'Move under Agent')!.click()
  })
  expect(childForkParent).toHaveBeenLastCalledWith('crew', false)

  // Drag Parent onto its own sub-chat Child -> refused cleanly without opening a dialog.
  await act(async () => drag('dragstart', parentRow))
  await act(async () => drag('dragover', subRow, 118))
  expect(subRow.textContent).toContain('Own sub-chat')
  await act(async () => drag('drop', subRow, 118))
  expect(parentForkParent).not.toHaveBeenCalled()
  expect(host.querySelector('[role="alert"]')?.textContent).toContain('Parent can’t go under Child')

  // Menu fallback: Move under… lists eligible chats and opens the Move dialog with Make worker checked by default.
  childForkParent.mockClear()
  await click('More for Topic')
  await click('Move under…', '[role="menuitem"]')
  const menuText = host.querySelector('[role="group"][aria-label="Make Topic a sub-chat under"]')?.textContent || ''
  expect(menuText).toContain('Parent')
  expect(menuText).toContain('Agent')
  expect(menuText).not.toContain('Topic')
  await click('Parent', '[role="menuitem"]')
  moveDialog = document.querySelector<HTMLElement>('[role="dialog"][aria-label="Move Topic under Parent"]')!
  expect(moveDialog).toBeTruthy()
  expect(moveDialog.querySelector<HTMLInputElement>('input[type="checkbox"]')!.checked).toBe(true)
  await act(async () => {
    ;[...moveDialog.querySelectorAll<HTMLButtonElement>('button')].find(b => b.textContent?.trim() === 'Move under Parent')!.click()
  })
  expect(childForkParent).toHaveBeenLastCalledWith('crew:chat:parent', true)
  expect(host.querySelector('[role="status"]')).toBeNull()
 } finally { f.extra = []; window.localStorage.clear(); await act(async () => root.unmount()) }
})

// #5784: move all eligible own chats in a sidebar group under another agent via group ⋯ → Move all under… + confirm sheet.
it('moves eligible chats in a group under another agent via Move all under… with confirm preview', async () => {
 f.moveGroupUnder.mockClear()
 f.teamAgentsByKey = { 'crew:chat:mate': { id: 'p1', can_pair_write: true } }
 f.groups = {
  crew: 'Workflows',
  'crew:chat:cfo': 'Workflows',
  'crew:chat:mf': 'Workflows',
  'crew:chat:cc': 'Workflows',
  'crew:chat:mate': 'Workflows',
 }
 f.extra = [
  { tabId: 'main', key: 'crew', name: 'Main', isDefault: true, sidebarOrder: 0 },
  { tabId: 'cfo', key: 'crew:chat:cfo', name: 'CFO', sidebarOrder: 1, actions: { orderKey: 'crew:chat:cfo' } },
  { tabId: 'mf', key: 'crew:chat:mf', name: 'Mutual funds', sidebarOrder: 2, actions: { orderKey: 'crew:chat:mf' } },
  { tabId: 'cc', key: 'crew:chat:cc', name: 'Credit card', worker: true, sidebarOrder: 3, actions: { orderKey: 'crew:chat:cc' } },
  { tabId: 'mate', key: 'crew:chat:mate', name: 'Partner bot', ownerId: 'peer', owner: 'Ana', sidebarOrder: 4 },
 ]
 const host = document.createElement('div'), root = createRoot(host)
 document.body.append(host)
 try {
  await act(async () => root.render(<SidebarCrewAgents projectId="crew" onSelect={f.select} />))
  const moreGroup = host.querySelector<HTMLButtonElement>('button[aria-label="More for group Workflows"]')!
  await act(async () => moreGroup.click())
  const moveAllBtn = [...host.querySelectorAll<HTMLButtonElement>('[role="menuitem"]')].find(b => b.textContent?.includes('Move all under'))!
  expect(moveAllBtn).toBeTruthy()
  await act(async () => moveAllBtn.click())
  const cfoTarget = [...host.querySelectorAll<HTMLButtonElement>('[role="menuitem"]')].find(b => b.textContent?.trim() === 'CFO')!
  expect(cfoTarget).toBeTruthy()
  await act(async () => cfoTarget.click())

  const dialog = document.querySelector<HTMLElement>('[role="dialog"][aria-label="Move Workflows under CFO"]')!
  expect(dialog).toBeTruthy()
  expect(dialog.textContent).toContain('Mutual funds')
  expect(dialog.textContent).toContain('Credit card')
  expect(dialog.textContent).toContain('Worker')
  expect(dialog.textContent).toContain('Existing workers will report to CFO instead.')
  expect(dialog.textContent).toContain('Main')
  expect(dialog.textContent).toContain('Default agent stays top-level')
  expect(dialog.textContent).toContain('Partner bot')
  expect(dialog.textContent).not.toContain('Destination agent')
  const makeWorkerBox = dialog.querySelector<HTMLInputElement>('input[type="checkbox"]')!
  expect(makeWorkerBox).toBeTruthy()
  expect(makeWorkerBox.checked).toBe(true)
  expect(dialog.textContent).toContain('Make worker')
  expect(dialog.textContent).toContain('can change their CLI, model, and effort.')
  expect(dialog.textContent).toContain('CFO will be able to delete chats nested under it.')

  const confirmBtn = [...dialog.querySelectorAll<HTMLButtonElement>('button')].find(b => b.textContent?.trim() === 'Move 2 chats')!
  expect(confirmBtn).toBeTruthy()
  await act(async () => confirmBtn.click())
  expect(f.moveGroupUnder).toHaveBeenCalledExactlyOnceWith('crew', 'Workflows', 'crew:chat:cfo', true)
  expect(document.querySelector('[role="dialog"][aria-label="Move Workflows under CFO"]')).toBeNull()

  // Reopen and uncheck "Make worker" -> forwards makeWorker=false (#5816).
  f.moveGroupUnder.mockClear()
  await act(async () => moreGroup.click())
  const moveAllBtn2 = [...host.querySelectorAll<HTMLButtonElement>('[role="menuitem"]')].find(b => b.textContent?.includes('Move all under'))!
  await act(async () => moveAllBtn2.click())
  const cfoTarget2 = [...host.querySelectorAll<HTMLButtonElement>('[role="menuitem"]')].find(b => b.textContent?.trim() === 'CFO')!
  await act(async () => cfoTarget2.click())
  const dialog2 = document.querySelector<HTMLElement>('[role="dialog"][aria-label="Move Workflows under CFO"]')!
  const box2 = dialog2.querySelector<HTMLInputElement>('input[type="checkbox"]')!
  expect(box2.checked).toBe(true)
  await act(async () => box2.click())
  expect(box2.checked).toBe(false)
  expect(dialog2.textContent).toContain('existing worker settings won’t change.')
  const confirmBtn2 = [...dialog2.querySelectorAll<HTMLButtonElement>('button')].find(b => b.textContent?.trim() === 'Move 2 chats')!
  await act(async () => confirmBtn2.click())
  expect(f.moveGroupUnder).toHaveBeenCalledExactlyOnceWith('crew', 'Workflows', 'crew:chat:cfo', false)
 } finally {
  f.groups = {}
  f.extra = []
  f.teamAgentsByKey = {}
  await act(async () => root.unmount())
  host.remove()
 }
})

// #5917: drag a sidebar group header directly onto an agent to move its eligible chats under that agent.
it('drags a sidebar group header onto an agent to open Move group under and refuses non-movable groups', async () => {
 f.moveGroupUnder.mockClear()
 f.teamAgentsByKey = {
  'crew:chat:mate': { id: 'm1', can_pair_write: true },
  'crew:chat:onlymate': { id: 'm2', can_pair_write: true },
 }
 f.groups = {
  'crew:chat:dev': 'CLIAGENTS',
  'crew:chat:coding': 'CLIAGENTS',
  'crew:chat:mate': 'CLIAGENTS',
  'crew:chat:onlymate': 'TeammatesOnly',
 }
 f.extra = [
  { tabId: 'dev', key: 'crew:chat:dev', name: 'Developer features', sidebarOrder: 1, actions: { orderKey: 'crew:chat:dev' } },
  { tabId: 'coding', key: 'crew:chat:coding', name: 'Chat & coding', sidebarOrder: 2, actions: { orderKey: 'crew:chat:coding' } },
  { tabId: 'mate', key: 'crew:chat:mate', name: 'Native agents', ownerId: 'peer', owner: 'Ana', sidebarOrder: 3 },
  { tabId: 'onlymate', key: 'crew:chat:onlymate', name: 'Peer helper', ownerId: 'peer', owner: 'Ana', sidebarOrder: 4 },
  { tabId: 'uiux', key: 'crew:chat:uiux', name: 'UI/UX', sidebarOrder: 5, actions: { orderKey: 'crew:chat:uiux' } },
 ]
 const host = document.createElement('div'), root = createRoot(host)
 document.body.append(host)
 const drag = (type: string, target: Element) => {
  const event = new Event(type, { bubbles: true, cancelable: true }) as Event & { dataTransfer: { setData: () => void; effectAllowed: string; dropEffect: string } }
  event.dataTransfer = { setData: () => {}, effectAllowed: 'move', dropEffect: 'move' }
  target.dispatchEvent(event)
 }
 try {
  await act(async () => root.render(<SidebarCrewAgents projectId="crew" onSelect={f.select} />))
  const cliHeader = host.querySelector<HTMLElement>('[data-sidebar-group-header="CLIAGENTS"]')!
  const uiuxRow = host.querySelector<HTMLElement>('[data-sidebar-agent-row="crew:chat:uiux"]')!
  const mateRow = host.querySelector<HTMLElement>('[data-sidebar-agent-row="crew:chat:mate"]')!
  expect(cliHeader).toBeTruthy()
  expect(uiuxRow).toBeTruthy()

  // Dragging CLIAGENTS onto a teammate's row does not accept the drop.
  await act(async () => drag('dragstart', cliHeader))
  await act(async () => drag('dragover', mateRow))
  expect(mateRow.textContent).not.toContain('Move group here')
  await act(async () => drag('drop', mateRow))
  expect(document.querySelector('[role="dialog"]')).toBeNull()

  // Dragging CLIAGENTS onto UI/UX highlights "Move group here" and opens the confirm dialog.
  await act(async () => drag('dragstart', cliHeader))
  await act(async () => drag('dragover', uiuxRow))
  expect(uiuxRow.textContent).toContain('Move group here')
  await act(async () => drag('drop', uiuxRow))
  const dialog = document.querySelector<HTMLElement>('[role="dialog"][aria-label="Move CLIAGENTS under UI/UX"]')!
  expect(dialog).toBeTruthy()
  expect(dialog.textContent).toContain('Developer features')
  expect(dialog.textContent).toContain('Chat & coding')
  expect(dialog.textContent).toContain('Native agents')
  expect(dialog.querySelector<HTMLInputElement>('input[type="checkbox"]')!.checked).toBe(true)
  const confirmBtn = [...dialog.querySelectorAll<HTMLButtonElement>('button')].find(b => b.textContent?.trim() === 'Move 2 chats')!
  await act(async () => confirmBtn.click())
  expect(f.moveGroupUnder).toHaveBeenCalledExactlyOnceWith('crew', 'CLIAGENTS', 'crew:chat:uiux', true)

  // Dragging a group with no movable own chats refuses cleanly without opening a dialog.
  const onlyMateHeader = host.querySelector<HTMLElement>('[data-sidebar-group-header="TeammatesOnly"]')!
  await act(async () => drag('dragstart', onlyMateHeader))
  await act(async () => drag('dragover', uiuxRow))
  expect(uiuxRow.textContent).toContain('No movable chats')
  await act(async () => drag('drop', uiuxRow))
  expect(document.querySelector('[role="dialog"]')).toBeNull()
  expect(host.querySelector('[role="alert"]')?.textContent).toContain('TeammatesOnly can’t move under UI/UX')
 } finally {
  f.groups = {}
  f.extra = []
  f.teamAgentsByKey = {}
  await act(async () => root.unmount())
  host.remove()
 }
})

it('keeps group and worker folds and the archive in the right account and connection for identical project IDs', async () => {
 const host = document.createElement('div'), root = createRoot(host)
 f.hidden.add('h')
 f.groups = { sibling: 'Planning' }
 f.extra = [
  { tabId: 'sibling', key: 'sibling', name: 'Grouped fixture' },
  { tabId: 'parent', key: 'parent', name: 'Parent' },
  { tabId: 'worker', key: 'worker', name: 'Worker fixture', forkedFrom: 'parent', worker: true },
 ]
 const render = (account: string, connection: string) => act(async () => {
  root.render(<SidebarCrewAgents projectId="crew" preferences={{ account, connection }} />)
 })
 try {
  localStorage.clear()
  await render('owner', 'remote')
  await act(async () => {
   host.querySelector<HTMLButtonElement>('button[aria-label="Hide forks of Parent"]')!.click()
   ;[...host.querySelectorAll('button')].find(btn => btn.textContent?.includes('Archived ·'))!.click()
  })
  await act(async () => host.querySelector<HTMLButtonElement>('[aria-label="Group Planning"] button[aria-expanded]')!.click())
  expect(host.textContent).not.toContain('Grouped fixture')
  for (const [account, connection] of [['owner', 'local'], ['other', 'remote']]) {
   await render(account, connection)
   expect(host.textContent).toContain('Grouped fixture')
   expect(host.textContent).toContain('Worker fixture')
   expect(host.textContent).not.toContain('Third')
  }
  await act(async () => root.render(null))
  await render('owner', 'remote')
  expect(host.textContent).not.toContain('Grouped fixture')
  expect(host.textContent).not.toContain('Worker fixture')
  expect(host.textContent).toContain('Third')
 } finally {
  f.groups = {}
  f.hidden.clear()
  f.extra = []
  localStorage.clear()
  await act(async () => root.unmount())
 }
})

// #7297: worker and fork trees default to open and never auto-fold when switching away; manual fold still works.
it('keeps worker and fork trees open by default without auto-folding on selection change, while manual fold works', async () => {
 f.active = 'c1'
 f.extra = [
  { tabId: 'p1', key: 'crew:chat:p1', name: 'Active parent', sidebarOrder: 4 },
  { tabId: 'c1', key: 'crew:chat:c1', forkedFrom: 'crew:chat:p1', worker: true, name: 'Active child', sidebarOrder: 5 },
  { tabId: 'p2', key: 'crew:chat:p2', name: 'Quiet parent', sidebarOrder: 6 },
  { tabId: 'c2', key: 'crew:chat:c2', forkedFrom: 'crew:chat:p2', worker: true, name: 'Quiet child', sidebarOrder: 7 },
 ]
 const host = document.createElement('div'), root = createRoot(host)
 try {
  window.localStorage.clear()
  await act(async () => root.render(<SidebarCrewAgents projectId="crew" onSelect={f.select} />))
  expect(host.textContent).toContain('Active child')
  expect(host.textContent).toContain('Quiet child')
  // Switching away from Active child must not auto-fold Active parent (#7297).
  f.active = 'a'
  await act(async () => root.render(<SidebarCrewAgents projectId="crew" onSelect={f.select} />))
  expect(host.textContent).toContain('Active child')
  // Explicit manual fold still collapses the tree and marks the folded parent when its child is active (#6184).
  f.active = 'c1'
  await act(async () => root.render(<SidebarCrewAgents projectId="crew" onSelect={f.select} />))
  await act(async () => { host.querySelector<HTMLButtonElement>('button[aria-label="Hide forks of Active parent"]')!.click() })
  expect(host.textContent).not.toContain('Active child')
  const foldedParent = host.querySelector('[data-id="crew:chat:p1"]')!
  expect(foldedParent.getAttribute('data-contains-active')).toBe('true')
  const foldedParentRow = foldedParent.closest('[data-sidebar-agent-row]')!
  expect(foldedParentRow.className).toContain('bg-card/70')
  // Fork count and caret sit inside the same full-width row pill (#6184).
  expect(foldedParentRow.querySelector('button[aria-label="Show forks of Active parent"]')).toBeTruthy()
  expect(foldedParentRow.querySelector('span[title="1 fork"]')?.textContent).toBe('1')
 } finally {
  f.active = 'a'
  f.extra = []
  window.localStorage.clear()
  await act(async () => root.unmount())
 }
})

// #6184: active selection stays visible in loaded mode for the selected project and on collapsed Archived rows.
it('keeps active selection visible in loaded mode for the selected project and marks collapsed Archived rows', async () => {
 f.active = 'live-tab-2'
 f.chatTabsExtra = {
  'live-tab-2': {
   sessionId: 'sess-loaded-2',
   metadata: { agentProfileProjectId: 'crew', agentProfileConversationKey: 'crew:chat:two' },
  },
 }
 const loaded: SidebarLoadedAgents = {
  local: true,
  closed: [],
  agents: [
   { tabId: 'crew:chat:one', key: 'crew:chat:one', name: 'One', isDefault: false, sessionId: 'sess-loaded-1' },
   { tabId: 'crew:chat:two', key: 'crew:chat:two', name: 'Two', isDefault: false, sessionId: 'sess-loaded-2' },
  ],
 }
 const host = document.createElement('div'), root = createRoot(host)
 try {
  // When selected=false (unselected project), loaded rows do not highlight.
  await act(async () => root.render(<SidebarCrewAgents projectId="crew" selected={false} loaded={loaded} />))
  expect(host.querySelector('[aria-current="page"]')).toBeNull()

  // Theme overrides target the outer row; a background on the inner
  // button alone would leave custom themes highlighting the wrong chat.
  const selectedThemeRow = '[data-theme-row="agent"][data-theme-agent-selected="true"]'
  expect(host.querySelector(selectedThemeRow)).toBeNull()

  // When selected=true (open project in loaded mode), matching by key/session highlights the active row.
  await act(async () => root.render(<SidebarCrewAgents projectId="crew" selected loaded={loaded} />))
  const activeLoadedRow = host.querySelector('[aria-current="page"]')!
  expect(activeLoadedRow.textContent).toBe('Two')
  expect(host.querySelectorAll(selectedThemeRow)).toHaveLength(1)
  expect(activeLoadedRow.closest(selectedThemeRow)).not.toBeNull()
  expect(activeLoadedRow.closest('[data-sidebar-agent-row]')?.className).toContain('bg-card')

  // When the active chat lives inside a collapsed Archived section, the Archived toggle shows an active cue.
  f.hidden = new Set(['b'])
  f.active = 'b'
  await act(async () => root.render(<SidebarCrewAgents projectId="crew" selected />))
  const archivedBtn = [...host.querySelectorAll('button')].find(btn => btn.textContent?.includes('Archived ·'))!
  expect(archivedBtn.getAttribute('data-contains-active')).toBe('true')
  expect(archivedBtn.className).toContain('bg-card/70')
 } finally {
  f.active = 'a'
  f.chatTabsExtra = {}
  f.hidden.clear()
  await act(async () => root.unmount())
 }
})

// #6915: 3-zone hit target, crisp insertion lines, and 1-step top-level placement for sub-chats and grouped agents.
it('splits rows cleanly into before / nest / after zones and suppresses no-op edges', () => {
 const rect = { top: 100, height: 30 }
 expect(rowDropMode(104, rect, { canBefore: true, canAfter: true, nest: { ok: true } })).toBe('before')
 expect(rowDropMode(115, rect, { canBefore: true, canAfter: true, nest: { ok: true } })).toBe('nest')
 expect(rowDropMode(126, rect, { canBefore: true, canAfter: true, nest: { ok: true } })).toBe('after')
 // No-op adjacent edges never fall back to accidental nesting.
 expect(rowDropMode(104, rect, { canBefore: false, canAfter: true, nest: { ok: true }, ignoreEdgeNoopBefore: true })).toBeNull()
 expect(rowDropMode(126, rect, { canBefore: true, canAfter: false, nest: { ok: true }, ignoreEdgeNoopAfter: true })).toBeNull()
 // Non-nestable rows split 50/50 into before/after reorder.
 expect(rowDropMode(112, rect, { canBefore: true, canAfter: true, nest: { ok: false } })).toBe('before')
 expect(rowDropMode(118, rect, { canBefore: true, canAfter: true, nest: { ok: false } })).toBe('after')
 // Refused nest in middle band still reports refuse.
 expect(rowDropMode(115, rect, { canBefore: true, canAfter: true, nest: { ok: false, reason: 'Own sub-chat' } })).toBe('refuse')
})

it('places top-level, nested, and grouped agents directly into any top-level slot in one drop (#6915)', async () => {
 const host = document.createElement('div'), root = createRoot(host)
 const childForkParent = vi.fn(async (_parent: string) => {})
 const dropAlpha = vi.fn()
 const dropBeta = vi.fn()
 const dropGamma = vi.fn()
 const rect = (el: Element) => {
  Object.defineProperty(el, 'getBoundingClientRect', { configurable: true, value: () => ({ top: 100, bottom: 130, height: 30, left: 0, right: 200, width: 200 }) })
 }
 const drag = (type: string, target: Element, clientY = 115) => {
  const event = new MouseEvent(type, { bubbles: true, cancelable: true, clientY })
  Object.defineProperty(event, 'dataTransfer', { value: { setData: () => {}, effectAllowed: '', dropEffect: '' } })
  target.dispatchEvent(event)
 }
 const rowByKey = (key: string) => host.querySelector(`[data-sidebar-agent-row="${key}"]`)!
 const click = async (label: string) => await act(async () => {
  const target = [...host.querySelectorAll('button')].find(b => b.getAttribute('aria-label') === label || b.textContent?.trim() === label)
  expect(target, label).toBeTruthy()
  target!.click()
 })
 try {
  // 1) Non-grouped top-level rows: bottom edge inserts after, no row tint, no-op seam suppressed, and sub-chat promotes in one drop.
  f.hidden = new Set(); f.active = 'a'; f.canHide = false; f.groups = {}
  f.extra = [
   { tabId: 'alpha', key: 'crew:chat:alpha', name: 'Alpha', sidebarOrder: 4, actions: { orderKey: 'crew:chat:alpha', forkParent: vi.fn(async () => {}), dropHere: dropAlpha } },
   { tabId: 'sub', key: 'crew:chat:sub', forkedFrom: 'crew:chat:alpha', name: 'Alpha child', sidebarOrder: 5, actions: { orderKey: 'crew:chat:sub', forkParent: childForkParent } },
   { tabId: 'beta', key: 'crew:chat:beta', name: 'Beta', sidebarOrder: 6, actions: { orderKey: 'crew:chat:beta', forkParent: vi.fn(async () => {}), dropHere: dropBeta } },
   { tabId: 'gamma', key: 'crew:chat:gamma', name: 'Gamma', sidebarOrder: 7, actions: { orderKey: 'crew:chat:gamma', forkParent: vi.fn(async () => {}), dropHere: dropGamma } },
  ]
  localStorage.clear()
  await act(async () => root.render(<SidebarCrewAgents projectId="crew" onSelect={f.select} />))
  const alphaRow = rowByKey('crew:chat:alpha')
  const subRow = rowByKey('crew:chat:sub')
  const betaRow = rowByKey('crew:chat:beta')
  const gammaRow = rowByKey('crew:chat:gamma')
  rect(alphaRow); rect(subRow); rect(betaRow); rect(gammaRow)

  // Drag Alpha onto bottom 33% of Gamma -> dims Alpha, shows insertion line without row tint, drops 'after' Gamma.
  await act(async () => drag('dragstart', alphaRow))
  expect(alphaRow.className).toContain('opacity-40')
  // Hovering top edge of Beta (right after Alpha) is a no-op and must not show Make sub-chat.
  await act(async () => drag('dragover', betaRow, 102))
  expect(betaRow.textContent).not.toContain('Make sub-chat')
  // Hovering bottom edge of Gamma lights up the end seam without row fill or Make sub-chat.
  await act(async () => drag('dragover', gammaRow, 127))
  expect(gammaRow.textContent).not.toContain('Make sub-chat')
  expect(gammaRow.className).not.toContain('bg-primary/10')
  expect(host.querySelector('[data-sidebar-drop-line="seam"]')).toBeTruthy()
  await act(async () => drag('drop', gammaRow, 127))
  expect(dropGamma).toHaveBeenCalledWith('crew:chat:alpha', 'after')

  // Drag nested Alpha child onto top edge of Alpha -> shows Top level line, unparents AND places before Alpha in one drop.
  dropAlpha.mockClear(); childForkParent.mockClear()
  await act(async () => drag('dragstart', subRow))
  await act(async () => drag('dragover', alphaRow, 102))
  const topLine = host.querySelector('[data-sidebar-drop-line="seam"]')
  expect(topLine?.textContent).toContain('Top level')
  await act(async () => drag('drop', alphaRow, 102))
  expect(childForkParent).toHaveBeenCalledWith('')
  expect(dropAlpha).toHaveBeenCalledWith('crew:chat:sub')

  // 2) Mixed mode with groups: dragging a grouped agent onto a top-level row ungroups + places in one drop;
  //    dragging a top-level agent onto top edge of a group header reorders above the group without entering it.
  f.edit.mockClear()
  f.groups = { 'crew:chat:tools': 'CLI agents' }
  f.extra = [
   { tabId: 'tools', key: 'crew:chat:tools', name: 'Tools', sidebarOrder: 4, actions: { orderKey: 'crew:chat:tools' } },
   { tabId: 'lead', key: 'crew:chat:lead', name: 'Lead', sidebarOrder: 5, actions: { orderKey: 'crew:chat:lead' } },
  ]
  localStorage.clear()
  await act(async () => root.render(<SidebarCrewAgents projectId="crew" onSelect={f.select} />))
  const toolsRow = rowByKey('crew:chat:tools')
  const leadRow = rowByKey('crew:chat:lead')
  const groupHeader = host.querySelector<HTMLElement>('[data-sidebar-group-header="CLI agents"]')!
  rect(toolsRow); rect(leadRow); rect(groupHeader)

  // Drag Lead onto top edge of CLI agents header -> places Lead above CLI agents without moving Lead into the group.
  await act(async () => drag('dragstart', leadRow))
  await act(async () => drag('dragover', groupHeader, 102))
  expect(host.querySelector('[data-sidebar-drop-line="seam"]')).toBeTruthy()
  expect(groupHeader.textContent).not.toContain('Move here')
  await act(async () => drag('drop', groupHeader, 102))
  expect(f.edit).not.toHaveBeenCalled()
  expect(host.textContent!.indexOf('Lead')).toBeLessThan(host.textContent!.indexOf('CLI agents'))

  // Drag Tools (inside CLI agents) onto top edge of Lead -> shows Top level line, ungroups AND places Tools before Lead.
  await act(async () => drag('dragstart', toolsRow))
  await act(async () => drag('dragover', leadRow, 102))
  expect(host.querySelector('[data-sidebar-drop-line="seam"]')?.textContent).toContain('Top level')
  await act(async () => drag('drop', leadRow, 102))
  expect(f.edit).toHaveBeenCalledWith({ op: 'move', key: 'crew:chat:tools', group: '' })
  const savedOrder = JSON.parse(localStorage.getItem(Object.keys(localStorage).find(k => k.includes('agent-order'))!) || '[]') as string[]
  expect(savedOrder.indexOf('agent:crew:chat:tools')).toBeGreaterThanOrEqual(0)
  expect(savedOrder.indexOf('agent:crew:chat:tools')).toBeLessThan(savedOrder.indexOf('agent:crew:chat:lead'))
 } finally {
  f.groups = {}; f.extra = []; f.edit.mockClear(); localStorage.clear()
  await act(async () => root.unmount())
 }
})

// #7837: a shared server agent is a normal agent. Your own row stays (with its namesake); a teammate's
// read-only row gives way to the shared row listed in sharedRows.
it('keeps your shared agent in the list and lets a teammate row give way to the shared row', async () => {
 const host = document.createElement('div'), root = createRoot(host)
 try {
  await act(async () => root.render(<SidebarCrewAgents projectId="crew" sharedKeys={new Set(['online:chat:a','online:chat:c'])}
    sharedRows={<span>Shared row</span>} loaded={{local:true, closed:[], agents:[
     {tabId:'a',key:'online:chat:a',name:'Analyst',isDefault:false},
     {tabId:'b',key:'online:chat:b',name:'Analyst',isDefault:false},
     {tabId:'c',key:'online:chat:c',name:'Helper',isDefault:false,ownerId:'teammate',owner:'Teammate'},
    ]}} />))
  expect(host.querySelectorAll('[role="listitem"]')).toHaveLength(2)
  expect(host.textContent).not.toContain('Helper')
  expect(host.textContent).toContain('Shared row')
 } finally {await act(async () => root.unmount())}
})

it('shows Pick for live pairs only and keeps ask-only agents out of paired chats', async () => {
 const host = document.createElement('div'), root = createRoot(host)
 const pickingSession = (id: string) => ({
  session_id: id,
  runtime_state: {
   next_card: { event_id: `ev-${id}`, summary: 'Done', question: 'Next?', options: [{ text: 'Go' }] },
   next_card_waiting: true,
   observed_at: '2026-12-14T06:00:00Z',
  },
 }) as unknown as NonNullable<SidebarLoadedAgents['agents'][number]['session']>
 f.team = {
  view: {
   reachable: [
    { agent_id: 'a-live', online: true },
    { agent_id: 'a-off', online: false },
    { agent_id: 'a-view', online: true },
   ],
  },
 }
 f.teamAgentsByKey = {
  'crew:team:live': { id: 'a-live', can_pair_write: true, pair: { joined: true } },
  'crew:team:off': { id: 'a-off', can_pair_write: true },
  'crew:team:view': { id: 'a-view', chat_invited: true },
  // Sharing alone gives access to the card, not the chat in the sidebar (#8444).
  'crew:team:team': { id: 'a-team', can_pair_write: false, shared: true, can_message: true },
 }
 try {
  await act(async () => root.render(<SidebarCrewAgents projectId="crew" loaded={{
   local: true,
   closed: [],
   agents: [
    { tabId: 't-live', key: 'crew:team:live', name: 'Live Pair', isDefault: false, ownerId: 'mate', owner: 'Ana', sessionId: 's-live', session: pickingSession('s-live') },
    { tabId: 't-off', key: 'crew:team:off', name: 'Offline Pair', isDefault: false, ownerId: 'mate', owner: 'Ana', sessionId: 's-off', session: pickingSession('s-off') },
    { tabId: 't-view', key: 'crew:team:view', name: 'View Only', isDefault: false, ownerId: 'mate', owner: 'Ana', sessionId: 's-view', session: pickingSession('s-view') },
    { tabId: 't-team', key: 'crew:team:team', name: 'Team Agent', isDefault: false, ownerId: 'mate', owner: 'Ana', sessionId: 's-team' },
   ],
  }} />))
  const rowText = (name: string) => [...host.querySelectorAll('[role="listitem"]')].find(el => el.textContent?.includes(name))
  expect(rowText('Live Pair')?.querySelector('[data-testid="sidebar-next-pick"]')).toBeTruthy()
  expect(rowText('Offline Pair')?.querySelector('[data-testid="sidebar-next-pick"]')).toBeNull()
  expect(rowText('View Only')?.querySelector('[data-testid="sidebar-next-pick"]')).toBeNull()
  expect(rowText('Team Agent')).toBeUndefined()
 } finally {
  f.team = {}
  f.teamAgentsByKey = {}
  await act(async () => root.unmount())
 }
})

// #8491: in a shared online project (both team.on false and team.on true), owners and co-owners see each other's unpaired/unregistered
// direct project chats view-only with an owner label in both active and inactive left menus, while paired rows stay once and non-builder/Mac/remote rows stay hidden.
it('shows unpaired online project builder chats view-only in active and inactive left menus for both team.on true and false without duplicating pairs (#8491)', async () => {
 const host = document.createElement('div'), root = createRoot(host)
 const builderRows = [
  { tabId: 'b-unreg', key: 'crew:chat:bob-unreg', name: 'Release plan', isDefault: false, ownerId: 'bob', owner: 'Bob', coOwnerRead: true },
  { tabId: 'b-paired', key: 'crew:chat:bob-paired', name: 'Live pair', isDefault: false, ownerId: 'bob', owner: 'Bob', coOwnerRead: true },
  { tabId: 'm-chat', key: 'crew:chat:dan-member', name: 'Member chat', isDefault: false, ownerId: 'dan', owner: 'Dan' },
  { tabId: 'mac-chat', key: 'crew:chat:bob-mac', name: 'Mac chat', isDefault: false, ownerId: 'bob', owner: 'Bob', place: 'mac' as const },
  { tabId: 'team-link', key: 'crew:team:other:chat:x', name: 'Remote linked', isDefault: false, ownerId: 'bob', owner: 'Bob' },
 ]
 f.teamAgentsByKey = {
  'crew:chat:bob-paired': { id: 'a-pair', can_pair_write: true, chat_invited: true },
 }
 f.extra = builderRows
 const assertMenu = () => {
  const rows = [...host.querySelectorAll('[role="listitem"]')]
  const unreg = rows.filter(el => el.textContent?.includes('Release plan'))
  expect(unreg).toHaveLength(1)
  expect(unreg[0].textContent).toContain('Bob')
  expect(unreg[0].querySelector('[role="img"][aria-label="Bob’s shared chat (view only)"]')).toBeTruthy()
  expect(unreg[0].textContent).not.toContain('Join')
  const paired = rows.filter(el => el.textContent?.includes('Live pair'))
  expect(paired).toHaveLength(1)
  expect(paired[0].querySelector('[role="img"][aria-label="Paired with Bob"]')).toBeTruthy()
  expect(host.textContent).not.toContain('Member chat')
  expect(host.textContent).not.toContain('Mac chat')
  expect(host.textContent).not.toContain('Remote linked')
 }
 try {
  for (const teamOn of [false, true]) {
   f.team = {
    view: {
     panel_kind: 'online_team',
     co_owner_read_ids: ['bob'],
     team: { on: teamOn },
     people: [
      { user_id: 'sidebar-owner', name: 'Alice', note: 'owner', you: true },
      // Team-on leaves co-owner note blank on the server; co_owner_read_ids must drive visibility.
      { user_id: 'bob', name: 'Bob', note: teamOn ? '' : 'co-owner', you: false },
      { user_id: 'dan', name: 'Dan', note: teamOn ? '' : 'Team', you: false },
     ],
     agents: [
      { id: 'a-pair', key: 'a-pair', watch_key: 'crew:chat:bob-paired', name: 'Live pair', owner_id: 'bob', owner_name: 'Bob', chat_invited: true, can_pair_write: true },
     ],
     reachable: [{ agent_id: 'a-pair', online: true }],
    },
   }
   // Active left menu
   await act(async () => root.render(<SidebarCrewAgents projectId="crew" onSelect={f.select} />))
   assertMenu()
   // Inactive (loaded) left menu
   await act(async () => root.render(<SidebarCrewAgents projectId="crew" selected={false} loaded={{ local: false, connectionId: 'srv-1', closed: [], agents: builderRows }} />))
   assertMenu()
  }
 } finally {
  f.extra = []
  f.team = {}
  f.teamAgentsByKey = {}
  await act(async () => root.unmount())
 }
})

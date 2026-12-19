// @vitest-environment happy-dom
import React, { act } from 'react'
import { createRoot } from 'react-dom/client'
import { afterEach, expect, it, vi } from 'vitest'
import { Files, Globe, Settings, Zap } from 'lucide-react'
import type { ProductPanel } from '../productPanels'
import type { WorkWorkspaceView } from './WorkWorkspacePane'

const f = vi.hoisted(() => ({
  user: { id: 'owner', allowed_products: ['work'] as string[] },
  server: 'local',
  opened: vi.fn(),
  target: vi.fn(),
  changesKeys: [] as string[],
  team: { view: undefined } as any,
  panelData: null as any,
}))

vi.mock('../../stores/useAuthStore', () => ({
  useAuthStore: Object.assign(
    (select: (state: unknown) => unknown) => select({ user: f.user }),
    { getState: () => ({ user: f.user }) },
  ),
}))
vi.mock('../../stores/useWorkspaceConnectionStore', async importOriginal => ({
  ...await importOriginal<typeof import('../../stores/useWorkspaceConnectionStore')>(),
  useWorkspaceConnectionStore: Object.assign(
    (select: (state: unknown) => unknown) => select({ activeWorkspaceId: f.server }),
    { getState: () => ({ activeWorkspaceId: f.server }) },
  ),
}))
vi.mock('../../stores/useChatStore', async importOriginal => ({
  ...await importOriginal<typeof import('../../stores/useChatStore')>(),
  useChatStore: Object.assign(
    (select: (state: unknown) => unknown) => select({ addToast: vi.fn() }),
    { getState: () => ({ addToast: vi.fn() }) },
  ),
}))
vi.mock('../../hooks/useWorkspaceViewTarget', () => ({ setWorkspaceViewTarget: f.target }))
vi.mock('./useCrewPanel', () => ({
  useCrewPanel: () => ({
    data: f.panelData ?? {
      sections: [
        { id: 'connections', rows: [] },
        { id: 'changes', title: 'Git', detail: '1 repository', rows: [{ id: 'r1', label: 'repo' }] },
      ],
      details: {},
    },
    refresh: () => {},
  }),
}))
vi.mock('./teamApi', () => ({ useTeamTab: () => f.team }))
vi.mock('./useTeamSetupsList', () => ({ useTeamSetupsList: () => ({ data: undefined }) }))
vi.mock('./ActivitySection', () => ({ CrewActivitySection: () => null }))
vi.mock('./CrewTeamPanel', () => ({ CrewTeamPanel: () => null }))
vi.mock('./OnlineAgentsSection', () => ({ OnlineAgentsSection: () => null }))
vi.mock('./TeamTab', () => ({ TeamTab: ({ brainPanelAvailable }: { brainPanelAvailable?: boolean }) => <div data-testid="mock-team-tab" data-brain-panel-available={String(brainPanelAvailable)}>Team roster</div> }))
vi.mock('../../components/workspace/ChatContextSection', () => ({ ChatContextSection: () => null }))
vi.mock('../../components/workspace/ChatChangesRow', () => ({
  ChatChangesRow: ({ storageKey }: { storageKey: string }) => {
    f.changesKeys.push(storageKey)
    return <div data-testid="changes-row">{storageKey}</div>
  },
}))

vi.mock('../../components/integrations/CompanyAppsConnections', () => ({
  CompanyAppsConnections: () => <div>Company apps and Vault</div>,
}))
import { WorkContextSubmenu } from './WorkContextSubmenu'
import { WorkContextPanel } from './WorkContextPanel'

Object.assign(globalThis, { IS_REACT_ACT_ENVIRONMENT: true })
const host = document.createElement('div')
document.body.append(host)
const root = createRoot(host)

const panels: ProductPanel<WorkWorkspaceView>[] = [
  { id: 'files', label: 'Files', icon: Files },
  { id: 'mcp', label: 'Connections', icon: Globe },
  { id: 'identity', label: 'Settings', icon: Settings },
]

afterEach(async () => {
  await act(async () => root.render(null))
  f.user = { id: 'owner', allowed_products: ['work'] }
  f.server = 'local'
  f.changesKeys = []
  f.team = { view: undefined }
  f.panelData = null
  vi.clearAllMocks()
})

it('scopes ChatChangesRow storageKey by server, user, and workspace path', async () => {
  await act(async () => root.render(
    <WorkContextPanel workspacePath="Crew/demo" projectId="demo" reviewSessionId="s1" panels={panels} onOpen={f.opened} />,
  ))
  expect(f.changesKeys.at(-1)).toBe(JSON.stringify(['agentworks.changes-panel', 'local', 'owner', 'Crew/demo']))

  // The panel is memoized (#7901) and these mocked stores do not notify subscribers, so remount to read the new server and user.
  await act(async () => root.render(null))
  f.server = 'remote-1'
  f.user = { id: 'peer', allowed_products: ['work'] }
  await act(async () => root.render(
    <WorkContextPanel workspacePath="Crew/demo" projectId="demo" reviewSessionId="s1" panels={panels} onOpen={f.opened} />,
  ))
  expect(f.changesKeys.at(-1)).toBe(JSON.stringify(['agentworks.changes-panel', 'remote-1', 'peer', 'Crew/demo']))
})

it('hides the bottom footer and ⋯ button, placing project tools inside ← Connections (#5769, #6657)', async () => {
  await act(async () => root.render(
    <WorkContextPanel workspacePath="Crew/demo" projectId="demo" panels={panels} onOpen={f.opened} />,
  ))
  expect(host.querySelector('footer')).toBeNull()
  expect(host.textContent).not.toContain('Full menu')
  expect(host.querySelector('[data-testid="context-more"]')).toBeNull()
  const connBtn = host.querySelector<HTMLButtonElement>('[data-testid="context-connections"]')!
  expect(connBtn).toBeTruthy()
  await act(async () => connBtn.click())
  expect(host.querySelector('h2')?.textContent).toContain('Connections')
  // Chat history was removed (#6492) and Workflows moved into Automations (#6657).
  expect(host.textContent).not.toContain('Chat history')
  const filesBtn = [...host.querySelectorAll('button')].find(b => b.textContent?.trim() === 'Files')!
  await act(async () => filesBtn.click())
  expect(f.target).toHaveBeenCalledWith('files', 'browse')
  expect(f.opened).toHaveBeenCalledWith('files')

  expect(host.querySelector('[data-testid="context-all-tools"]')).toBeNull()

  const backBtn = host.querySelector<HTMLButtonElement>('button[aria-label="Back to workspace"]')!
  await act(async () => backBtn.click())
  expect(host.querySelector('[data-testid="context-connections"]')).toBeTruthy()
})

it('renders 4 icons (Connections, Automations, Artifacts, Brain) on own Mac projects and keeps Settings under Connections (#5754, #7423, #7507, #9031)', async () => {
  const runtimeWindow = window as Window & { __APP_RUNTIME_CONFIG__?: { deploymentMode?: string } }
  const previous = runtimeWindow.__APP_RUNTIME_CONFIG__
  runtimeWindow.__APP_RUNTIME_CONFIG__ = { deploymentMode: 'local' }
  const fullPanels: ProductPanel<WorkWorkspaceView>[] = [
    ...panels,
    { id: 'schedules', label: 'Automations', icon: Zap },
  ]
  f.panelData = {
    sections: [
      { id: 'connections', rows: [{ id: 'm1', label: 'Linear', destination: 'mcp:connected', connected: true }] },
      { id: 'schedules', rows: [{ id: 's1', label: 'Daily', detail: 'Next · 12 Dec 09:00 UTC' }, { id: 's2', label: 'Weekly', detail: 'On' }, { id: 's3', label: 'Paused job', detail: 'Paused' }, { id: 's4', label: 'Workflow paused', detail: 'Paused · Demo' }] },
      { id: 'watchers', rows: [{ id: 'w1', label: 'Watch #dev', detail: 'On' }, { id: 'w2', label: 'Old Slack', detail: 'Paused' }, { id: 'w3', label: 'Done PR', detail: 'Completed' }] },
      { id: 'access', rows: [], access: { place: 'mac', tree: [{ kind: 'dashboard', group: 'online', title: 'Artifacts', count: 7 }] } },
    ],
    details: {},
  }
  try {
    await act(async () => root.render(
      <WorkContextPanel workspacePath="Crew/demo" projectId="demo" panels={fullPanels} onOpen={f.opened} />,
    ))
    const strip = host.querySelector('[data-testid="context-tools-strip"]')!
    expect(strip).toBeTruthy()
    expect(strip.querySelectorAll('button').length).toBe(4)
    const conn = strip.querySelector<HTMLButtonElement>('[data-testid="context-connections"]')!
    const auto = strip.querySelector<HTMLButtonElement>('[data-testid="context-automations"]')!
    const art = strip.querySelector<HTMLButtonElement>('[data-testid="context-artifacts"]')!
    const brain = strip.querySelector<HTMLButtonElement>('[data-testid="context-brain"]')!
    expect(brain).toBeTruthy()
    expect(strip.querySelector('[data-testid="context-remote"]')).toBeNull()
    expect(strip.querySelector('[data-testid="context-settings"]')).toBeNull()
    expect(conn.textContent).toBe('1')
    // Only active schedules (2) + active watchers (1) are counted; paused & completed rows are excluded (#7017).
    expect(auto.textContent).toBe('3')
    expect(auto.getAttribute('aria-label')).toContain('2 active schedules · 1 active watcher')
    expect(art.textContent).toBe('7')

    await act(async () => auto.click())
    expect(f.opened).toHaveBeenCalledWith('schedules')

    await act(async () => art.click())
    expect(f.opened).toHaveBeenLastCalledWith('mcp')

    await act(async () => conn.click())
    expect(host.textContent).toContain('Connections')
    expect(host.textContent).toContain('Settings')
  } finally {
    runtimeWindow.__APP_RUNTIME_CONFIG__ = previous
  }
})

it('shows 3 icons on own online projects and keeps 4th Sharing icon on teammate-shared projects (#7423, #7507)', async () => {
  const runtimeWindow = window as Window & { __APP_RUNTIME_CONFIG__?: { deploymentMode?: string } }
  const previous = runtimeWindow.__APP_RUNTIME_CONFIG__
  runtimeWindow.__APP_RUNTIME_CONFIG__ = { deploymentMode: 'server' }
  f.panelData = {
    sections: [
      { id: 'connections', rows: [] },
      { id: 'access', rows: [], access: { place: 'online', role: 'owner', tree: [] } },
    ],
    details: {},
  }
  try {
    await act(async () => root.render(
      <WorkContextPanel workspacePath="Crew/demo" projectId="demo" panels={panels} onOpen={f.opened} />,
    ))
    expect(host.querySelector('[data-testid="context-remote"]')).toBeNull()
    expect(host.querySelector('[data-testid="context-settings"]')).toBeNull()

    // Teammate-shared projects keep the Sharing icon (and mac_off warning note when offline).
    f.panelData = {
      sections: [
        { id: 'connections', rows: [] },
        { id: 'access', rows: [], access: { place: 'mac_off', role: 'member', tree: [] } },
      ],
      details: {},
    }
    await act(async () => root.render(null))
    await act(async () => root.render(
      <WorkContextPanel workspacePath="Crew/demo" projectId="demo" panels={panels} onOpen={f.opened} />,
    ))
    const sharedBtn = host.querySelector<HTMLButtonElement>('[data-testid="context-remote"]')!
    expect(sharedBtn).toBeTruthy()
    expect(sharedBtn.dataset.status).toBe('warn')
    expect(sharedBtn.getAttribute('aria-label')).toContain('Shared project · Mac offline')
    expect(host.textContent).toContain('Shared project · Mac offline')
    await act(async () => sharedBtn.click())
    expect(f.opened).toHaveBeenCalledWith('mcp')
  } finally {
    runtimeWindow.__APP_RUNTIME_CONFIG__ = previous
  }
})

it('puts only available setup rows below company connections (#7518)', async () => {
  const items = ['cli', 'connected', 'mac-folders', 'linked-projects'].map(label => ({
    id: 'mcp:' + label, label, icon: Globe, group: 'Integrations' as const,
  }))
  const open = vi.fn()
  const menu = (rows: typeof items) => <WorkContextSubmenu view="integrations" scope="test" workspacePath="Crew/demo"
    inventory={items} integrations={rows} apps={[]} documents={[]} browser={{ connected: false, label: '' }}
    workflowMenuRow={null} onOpen={open} onOpenAutomation={vi.fn()} onBack={vi.fn()} />
  await act(async () => root.render(menu(items)))
  expect(host.textContent).toMatch(/connected.*Company apps and Vault.*Project setup/)
  const buttons = host.querySelectorAll<HTMLButtonElement>('section[aria-label="Project setup"] button')
  expect(Array.from(buttons, button => button.textContent)).toEqual(['cli', 'mac-folders', 'linked-projects'])
  await act(async () => buttons[0].click())
  expect(open).toHaveBeenCalledWith(items[0])
  await act(async () => root.render(menu(items.filter(item => item.label === 'connected'))))
  expect(host.textContent).not.toContain('Project setup')
})

it('renders the online Team panel for a restricted projectUser without exposing project setup, git, connections or activity (#8602)', async () => {
  f.team = {
    view: {
      panel_kind: 'online_team',
      team: { on: false, name: 'Online team' },
      people: [{ user_id: 'owner', name: 'Owner' }, { user_id: 'member', name: 'Member', you: true }],
      team_panel: { header: 'Online team', online: 1, company_teams: true },
    },
  }
  f.panelData = {
    sections: [
      { id: 'connections', rows: [{ id: 'm1', label: 'Secret MCP', destination: 'mcp:connected', connected: true }] },
      { id: 'changes', title: 'Git', detail: '1 repository', rows: [{ id: 'r1', label: 'repo' }] },
      { id: 'activity', rows: [{ id: 'a1', label: 'Private autopilot' }] },
      { id: 'browser', rows: [{ id: 'b1', label: 'Chrome', detail: 'Connected', connected: true }] },
      { id: 'access', rows: [], access: { place: 'online', role: 'user', view: 'summary', tree: [] } },
    ],
    details: {},
  }
  await act(async () => root.render(
    <WorkContextPanel workspacePath="Crew/team-proj" projectId="team-proj" reviewSessionId="s-pair" panels={[]} enabledPanels={new Set(['context', 'dashboard'])} restrictedContext onOpen={f.opened} />,
  ))
  expect(host.querySelector('[data-testid="mock-team-tab"]')).toBeTruthy()
  expect(host.querySelector('[data-testid="mock-team-tab"]')?.getAttribute('data-brain-panel-available')).toBe('false')
  expect(host.textContent).toContain('Online team')
  expect(host.querySelector('[data-testid="changes-row"]')).toBeNull()
  expect(host.querySelector('[data-testid="context-connections"]')).toBeNull()
  expect(host.querySelector('[data-testid="context-automations"]')).toBeNull()
  expect(host.querySelector('[data-testid="context-remote"]')).toBeNull()
  expect(host.textContent).not.toContain('Private autopilot')
  expect(host.textContent).not.toContain('Secret MCP')
})

it('passes real Brain panel availability to WorkContextAccessFooter and retains fallback for mac_elsewhere or foreign main project (#9031)', async () => {
  f.team = {
    view: {
      panel_kind: 'mac_team',
      team: { on: true, name: 'Storefront' },
      people: [],
      team_panel: { header: 'Storefront', online: 1 },
    },
  }
  f.panelData = {
    mac_elsewhere: false,
    sections: [
      { id: 'access', rows: [], access: { place: 'online', role: 'owner', tree: [] } },
    ],
    details: {},
  }
  await act(async () => root.render(
    <WorkContextPanel workspacePath="Crew/demo" projectId="demo" mainProjectId="demo" panels={panels} onOpen={f.opened} />,
  ))
  expect(host.querySelector('[data-testid="context-brain"]')).toBeTruthy()
  expect(host.querySelector('[data-testid="mock-team-tab"]')?.getAttribute('data-brain-panel-available')).toBe('true')

  // Mac elsewhere hides the Brain tool strip icon -> fallback Team Brain row must stay available.
  f.panelData = {
    mac_elsewhere: true,
    sections: [
      { id: 'access', rows: [], access: { place: 'mac', role: 'owner', tree: [] } },
    ],
    details: {},
  }
  await act(async () => root.render(null))
  await act(async () => root.render(
    <WorkContextPanel workspacePath="Crew/demo" projectId="demo" mainProjectId="demo" panels={panels} onOpen={f.opened} />,
  ))
  expect(host.querySelector('[data-testid="context-brain"]')).toBeNull()
  expect(host.querySelector('[data-testid="mock-team-tab"]')?.getAttribute('data-brain-panel-available')).toBe('false')

  // Different main project (online/machine chat viewing another project) -> do not assume Brain icon targets mainProjectId's Team.
  f.panelData = {
    mac_elsewhere: false,
    sections: [
      { id: 'access', rows: [], access: { place: 'online', role: 'owner', tree: [] } },
    ],
    details: {},
  }
  await act(async () => root.render(null))
  await act(async () => root.render(
    <WorkContextPanel workspacePath="Crew/chat-proj" projectId="chat-proj" mainProjectId="main-proj" mainWorkspacePath="Crew/main-proj" panels={panels} onOpen={f.opened} />,
  ))
  expect(host.querySelector('[data-testid="mock-team-tab"]')?.getAttribute('data-brain-panel-available')).toBe('false')
})

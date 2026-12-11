// @vitest-environment happy-dom
import React, { act } from 'react'
import { createRoot } from 'react-dom/client'
import { afterEach, expect, it, vi } from 'vitest'
import { Files, Globe, Zap } from 'lucide-react'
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
vi.mock('../../components/workspace/ChatContextSection', () => ({ ChatContextSection: () => null }))
vi.mock('../../components/workspace/ChatChangesRow', () => ({
  ChatChangesRow: ({ storageKey }: { storageKey: string }) => {
    f.changesKeys.push(storageKey)
    return <div data-testid="changes-row">{storageKey}</div>
  },
}))

import { WorkContextPanel } from './WorkContextPanel'

Object.assign(globalThis, { IS_REACT_ACT_ENVIRONMENT: true })
const host = document.createElement('div')
document.body.append(host)
const root = createRoot(host)

const panels: ProductPanel<WorkWorkspaceView>[] = [
  { id: 'files', label: 'Files', icon: Files },
  { id: 'mcp', label: 'Connections', icon: Globe },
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

  f.server = 'remote-1'
  f.user = { id: 'peer', allowed_products: ['work'] }
  await act(async () => root.render(
    <WorkContextPanel workspacePath="Crew/demo" projectId="demo" reviewSessionId="s1" panels={panels} onOpen={f.opened} />,
  ))
  expect(f.changesKeys.at(-1)).toBe(JSON.stringify(['agentworks.changes-panel', 'remote-1', 'peer', 'Crew/demo']))
})

it('hides the bottom footer and ⋯ button, placing project tools inside ← Connections (#5769, #6657)', async () => {
  const search = vi.fn()
  window.addEventListener('open-quick-switcher', search)
  try {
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

    const searchBtn = host.querySelector<HTMLButtonElement>('[data-testid="context-all-tools"]')!
    await act(async () => searchBtn.click())
    expect(search).toHaveBeenCalledOnce()
    expect(search.mock.calls[0][0].detail).toEqual({ query: '@panels ' })

    const backBtn = host.querySelector<HTMLButtonElement>('button[aria-label="Back to workspace"]')!
    await act(async () => backBtn.click())
    expect(host.querySelector('[data-testid="context-connections"]')).toBeTruthy()
  } finally {
    window.removeEventListener('open-quick-switcher', search)
  }
})

it('renders Connections, Automations, Remote Control, and Artifacts as a compact 4-icon strip (#5754)', async () => {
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
    const conn = strip.querySelector<HTMLButtonElement>('[data-testid="context-connections"]')!
    const auto = strip.querySelector<HTMLButtonElement>('[data-testid="context-automations"]')!
    const rc = strip.querySelector<HTMLButtonElement>('[data-testid="context-remote"]')!
    const art = strip.querySelector<HTMLButtonElement>('[data-testid="context-artifacts"]')!
    expect(conn.textContent).toBe('1')
    // Only active schedules (2) + active watchers (1) are counted; paused & completed rows are excluded (#7017).
    expect(auto.textContent).toBe('3')
    expect(auto.getAttribute('aria-label')).toContain('2 active schedules · 1 active watcher')
    expect(art.textContent).toBe('7')
    expect(rc.dataset.status).toBe('on')
    expect(rc.getAttribute('aria-label')).toContain('Remote Control · On')

    await act(async () => auto.click())
    expect(f.opened).toHaveBeenCalledWith('schedules')

    await act(async () => rc.click())
    expect(f.opened).toHaveBeenCalledWith('mcp')

    await act(async () => art.click())
    expect(f.opened).toHaveBeenLastCalledWith('mcp')

    await act(async () => conn.click())
    expect(host.textContent).toContain('Connections')

    // Mac offline shows amber warning dot and inline status note; Off shows no dot.
    f.panelData = {
      ...f.panelData,
      sections: [
        { id: 'connections', rows: [] },
        { id: 'access', rows: [], access: { place: 'mac_off', tree: [] } },
      ],
    }
    await act(async () => root.render(null))
    await act(async () => root.render(
      <WorkContextPanel workspacePath="Crew/demo" projectId="demo" panels={fullPanels} onOpen={f.opened} />,
    ))
    const rcOffline = host.querySelector<HTMLButtonElement>('[data-testid="context-remote"]')!
    expect(rcOffline.dataset.status).toBe('warn')
    expect(host.textContent).toContain('Remote Control · Mac offline')

    f.panelData = {
      ...f.panelData,
      sections: [
        { id: 'connections', rows: [] },
        { id: 'access', rows: [], access: { place: 'offline', tree: [] } },
      ],
    }
    await act(async () => root.render(
      <WorkContextPanel workspacePath="Crew/demo" projectId="demo" panels={fullPanels} onOpen={f.opened} />,
    ))
    const rcOff = host.querySelector<HTMLButtonElement>('[data-testid="context-remote"]')!
    expect(rcOff.dataset.status).toBe('idle')
    expect(host.textContent).not.toContain('Remote Control · Mac offline')
  } finally {
    runtimeWindow.__APP_RUNTIME_CONFIG__ = previous
  }
})

it('shows Remote Control in the right tool strip on online server projects (#6906)', async () => {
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
    const rc = host.querySelector<HTMLButtonElement>('[data-testid="context-remote"]')!
    expect(rc).toBeTruthy()
    expect(rc.dataset.status).toBe('on')
    expect(rc.getAttribute('aria-label')).toContain('Remote Control · On — click for QR & phone link')
    await act(async () => rc.click())
    expect(f.opened).toHaveBeenCalledWith('mcp')
  } finally {
    runtimeWindow.__APP_RUNTIME_CONFIG__ = previous
  }
})

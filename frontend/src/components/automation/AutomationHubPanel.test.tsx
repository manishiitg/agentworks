// @vitest-environment happy-dom
import React, { act } from 'react'
import { createRoot } from 'react-dom/client'
import { afterEach, describe, expect, it, vi } from 'vitest'

const mocks = vi.hoisted(() => ({
  localMode: false,
  activeWorkspaceId: 'server',
  remoteConnection: undefined as string | undefined,
  apiGet: vi.fn().mockResolvedValue({ data: { executables: [] } }),
}))

vi.mock('../../services/api', async (importOriginal) => ({
  ...(await importOriginal<typeof import('../../services/api')>()),
  default: { get: mocks.apiGet },
}))
vi.mock('../../stores/useCapabilitiesStore', () => ({
  useCapabilitiesStore: (selector: (s: { capabilities: { local_mode: boolean } }) => unknown) =>
    selector({ capabilities: { local_mode: mocks.localMode } }),
}))
vi.mock('../../stores/useWorkspaceConnectionStore', async (importOriginal) => ({
  ...(await importOriginal<typeof import('../../stores/useWorkspaceConnectionStore')>()),
  useWorkspaceConnectionStore: (selector: (s: { activeWorkspaceId: string }) => unknown) =>
    selector({ activeWorkspaceId: mocks.activeWorkspaceId }),
}))
vi.mock('../../utils/remoteSessions', async (importOriginal) => ({
  ...(await importOriginal<typeof import('../../utils/remoteSessions')>()),
  remoteProjectConnection: () => mocks.remoteConnection,
}))
vi.mock('../integrations/AgentInboxPanel', () => ({
  AgentInboxPanel: () => <div>Inbox</div>,
  useAgentInboxEnabled: () => false,
}))
vi.mock('../scheduler/WorkflowScheduleRunsPanel', () => ({
  default: () => <div>Schedules body</div>,
}))
vi.mock('../workflow/WorkflowAPITriggersView', () => ({
  default: () => <div>Webhooks body</div>,
}))
vi.mock('../workflow/ProductAPITriggersView', () => ({
  default: () => <div>Chat webhooks body</div>,
}))
vi.mock('./ConditionTriggersView', () => ({
  default: () => <div>Watchers body</div>,
}))

import { AutomationHubPanel } from './AutomationHubPanel'
import { PageCard } from './AutomationKit'

Object.assign(globalThis, { IS_REACT_ACT_ENVIRONMENT: true })

afterEach(() => {
  vi.clearAllMocks()
  mocks.localMode = false
  mocks.activeWorkspaceId = 'server'
  mocks.remoteConnection = undefined
})

describe('project automation panel (#5396)', () => {
  it('shows Webhooks tab on server projects and remote server projects opened in Mac app, but hides it on local Mac projects', async () => {
    const scope = { profileId: 'work', projectId: 'proj-1' } as const
    const renderTabs = async () => {
      const host = document.createElement('div')
      document.body.append(host)
      const root = createRoot(host)
      try {
        await act(async () => {
          root.render(<AutomationHubPanel entityType="product" workspacePath="Crew/proj-1" productTriggerScope={scope} />)
        })
        return Array.from(host.querySelectorAll('nav[aria-label="Automations"] button > span:first-child')).map(el => el.textContent?.trim())
      } finally {
        await act(async () => root.unmount())
        host.remove()
      }
    }

    // Server web app: shows Webhooks
    expect(await renderTabs()).toEqual(['Schedules', 'Watchers', 'Webhooks'])

    // Pure local Mac project: no external Webhooks tab
    mocks.localMode = true
    mocks.activeWorkspaceId = 'local'
    expect(await renderTabs()).toEqual(['Schedules', 'Watchers'])

    // Remote server project opened in-place in Mac app: shows Webhooks
    mocks.remoteConnection = 'conn-server'
    expect(await renderTabs()).toEqual(['Schedules', 'Watchers', 'Webhooks'])
  })

  it('shows Workflows tab inside Automations when workflowsContent is provided (#6657)', async () => {
    const scope = { profileId: 'work', projectId: 'proj-1' } as const
    const host = document.createElement('div')
    document.body.append(host)
    const root = createRoot(host)
    try {
      await act(async () => {
        root.render(
          <AutomationHubPanel
            entityType="product"
            workspacePath="Crew/proj-1"
            productTriggerScope={scope}
            workflowsContent={<div>Workflows body</div>}
          />,
        )
      })
      const tabs = Array.from(host.querySelectorAll('nav[aria-label="Automations"] button > span:first-child')).map(el => el.textContent?.trim())
      expect(tabs).toEqual(['Schedules', 'Watchers', 'Workflows', 'Webhooks'])
      const workflowsBtn = Array.from(host.querySelectorAll<HTMLButtonElement>('nav[aria-label="Automations"] button')).find(btn => btn.textContent?.includes('Workflows'))!
      await act(async () => workflowsBtn.click())
      expect(host.querySelector('[data-testid="automation-hub-workflows"]')?.textContent).toContain('Workflows body')
    } finally {
      await act(async () => root.unmount())
      host.remove()
    }
  })

  it('renders PageCard status pills in a separate wrapped row below the title/hint header', async () => {
    const host = document.createElement('div')
    document.body.append(host)
    const root = createRoot(host)
    try {
      await act(async () => {
        root.render(
          <PageCard
            title="Schedules"
            hint="Runs at set times, like every morning at 9."
            onRefresh={() => {}}
            onAsk={() => {}}
            below={<span data-testid="status-pill">1 schedule</span>}
          >
            <div>Row</div>
          </PageCard>,
        )
      })
      const heading = host.querySelector('h3')
      const pill = host.querySelector('[data-testid="status-pill"]')
      expect(heading?.textContent).toBe('Schedules')
      expect(pill).not.toBeNull()
      // Heading row and pills row are separate sibling containers so pills never squeeze the title.
      expect(heading?.closest('.flex-wrap')).not.toBe(pill?.parentElement)
    } finally {
      await act(async () => root.unmount())
      host.remove()
    }
  })
})

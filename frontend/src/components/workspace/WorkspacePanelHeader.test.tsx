// @vitest-environment happy-dom
import { act, useState } from 'react'
import { createRoot } from 'react-dom/client'
import { afterEach, expect, it, vi } from 'vitest'
import { Server } from 'lucide-react'
import { WorkspacePanelHeader } from './WorkspacePanelHeader'
import { WorkspacePanelHeaderSlotsProvider } from './WorkspacePanelHeaderSlots'
import { WorkspaceViewHeader } from '../workflow/WorkspaceViewHeader'

Object.assign(globalThis, { IS_REACT_ACT_ENVIRONMENT: true })
afterEach(() => { document.body.innerHTML = '' })

it('#5602: places Back on the left, drops border-b and 32px icon tile in hosted right panels', () => {
  const onBack = vi.fn()
  const host = document.createElement('div')
  document.body.append(host)
  const root = createRoot(host)
  try {
    act(() => {
      root.render(
        <WorkspacePanelHeaderSlotsProvider>
          <WorkspacePanelHeader view="mcp" title="Connections" onBack={onBack} />
          <WorkspaceViewHeader icon={Server} title="WhatsApp" />
        </WorkspacePanelHeaderSlotsProvider>,
      )
    })
    const header = host.querySelector<HTMLElement>('[data-testid="workspace-panel-header"]')!
    expect(header).toBeTruthy()
    expect(header.className).not.toContain('border-b')
    const back = header.querySelector<HTMLButtonElement>('button[aria-label="Back to context"]')!
    const title = header.querySelector<HTMLElement>('[data-workspace-panel-title]')!
    expect(back).toBeTruthy()
    expect(title.textContent).toBe('WhatsApp')
    expect(back.compareDocumentPosition(title) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy()
    expect(title.querySelector('svg')).toBeNull()
    act(() => back.click())
    expect(onBack).toHaveBeenCalledTimes(1)
  } finally {
    act(() => root.unmount())
  }
})

it('#5602: renders hosted tabs on the single header row and preserves them when a nested child hides its header', () => {
  const host = document.createElement('div')
  document.body.append(host)
  const root = createRoot(host)
  function SettingsFixture() {
    const [tab, setTab] = useState('general')
    return (
      <WorkspacePanelHeaderSlotsProvider>
        <WorkspacePanelHeader view="identity" title="Settings" onBack={() => {}} />
        <WorkspaceViewHeader
          title="Settings"
          tabs={{
            value: tab,
            onChange: setTab,
            ariaLabel: 'Project settings',
            options: [
              { value: 'general', label: 'General' },
              { value: 'memory', label: 'Memory' },
            ],
          }}
        />
        {tab === 'memory' && <WorkspaceViewHeader title="Memory" hideHeader />}
      </WorkspacePanelHeaderSlotsProvider>
    )
  }
  try {
    act(() => root.render(<SettingsFixture />))
    const header = host.querySelector<HTMLElement>('[data-testid="workspace-panel-header"]')!
    const tabs = () => [...header.querySelectorAll<HTMLButtonElement>('[role="tab"]')]
    expect(tabs().map(t => t.textContent)).toEqual(['General', 'Memory'])
    expect(tabs()[0].getAttribute('aria-selected')).toBe('true')
    act(() => tabs()[1].click())
    // Switching to Memory (which mounts a nested hideHeader WorkspaceViewHeader) must keep the header tabs visible.
    expect(tabs().map(t => t.textContent)).toEqual(['General', 'Memory'])
    expect(tabs()[1].getAttribute('aria-selected')).toBe('true')
  } finally {
    act(() => root.unmount())
  }
})

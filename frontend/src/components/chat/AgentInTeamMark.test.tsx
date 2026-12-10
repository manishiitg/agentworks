// @vitest-environment happy-dom
import React, { act } from 'react'
import { createRoot } from 'react-dom/client'
import { describe, expect, it, vi } from 'vitest'
import { agentTeamShareFromRow, describeAgentShare } from './AgentInTeamMark'
import { AgentHeaderLine, type CrewAgentRow } from './AgentCard'

vi.mock('../../products/work/ShareCrew', () => ({
  HeaderAgentSharing: ({ agentKey, defaultOpen, bare }: { agentKey: string; defaultOpen?: boolean; bare?: boolean }) => (
    <div data-testid="header-sharing" data-agent-key={agentKey} data-default-open={defaultOpen ? 'true' : 'false'} data-bare={bare ? 'true' : 'false'} />
  ),
}))

Object.assign(globalThis, { IS_REACT_ACT_ENVIRONMENT: true })

describe('sharing is Private or Team (#6870)', () => {
  it('marks only Team agents, and names the people picked', () => {
    expect(describeAgentShare(undefined)).toBeNull()
    expect(describeAgentShare(agentTeamShareFromRow({ mine: true, in_team: false, audience: 'whole_team' }))).toBeNull()
    expect(describeAgentShare(agentTeamShareFromRow({ mine: true, in_team: true, audience: 'whole_team' }))?.label).toBe('Team')
    expect(describeAgentShare(agentTeamShareFromRow({ mine: true, in_team: true, audience: 'chosen', chosen_people: [{ name: 'Ana' }, { name: 'Sam' }] }))?.tooltip).toContain('Ana, Sam')
  })
})

describe('AgentHeaderLine sharing pill', () => {
  it('hides the pill for private agents and opens expanded sharing controls for shared agents', async () => {
    const host = document.createElement('div')
    const root = createRoot(host)
    const privateRow: CrewAgentRow = {
      tabId: 't1',
      name: 'Scratchpad',
      isDefault: false,
      info: { name: 'Scratchpad', sharing: { projectId: 'crew', agentKey: 'scratch' } },
    }
    const forkTo = vi.fn()
    const fork = vi.fn(async () => {})
    const rename = vi.fn(async () => {})
    const setSidebarHidden = vi.fn()
    const onRemove = vi.fn()
    const sharedRow: CrewAgentRow = {
      tabId: 't2',
      name: 'Design',
      isDefault: false,
      inTeam: true,
      teamShare: { inTeam: true, audience: 'whole_team' },
      actions: { forkTo, fork, rename, setSidebarHidden },
      info: {
        name: 'Design',
        sharing: { projectId: 'crew', agentKey: 'design' },
        teamShare: { inTeam: true, audience: 'whole_team' },
        onRemove,
      },
    }
    try {
      await act(async () => root.render(<AgentHeaderLine crewName="ai-work" agent={privateRow} />))
      expect(host.textContent).not.toContain('Only you')
      expect(host.textContent).not.toContain('Team')

      // Private agent name opens details without embedded sharing, with a Share… link to open sharing.
      const privateTrigger = host.querySelector<HTMLButtonElement>('button[aria-label="About Scratchpad"]')
      expect(privateTrigger).not.toBeNull()
      await act(async () => privateTrigger!.click())
      const privateDetails = document.body.querySelector('[role="dialog"][aria-label="Scratchpad"]')
      expect(privateDetails).not.toBeNull()
      expect(privateDetails?.textContent).not.toContain('Scratchpad')
      expect(privateDetails?.querySelector('[data-testid="header-sharing"]')).toBeNull()
      const shareLink = [...(privateDetails?.querySelectorAll('button') || [])].find(b => b.textContent === 'Share…')
      expect(shareLink).toBeTruthy()
      await act(async () => shareLink!.click())
      const privateSharing = document.body.querySelector('[role="dialog"][aria-label="Sharing for Scratchpad"]')
      expect(privateSharing).not.toBeNull()
      expect(privateSharing?.querySelector('[data-testid="header-sharing"]')?.getAttribute('data-bare')).toBe('true')

      // Shared agent name opens details without sharing; the header Team pill opens bare sharing directly.
      await act(async () => root.render(<AgentHeaderLine crewName="ai-work" agent={sharedRow} />))
      // Clicking a renameable agent's name in the header starts inline rename without opening the menu.
      const headerNameButton = host.querySelector<HTMLButtonElement>('button[aria-label="Rename Design"]')
      expect(headerNameButton).not.toBeNull()
      await act(async () => headerNameButton!.click())
      expect(document.body.querySelector('[role="dialog"][aria-label="Design"]')).toBeNull()
      const headerRenameInput = host.querySelector<HTMLInputElement>('input[aria-label="Rename Design"]')
      expect(headerRenameInput).not.toBeNull()
      await act(async () => {
        headerRenameInput!.dispatchEvent(new KeyboardEvent('keydown', { key: 'Enter', bubbles: true }))
      })
      expect(rename).toHaveBeenCalledWith('Design')
      rename.mockClear()

      // Clicking the header caret opens the details menu with stacked action rows.
      const sharedTrigger = host.querySelector<HTMLButtonElement>('button[aria-label="About Design"]')
      expect(sharedTrigger).not.toBeNull()
      await act(async () => sharedTrigger!.click())
      const sharedDetails = document.body.querySelector('[role="dialog"][aria-label="Design"]')
      expect(sharedDetails).not.toBeNull()
      expect(sharedDetails?.querySelector('[data-testid="header-sharing"]')).toBeNull()
      expect(sharedDetails?.textContent).not.toContain('Share…')
      expect(sharedDetails?.textContent).not.toContain('Send a copy to a teammate…')
      const forkSelfButton = [...(sharedDetails?.querySelectorAll('button') || [])].find(b => b.textContent?.includes('Fork chat'))
      expect(forkSelfButton).toBeTruthy()
      await act(async () => forkSelfButton!.click())
      expect(fork).toHaveBeenCalledOnce()

      await act(async () => sharedTrigger!.click())
      const reopenedForHide = document.body.querySelector('[role="dialog"][aria-label="Design"]')
      const hideButton = [...(reopenedForHide?.querySelectorAll('button') || [])].find(b => b.textContent?.includes('Archive'))
      expect(hideButton).toBeTruthy()
      await act(async () => hideButton!.click())
      expect(setSidebarHidden).toHaveBeenCalledWith(true)

      await act(async () => sharedTrigger!.click())
      const reopened = document.body.querySelector('[role="dialog"][aria-label="Design"]')
      const removeButton = [...(reopened?.querySelectorAll('button') || [])].find(b => b.textContent?.includes('Remove agent…'))
      expect(removeButton).toBeTruthy()
      await act(async () => removeButton!.click())
      expect(onRemove).toHaveBeenCalledOnce()

      await act(async () => sharedTrigger!.click())
      const reopenedForRename = document.body.querySelector('[role="dialog"][aria-label="Design"]')
      const renameButton = [...(reopenedForRename?.querySelectorAll('button') || [])].find(b => b.textContent?.includes('Rename'))
      expect(renameButton).toBeTruthy()
      await act(async () => renameButton!.click())
      const renameInput = document.body.querySelector<HTMLInputElement>('input[aria-label="New name for Design"]')
      expect(renameInput).not.toBeNull()
      await act(async () => {
        renameInput!.dispatchEvent(new KeyboardEvent('keydown', { key: 'Enter', bubbles: true }))
      })
      expect(rename).toHaveBeenCalledWith('Design')

      const pill = host.querySelector<HTMLButtonElement>('[data-testid="agent-share-pill"]')
      expect(pill?.textContent).toBe('Team')

      // While a teammate can type in it, the same pill says so; a Private agent pairs too (#6870).
      await act(async () => root.render(<AgentHeaderLine crewName="ai-work" agent={{ ...sharedRow, info: { ...sharedRow.info!, pairing: 'Pairing with Riya' } }} />))
      expect(host.querySelector('[data-testid="agent-share-pill"]')?.textContent).toContain('Pairing with Riya')
      await act(async () => root.render(<AgentHeaderLine crewName="ai-work" agent={{ ...sharedRow, info: { ...sharedRow.info!, teamShare: undefined, isPrivate: true } }} />))
      expect(host.querySelector('[data-testid="agent-share-pill"]')?.textContent).toBe('Private')
      await act(async () => root.render(<AgentHeaderLine crewName="ai-work" agent={sharedRow} />))

      await act(async () => host.querySelector<HTMLButtonElement>('[data-testid="agent-share-pill"]')!.click())
      const dialog = document.body.querySelector('[role="dialog"][aria-label="Sharing for Design"]')
      expect(dialog).not.toBeNull()
      const sharing = dialog?.querySelector('[data-testid="header-sharing"]')
      expect(sharing?.getAttribute('data-agent-key')).toBe('design')
      expect(sharing?.getAttribute('data-default-open')).toBe('true')
      expect(sharing?.getAttribute('data-bare')).toBe('true')
      const forkButton = [...(dialog?.querySelectorAll('button') || [])].find(b => b.textContent?.includes('Send a copy to a teammate…'))
      expect(forkButton).toBeTruthy()
      await act(async () => forkButton!.click())
      expect(forkTo).toHaveBeenCalledOnce()
    } finally {
      await act(async () => root.unmount())
    }
  })

  // #5766: clicking the header "Worker for <parent>" pill explains what Worker does and offers a quick turn-off.
  it('opens the header Worker popover and lets the person turn Worker off', async () => {
    const setWorker = vi.fn(async () => {})
    const host = document.createElement('div')
    document.body.appendChild(host)
    const root = createRoot(host)
    try {
      await act(async () => root.render(<AgentHeaderLine crewName="ai-work" workerFor="Release planner"
        agent={{ key: 'w1', tabId: 't1', name: 'Fix login tests', isDefault: false, worker: true, actions: { setWorker } }} />))
      const pill = host.querySelector('[data-agent-header-worker]') as HTMLElement
      expect(pill).not.toBeNull()
      await act(async () => { pill.dispatchEvent(new KeyboardEvent('keydown', { key: 'Enter', bubbles: true })) })
      const pop = document.querySelector('[data-testid="header-worker-popover"]') as HTMLElement
      expect(pop).not.toBeNull()
      expect(pop.textContent).toContain('Questions, plans, and forms go to Release planner')
      await act(async () => { (document.querySelector('[data-testid="header-stop-worker"]') as HTMLElement).click() })
      expect(setWorker).toHaveBeenCalledWith(false)
    } finally {
      await act(async () => root.unmount())
      host.remove()
    }
  })
})

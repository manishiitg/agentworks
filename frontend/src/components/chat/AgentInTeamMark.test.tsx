// @vitest-environment happy-dom
import React, { act } from 'react'
import { createRoot } from 'react-dom/client'
import { describe, expect, it, vi } from 'vitest'
import { AgentInTeamMark, agentTeamShareFromRow, describeAgentShare } from './AgentInTeamMark'
import { AgentHeaderLine, type CrewAgentRow } from './AgentCard'

vi.mock('../../products/work/ShareCrew', () => ({
  HeaderAgentSharing: ({ agentKey, defaultOpen, bare }: { agentKey: string; defaultOpen?: boolean; bare?: boolean }) => (
    <div data-testid="header-sharing" data-agent-key={agentKey} data-default-open={defaultOpen ? 'true' : 'false'} data-bare={bare ? 'true' : 'false'} />
  ),
}))

Object.assign(globalThis, { IS_REACT_ACT_ENVIRONMENT: true })

describe('AgentInTeamMark and describeAgentShare', () => {
  it('returns null for private agents and renders nothing', async () => {
    expect(describeAgentShare(undefined)).toBeNull()
    expect(describeAgentShare({ inTeam: false, audience: 'whole_team', chatShare: 'live' })).toBeNull()
    expect(agentTeamShareFromRow({ mine: true, in_team: false, audience: 'whole_team', chat_share: 'live' })).toBeUndefined()
    expect(agentTeamShareFromRow({ mine: true, in_team: true, audience: 'whole_team' })).toEqual({
      inTeam: true,
      audience: 'whole_team',
      chosenPeople: undefined,
      chatShare: 'live',
    })

    const host = document.createElement('div')
    const root = createRoot(host)
    try {
      await act(async () => root.render(<AgentInTeamMark on={false} />))
      expect(host.innerHTML).toBe('')

      await act(async () => root.render(<AgentInTeamMark on share={{ inTeam: true, audience: 'whole_team', chatShare: 'agent' }} />))
      expect(host.querySelector('[role="img"]')?.getAttribute('aria-label')).toBe('Private chat: everyone on the Team can ask it and hand it work, not read its chat')

      await act(async () => root.render(<AgentInTeamMark on share={{ inTeam: true, audience: 'whole_team', chatShare: 'summaries' }} />))
      expect(host.querySelector('[role="img"]')?.getAttribute('aria-label')).toBe('Summaries only: everyone on the Team can ask it and see summaries, not the full chat')

      await act(async () => root.render(<AgentInTeamMark on share={{ inTeam: true, audience: 'chosen', chosenPeople: ['Ana'], chatShare: 'agent' }} />))
      expect(host.querySelector('[role="img"]')?.getAttribute('aria-label')).toBe('Shared with Ana · Private chat')

      await act(async () => root.render(<AgentInTeamMark on share={{ inTeam: true, audience: 'whole_team', chatShare: 'live' }} />))
      expect(host.querySelector('[role="img"]')?.getAttribute('aria-label')).toBe('Team: everyone on the Team can ask it, hand it work and read its chat')
    } finally {
      await act(async () => root.unmount())
    }
  })

  it('distinguishes everyone vs chosen people and chat visible vs hidden', () => {
    expect(describeAgentShare({ inTeam: true, audience: 'whole_team', chatShare: 'live' })).toEqual({
      headerLabel: 'Team',
      shortLabel: 'Team',
      tooltip: 'Team: everyone on the Team can ask it, hand it work and read its chat',
      tone: 'team-visible',
      chosen: false,
      hidden: false,
    })
    expect(describeAgentShare({ inTeam: true, audience: 'whole_team', chatShare: 'agent' })).toEqual({
      headerLabel: 'Team · Private chat',
      shortLabel: 'Private chat',
      tooltip: 'Private chat: everyone on the Team can ask it and hand it work, not read its chat',
      tone: 'team-hidden',
      chosen: false,
      hidden: true,
    })
    expect(describeAgentShare({ inTeam: true, audience: 'chosen', chosenPeople: ['Ana', 'Sam'], chatShare: 'agent' })).toEqual({
      headerLabel: '2 people · Private chat',
      shortLabel: '2 ppl · private',
      tooltip: 'Shared with Ana, Sam · Private chat',
      tone: 'chosen',
      chosen: true,
      hidden: true,
    })
    expect(describeAgentShare({ inTeam: true, audience: 'chosen', chosenPeople: ['Ana'], chatShare: 'live' })).toEqual({
      headerLabel: 'Ana · Chat readable',
      shortLabel: 'Ana',
      tooltip: 'Shared with Ana · Chat readable',
      tone: 'chosen',
      chosen: true,
      hidden: false,
    })
    expect(describeAgentShare({ inTeam: true, audience: 'whole_team', chatShare: 'summaries' })).toEqual({
      headerLabel: 'Team · Summaries only',
      shortLabel: 'Summaries only',
      tooltip: 'Summaries only: everyone on the Team can ask it and see summaries, not the full chat',
      tone: 'team-hidden',
      chosen: false,
      hidden: true,
      summaries: true,
    })
    expect(describeAgentShare({ inTeam: true, audience: 'chosen', chosenPeople: ['Ana'], chatShare: 'summaries' })).toEqual({
      headerLabel: 'Ana · Summaries only',
      shortLabel: 'Ana · summaries',
      tooltip: 'Shared with Ana · Summaries only',
      tone: 'chosen',
      chosen: true,
      hidden: true,
      summaries: true,
    })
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
      teamShare: { inTeam: true, audience: 'whole_team', chatShare: 'agent' },
      actions: { forkTo, fork, rename, setSidebarHidden },
      info: {
        name: 'Design',
        sharing: { projectId: 'crew', agentKey: 'design' },
        teamShare: { inTeam: true, audience: 'whole_team', chatShare: 'agent' },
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

      const pill = host.querySelector<HTMLButtonElement>('button[aria-label*="Private chat"]')
      expect(pill).not.toBeNull()
      expect(pill?.textContent).toBe('')
      expect(pill?.getAttribute('title')).toContain('Private chat')

      await act(async () => pill!.click())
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

  // #5766, #6981: clicking the icon-only header Worker button explains what Worker does and offers a quick turn-off.
  it('opens the header Worker popover from the icon-only button and lets the person turn Worker off', async () => {
    const setWorker = vi.fn(async () => {})
    const host = document.createElement('div')
    document.body.appendChild(host)
    const root = createRoot(host)
    try {
      await act(async () => root.render(<AgentHeaderLine crewName="ai-work" workerFor="Release planner"
        agent={{ key: 'w1', tabId: 't1', name: 'Fix login tests', isDefault: false, worker: true, actions: { setWorker } }} />))
      const pill = host.querySelector('[data-agent-header-worker]') as HTMLElement
      expect(pill).not.toBeNull()
      expect(pill.textContent?.trim()).toBe('')
      expect(pill.getAttribute('aria-label')).toBe('Worker for Release planner')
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

// @vitest-environment happy-dom
import { act } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { AvailabilityFields, SharingFields, resetShareTargetsCache } from './SharingEditor'
import AccountManageDrawer, { accountDisplayName } from './AccountManageDrawer'
import ProviderAccounts from './ProviderAccounts'
import { filterReasoningLevelsByMaxEffort, resolveEffortForLevels } from '../../products/work/useWorkModelChoices'
import { llmConfigService, type ProviderConnection } from '../../services/llm-config-api'

let container: HTMLDivElement
let root: Root

beforeEach(() => {
  ;(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true
  container = document.createElement('div')
  document.body.appendChild(container)
  root = createRoot(container)
  resetShareTargetsCache()
})

afterEach(() => {
  act(() => root.unmount())
  container.remove()
  vi.restoreAllMocks()
})

describe('CompanyAccountSetupUx (#7305, #7306, #7307)', () => {
  it('#7306 AvailabilityFields renders selected chips, Admins pill, searchable checklist in stable order', async () => {
    const onChange = vi.fn()
    const loadTargets = vi.fn().mockResolvedValue({
      workflows: [],
      crews: [],
      users: [
        { id: 'u-zara', name: 'Zara Khan', email: 'zara@example.com' },
        { id: 'u-alex', name: 'Alex Patel', email: 'alex@example.com' },
        { id: 'u-maya', name: 'Maya Lin', email: 'maya@example.com' },
      ],
    })

    await act(async () => {
      root.render(
        <AvailabilityFields
          value={{ users: ['u-zara'] }}
          onChange={onChange}
          loadTargets={loadTargets}
        />,
      )
      await Promise.resolve()
    })

    // Selected strip shows Admins (always) + Zara Khan chip
    const selectedStrip = container.querySelector('[data-testid="people-picker-selected"]')
    expect(selectedStrip?.textContent).toContain('Admins (always)')
    expect(selectedStrip?.textContent).toContain('Zara Khan')

    // Directory stays alphabetical (Alex, Maya, Zara) even though Zara is selected
    const checkboxes = [...container.querySelectorAll<HTMLInputElement>('input[type="checkbox"]')]
    expect(checkboxes).toHaveLength(3)
    const rowLabels = [...container.querySelectorAll('label')].map(el => el.textContent || '')
    expect(rowLabels[0]).toContain('Alex Patel')
    expect(rowLabels[1]).toContain('Maya Lin')
    expect(rowLabels[2]).toContain('Zara Khan')

    // Clicking Alex adds him via onChange
    await act(async () => {
      checkboxes[0].click()
    })
    expect(onChange).toHaveBeenCalledWith({ users: ['u-zara', 'u-alex'] })

    // Removing Zara via her chip × button calls onChange with []
    const removeZara = container.querySelector<HTMLButtonElement>('button[aria-label="Remove Zara Khan"]')
    expect(removeZara).not.toBeNull()
    await act(async () => {
      removeZara!.click()
    })
    expect(onChange).toHaveBeenCalledWith({ users: [] })
  })

  it('#7305 custom company label renders and saves on global:<provider> without creating a second account, and duplicate email shows warning', async () => {
    const company: ProviderConnection = {
      id: 'global:claude-code',
      provider: 'claude-code',
      display_name: 'Engineering Claude',
      scope: 'global',
      auth_method: 'server',
      updated_at: '',
      relation: 'server',
      can_manage: true,
      configured: true,
      identity: 'eng@example.com',
    }
    const duplicate: ProviderConnection = {
      id: 'acc-dup-1',
      provider: 'claude-code',
      display_name: "Alex's Claude",
      scope: 'user',
      auth_method: 'cli_login',
      updated_at: '',
      relation: 'own',
      can_manage: true,
      configured: true,
      identity: 'eng@example.com',
      duplicate_of: 'Engineering Claude',
    }

    expect(accountDisplayName(company, undefined, false)).toBe('Engineering Claude')

    const updateServerSpy = vi.spyOn(llmConfigService, 'updateServerAccount').mockResolvedValue(undefined)
    const addSpy = vi.spyOn(llmConfigService, 'addProviderConnection').mockResolvedValue(duplicate)
    vi.spyOn(llmConfigService, 'getProviderAccountStatus').mockResolvedValue({ state: 'signed_in', identity: 'eng@example.com', checked_at: '', verified: true })
    vi.spyOn(llmConfigService, 'getMacAppLending').mockResolvedValue({ available: false })

    await act(async () => {
      root.render(
        <ProviderAccounts
          provider="claude-code"
          providerLabel="Claude Code"
          inventory={[company, duplicate]}
        />,
      )
      await Promise.resolve()
    })

    // Duplicate email warning + 1-click Remove duplicate button rendered
    expect(container.textContent).toContain('Same email as Engineering Claude')
    expect(container.textContent).toContain('Remove duplicate')

    // Editing the inline company account label saves via updateServerAccount (never addProviderConnection)
    const labelInput = container.querySelector<HTMLInputElement>('input[aria-label="Organization account label"]')
    expect(labelInput).not.toBeNull()
    await act(async () => {
      const setter = Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')!.set!
      setter.call(labelInput!, 'Platform Claude')
      labelInput!.dispatchEvent(new Event('input', { bubbles: true }))
    })
    const saveBtn = [...container.querySelectorAll<HTMLButtonElement>('button')].find(b => b.textContent?.includes('Save label'))
    expect(saveBtn).toBeDefined()
    await act(async () => {
      saveBtn!.click()
      await Promise.resolve()
    })
    expect(updateServerSpy).toHaveBeenCalledWith('claude-code', { display_name: 'Platform Claude' })
    expect(addSpy).not.toHaveBeenCalled()
  })

  it('#7307 AccountManageDrawer exposes Max thinking / effort next to Allowed models and saves cap', async () => {
    const company: ProviderConnection = {
      id: 'global:claude-code',
      provider: 'claude-code',
      display_name: 'Engineering Claude',
      scope: 'global',
      auth_method: 'server',
      updated_at: '',
      relation: 'server',
      can_manage: true,
      configured: true,
      max_effort: '',
    }

    const updateServerSpy = vi.spyOn(llmConfigService, 'updateServerAccount').mockResolvedValue(undefined)
    vi.spyOn(llmConfigService, 'getProviderAccountStatus').mockResolvedValue({ state: 'signed_in', checked_at: '', verified: true })
    vi.spyOn(llmConfigService, 'getMacAppLending').mockResolvedValue({ available: false })

    await act(async () => {
      root.render(
        <AccountManageDrawer
          record={company}
          initialTab="models"
          onThisMac={false}
          isAdmin
          connectedServers={[]}
          onClose={vi.fn()}
          onChanged={vi.fn()}
        />,
      )
      await Promise.resolve()
    })

    const section = document.body.querySelector('[data-testid="account-max-effort-section"]')
    expect(section).not.toBeNull()
    expect(section?.textContent).toContain('Max thinking / effort')

    const mediumBtn = [...section!.querySelectorAll<HTMLButtonElement>('button[role="radio"]')].find(b => b.textContent === 'Medium')
    expect(mediumBtn).toBeDefined()
    await act(async () => {
      mediumBtn!.click()
    })
    const saveBtn = [...section!.querySelectorAll<HTMLButtonElement>('button')].find(b => b.textContent?.includes('Save thinking cap'))
    expect(saveBtn).toBeDefined()
    await act(async () => {
      saveBtn!.click()
      await Promise.resolve()
    })
    expect(updateServerSpy).toHaveBeenCalledWith('claude-code', { max_effort: 'medium' })
  })

  it('#7307 filterReasoningLevelsByMaxEffort caps composer efforts and resolveEffortForLevels clamps saved higher effort to the cap', () => {
    const levels = [{ id: 'low' }, { id: 'medium' }, { id: 'high' }, { id: 'max' }]
    const capped = filterReasoningLevelsByMaxEffort(levels, 'medium')
    expect(capped.map(l => l.id)).toEqual(['low', 'medium'])
    expect(filterReasoningLevelsByMaxEffort(levels, '').map(l => l.id)).toEqual(['low', 'medium', 'high', 'max'])
    expect(filterReasoningLevelsByMaxEffort(levels, undefined).map(l => l.id)).toEqual(['low', 'medium', 'high', 'max'])
    // Saved effort above the cap clamps to the highest remaining level ('medium'), not lowest ('low').
    expect(resolveEffortForLevels(capped, 'high', 'high')).toBe('medium')
    expect(resolveEffortForLevels(capped, 'max', 'low')).toBe('medium')
    // Saved effort within the cap stays intact.
    expect(resolveEffortForLevels(capped, 'low', 'medium')).toBe('low')
    // Missing requested effort with a capped-out default also clamps to the cap rather than dropping to lowest.
    expect(resolveEffortForLevels(capped, undefined, 'high')).toBe('medium')
    // Requested effort below the lowest offered level picks the lowest offered level.
    expect(resolveEffortForLevels(levels, 'minimal', 'medium')).toBe('low')
  })

  it('SharingFields shows Only me / Chosen people with no workflow or project picklists', async () => {
    resetShareTargetsCache()
    vi.spyOn(llmConfigService, 'getProviderShareTargets').mockResolvedValue({
      workflows: [{ id: 'wf-1', name: 'Old workflow' }],
      crews: [{ id: 'crew-1', name: 'Old project', owner: 'alice' }],
      users: [{ id: 'u1', name: 'Alice', email: 'alice@example.com' }],
    })
    const onChange = vi.fn()
    await act(async () => {
      root.render(<SharingFields value={{ mode: 'shared', users: [] }} onChange={onChange} />)
      await Promise.resolve()
    })
    expect(container.textContent).toContain('Only me')
    expect(container.textContent).toContain('Chosen people')
    expect(container.textContent).not.toContain('Chosen workflows, projects and people')
    expect(container.textContent).not.toContain('Old workflow')
    expect(container.textContent).not.toContain('Old project')
    expect(container.textContent).toContain('Alice')
  })

  it('AccountManageDrawer Check now verifies status inline and triggers onChanged', async () => {
    const company: ProviderConnection = {
      id: 'global:cursor-cli',
      provider: 'cursor-cli',
      display_name: 'Organization Cursor',
      scope: 'global',
      auth_method: 'server',
      relation: 'server',
      can_manage: true,
      configured: true,
      updated_at: '',
    }
    const statusSpy = vi.spyOn(llmConfigService, 'getProviderAccountStatus').mockResolvedValue({
      state: 'signed_in',
      identity: 'team@example.com',
      checked_at: '2026-12-14T07:16:39Z',
      verified: true,
    })
    vi.spyOn(llmConfigService, 'getMacAppLending').mockResolvedValue({ available: false })
    const onChanged = vi.fn()

    await act(async () => {
      root.render(
        <AccountManageDrawer
          record={company}
          initialTab="overview"
          onThisMac={false}
          isAdmin
          connectedServers={[]}
          onClose={vi.fn()}
          onChanged={onChanged}
        />,
      )
      await Promise.resolve()
    })

    const checkBtn = [...document.body.querySelectorAll<HTMLButtonElement>('button')].find(b => b.textContent?.includes('Check now'))
    expect(checkBtn).toBeDefined()
    await act(async () => {
      checkBtn!.click()
      await Promise.resolve()
    })

    expect(statusSpy).toHaveBeenCalledWith('global:cursor-cli', true)
    expect(onChanged).toHaveBeenCalledWith({ refreshRemote: false })
    expect(document.body.querySelector('[data-testid="account-check-status"]')?.textContent).toContain('Verified as team@example.com.')
  })
})

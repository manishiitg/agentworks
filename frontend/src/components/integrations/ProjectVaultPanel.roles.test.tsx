// @vitest-environment happy-dom
import React, { act } from 'react'
import { createRoot } from 'react-dom/client'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import type { ProjectVaultInventory } from '../../api/projectVault'

const {
  loadProjectVault,
  selectProjectVaultItem,
  setUseAllVaultApps,
  copyPersonalSecretToProjectVault,
  removeProjectVaultSecret,
  removeProjectVaultConnection,
  signInProjectVaultConnection,
  revealGlobalSecret,
  encryptSecret,
  storeWorkflowSecret,
} = vi.hoisted(() => ({
  loadProjectVault: vi.fn(),
  selectProjectVaultItem: vi.fn(),
  setUseAllVaultApps: vi.fn(),
  copyPersonalSecretToProjectVault: vi.fn(),
  removeProjectVaultSecret: vi.fn(),
  removeProjectVaultConnection: vi.fn(),
  signInProjectVaultConnection: vi.fn(),
  revealGlobalSecret: vi.fn(),
  encryptSecret: vi.fn(),
  storeWorkflowSecret: vi.fn(),
}))

vi.mock('../../api/projectVault', async (importOriginal) => {
  const actual = await importOriginal<typeof import('../../api/projectVault')>()
  return {
    ...actual,
    loadProjectVault,
    selectProjectVaultItem,
    setUseAllVaultApps,
    copyPersonalSecretToProjectVault,
    removeProjectVaultSecret,
    removeProjectVaultConnection,
    signInProjectVaultConnection,
  }
})
vi.mock('../../api/secrets', () => ({
  secretsApi: {
    revealGlobalSecret,
    encrypt: encryptSecret,
    storeWorkflowSecret,
  },
}))
vi.mock('../../stores/useAuthStore', () => ({
  useAuthStore: Object.assign(
    (selector: (s: { user?: { id: string } }) => unknown) => selector({ user: { id: 'u1' } }),
    { getState: () => ({ user: { id: 'u1' } }) },
  ),
}))
vi.mock('../../stores/useWorkspaceConnectionStore', async (importOriginal) => {
  const actual = await importOriginal<typeof import('../../stores/useWorkspaceConnectionStore')>()
  return {
    ...actual,
    useWorkspaceConnectionStore: Object.assign(
      (selector: (s: { activeWorkspaceId: string }) => unknown) => selector({ activeWorkspaceId: 'srv-1' }),
      { getState: () => ({ activeWorkspaceId: 'srv-1' }) },
    ),
  }
})
vi.mock('../../stores/useChatStore', () => ({
  useChatStore: (selector: (s: { chatTabs: Record<string, never> }) => unknown) => selector({ chatTabs: {} }),
}))
vi.mock('../../hooks/useLiveRefetch', () => ({
  useLiveRefetch: () => {},
}))
vi.mock('../../hooks/useCanWriteWorkflow', () => ({
  useCanWriteWorkflow: () => true,
}))
vi.mock('./useVaultSetupDraft', () => ({
  useVaultSetupDraft: () => ({ open: vi.fn(), error: '' }),
}))
vi.mock('../../products/work/TeamWay', () => ({
  AddToTeamControl: () => null,
  useAddToTeam: () => null,
}))
vi.mock('./useVaultMcpConnections', () => ({
  useVaultMcpConnections: () => ({ loading: false, refresh: vi.fn(), items: [], canConnect: false, notices: [], servers: [] }),
}))
vi.mock('../../api/vaultConnections', () => ({
  vaultConnectionsApi: { catalog: vi.fn().mockResolvedValue([]) },
}))
vi.mock('../../products/work/LocalMcpImport', () => ({
  LocalMcpImport: () => null,
  useLocalMcpServers: () => ({ servers: [] }),
}))
vi.mock('./GitHubVault', () => ({
  GitHubVaultCard: () => null,
}))
vi.mock('../secrets/SecretSelectionSection', () => ({
  SecretSelectionSection: ({ inventory, hideAddAction }: { inventory?: React.ReactNode; hideAddAction?: boolean }) => (
    <div data-testid="secret-selection-wrapper" data-hide-add={String(Boolean(hideAddAction))}>{inventory}</div>
  ),
}))

import { ProjectVaultPanel } from './ProjectVaultPanel'
import { ProjectIntegrationPanel } from './ProjectIntegrationPanel'

function serverCrewInventory(overrides: Partial<ProjectVaultInventory> = {}): ProjectVaultInventory {
  const canEdit = overrides.can_edit_project_vault ?? true
  return {
    project_place: 'server',
    crew_id: 'srv-proj-1',
    project_vault_mode: true,
    can_edit_project_vault: canEdit,
    role: canEdit ? 'owner' : 'user',
    use_all_vault_apps: false,
    selected_servers: ['vault_c-1111aaaa', 'vault_c-2222bbbb'],
    selected_global_secret_names: ['VLT_CREW__DEPLOY_API_TOKEN'],
    notices: [],
    vaults: [
      {
        id: 'project_vault',
        name: 'Project vault',
        sharing: 'Every chat, agent, schedule, and workflow in this project uses everything here automatically.',
        project: true,
        items: [
          { id: 'c-1111aaaa', name: 'Linear · Ops', kind: 'mcp', provider: 'Linear', source: 'Project vault', location: 'server', status: 'connected', selected: true, can_select: false, can_remove: canEdit },
          { id: 'c-2222bbbb', name: 'Notion · Wiki', kind: 'mcp', provider: 'Notion', source: 'Project vault', location: 'server', status: 'needs_attention', selected: true, can_select: false, can_remove: canEdit },
          { id: 'VLT_CREW__DEPLOY_API_TOKEN', name: 'DEPLOY_API_TOKEN', kind: 'shared_secret', source: 'Project vault', location: 'server', status: 'stored', selected: true, can_select: false, can_reveal: canEdit, can_remove: canEdit },
        ],
      },
      {
        id: 'company',
        name: 'Company keys',
        sharing: 'Available automatically across online projects.',
        project: false,
        items: [
          { id: 'OPENAI_ORG_KEY', name: 'OPENAI_ORG_KEY', kind: 'shared_secret', source: 'Company key', location: 'server', status: 'stored', selected: true, can_select: false, overridden_by_project: false },
          { id: 'DEPLOY_API_TOKEN', name: 'DEPLOY_API_TOKEN', kind: 'shared_secret', source: 'Company key', location: 'server', status: 'stored', selected: true, can_select: false, overridden_by_project: true },
        ],
      },
      {
        id: 'yours',
        name: 'Your personal vault',
        sharing: 'Your own turns only.',
        project: false,
        collapsed: true,
        items: [
          { id: 'c-3333cccc', name: 'Slack · Example', kind: 'mcp', provider: 'Slack', source: 'you', location: 'server', status: 'connected', selected: false, can_select: false },
          { id: 'VLT_ME__SANDBOX_KEY', name: 'SANDBOX_KEY', kind: 'shared_secret', source: 'you', location: 'server', status: 'stored', selected: false, can_select: false, can_reveal: true, can_copy_to_project: canEdit },
        ],
      },
    ],
    ...overrides,
  }
}

beforeEach(() => {
  ;(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true
  loadProjectVault.mockReset()
  selectProjectVaultItem.mockReset()
  setUseAllVaultApps.mockReset()
  copyPersonalSecretToProjectVault.mockReset()
  removeProjectVaultSecret.mockReset()
  removeProjectVaultConnection.mockReset()
  signInProjectVaultConnection.mockReset()
  revealGlobalSecret.mockReset()
  encryptSecret.mockReset()
  storeWorkflowSecret.mockReset()
})

describe('ProjectVaultPanel role states and Mac/server labels (#3596)', () => {
  it('renders Owner / Co-owner online project view with collapsed personal vault, no checkboxes, override badge, reveal, and copy-to-project', async () => {
    const inv = serverCrewInventory({ role: 'owner', can_edit_project_vault: true })
    loadProjectVault.mockResolvedValue(inv)
    revealGlobalSecret.mockResolvedValue({ value: 'dummy-proj-secret-value' })
    copyPersonalSecretToProjectVault.mockResolvedValue({
      ...inv,
      vaults: inv.vaults.map(g =>
        g.id === 'project_vault'
          ? { ...g, items: [...g.items, { id: 'VLT_CREW__SANDBOX_KEY', name: 'SANDBOX_KEY', kind: 'shared_secret', source: 'Project vault', location: 'server', status: 'stored', selected: true, can_select: false, can_reveal: true, can_remove: true }] }
          : g,
      ),
    })

    const host = document.createElement('div')
    document.body.appendChild(host)
    const root = createRoot(host)
    await act(async () => {
      root.render(<ProjectVaultPanel workspacePath="Crew/srv-proj-1" initialTab="all" />)
    })

    expect(host.querySelector('[data-testid="crew-vault-panel"]')).not.toBeNull()
    expect(host.querySelector('[data-testid="crew-vault-readonly-banner"]')).toBeNull()
    expect(host.querySelectorAll('input[type="checkbox"]').length).toBe(0)
    expect(host.textContent).not.toContain('Use all my apps automatically')
    expect(host.textContent).toContain('On the server')
    expect(host.textContent).toContain('Linear · Ops')
    expect(host.textContent).toContain('DEPLOY_API_TOKEN')
    expect(host.textContent).toContain('Overridden by project key')
    expect(host.textContent).toContain('Active')

    // Owner decision (6 Dec): Your personal vault starts collapsed on online projects.
    const personal = host.querySelector<HTMLDetailsElement>('[data-testid="personal-vault-section"]')!
    expect(personal).not.toBeNull()
    expect(personal.open).toBe(false)

    // Owner sees + App, + Key, Sign in, View, Copy, Remove.
    const buttons = [...host.querySelectorAll('button')].map(b => b.textContent?.trim())
    expect(buttons).toContain('App')
    expect(buttons).toContain('Key')
    expect(buttons).toContain('Sign in')
    expect(buttons).toContain('Copy to project')

    // Reveal Project vault secret works for owner.
    const viewBtn = host.querySelector<HTMLButtonElement>('[aria-label="View DEPLOY_API_TOKEN"]')!
    await act(async () => { viewBtn.click() })
    expect(revealGlobalSecret).toHaveBeenCalledWith('VLT_CREW__DEPLOY_API_TOKEN')
    expect(host.textContent).toContain('dummy-proj-secret-value')

    // Copy personal key into Project vault calls server-to-server op.
    const copyToProjBtn = [...host.querySelectorAll('button')].find(b => b.textContent?.trim() === 'Copy to project')!
    await act(async () => { copyToProjBtn.click() })
    expect(copyPersonalSecretToProjectVault).toHaveBeenCalledWith('Crew/srv-proj-1', 'VLT_ME__SANDBOX_KEY')
    expect(host.textContent).toContain('Copied SANDBOX_KEY into the Project vault')

    act(() => root.unmount())
    host.remove()
  })

  it('renders Project User (Team member) online project view read-only without edit, reveal, remove, or copy-to-project controls', async () => {
    loadProjectVault.mockResolvedValue(serverCrewInventory({ role: 'user', can_edit_project_vault: false }))

    const host = document.createElement('div')
    document.body.appendChild(host)
    const root = createRoot(host)
    await act(async () => {
      root.render(<ProjectVaultPanel workspacePath="Crew/srv-proj-1" initialTab="all" />)
    })

    expect(host.querySelector('[data-testid="crew-vault-readonly-banner"]')).not.toBeNull()
    expect(host.querySelectorAll('input[type="checkbox"]').length).toBe(0)
    expect(host.textContent).toContain('Shared by project')
    expect(host.querySelector('[aria-label="View DEPLOY_API_TOKEN"]')).toBeNull()
    expect(host.querySelector('[aria-label="Edit DEPLOY_API_TOKEN"]')).toBeNull()

    const buttons = [...host.querySelectorAll('button')].map(b => b.textContent?.trim())
    expect(buttons).not.toContain('App')
    expect(buttons).not.toContain('Key')
    expect(buttons).not.toContain('Sign in')
    expect(buttons).not.toContain('Edit')
    expect(buttons).not.toContain('Remove')
    expect(buttons).not.toContain('Copy to project')

    const personal = host.querySelector<HTMLDetailsElement>('[data-testid="personal-vault-section"]')!
    expect(personal.open).toBe(false)

    act(() => root.unmount())
    host.remove()
  })

  it('renders Empty state differently for Owner vs Project User', async () => {
    const emptyInv = (canEdit: boolean) =>
      serverCrewInventory({
        role: canEdit ? 'owner' : 'user',
        can_edit_project_vault: canEdit,
        vaults: [
          { id: 'project_vault', name: 'Project vault', sharing: 'Shared automatically.', project: true, items: [] },
        ],
      })

    const host = document.createElement('div')
    document.body.appendChild(host)
    const root = createRoot(host)

    loadProjectVault.mockResolvedValueOnce(emptyInv(true))
    await act(async () => {
      root.render(<ProjectVaultPanel workspacePath="Crew/empty-1" initialTab="all" />)
    })
    expect(host.textContent).toContain('No apps or keys in this Project vault yet.')
    expect(host.textContent).toContain('+ Add secret key')
    expect(host.textContent).toContain('+ Connect app')

    loadProjectVault.mockResolvedValueOnce(emptyInv(false))
    await act(async () => {
      root.render(<ProjectVaultPanel workspacePath="Crew/empty-2" initialTab="all" />)
    })
    expect(host.textContent).toContain('Ask a project owner to add shared apps or keys here.')
    expect(host.textContent).not.toContain('+ Add secret key')

    act(() => root.unmount())
    host.remove()
  })

  it('renders Mac project mode with checkboxes and On this Mac / On the server location badges', async () => {
    loadProjectVault.mockResolvedValue({
      project_place: 'mac',
      project_vault_mode: false,
      use_all_vault_apps: false,
      selected_servers: ['vault_c-mac-1'],
      selected_global_secret_names: ['VLT_MAC__LOCAL_TOKEN'],
      notices: [],
      vaults: [
        {
          id: 'yours',
          name: 'Yours',
          sharing: 'Only you',
          project: false,
          items: [
            { id: 'c-mac-1', name: 'GitHub · dev', kind: 'mcp', provider: 'GitHub', source: 'you', location: 'mac', status: 'connected', selected: true, can_select: true },
            { id: 'srv_12345678_c-srv-1', name: 'Slack · Company', kind: 'mcp', provider: 'Slack', source: 'you', location: 'server', status: 'connected', selected: true, can_select: false },
            { id: 'VLT_MAC__LOCAL_TOKEN', name: 'LOCAL_TOKEN', kind: 'shared_secret', source: 'you', location: 'mac', status: 'stored', selected: true, can_select: true, can_reveal: true },
          ],
        },
      ],
    })

    const host = document.createElement('div')
    document.body.appendChild(host)
    const root = createRoot(host)
    await act(async () => {
      root.render(<ProjectVaultPanel workspacePath="Crew/local-mac" />)
    })

    expect(host.querySelector('[data-testid="crew-vault-panel"]')).toBeNull()
    expect(host.textContent).toContain('Use all my apps automatically')
    expect(host.querySelectorAll('[data-testid="location-badge-mac"]').length).toBeGreaterThanOrEqual(2)
    expect(host.querySelectorAll('[data-testid="location-badge-server"]').length).toBe(1)
    expect(host.textContent).toContain('On this Mac')
    expect(host.textContent).toContain('On the server')

    act(() => root.unmount())
    host.remove()
  })

  it('replaces personal Apps/Secrets pickers on server Crews inside ProjectIntegrationPanel and hides legacy Add actions for Users', async () => {
    loadProjectVault.mockResolvedValue(serverCrewInventory({ role: 'user', can_edit_project_vault: false }))

    const host = document.createElement('div')
    document.body.appendChild(host)
    const root = createRoot(host)

    await act(async () => {
      root.render(<ProjectIntegrationPanel workspacePath="Crew/srv-proj-1" placeNoun="Project" section="connected" canEdit onAsk={async () => {}} />)
    })
    expect(host.querySelector('[data-testid="crew-vault-panel"]')).not.toBeNull()
    expect(host.textContent).not.toContain('Add an app')

    await act(async () => {
      root.render(<ProjectIntegrationPanel workspacePath="Crew/srv-proj-1" placeNoun="Project" section="secrets" canEdit onAsk={async () => {}} />)
    })
    expect(host.querySelector('[data-testid="crew-vault-panel"]')).not.toBeNull()
    expect(host.querySelector('[data-testid="secret-selection-wrapper"]')?.getAttribute('data-hide-add')).toBe('true')

    act(() => root.unmount())
    host.remove()
  })

  it('allows owners and co-owners to edit an existing Project vault secret value in place (#9210)', async () => {
    const inv = serverCrewInventory({ role: 'co_owner', can_edit_project_vault: true })
    loadProjectVault.mockResolvedValue(inv)
    revealGlobalSecret.mockResolvedValue({ value: 'old-secret-value' })
    encryptSecret.mockResolvedValue({ encrypted: 'enc-rotated' })
    storeWorkflowSecret.mockResolvedValue({ success: true })

    const host = document.createElement('div')
    document.body.appendChild(host)
    const root = createRoot(host)
    await act(async () => {
      root.render(<ProjectVaultPanel workspacePath="Crew/srv-proj-1" initialTab="keys" />)
    })

    // Reveal first to confirm editing clears stale revealed plaintext.
    await act(async () => {
      host.querySelector<HTMLButtonElement>('[aria-label="View DEPLOY_API_TOKEN"]')!.click()
    })
    expect(host.textContent).toContain('old-secret-value')

    // Open inline edit form.
    const editBtn = host.querySelector<HTMLButtonElement>('[aria-label="Edit DEPLOY_API_TOKEN"]')!
    expect(editBtn).not.toBeNull()
    act(() => { editBtn.click() })

    const form = host.querySelector<HTMLFormElement>('form[aria-label="Edit secret DEPLOY_API_TOKEN"]')!
    expect(form).not.toBeNull()
    const input = form.querySelector<HTMLInputElement>('input')!
    const saveBtn = [...form.querySelectorAll('button')].find(b => b.textContent?.trim() === 'Save changes')!
    expect(saveBtn.disabled).toBe(true)

    // Cancel closes the editor without calling the API.
    const setValue = Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')!.set!
    act(() => {
      setValue.call(input, 'draft-value')
      input.dispatchEvent(new Event('input', { bubbles: true }))
    })
    const cancelBtn = [...form.querySelectorAll('button')].find(b => b.textContent?.trim() === 'Cancel')!
    act(() => { cancelBtn.click() })
    expect(host.querySelector('form[aria-label="Edit secret DEPLOY_API_TOKEN"]')).toBeNull()
    expect(encryptSecret).not.toHaveBeenCalled()
    expect(storeWorkflowSecret).not.toHaveBeenCalled()

    // Re-open, enter new value, and save in place.
    act(() => { host.querySelector<HTMLButtonElement>('[aria-label="Edit DEPLOY_API_TOKEN"]')!.click() })
    const form2 = host.querySelector<HTMLFormElement>('form[aria-label="Edit secret DEPLOY_API_TOKEN"]')!
    const input2 = form2.querySelector<HTMLInputElement>('input')!
    expect(input2.value).toBe('')
    act(() => {
      setValue.call(input2, 'rotated-secret-value')
      input2.dispatchEvent(new Event('input', { bubbles: true }))
    })
    const saveBtn2 = [...form2.querySelectorAll('button')].find(b => b.textContent?.trim() === 'Save changes')!
    expect(saveBtn2.disabled).toBe(false)
    await act(async () => { saveBtn2.click() })

    expect(encryptSecret).toHaveBeenCalledWith('rotated-secret-value', 'Crew/srv-proj-1')
    expect(storeWorkflowSecret).toHaveBeenCalledWith('Crew/srv-proj-1', 'DEPLOY_API_TOKEN', 'enc-rotated')
    expect(host.querySelector('form[aria-label="Edit secret DEPLOY_API_TOKEN"]')).toBeNull()
    expect(host.textContent).not.toContain('old-secret-value')
    expect(host.textContent).toContain('Updated DEPLOY_API_TOKEN in the Project vault.')
    expect(loadProjectVault).toHaveBeenCalledTimes(2)

    // Failed save keeps editor open and shows error alert.
    storeWorkflowSecret.mockRejectedValueOnce(new Error('vault unavailable'))
    act(() => { host.querySelector<HTMLButtonElement>('[aria-label="Edit DEPLOY_API_TOKEN"]')!.click() })
    const form3 = host.querySelector<HTMLFormElement>('form[aria-label="Edit secret DEPLOY_API_TOKEN"]')!
    const input3 = form3.querySelector<HTMLInputElement>('input')!
    act(() => {
      setValue.call(input3, 'another-value')
      input3.dispatchEvent(new Event('input', { bubbles: true }))
    })
    const saveBtn3 = [...form3.querySelectorAll('button')].find(b => b.textContent?.trim() === 'Save changes')!
    await act(async () => { saveBtn3.click() })
    expect(host.querySelector('form[aria-label="Edit secret DEPLOY_API_TOKEN"]')).not.toBeNull()
    expect(host.textContent).toContain('vault unavailable')

    act(() => root.unmount())
    host.remove()
  })
})

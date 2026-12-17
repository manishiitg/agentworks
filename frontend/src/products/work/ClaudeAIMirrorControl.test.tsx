// @vitest-environment happy-dom
import { act, type ReactElement } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { ClaudeAIMirrorControl } from './ClaudeAILinkMenuItem'
import { PairAccessControls } from './PairAccessControls'

const mockApi = vi.hoisted(() => ({
  get: vi.fn(),
  post: vi.fn(),
}))

const mockOpenSettings = vi.hoisted(() => vi.fn())

vi.mock('../../services/api', () => ({
  default: mockApi,
}))

vi.mock('../../utils/workspaceSettingsNavigation', () => ({
  openWorkspaceSettings: mockOpenSettings,
}))

Object.assign(globalThis, { IS_REACT_ACT_ENVIRONMENT: true })

let root: Root | null = null
let host: HTMLDivElement | null = null

async function renderInto(element: ReactElement) {
  host = document.createElement('div')
  document.body.appendChild(host)
  root = createRoot(host)
  await act(async () => {
    root!.render(element)
  })
  await act(async () => {
    await Promise.resolve()
    await Promise.resolve()
  })
  return host
}

afterEach(async () => {
  if (root) {
    await act(async () => { root?.unmount() })
    root = null
  }
  if (host) {
    host.remove()
    host = null
  }
  mockApi.get.mockReset()
  mockApi.post.mockReset()
  mockOpenSettings.mockReset()
})

describe('ClaudeAIMirrorControl (#8814)', () => {
  it('activates and stops a paired teammate mirror in one click without extra confirmations', async () => {
    mockApi.get.mockResolvedValueOnce({
      data: {
        visible: true,
        eligible: true,
        enabled: false,
        connected: false,
        role: 'mirror',
        access: 'write',
        owner_name: 'Alice',
      },
    })
    mockApi.post.mockResolvedValueOnce({
      data: {
        visible: true,
        eligible: true,
        enabled: true,
        connected: true,
        role: 'mirror',
        access: 'write',
        owner_name: 'Alice',
        claude_session_id: 'cse_01MIRROR',
        url: 'https://claude.ai/code/session_01MIRROR',
      },
    })
    mockApi.post.mockResolvedValueOnce({
      data: {
        visible: true,
        eligible: true,
        enabled: false,
        connected: false,
        role: 'mirror',
        access: 'write',
        owner_name: 'Alice',
      },
    })

    const container = await renderInto(
      <ClaudeAIMirrorControl sessionId="chat-alice-1" projectId="proj-1" connection="srv-1" />,
    )

    const toggle = container.querySelector('[data-testid="claude-mirror-toggle"]') as HTMLButtonElement | null
    expect(toggle).not.toBeNull()
    expect(toggle?.textContent).toContain('Show on my claude.ai')
    expect(container.textContent).toContain("Runs on Alice's Claude account")

    await act(async () => {
      toggle!.click()
      await Promise.resolve()
    })

    expect(mockApi.post).toHaveBeenCalledWith(
      '/api/chat/claude-ai-link',
      { session_id: 'chat-alice-1', project_id: 'proj-1', enabled: true },
      { connection: 'srv-1' },
    )
    const openBtn = container.querySelector('[data-testid="claude-mirror-open"]') as HTMLButtonElement | null
    expect(openBtn).not.toBeNull()
    expect(openBtn?.textContent).toContain('Open on my claude.ai')

    const stopBtn = container.querySelector('[data-testid="claude-mirror-disable"]') as HTMLButtonElement | null
    expect(stopBtn).not.toBeNull()
    await act(async () => {
      stopBtn!.click()
      await Promise.resolve()
    })

    expect(mockApi.post).toHaveBeenLastCalledWith(
      '/api/chat/claude-ai-link',
      { session_id: 'chat-alice-1', project_id: 'proj-1', enabled: false },
      { connection: 'srv-1' },
    )
    expect(container.querySelector('[data-testid="claude-mirror-toggle"]')).not.toBeNull()
  })

  it('shows an inline 1-click Sign in with Claude button when the teammate has no Claude login', async () => {
    mockApi.get.mockResolvedValueOnce({
      data: {
        visible: true,
        eligible: false,
        enabled: false,
        role: 'mirror',
        access: 'write',
        owner_name: 'Alice',
        needs_claude_login: true,
      },
    })

    const container = await renderInto(
      <ClaudeAIMirrorControl sessionId="chat-alice-2" projectId="proj-1" connection="srv-1" />,
    )

    const signIn = container.querySelector('[data-testid="claude-mirror-signin"]') as HTMLButtonElement | null
    expect(signIn).not.toBeNull()
    expect(signIn?.textContent).toContain('Sign in with Claude')

    await act(async () => {
      signIn!.click()
    })
    expect(mockOpenSettings).toHaveBeenCalledWith('providers')
  })

  it('labels View only mirrors clearly and hides non-mirror statuses', async () => {
    mockApi.get.mockResolvedValueOnce({
      data: {
        visible: true,
        eligible: true,
        enabled: false,
        role: 'mirror',
        access: 'read',
        owner_name: 'Alice',
      },
    })

    const container = await renderInto(
      <ClaudeAIMirrorControl sessionId="chat-alice-3" projectId="proj-1" connection="srv-1" />,
    )
    expect(container.textContent).toContain("Runs on Alice's Claude account · View only")
    expect(container.querySelector('[data-testid="claude-mirror-toggle"]')?.getAttribute('data-access')).toBe('read')
  })
})

describe('PairAccessControls mirrored viewer badge (#8814)', () => {
  it('shows On claude.ai badge only next to paired teammates actively mirroring', async () => {
    const container = await renderInto(
      <PairAccessControls
        options={[
          { value: 'only_me', label: 'Off', line: 'Only you' },
          { value: 'chosen', label: 'Chosen people', line: 'Specific teammates' },
        ]}
        audience="chosen"
        chosenPeople={[
          { user_id: 'bob', name: 'Bob' },
          { user_id: 'carol', name: 'Carol' },
        ]}
        pairAccess={{ default: 'view', people: { bob: 'type', carol: 'view' } }}
        teammates={[
          { user_id: 'bob', name: 'Bob' },
          { user_id: 'carol', name: 'Carol' },
        ]}
        canChange
        busy={false}
        cardRead
        mirroredViewers={['bob']}
        onSave={vi.fn().mockResolvedValue(true)}
      />,
    )

    const bobBadge = container.querySelector('[data-testid="pair-mirrored-badge-bob"]')
    expect(bobBadge).not.toBeNull()
    expect(bobBadge?.textContent).toContain('On claude.ai')
    expect(container.querySelector('[data-testid="pair-mirrored-badge-carol"]')).toBeNull()
  })
})

// @vitest-environment happy-dom
import { act } from 'react'
import { createRoot } from 'react-dom/client'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import api from '../../services/api'
import type { ProjectWorktreeJob } from '../../services/workspaceGit'
import { DevPreviewPanel, parseManualPreviewUrl } from './DevPreviewPanel'
import { stripAnsi } from './WorktreeLogDrawer'

vi.mock('../../services/api', async (importOriginal) => {
  const actual = await importOriginal<typeof import('../../services/api')>()
  return {
    ...actual,
    default: { post: vi.fn(), get: vi.fn() },
  }
})
const sendToChat = vi.hoisted(() => vi.fn().mockResolvedValue({ tabId: 'tab-1' }))
vi.mock('../../utils/workspacePaneChat', () => ({
  sendWorkspacePaneMessageToChat: sendToChat,
  openWorkspacePaneChatWithDraft: vi.fn(),
}))
vi.mock('../../stores/useChatStore', () => ({
  useChatStore: Object.assign(
    (selector: (s: { activeTabId: string | null }) => unknown) => selector({ activeTabId: 'tab-1' }),
    { getState: () => ({ activeTabId: 'tab-1' }) },
  ),
}))
vi.mock('../workflow/WorkflowLiveBrowser', () => ({
  default: ({
    targetUrl,
    embeddedLabel,
    navigationNonce,
    viewportSize,
    embedded,
    autoStart,
  }: {
    targetUrl?: string
    embeddedLabel?: string
    navigationNonce?: number
    viewportSize?: { width: number; height: number } | null
    embedded?: boolean
    autoStart?: boolean
  }) => (
    <div
      data-testid="mock-live-browser"
      data-url={targetUrl || ''}
      data-label={embeddedLabel || ''}
      data-nav={String(navigationNonce ?? 0)}
      data-viewport={viewportSize ? `${viewportSize.width}x${viewportSize.height}` : 'fit'}
      data-embedded={String(Boolean(embedded))}
      data-autostart={String(Boolean(autoStart))}
    />
  ),
}))

Object.assign(globalThis, { IS_REACT_ACT_ENVIRONMENT: true })

function setDeploymentMode(mode: 'local' | 'server') {
  ;(window as Window & { __APP_RUNTIME_CONFIG__?: { deploymentMode?: string } }).__APP_RUNTIME_CONFIG__ = {
    deploymentMode: mode,
  }
}

describe('DevPreviewPanel and WorktreeLogDrawer', () => {
  beforeEach(() => {
    setDeploymentMode('local')
    vi.mocked(api.post).mockReset()
    vi.mocked(api.get).mockReset()
    sendToChat.mockClear()
  })

  it('strips ANSI escape sequences cleanly', () => {
    expect(stripAnsi('\x1b[32m➜  Local:\x1b[0m http://localhost:5174/')).toBe('➜  Local: http://localhost:5174/')
  })

  it('renders live iframe, navigates path, switches viewport, and streams logs', async () => {
    vi.mocked(api.post).mockImplementation(async (_path, body) => {
      const req = body as Record<string, unknown>
      if (req.op === 'worktree_logs') {
        return {
          data: {
            job: { id: 'j1', name: 'dev', state: 'running', port: 5174, ready: true, url: 'http://localhost:5174' },
            output: '$ npm run dev\n  Local: http://localhost:5174/',
            lines: 200,
          },
        } as never
      }
      throw new Error(`unexpected op ${String(req.op)}`)
    })

    const jobs: ProjectWorktreeJob[] = [
      {
        id: 'j1',
        name: 'dev',
        state: 'running',
        background: true,
        port: 5174,
        ready: true,
        url: 'http://localhost:5174',
        repo: 'wt-checkout-ui',
        worktree_name: 'wt-checkout-ui',
        is_main: false,
      },
    ]

    const host = document.createElement('div')
    document.body.appendChild(host)
    const root = createRoot(host)
    try {
      await act(async () => {
        root.render(
          <DevPreviewPanel
            workspacePath="Crew/example"
            tabId="tab-1"
            jobs={jobs}
            onRefreshJobs={() => {}}
          />,
        )
      })
      const iframe = host.querySelector('[data-testid="dev-preview-iframe"]') as HTMLIFrameElement
      expect(iframe).not.toBeNull()
      expect(iframe.src).toBe('http://localhost:5174/')
      expect(host.querySelector('[data-testid="worktree-log-drawer"]')?.textContent).toContain('Local: http://localhost:5174/')
      expect(host.textContent).toContain('Blocked or login needed? Switch to Live Browser')

      // Navigate to /checkout via the single editable URL bar.
      const input = host.querySelector('input[aria-label="Preview URL"]') as HTMLInputElement
      expect(input.value).toBe('localhost:5174/')
      const setter = Object.getOwnPropertyDescriptor(window.HTMLInputElement.prototype, 'value')?.set
      await act(async () => {
        setter?.call(input, '/checkout')
        input.dispatchEvent(new Event('input', { bubbles: true }))
      })
      const form = input.closest('form') as HTMLFormElement
      await act(async () => {
        form.dispatchEvent(new Event('submit', { bubbles: true, cancelable: true }))
      })
      const updatedIframe = host.querySelector('[data-testid="dev-preview-iframe"]') as HTMLIFrameElement
      expect(updatedIframe.src).toBe('http://localhost:5174/checkout')

      // Switch directly to a different localhost port from the same URL bar.
      await act(async () => {
        setter?.call(input, ':3000/settings')
        input.dispatchEvent(new Event('input', { bubbles: true }))
      })
      await act(async () => {
        form.dispatchEvent(new Event('submit', { bubbles: true, cancelable: true }))
      })
      expect((host.querySelector('[data-testid="dev-preview-iframe"]') as HTMLIFrameElement).src).toBe('http://localhost:3000/settings')

      // Switch to Mobile viewport (compact icon button).
      const mobileBtn = host.querySelector('button[aria-label="Mobile"]') as HTMLButtonElement
      await act(async () => mobileBtn.click())
      expect(mobileBtn.getAttribute('aria-pressed')).toBe('true')
    } finally {
      act(() => root.unmount())
      host.remove()
    }
  })

  it('switches local Preview to Live Browser, handles setup card, and syncs viewport and navigation', async () => {
    vi.mocked(api.get).mockResolvedValue({ data: { mode: 'extension', port: 9222 } } as never)
    vi.mocked(api.post).mockImplementation(async (path, body) => {
      if (path === '/api/browser/workspace') return { data: { mode: 'cdp', port: 9222 } } as never
      const req = body as Record<string, unknown>
      if (req.op === 'worktree_logs') return { data: { job: null, output: 'VITE ready', lines: 200 } } as never
      throw new Error(`unexpected post ${path}`)
    })

    const onOpenBrowser = vi.fn()
    const jobs: ProjectWorktreeJob[] = [
      {
        id: 'j1',
        name: 'dev',
        state: 'running',
        background: true,
        port: 5174,
        ready: true,
        url: 'http://localhost:5174',
        repo: 'wt-checkout-ui',
        worktree_name: 'wt-checkout-ui',
      },
    ]

    const host = document.createElement('div')
    document.body.appendChild(host)
    const root = createRoot(host)
    try {
      await act(async () => {
        root.render(
          <DevPreviewPanel
            workspacePath="Crew/example"
            tabId="tab-1"
            jobs={jobs}
            onRefreshJobs={() => {}}
            onOpenBrowser={onOpenBrowser}
          />,
        )
      })
      expect(host.querySelector('[data-testid="dev-preview-iframe"]')).not.toBeNull()

      // Open overflow menu and switch to Live Browser (CDP).
      const moreBtn = host.querySelector<HTMLButtonElement>('[data-testid="dev-preview-more-menu"]')!
      await act(async () => moreBtn.click())
      const liveBtn = [...host.querySelectorAll('[aria-label="Preview mode"] button')].find(b => b.textContent?.includes('Live Browser')) as HTMLButtonElement
      await act(async () => liveBtn.click())
      expect(host.querySelector('[data-testid="dev-preview-browser-setup"]')?.textContent).toContain('AgentWorks’ own Chrome isn’t enabled')

      const enableBtn = [...host.querySelectorAll('[data-testid="dev-preview-browser-setup"] button')].find(b => b.textContent?.includes('Use AgentWorks’ own Chrome')) as HTMLButtonElement
      await act(async () => enableBtn.click())
      expect(vi.mocked(api.post)).toHaveBeenCalledWith(
        '/api/browser/workspace',
        { action: 'save', mode: 'cdp', port: 9222 },
        { params: { workspace_path: 'Crew/example', profile_id: 'work' } },
      )

      const liveViewer = host.querySelector('[data-testid="mock-live-browser"]') as HTMLElement
      expect(liveViewer).not.toBeNull()
      expect(liveViewer.dataset.url).toBe('http://localhost:5174/')
      expect(liveViewer.dataset.label).toBe('AgentWorks’ own Chrome')
      expect(liveViewer.dataset.embedded).toBe('true')
      expect(liveViewer.dataset.autostart).toBe('true')

      const mobileBtn = host.querySelector('button[aria-label="Mobile"]') as HTMLButtonElement
      await act(async () => mobileBtn.click())
      expect(host.querySelector<HTMLElement>('[data-testid="mock-live-browser"]')?.dataset.viewport).toBe('390x844')

      await act(async () => moreBtn.click())
      const fullBrowserBtn = [...host.querySelectorAll('[role="menu"] button')].find(b => b.textContent?.includes('Full Browser')) as HTMLButtonElement
      await act(async () => fullBrowserBtn.click())
      expect(onOpenBrowser).toHaveBeenCalledTimes(1)
    } finally {
      act(() => root.unmount())
      host.remove()
    }
  })

  it('defaults hosted server Preview directly to Browser on the server without local iframe or external link', async () => {
    setDeploymentMode('server')
    vi.mocked(api.get).mockResolvedValue({ data: { mode: 'none', port: 9222 } } as never)
    vi.mocked(api.post).mockImplementation(async (path, body) => {
      if (path === '/api/browser/workspace') return { data: { mode: 'headless', port: 9222 } } as never
      const req = body as Record<string, unknown>
      if (req.op === 'worktree_logs') return { data: { job: null, output: 'VITE ready', lines: 200 } } as never
      throw new Error(`unexpected post ${path}`)
    })

    const jobs: ProjectWorktreeJob[] = [
      {
        id: 'j1',
        name: 'dev',
        state: 'running',
        background: true,
        port: 5174,
        ready: true,
        url: 'http://localhost:5174',
        repo: 'wt-checkout-ui',
        worktree_name: 'wt-checkout-ui',
      },
    ]

    const host = document.createElement('div')
    document.body.appendChild(host)
    const root = createRoot(host)
    try {
      await act(async () => {
        root.render(
          <DevPreviewPanel
            workspacePath="Crew/example"
            tabId="tab-1"
            jobs={jobs}
            onRefreshJobs={() => {}}
            onOpenBrowser={() => {}}
          />,
        )
      })
      expect(host.querySelector('[data-testid="dev-preview-iframe"]')).toBeNull()
      expect(host.querySelector('[aria-label="Preview mode"]')).toBeNull()
      expect(host.querySelector('[data-testid="dev-preview-server-badge"]')?.textContent).toContain('Server · Live Browser')
      expect([...host.querySelectorAll('button')].some(b => b.title === 'Open in default browser')).toBe(false)
      expect(host.querySelector('[data-testid="dev-preview-browser-setup"]')?.textContent).toContain('Browser on the server isn’t enabled')

      const enableBtn = [...host.querySelectorAll('[data-testid="dev-preview-browser-setup"] button')].find(b => b.textContent?.includes('Enable & open Browser on the server')) as HTMLButtonElement
      await act(async () => enableBtn.click())
      expect(vi.mocked(api.post)).toHaveBeenCalledWith(
        '/api/browser/workspace',
        { action: 'save', mode: 'headless', port: 9222 },
        { params: { workspace_path: 'Crew/example', profile_id: 'work' } },
      )
      const liveViewer = host.querySelector('[data-testid="mock-live-browser"]') as HTMLElement
      expect(liveViewer).not.toBeNull()
      expect(liveViewer.dataset.label).toBe('Browser on the server')
      expect(liveViewer.dataset.url).toBe('http://localhost:5174/')
    } finally {
      act(() => root.unmount())
      host.remove()
    }
  })

  it('shows booting overlay while port is not ready yet', async () => {
    vi.mocked(api.post).mockResolvedValue({ data: { job: null, output: 'Starting Vite…', lines: 200 } } as never)
    const jobs: ProjectWorktreeJob[] = [
      {
        id: 'j2',
        name: 'dev',
        state: 'running',
        background: true,
        port: 5175,
        ready: false,
        url: 'http://localhost:5175',
        repo: 'web-app',
        worktree_name: 'web-app',
        is_main: true,
      },
    ]
    const host = document.createElement('div')
    document.body.appendChild(host)
    const root = createRoot(host)
    try {
      await act(async () => {
        root.render(<DevPreviewPanel workspacePath="Crew/example" tabId="tab-1" jobs={jobs} onRefreshJobs={() => {}} />)
      })
      expect(host.querySelector('[data-testid="dev-preview-booting"]')?.textContent).toContain('Starting dev on localhost:5175')
      expect(host.querySelector('[data-testid="dev-preview-iframe"]')).toBeNull()
    } finally {
      act(() => root.unmount())
      host.remove()
    }
  })

  it('shows crashed overlay with Send error to chat and Restart', async () => {
    const onRefreshJobs = vi.fn()
    vi.mocked(api.post).mockImplementation(async (_path, body) => {
      const req = body as Record<string, unknown>
      if (req.op === 'worktree_logs') {
        return {
          data: {
            job: { id: 'j3', name: 'dev', state: 'failed', exit_code: 1, port: 5176, url: 'http://localhost:5176' },
            output: 'SyntaxError: Unexpected token at OrderSummary.tsx:42',
            lines: 35,
          },
        } as never
      }
      if (req.op === 'worktree_run') {
        return { data: { id: 'j4', name: 'dev', state: 'running', port: 5177, url: 'http://localhost:5177' } } as never
      }
      throw new Error(`unexpected op ${String(req.op)}`)
    })

    const jobs: ProjectWorktreeJob[] = [
      {
        id: 'j3',
        name: 'dev',
        state: 'failed',
        exit_code: 1,
        background: true,
        port: 5176,
        ready: false,
        url: 'http://localhost:5176',
        repo: 'wt-checkout-ui',
        worktree_name: 'wt-checkout-ui',
      },
    ]

    const host = document.createElement('div')
    document.body.appendChild(host)
    const root = createRoot(host)
    try {
      await act(async () => {
        root.render(<DevPreviewPanel workspacePath="Crew/example" tabId="tab-1" jobs={jobs} onRefreshJobs={onRefreshJobs} />)
      })
      expect(host.querySelector('[data-testid="dev-preview-stopped"]')?.textContent).toContain('exited with code 1')

      const sendErr = host.querySelector('[data-testid="dev-preview-stopped"] button') as HTMLButtonElement
      await act(async () => sendErr.click())
      expect(sendToChat).toHaveBeenCalledWith(expect.objectContaining({
        tabId: 'tab-1',
        message: expect.stringContaining('SyntaxError: Unexpected token at OrderSummary.tsx:42'),
      }))

      const restartBtn = [...host.querySelectorAll('[data-testid="dev-preview-stopped"] button')].find(b => b.textContent?.includes('Restart dev')) as HTMLButtonElement
      await act(async () => restartBtn.click())
      expect(vi.mocked(api.post)).toHaveBeenCalledWith('/api/workspace-git', expect.objectContaining({ op: 'worktree_run', repo: 'wt-checkout-ui', name: 'dev' }))
      expect(onRefreshJobs).toHaveBeenCalled()
    } finally {
      act(() => root.unmount())
      host.remove()
    }
  })

  it('parses manual loopback URLs and ports while rejecting external hosts', () => {
    expect(parseManualPreviewUrl('5173')).toEqual({ origin: 'http://localhost:5173', path: '/' })
    expect(parseManualPreviewUrl(':3000/app')).toEqual({ origin: 'http://localhost:3000', path: '/app' })
    expect(parseManualPreviewUrl('localhost:3000/dashboard?tab=1')).toEqual({ origin: 'http://localhost:3000', path: '/dashboard?tab=1' })
    expect(parseManualPreviewUrl('http://127.0.0.1:8080/health')).toEqual({ origin: 'http://127.0.0.1:8080', path: '/health' })
    expect(parseManualPreviewUrl('http://[::1]:4000')).toEqual({ origin: 'http://[::1]:4000', path: '/' })
    expect(parseManualPreviewUrl('https://example.com')).toEqual({
      error: 'Preview only opens loopback dev servers (localhost, 127.0.0.1, or ::1). Use the Browser panel for external sites.',
    })
  })

  it('distinguishes loading, API error, and missing config on the Preview start screen and opens manual local URLs', async () => {
    const onRefreshJobs = vi.fn()
    vi.mocked(api.post).mockResolvedValue({ data: { repos: [{ root: 'app-repo', name: 'app-repo', has_file: false, approval: 'none', copies: 0 }] } } as never)

    const host = document.createElement('div')
    document.body.appendChild(host)
    const root = createRoot(host)
    try {
      // Loading state
      await act(async () => {
        root.render(<DevPreviewPanel workspacePath="Crew/example" tabId="tab-1" jobs={[]} jobsLoading onRefreshJobs={onRefreshJobs} />)
      })
      expect(host.querySelector('[data-testid="dev-preview-jobs-loading"]')).not.toBeNull()
      expect(host.querySelector('[data-testid="dev-preview-no-config-card"]')).toBeNull()

      // API error state (never mislabeled as missing .agentworks/worktree.json)
      await act(async () => {
        root.render(<DevPreviewPanel workspacePath="Crew/example" tabId="tab-1" jobs={[]} jobsError="unknown git op: worktree_jobs" onRefreshJobs={onRefreshJobs} />)
      })
      const errCard = host.querySelector('[data-testid="dev-preview-api-error"]')
      expect(errCard).not.toBeNull()
      expect(errCard?.textContent).toContain('unknown git op: worktree_jobs')
      expect(host.querySelector('[data-testid="dev-preview-no-config-card"]')).toBeNull()
      const retryBtn = [...host.querySelectorAll('[data-testid="dev-preview-api-error"] button')].find(b => b.textContent?.includes('Retry')) as HTMLButtonElement
      await act(async () => retryBtn.click())
      expect(onRefreshJobs).toHaveBeenCalled()

      // Confirmed no_config state + opening a manual local port in Embed iframe
      await act(async () => {
        root.render(<DevPreviewPanel workspacePath="Crew/example" tabId="tab-1" jobs={[]} onRefreshJobs={onRefreshJobs} />)
      })
      expect(host.querySelector('[data-testid="dev-preview-no-config-card"]')?.textContent).toContain('.agentworks/worktree.json')
      const port3000 = [...host.querySelectorAll('button')].find(b => b.textContent?.includes(':3000')) as HTMLButtonElement
      await act(async () => port3000.click())
      const iframe = host.querySelector('[data-testid="dev-preview-iframe"]') as HTMLIFrameElement
      expect(iframe).not.toBeNull()
      expect(iframe.src).toBe('http://localhost:3000/')
      expect((host.querySelector('input[aria-label="Preview URL"]') as HTMLInputElement).value).toBe('localhost:3000/')
    } finally {
      act(() => root.unmount())
      host.remove()
    }
  })

  it('routes manual localhost URLs on remote server workspaces through Server · Live Browser with its setup card', async () => {
    setDeploymentMode('server')
    vi.mocked(api.get).mockResolvedValue({ data: { mode: 'none', port: 9222 } } as never)
    vi.mocked(api.post).mockResolvedValue({ data: { repos: [] } } as never)

    const host = document.createElement('div')
    document.body.appendChild(host)
    const root = createRoot(host)
    try {
      await act(async () => {
        root.render(<DevPreviewPanel workspacePath="Crew/example" tabId="tab-1" jobs={[]} onRefreshJobs={() => {}} onOpenBrowser={() => {}} />)
      })
      expect(host.querySelector('[data-testid="dev-preview-routing-hint"]')?.textContent).toContain('Routes via Server · Live Browser')
      const port5173 = [...host.querySelectorAll('button')].find(b => b.textContent?.includes(':5173')) as HTMLButtonElement
      await act(async () => port5173.click())

      expect(host.querySelector('[data-testid="dev-preview-iframe"]')).toBeNull()
      expect(host.querySelector('[aria-label="Preview mode"]')).toBeNull()
      expect(host.querySelector('[data-testid="dev-preview-server-badge"]')?.textContent).toContain('Server · Live Browser')
      expect(host.querySelector('[data-testid="dev-preview-browser-setup"]')?.textContent).toContain('Browser on the server isn’t enabled')
    } finally {
      act(() => root.unmount())
      host.remove()
    }
  })

  it('shows a quiet info note instead of an API error when managed repo scripts require a linked local folder', async () => {
    const host = document.createElement('div')
    document.body.appendChild(host)
    const root = createRoot(host)
    try {
      // Case 1: Caller knows the workspace is a managed Crew folder (not linked to a local folder).
      await act(async () => {
        root.render(
          <DevPreviewPanel
            workspacePath="Crew/managed-ops"
            tabId="tab-1"
            jobs={[]}
            managedReposSupported={false}
            onRefreshJobs={() => {}}
          />,
        )
      })
      expect(vi.mocked(api.post)).not.toHaveBeenCalled()
      expect(host.querySelector('[data-testid="dev-preview-api-error"]')).toBeNull()
      expect(host.querySelector('[data-testid="dev-preview-local-folder-only"]')?.textContent).toContain('Linked folder only')

      // Case 2: Defensive fallback if backend returns 403 for non-linked projects.
      vi.mocked(api.post).mockRejectedValueOnce({
        response: {
          status: 403,
          data: { error: 'Repo setup commands run only in a project that works in a folder on this computer.' },
        },
      })
      await act(async () => {
        root.render(
          <DevPreviewPanel
            workspacePath="Crew/managed-ops-2"
            tabId="tab-1"
            jobs={[]}
            managedReposSupported
            onRefreshJobs={() => {}}
          />,
        )
      })
      expect(host.querySelector('[data-testid="dev-preview-api-error"]')).toBeNull()
      expect(host.querySelector('[data-testid="dev-preview-local-folder-only"]')?.textContent).toContain('Linked folder only')
    } finally {
      act(() => root.unmount())
      host.remove()
    }
  })
})

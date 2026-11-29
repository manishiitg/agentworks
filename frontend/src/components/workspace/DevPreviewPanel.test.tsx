// @vitest-environment happy-dom
import { act } from 'react'
import { createRoot } from 'react-dom/client'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import api from '../../services/api'
import type { ProjectWorktreeJob } from '../../services/workspaceGit'
import { DevPreviewPanel } from './DevPreviewPanel'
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

Object.assign(globalThis, { IS_REACT_ACT_ENVIRONMENT: true })

describe('DevPreviewPanel and WorktreeLogDrawer', () => {
  beforeEach(() => {
    vi.mocked(api.post).mockReset()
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

      // Navigate to /checkout via URL form.
      const input = host.querySelector('input[aria-label="Preview URL path"]') as HTMLInputElement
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

      // Switch to Mobile viewport.
      const mobileBtn = [...host.querySelectorAll('button')].find(b => b.textContent?.includes('Mobile')) as HTMLButtonElement
      await act(async () => mobileBtn.click())
      expect(mobileBtn.getAttribute('aria-pressed')).toBe('true')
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
})

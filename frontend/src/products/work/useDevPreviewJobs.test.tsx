// @vitest-environment happy-dom
import { act } from 'react'
import { createRoot } from 'react-dom/client'
import { expect, it, vi } from 'vitest'
import api from '../../services/api'
import { useDevPreviewJobs } from './useDevPreviewJobs'

vi.mock('../../services/api', async (importOriginal) => {
  const actual = await importOriginal<typeof import('../../services/api')>()
  return { ...actual, default: { post: vi.fn(), get: vi.fn() } }
})
Object.assign(globalThis, { IS_REACT_ACT_ENVIRONMENT: true })

function Harness({ workspacePath, enabled }: { workspacePath: string; enabled: boolean }) {
  const state = useDevPreviewJobs(workspacePath, enabled, true)
  return (
    <div
      data-testid="hook-state"
      data-show={String(state.showPreviewTab)}
      data-loading={String(state.loading)}
      data-error={state.error}
      data-count={String(state.jobs.length)}
    />
  )
}

it('keeps Preview tab visible when enabled and surfaces API errors instead of swallowing them', async () => {
  vi.mocked(api.post).mockRejectedValueOnce({ response: { data: { error: 'unknown git op: worktree_jobs' } } })
  const host = document.createElement('div')
  document.body.appendChild(host)
  const root = createRoot(host)
  try {
    await act(async () => root.render(<Harness workspacePath="Crew/example" enabled />))
    const el = host.querySelector('[data-testid="hook-state"]') as HTMLElement
    expect(el.dataset.show).toBe('true')
    expect(el.dataset.loading).toBe('false')
    expect(el.dataset.error).toBe('unknown git op: worktree_jobs')
    expect(el.dataset.count).toBe('0')
  } finally {
    act(() => root.unmount())
    host.remove()
  }
})

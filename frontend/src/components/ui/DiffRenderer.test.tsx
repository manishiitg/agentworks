// @vitest-environment happy-dom
import React, { act } from 'react'
import { createRoot } from 'react-dom/client'
import { expect, it, vi } from 'vitest'
import { DiffRenderer } from './DiffRenderer'
vi.mock('../../hooks/useTheme', () => ({ useTheme: () => ({ theme: 'dark' }) }))
vi.mock('../../hooks/useMobileViewport', () => ({ useMobileViewport: () => false }))
vi.mock('./DiffCode', () => ({ default: () => null }))
Object.assign(globalThis, { IS_REACT_ACT_ENVIRONMENT: true })

// PLAT-746-1002: opening a removed line must target the CURRENT after-line,
// while clicking its comment number still selects the original before-line.
it('keeps current editor coordinates separate from before-side comment anchors', async () => {
  const open = vi.fn(), comment = vi.fn()
  const host = document.createElement('div'), root = createRoot(host)
  try {
    await act(async () => root.render(<DiffRenderer content={'@@ -10,2 +20,2 @@\n-old\n+new\n context'} onOpenLine={open} onSelectLine={comment} />))
    const click = async (label: string) => { await act(async () => (host.querySelector(`[aria-label="${label}"]`) as HTMLButtonElement).click()) }
    await click('Comment on before line 10')
    expect(comment).toHaveBeenCalledWith({ side: 'before', line: 10 })
    expect(open).not.toHaveBeenCalled()
    await click('Open current file at line 20')
    expect(open).toHaveBeenCalledWith(20)
    expect(comment).toHaveBeenCalledTimes(1)
  } finally { await act(async () => root.unmount()) }
})

// #4857: inline batch commenting renders the gutter + button, passes line text
// + shiftKey for range selection, and renders inline extras beneath the anchor.
it('supports inline comment actions, shift-range clicks, and inline extras', async () => {
  const action = vi.fn()
  const host = document.createElement('div'), root = createRoot(host)
  try {
    await act(async () => root.render(
      <DiffRenderer
        content={'@@ -1,1 +1,2 @@\n-old line\n+new line\n kept'}
        onLineAction={action}
        renderLineExtras={(anchor) => anchor.side === 'after' && anchor.line === 1
          ? <div data-testid="inline-comment-slot">Pending comment</div>
          : null}
      />,
    ))
    const plusBtn = host.querySelector('[aria-label="Add comment on after line 1"]') as HTMLButtonElement
    expect(plusBtn).toBeTruthy()
    await act(async () => {
      plusBtn.dispatchEvent(new MouseEvent('click', { bubbles: true, shiftKey: true }))
    })
    expect(action).toHaveBeenCalledWith({ side: 'after', line: 1, text: 'new line' }, { shiftKey: true })
    expect(host.querySelector('[data-testid="inline-comment-slot"]')?.textContent).toBe('Pending comment')
  } finally { await act(async () => root.unmount()) }
})

// #4894: embedded Changes viewer merges filename, file/diff switch, and Unified|Split controls into one bar.
it('renders merged single header bar with Unified/Split and Ignore ws when headerStart is provided', async () => {
  const host = document.createElement('div'), root = createRoot(host)
  try {
    await act(async () => root.render(
      <DiffRenderer
        content={'@@ -1,1 +1,1 @@\n-old\n+new'}
        flat
        headerStart={<span data-testid="merged-file-name">src/App.tsx</span>}
        headerControls={<span data-testid="merged-version-toggle">Diff|File</span>}
      />,
    ))
    expect(host.querySelector('[data-testid="merged-file-name"]')?.textContent).toBe('src/App.tsx')
    expect(host.querySelector('[data-testid="merged-version-toggle"]')?.textContent).toBe('Diff|File')
    const splitBtn = [...host.querySelectorAll('button')].find(b => b.textContent === 'Split') as HTMLButtonElement
    expect(splitBtn).toBeTruthy()
    await act(async () => splitBtn.click())
    expect(splitBtn.getAttribute('aria-pressed')).toBe('true')
    expect(host.querySelector('[data-split-row]')).toBeTruthy()
  } finally { await act(async () => root.unmount()) }
})

// #5353: a new file in side-by-side view left half the width empty under a "new file mode" line and a bare "⋯".
it('shows a new file in one column without git noise, even when side by side is chosen', async () => {
  localStorage.setItem('diff-view:split', '1')
  const host = document.createElement('div'), root = createRoot(host)
  try {
    await act(async () => root.render(<DiffRenderer content={'diff --git a/p.py b/p.py\nnew file mode 100644\n--- /dev/null\n+++ b/p.py\n@@ -0,0 +1,2 @@\n+def a():\n+    return 1'} />))
    expect(host.querySelector('[data-split-row]')).toBeNull()
    expect(host.textContent).not.toContain('new file mode')
    expect(host.textContent).not.toContain('⋯')
    expect(host.textContent).not.toContain('Side by side')
    expect(host.querySelector('[data-diff-line="after:2"]')).toBeTruthy()
  } finally { localStorage.removeItem('diff-view:split'); await act(async () => root.unmount()) }
})

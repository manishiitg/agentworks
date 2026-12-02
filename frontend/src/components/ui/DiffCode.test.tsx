// @vitest-environment happy-dom
import { act } from 'react'
import { createRoot } from 'react-dom/client'
import { expect, it } from 'vitest'
import DiffCode from './DiffCode'
Object.assign(globalThis, { IS_REACT_ACT_ENVIRONMENT: true })

// #5353: the theme's pre style (white-space: pre) stopped highlighted lines
// from wrapping, so long lines spilled into the other side-by-side column.
it('lets a highlighted diff line wrap', async () => {
  const host = document.createElement('div'), root = createRoot(host)
  try {
    await act(async () => root.render(<DiffCode text={'| 872-187 | Support project `REVIEW.md` guidelines in a very long table row'} language="markdown" isDark />))
    const outer = host.firstElementChild as HTMLElement
    expect(outer.style.whiteSpace).toBe('pre-wrap')
  } finally { await act(async () => root.unmount()) }
})

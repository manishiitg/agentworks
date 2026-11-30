// @vitest-environment happy-dom
import { act } from 'react'
import { createRoot } from 'react-dom/client'
import { expect, it, vi } from 'vitest'
import { HideTestsSwitch } from './HideTestsSwitch'

;(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true

it('renders nothing when count is 0 so non-test diffs stay uncluttered', () => {
  const host = document.createElement('div')
  const root = createRoot(host)
  act(() => root.render(<HideTestsSwitch hide={false} count={0} onChange={vi.fn()} />))
  expect(host.innerHTML).toBe('')
  act(() => root.unmount())
})

it('shows Hide test files with the count and toggles on click when test files exist', () => {
  const host = document.createElement('div')
  const root = createRoot(host)
  const onChange = vi.fn()
  act(() => root.render(<HideTestsSwitch hide={false} count={3} onChange={onChange} />))

  const btn = host.querySelector('button[role="switch"]') as HTMLButtonElement | null
  expect(btn).not.toBeNull()
  expect(btn?.getAttribute('aria-checked')).toBe('false')
  expect(btn?.textContent).toContain('Hide test files')
  expect(btn?.textContent).toContain('3')

  act(() => { btn?.click() })
  expect(onChange).toHaveBeenCalledWith(true)
  act(() => root.unmount())
})

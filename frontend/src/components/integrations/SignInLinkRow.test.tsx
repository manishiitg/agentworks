// @vitest-environment happy-dom
import { act } from 'react'
import { createRoot } from 'react-dom/client'
import { beforeEach, expect, it, vi } from 'vitest'
import { SignInLinkRow } from './SignInLinkRow'

beforeEach(() => {
  ;(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true
})

it('renders the sign-in link and copies the URL when Copy link is clicked', async () => {
  const writeText = vi.fn().mockResolvedValue(undefined)
  Object.defineProperty(navigator, 'clipboard', {
    configurable: true,
    value: { writeText },
  })

  const url = 'https://example.com/oauth/authorize?client_id=123'
  const host = document.createElement('div')
  document.body.appendChild(host)
  const root = createRoot(host)

  await act(async () => {
    root.render(<SignInLinkRow url={url} label="Continue sign-in in Slack" />)
  })

  const link = host.querySelector('a')
  expect(link?.getAttribute('href')).toBe(url)
  expect(link?.textContent).toBe('Continue sign-in in Slack')

  const copyBtn = host.querySelector('button')
  expect(copyBtn?.textContent).toContain('Copy link')

  await act(async () => {
    copyBtn?.click()
  })

  expect(writeText).toHaveBeenCalledWith(url)
  expect(copyBtn?.textContent).toContain('Link copied')

  act(() => { root.unmount() })
  host.remove()
})

it('reports a helpful fallback message when clipboard copy fails', async () => {
  const writeText = vi.fn().mockRejectedValue(new Error('denied'))
  Object.defineProperty(navigator, 'clipboard', {
    configurable: true,
    value: { writeText },
  })

  const onCopyError = vi.fn()
  const host = document.createElement('div')
  document.body.appendChild(host)
  const root = createRoot(host)

  await act(async () => {
    root.render(<SignInLinkRow url="https://example.com/oauth" label="Continue sign-in" onCopyError={onCopyError} />)
  })

  const copyBtn = host.querySelector('button')
  await act(async () => {
    copyBtn?.click()
  })

  expect(onCopyError).toHaveBeenCalledWith('Could not copy the sign-in link. Right-click the link to copy it.')
  expect(copyBtn?.textContent).toContain('Copy link')

  act(() => { root.unmount() })
  host.remove()
})

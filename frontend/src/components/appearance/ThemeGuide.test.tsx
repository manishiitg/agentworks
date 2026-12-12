// @vitest-environment happy-dom
import { act } from 'react'
import { createRoot } from 'react-dom/client'
import { expect, it, vi } from 'vitest'
import ThemeGuide from './ThemeGuide'

Object.assign(globalThis, { IS_REACT_ACT_ENVIRONMENT: true })

it('keeps a custom idea after a failed send and only asks for a preview on explicit submit', async () => {
  const root = createRoot(document.createElement('div'))
  const preview = vi.fn(async (_prompt: string) => 'Try again')
  const cancel = vi.fn()
  try {
    await act(async () => root.render(<ThemeGuide initialIdea="Blue jellyfish" onPreview={preview} onCancel={cancel} />))
    const dialog = document.querySelector('dialog')!
    const buttons = Array.from(dialog.querySelectorAll('button'))
    const submit = dialog.querySelector<HTMLButtonElement>('[type="submit"]')!
    expect(submit.disabled).toBe(true)
    for (const label of ['Dark', 'Still']) {
      await act(async () => buttons.find(button => button.textContent === label)!.click())
    }
    expect(preview).not.toHaveBeenCalled()
    await act(async () => submit.click())
    expect(preview).toHaveBeenCalledTimes(1)
    const request = preview.mock.calls[0][0]
    for (const detail of ['Blue jellyfish', 'Dark', 'Still', '/appearance/preview?mode=dark']) expect(request).toContain(detail)
    expect(dialog.querySelector('[role="alert"]')?.textContent).toBe('Try again')
    await act(async () => { dialog.dispatchEvent(new Event('cancel', { cancelable: true })) })
    expect(cancel).toHaveBeenCalledWith('Blue jellyfish')
  } finally {
    await act(async () => root.unmount())
  }
})

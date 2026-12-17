// @vitest-environment happy-dom
import { expect, it } from 'vitest'
import { applyReportDocumentTheme, installReportPalette, withReportBootstrap } from './reportHostRuntime'

it('keeps the viewer configuration out of header templates when head is omitted (#7553)', () => {
  const script = `<script>document.body.innerHTML = '<header>Team</header>'</script>`
  const shell = '<!doctype html><html lang="en">'
  const config = '<meta name="viewer">'
  const result = withReportBootstrap(shell + script, config, 'report')
  expect(result.startsWith(shell + config)).toBe(true)
  expect(result.endsWith(script)).toBe(true)
})

it('keeps authored palette and mode on initial load and rebinding', () => {
  const frame = document.createElement('iframe')
  document.body.append(frame)
  try {
    const doc = frame.contentDocument!
    doc.head.innerHTML = '<style>:root{--accent:#2563eb}</style>'
    const root = doc.documentElement
    root.className = 'dark'
    root.dataset.theme = 'paper'
    for (const mode of ['dark', 'light'] as const) {
      installReportPalette(doc, () => mode === 'dark' ? '0 0% 10%' : '0 0% 90%')
      applyReportDocumentTheme(doc, null, mode, true)
      expect(root.className).toBe('dark')
      expect(root.dataset.theme).toBe('paper')
      expect(root.style.getPropertyValue('--accent')).toBe('')
      expect(doc.head.querySelectorAll('#__report_theme_tokens')).toHaveLength(1)
      expect(doc.head.firstElementChild?.textContent).toContain(':where(html)')
      expect(doc.defaultView!.getComputedStyle(root).getPropertyValue('--accent').trim()).toBe('#2563eb')
    }
  } finally {
    frame.remove()
  }
})

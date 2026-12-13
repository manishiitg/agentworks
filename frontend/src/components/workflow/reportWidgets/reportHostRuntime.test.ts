// @vitest-environment happy-dom
import { expect, it } from 'vitest'
import { withReportBootstrap } from './reportHostRuntime'

it('keeps the viewer configuration out of header templates when head is omitted (#7553)', () => {
  const script = `<script>document.body.innerHTML = '<header>Team</header>'</script>`
  const shell = '<!doctype html><html lang="en">'
  const config = '<meta name="viewer">'
  const result = withReportBootstrap(shell + script, config, 'report')
  expect(result.startsWith(shell + config)).toBe(true)
  expect(result.endsWith(script)).toBe(true)
})

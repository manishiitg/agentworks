// @vitest-environment happy-dom
import { afterEach, describe, expect, it } from 'vitest'
import { TID } from './testids'
import {
  CAPTURE_MASKED_EMAIL,
  installCaptureMode,
  isCaptureMode,
  maskCaptureEmails,
  maskCaptureEmailsInNode,
  readCaptureQueryParam,
  resetCaptureModeForTest,
} from './utils/captureMode'

describe('TID shared test ID constants', () => {
  it('uses unique kebab-case identifiers with no whitespace or uppercase letters', () => {
    const entries = Object.entries(TID)
    expect(entries.length).toBeGreaterThan(90)
    const seen = new Set<string>()
    for (const [key, value] of entries) {
      expect(value, `${key} should be kebab-case`).toMatch(/^[a-z][a-z0-9]*(?:-[a-z0-9]+)+$/)
      expect(seen.has(value), `duplicate test ID value: ${value}`).toBe(false)
      seen.add(value)
    }
  })

  it('includes the core P1–P6 acceptance test IDs', () => {
    const required = [
      'composer-input',
      'composer-send',
      'composer-stop',
      'composer-model-chip',
      'model-setup-menu',
      'model-switch-panel',
      'model-switch-cli',
      'model-switch-account',
      'model-switch-model',
      'model-switch-effort',
      'model-switch-confirm',
      'model-switch-cancel',
      'slash-menu',
      'slash-option',
      'chat-messages',
      'chat-message',
      'agent-run-status',
      'second-opinion-panel',
      'second-opinion-option',
      'agent-add-menu',
      'add-agent-dialog',
      'add-agent-named',
      'add-agent-name-input',
      'add-agent-create',
      'sidebar-project',
      'sidebar-agent',
      'context-panel',
      'context-team',
      'team-panel',
      'team-agent',
      'team-ask-input',
      'team-ask-send',
      'needs-you-tray',
      'ai-accounts-page',
      'costs-page',
      'schedules-page',
      'browser-panel',
      'process-monitor',
      'project-tasks',
    ]
    const values = new Set<string>(Object.values(TID))
    for (const id of required) {
      expect(values.has(id), `missing required test ID: ${id}`).toBe(true)
    }
  })
})

describe('captureMode (?capture=1)', () => {
  afterEach(() => {
    resetCaptureModeForTest()
    window.history.replaceState(null, '', '/')
    document.body.innerHTML = ''
    delete document.documentElement.dataset.captureMode
  })

  it('parses ?capture=1 / true / 0 / false correctly', () => {
    expect(readCaptureQueryParam('')).toBeNull()
    expect(readCaptureQueryParam('?foo=bar')).toBeNull()
    expect(readCaptureQueryParam('?capture=1')).toBe(true)
    expect(readCaptureQueryParam('?foo=1&capture=true')).toBe(true)
    expect(readCaptureQueryParam('?capture=0')).toBe(false)
    expect(readCaptureQueryParam('?capture=false')).toBe(false)
  })

  it('stays enabled across SPA navigations until explicitly disabled', () => {
    window.history.replaceState(null, '', '/projects/demo?capture=1')
    expect(isCaptureMode()).toBe(true)

    window.history.replaceState(null, '', '/projects/demo')
    expect(isCaptureMode()).toBe(true)

    window.history.replaceState(null, '', '/projects/demo?capture=0')
    expect(isCaptureMode()).toBe(false)
  })

  it('masks email addresses in strings and DOM nodes/attributes without touching inputs', () => {
    expect(maskCaptureEmails('Signed in as person@example.com (backup: ops+1@test.org)')).toBe(
      `Signed in as ${CAPTURE_MASKED_EMAIL} (backup: ${CAPTURE_MASKED_EMAIL})`,
    )
    expect(maskCaptureEmails('No emails here @handle')).toBe('No emails here @handle')

    const container = document.createElement('div')
    container.innerHTML = `
      <span title="Owner: alice@example.com">alice@example.com</span>
      <button aria-label="Account bob@example.org">Account</button>
      <input value="keep@example.com" placeholder="Send to carol@example.com" />
    `
    maskCaptureEmailsInNode(container)

    const span = container.querySelector('span')!
    const button = container.querySelector('button')!
    const input = container.querySelector('input')!
    expect(span.textContent).toBe(CAPTURE_MASKED_EMAIL)
    expect(span.getAttribute('title')).toBe(`Owner: ${CAPTURE_MASKED_EMAIL}`)
    expect(button.getAttribute('aria-label')).toBe(`Account ${CAPTURE_MASKED_EMAIL}`)
    expect(input.value).toBe('keep@example.com')
    expect(input.getAttribute('placeholder')).toBe(`Send to ${CAPTURE_MASKED_EMAIL}`)
  })

  it('installs root data-capture-mode attribute and masks dynamically appended emails', async () => {
    window.history.replaceState(null, '', '/?capture=1')
    document.body.innerHTML = '<p id="initial">user@example.com</p>'

    const cleanup = installCaptureMode()
    expect(document.documentElement.dataset.captureMode).toBe('true')
    expect(document.getElementById('initial')?.textContent).toBe(CAPTURE_MASKED_EMAIL)

    const late = document.createElement('p')
    late.id = 'late'
    late.textContent = 'Contact: support@example.com'
    document.body.appendChild(late)

    await new Promise(resolve => setTimeout(resolve, 0))
    expect(document.getElementById('late')?.textContent).toBe(`Contact: ${CAPTURE_MASKED_EMAIL}`)

    cleanup()
    expect(document.documentElement.dataset.captureMode).toBeUndefined()
  })
})

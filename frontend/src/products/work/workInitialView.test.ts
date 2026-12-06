import { describe, expect, it } from 'vitest'
import { resolveWorkInitialView } from './workInitialView'

describe('resolveWorkInitialView (#5892)', () => {
  it('always lands on Project Menu (context) on page refresh regardless of stale URL view', () => {
    expect(resolveWorkInitialView({
      routeLink: { view: 'mcp' },
      defaultView: 'context',
      isRunMode: false,
      reload: true,
    })).toBe('context')

    expect(resolveWorkInitialView({
      routeLink: { view: 'mcp', target: 'share' },
      defaultView: 'context',
      isRunMode: false,
      reload: true,
    })).toBe('context')

    expect(resolveWorkInitialView({
      routeLink: { view: 'files' },
      defaultView: 'context',
      isRunMode: false,
      reload: true,
    })).toBe('context')
  })

  it('keeps Run-mode projects on dashboard even on refresh', () => {
    expect(resolveWorkInitialView({
      routeLink: { view: 'mcp' },
      defaultView: 'context',
      isRunMode: true,
      reload: true,
    })).toBe('dashboard')
  })

  it('falls back to Project Menu for bare /mcp without a sub-target on non-reload loads', () => {
    expect(resolveWorkInitialView({
      routeLink: { view: 'mcp' },
      defaultView: 'context',
      isRunMode: false,
      reload: false,
    })).toBe('context')
  })

  it('preserves explicit non-reload deep links (share/slack/dashboards targets and other views)', () => {
    expect(resolveWorkInitialView({
      routeLink: { view: 'mcp', target: 'share' },
      defaultView: 'context',
      isRunMode: false,
      reload: false,
    })).toBe('mcp')

    expect(resolveWorkInitialView({
      routeLink: { view: 'files' },
      defaultView: 'context',
      isRunMode: false,
      reload: false,
    })).toBe('files')
  })

  it('defaults to Project Menu when no route view is present', () => {
    expect(resolveWorkInitialView({
      routeLink: null,
      defaultView: 'context',
      isRunMode: false,
      reload: false,
    })).toBe('context')
  })
})

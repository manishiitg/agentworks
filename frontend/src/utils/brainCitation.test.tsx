// @vitest-environment happy-dom
import React, { StrictMode, act } from 'react'
import { createRoot } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import {
  BrainCitationProjectContext,
  OPEN_BRAIN_CITATION_EVENT,
  clearBrainCitation,
  formatBrainCitationHref,
  hasBrainCitationOpener,
  parseBrainCitationHref,
  registerBrainCitationOpener,
  requestOpenBrainCitation,
  useBrainCitation,
  validateBrainCitationTarget,
  type BrainCitationTarget,
  type OpenBrainCitationDetail,
} from './brainCitation'
import { ConversationMarkdownRenderer, MarkdownRenderer } from '../components/ui/MarkdownRenderer'

vi.mock('../services/api', () => ({
  getApiBaseUrl: () => 'http://localhost:18743',
  getDesktopApiBaseUrl: () => 'http://localhost:18743',
  getAuthToken: () => 'app-session',
  onAuthTokenChange: () => () => {},
  apiUrlForPath: (route: string) => `http://localhost:18743${route}`,
  workspaceApi: {},
  agentApi: {},
}))

Object.assign(globalThis, { IS_REACT_ACT_ENVIRONMENT: true })

describe('brainCitation (#9031)', () => {
  beforeEach(() => {
    clearBrainCitation()
  })

  afterEach(() => {
    clearBrainCitation()
    vi.restoreAllMocks()
  })

  it('parses and formats valid #brain/<owner>/<repo>[/<path>] citations and rejects unsafe or non-citation hrefs', () => {
    expect(parseBrainCitationHref('#brain/acme/eng-brain')).toEqual({ repo: 'acme/eng-brain' })
    expect(parseBrainCitationHref('#brain/acme/eng-brain/runbooks/deploy.md')).toEqual({
      repo: 'acme/eng-brain',
      path: 'runbooks/deploy.md',
    })
    expect(parseBrainCitationHref('#brain/acme/eng-brain/docs/release%20notes.md')).toEqual({
      repo: 'acme/eng-brain',
      path: 'docs/release notes.md',
    })
    expect(formatBrainCitationHref({ repo: 'acme/eng-brain' })).toBe('#brain/acme/eng-brain')
    expect(formatBrainCitationHref({ repo: 'acme/eng-brain', path: 'docs/release notes.md' })).toBe(
      '#brain/acme/eng-brain/docs/release%20notes.md',
    )

    // Normal URLs, anchors, workspace links, custom schemes, credentials, queries, and path traversal are rejected.
    const rejected = [
      '',
      'https://example.com/acme/eng-brain',
      'http://example.com',
      'mailto:user@example.com',
      '#section-heading',
      '#workspace/docs/file.md',
      'brain://acme/eng-brain/README.md',
      '#brain/',
      '#brain/only-owner',
      '#brain/user:pass@acme/eng-brain',
      '#brain/acme/eng-brain/',
      '#brain/acme//eng-brain',
      '#brain/acme/..',
      '#brain/../eng-brain',
      '#brain/acme/eng-brain/../secret.md',
      '#brain/acme/eng-brain/%2e%2e/secret.md',
      '#brain/acme/eng-brain/docs/./file.md',
      '#brain/acme/eng-brain/docs/a%2fb.md',
      '#brain/acme/eng-brain/docs/a%5cb.md',
      '#brain/acme/eng-brain/docs\\file.md',
      '#brain/acme/eng-brain/README.md?token=secret',
      '#brain/acme/eng-brain/README.md#frag',
      '#brain/acme/eng-brain/%zz',
      '#brain/acme/eng-brain/file with spaces.md',
    ]
    for (const href of rejected) {
      expect(parseBrainCitationHref(href), `should reject ${href}`).toBeNull()
    }

    expect(validateBrainCitationTarget({ repo: 'acme/eng-brain', path: '/etc/passwd' })).toBeNull()
    expect(validateBrainCitationTarget({ repo: 'acme/eng-brain', path: 'a/../b' })).toBeNull()
    expect(requestOpenBrainCitation('', { repo: 'acme/eng-brain' })).toBe(false)
    expect(requestOpenBrainCitation('proj-1', { repo: '../bad' })).toBe(false)
  })

  it('useBrainCitation holds pending targets for late mount (StrictMode safe), scopes strictly by projectId, and updates on live clicks', async () => {
    const host = document.createElement('div')
    const root = createRoot(host)
    const seen: Array<BrainCitationTarget | undefined> = []

    function Probe({ projectId }: { projectId: string | undefined }) {
      const citation = useBrainCitation(projectId)
      seen.push(citation)
      return (
        <div
          data-testid="probe"
          data-repo={citation?.repo || ''}
          data-path={citation?.path || ''}
        />
      )
    }

    try {
      // Click before panel mounts -> held as pending for proj-1 only.
      expect(requestOpenBrainCitation('proj-1', { repo: 'acme/eng-brain', path: 'decisions/001.md' })).toBe(true)

      await act(async () => {
        root.render(
          <StrictMode>
            <Probe projectId="proj-1" />
          </StrictMode>,
        )
      })
      expect(host.querySelector('[data-testid="probe"]')?.getAttribute('data-repo')).toBe('acme/eng-brain')
      expect(host.querySelector('[data-testid="probe"]')?.getAttribute('data-path')).toBe('decisions/001.md')

      // Click for another project does NOT bleed into proj-1.
      await act(async () => {
        requestOpenBrainCitation('proj-2', { repo: 'other/kb', path: 'other.md' })
      })
      expect(host.querySelector('[data-testid="probe"]')?.getAttribute('data-repo')).toBe('acme/eng-brain')
      expect(host.querySelector('[data-testid="probe"]')?.getAttribute('data-path')).toBe('decisions/001.md')

      // Live click for proj-1 updates immediately; re-clicking the same citation yields a fresh object reference.
      const prevCitation = seen[seen.length - 1]
      await act(async () => {
        requestOpenBrainCitation('proj-1', { repo: 'acme/eng-brain', path: 'decisions/001.md' })
      })
      expect(seen[seen.length - 1]).toEqual({ repo: 'acme/eng-brain', path: 'decisions/001.md' })
      expect(seen[seen.length - 1]).not.toBe(prevCitation)

      // Switching to proj-2 shows proj-2's held target; undefined project shows nothing.
      await act(async () => root.render(<Probe projectId="proj-2" />))
      expect(host.querySelector('[data-testid="probe"]')?.getAttribute('data-repo')).toBe('other/kb')
      expect(host.querySelector('[data-testid="probe"]')?.getAttribute('data-path')).toBe('other.md')

      await act(async () => root.render(<Probe projectId={undefined} />))
      expect(host.querySelector('[data-testid="probe"]')?.getAttribute('data-repo')).toBe('')

      // Clearing proj-1 pending target prevents stale replay on next mount.
      clearBrainCitation('proj-1')
      await act(async () => root.render(<Probe projectId="proj-1" />))
      expect(host.querySelector('[data-testid="probe"]')?.getAttribute('data-repo')).toBe('')
    } finally {
      await act(async () => root.unmount())
    }
  })

  it('MarkdownRenderer renders safe clickable citations only inside the registered current project and never hijacks normal links', async () => {
    const host = document.createElement('div')
    const root = createRoot(host)
    const fetchSpy = vi.spyOn(globalThis, 'fetch')
    const received: OpenBrainCitationDetail[] = []
    const onEvent = (e: Event) => received.push((e as CustomEvent<OpenBrainCitationDetail>).detail)
    window.addEventListener(OPEN_BRAIN_CITATION_EVENT, onEvent)

    const markdown = [
      'See [Deploy guide](#brain/acme/eng-brain/runbooks/deploy.md) and [Team KB](#brain/acme/eng-brain).',
      'Bad link: [Traversal](#brain/acme/eng-brain/../secret.md).',
      'Normal link: [Docs](https://example.com/docs).',
    ].join('\n\n')

    let unregister: (() => void) | undefined
    try {
      // 1) Without a registered project opener, #brain links stay inert text (normal link stays intact).
      await act(async () => {
        root.render(
          <BrainCitationProjectContext.Provider value="proj-1">
            <ConversationMarkdownRenderer content={markdown} />
          </BrainCitationProjectContext.Provider>,
        )
      })
      expect(hasBrainCitationOpener('proj-1')).toBe(false)
      expect(host.querySelectorAll('[data-testid="brain-citation-link"]')).toHaveLength(0)
      expect(host.querySelector('a[href="https://example.com/docs"]')).not.toBeNull()

      // 2) Register opener for proj-1 -> valid citations become clickable reactively; traversal stays inert.
      await act(async () => {
        unregister = registerBrainCitationOpener('proj-1')
      })
      const links = host.querySelectorAll<HTMLAnchorElement>('[data-testid="brain-citation-link"]')
      expect(links).toHaveLength(2)
      expect(links[0].getAttribute('data-brain-repo')).toBe('acme/eng-brain')
      expect(links[0].getAttribute('data-brain-path')).toBe('runbooks/deploy.md')
      expect(links[1].getAttribute('data-brain-repo')).toBe('acme/eng-brain')
      expect(links[1].getAttribute('data-brain-path')).toBeNull()
      // Traversal link did NOT become a clickable anchor.
      expect(host.querySelector('a[href*="secret.md"]')).toBeNull()
      // Normal https link is still untouched.
      expect(host.querySelector('a[href="https://example.com/docs"]')?.getAttribute('target')).toBe('_blank')

      // Clicking a valid citation dispatches scoped event without mutating hash or making network calls.
      const beforeHash = window.location.hash
      await act(async () => links[0].click())
      expect(received).toEqual([{ projectId: 'proj-1', repo: 'acme/eng-brain', path: 'runbooks/deploy.md' }])
      expect(window.location.hash).toBe(beforeHash)
      expect(fetchSpy).not.toHaveBeenCalled()

      // 3) untrustedContent blocks Brain citation links even when the project opener is registered.
      await act(async () => {
        root.render(
          <BrainCitationProjectContext.Provider value="proj-1">
            <MarkdownRenderer content={markdown} untrustedContent />
          </BrainCitationProjectContext.Provider>,
        )
      })
      expect(host.querySelectorAll('[data-testid="brain-citation-link"]')).toHaveLength(0)

      // 4) Unregistering the opener disables links and clears pending state for proj-1.
      await act(async () => {
        unregister?.()
        unregister = undefined
      })
      expect(hasBrainCitationOpener('proj-1')).toBe(false)
    } finally {
      unregister?.()
      window.removeEventListener(OPEN_BRAIN_CITATION_EVENT, onEvent)
      await act(async () => root.unmount())
    }
  })
})

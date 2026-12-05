// @vitest-environment happy-dom
import { act } from 'react'
import { createRoot } from 'react-dom/client'
import { describe, expect, it, vi } from 'vitest'
import { MarkdownRenderer, sanitizeMermaidSvg } from './MarkdownRenderer'

const initializeMock = vi.fn()
const renderMock = vi.fn()

vi.mock('mermaid', () => ({
  default: {
    initialize: (...args: unknown[]) => initializeMock(...args),
    render: (...args: unknown[]) => renderMock(...args),
  },
}))

Object.assign(globalThis, { IS_REACT_ACT_ENVIRONMENT: true })

describe('Mermaid SVG sanitization & untrustedContent gating (#5774)', () => {
  it('strips scripts, event handlers, javascript: links, and unsafe styles while preserving SVG nodes', () => {
    const dirty = [
      '<svg xmlns="http://www.w3.org/2000/svg" onload="alert(1)">',
      '<script>alert("xss")</script>',
      '<g onclick="alert(2)"><a href="javascript:alert(3)"><text style="fill:red;background:url(https://evil.example/a)">Hello</text></a></g>',
      '<a href="#safe-anchor"><rect width="10" height="10" style="fill:url(#grad1)"/></a>',
      '</svg>',
    ].join('')
    const clean = sanitizeMermaidSvg(dirty)
    expect(clean).toContain('<svg')
    expect(clean).toContain('Hello')
    expect(clean).toContain('#safe-anchor')
    expect(clean).toContain('url(#grad1)')
    expect(clean.toLowerCase()).not.toContain('<script')
    expect(clean.toLowerCase()).not.toContain('onload')
    expect(clean.toLowerCase()).not.toContain('onclick')
    expect(clean.toLowerCase()).not.toContain('javascript:')
    expect(clean.toLowerCase()).not.toContain('evil.example')
  })

  it('initializes mermaid with securityLevel strict and sanitizes output', async () => {
    initializeMock.mockClear()
    renderMock.mockReset().mockResolvedValue({
      svg: '<svg xmlns="http://www.w3.org/2000/svg"><script>alert(1)</script><text>OK</text></svg>',
    })

    const host = document.createElement('div')
    document.body.appendChild(host)
    const root = createRoot(host)
    try {
      await act(async () => {
        root.render(<MarkdownRenderer content={'```mermaid\ngraph TD\n  A-->B\n```'} />)
      })
      expect(initializeMock).toHaveBeenCalledWith(expect.objectContaining({ securityLevel: 'strict' }))
      expect(host.innerHTML).toContain('OK')
      expect(host.innerHTML.toLowerCase()).not.toContain('<script')
    } finally {
      act(() => root.unmount())
      host.remove()
    }
  })

  it('does not execute Mermaid when untrustedContent is true', async () => {
    initializeMock.mockClear()
    renderMock.mockClear()

    const host = document.createElement('div')
    document.body.appendChild(host)
    const root = createRoot(host)
    try {
      await act(async () => {
        root.render(<MarkdownRenderer untrustedContent content={'```mermaid\ngraph TD\n  A-->B\n```'} />)
      })
      expect(initializeMock).not.toHaveBeenCalled()
      expect(renderMock).not.toHaveBeenCalled()
      expect(host.textContent).toContain('graph TD')
    } finally {
      act(() => root.unmount())
      host.remove()
    }
  })
})

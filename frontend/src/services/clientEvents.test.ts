// @vitest-environment happy-dom
import { describe, expect, it, vi, beforeEach } from 'vitest'

const postMock = vi.fn().mockResolvedValue({})
vi.mock('./api', () => ({
  default: { post: (...args: unknown[]) => postMock(...args) },
}))

import { formatScreenErrorStack, isBrowserExtensionError, reportScreenError } from './clientEvents'

describe('formatScreenErrorStack', () => {
  beforeEach(() => {
    postMock.mockClear()
  })

  it('leads with React component chain and prioritizes app frames over react-dom internals', () => {
    const jsStack = [
      'Error: Rendered fewer hooks than expected.',
      '    at finishRenderingHooks (http://127.0.0.1:51733/node_modules/.vite/deps/react-dom_client.js?v=abc:5697:17)',
      '    at renderWithHooks (http://127.0.0.1:51733/node_modules/.vite/deps/react-dom_client.js?v=abc:5675:9)',
      '    at updateFunctionComponent (http://127.0.0.1:51733/node_modules/.vite/deps/react-dom_client.js?v=abc:7475:21)',
      '    at WorkContextAccessFooter (http://127.0.0.1:51733/src/products/work/WorkContextAccessFooter.tsx:135:15)',
      '    at WorkContextPanel (http://127.0.0.1:51733/src/products/work/WorkContextPanel.tsx:247:5)',
    ].join('\n')
    const componentStack = [
      '',
      '    at WorkContextAccessFooter (http://127.0.0.1:51733/src/products/work/WorkContextAccessFooter.tsx:40:3)',
      '    at div',
      '    at WorkContextPanel (http://127.0.0.1:51733/src/products/work/WorkContextPanel.tsx:12:3)',
      '    at WorkSurface (http://127.0.0.1:51733/src/products/work/WorkSurface.tsx:50:3)',
    ].join('\n')

    const formatted = formatScreenErrorStack(jsStack, componentStack)
    const lines = formatted.split('\n')

    expect(lines).toHaveLength(4)
    expect(lines[0]).toBe('components: WorkContextAccessFooter < WorkContextPanel < WorkSurface')
    expect(lines[1]).toContain('at finishRenderingHooks')
    expect(lines[2]).toContain('WorkContextAccessFooter.tsx:135:15')
    expect(lines[3]).toContain('WorkContextPanel.tsx:247:5')
    expect(formatted.length).toBeLessThanOrEqual(800)
  })

  it('keeps component chain even when error.stack only contains react-dom removeChildFromContainer frames', () => {
    const jsStack = [
      "NotFoundError: Failed to execute 'removeChild' on 'Node': The node to be removed is not a child of this node.",
      '    at removeChildFromContainer (http://127.0.0.1:51733/node_modules/.vite/deps/react-dom_client.js?v=abc:15921:128)',
      '    at runWithFiberInDEV (http://127.0.0.1:51733/node_modules/.vite/deps/react-dom_client.js?v=abc:997:72)',
      '    at commitDeletionEffectsOnFiber (http://127.0.0.1:51733/node_modules/.vite/deps/react-dom_client.js?v=abc:10175:19)',
    ].join('\n')
    const componentStack = '\n    at ProductTopBar\n    at div\n    at WorkSurface\n    at AppWorkspace'

    const formatted = formatScreenErrorStack(jsStack, componentStack)
    const lines = formatted.split('\n')

    expect(lines).toHaveLength(4)
    expect(lines[0]).toBe('components: ProductTopBar < WorkSurface < AppWorkspace')
    expect(lines[1]).toContain('removeChildFromContainer')
    expect(lines[2]).toContain('runWithFiberInDEV')
    expect(lines[3]).toContain('commitDeletionEffectsOnFiber')
  })

  it('passes formatted stack with componentStack through reportScreenError', () => {
    reportScreenError('react', 'Rendered fewer hooks', 'Error: x\n    at finishRenderingHooks (react-dom_client.js:1:1)', '\n    at WorkContextAccessFooter\n    at WorkSurface')
    expect(postMock).toHaveBeenCalledTimes(1)
    const [url, body] = postMock.mock.calls[0]
    expect(url).toBe('/api/client-events')
    expect(body).toMatchObject({
      kind: 'screen_error',
      detail: 'react',
      message: 'Rendered fewer hooks',
    })
    expect((body as { stack: string }).stack).toContain('components: WorkContextAccessFooter < WorkSurface')
  })

  it('ignores errors originating exclusively from third-party browser extensions', () => {
    const extStack = [
      "TypeError: Cannot read properties of undefined (reading 'EXT_PROP')",
      '    at b (chrome-extension://aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa/executors/200.js:1:761)',
      '    at XMLHttpRequest.onreadystatechange (chrome-extension://aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa/executors/200.js:1:2598)',
    ].join('\n')

    expect(isBrowserExtensionError(extStack)).toBe(true)
    expect(isBrowserExtensionError(undefined, 'moz-extension://1111/content.js')).toBe(true)
    reportScreenError('unhandledrejection', "Cannot read properties of undefined (reading 'EXT_PROP')", extStack)
    expect(postMock).not.toHaveBeenCalled()
  })

  it('still reports errors that include an app frame alongside an extension frame', () => {
    const mixedStack = [
      'TypeError: failure',
      '    at helper (chrome-extension://aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa/inject.js:1:10)',
      '    at submit (https://app.example.com/assets/index.js:2:100)',
    ].join('\n')

    expect(isBrowserExtensionError(mixedStack)).toBe(false)
    reportScreenError('unhandledrejection', 'failure', mixedStack)
    expect(postMock).toHaveBeenCalledTimes(1)
  })
})

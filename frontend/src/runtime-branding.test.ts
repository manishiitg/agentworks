// @vitest-environment happy-dom
import { describe, expect, it } from 'vitest'
import { applyRuntimeBranding } from './runtime-branding'

describe('applyRuntimeBranding (#6496)', () => {
  it('updates title, favicon, apple-mobile-web-app-title, and raster apple-touch-icon', () => {
    const doc = document.implementation.createHTMLDocument('AgentWorks')
    doc.head.innerHTML =
      '<link rel="icon" type="image/svg+xml" href="/logo.svg" />' +
      '<link rel="apple-touch-icon" href="/apple-touch-icon.png" />' +
      '<meta name="apple-mobile-web-app-title" content="AgentWorks" />'

    applyRuntimeBranding(
      {
        appName: 'Acme Agents',
        faviconUrl: '/brand/icon.svg',
        appleTouchIconUrl: '/brand/apple-touch-icon.png',
      },
      doc,
    )

    expect(doc.title).toBe('Acme Agents')
    expect(doc.querySelector<HTMLMetaElement>('meta[name="apple-mobile-web-app-title"]')?.content).toBe('Acme Agents')
    expect(doc.querySelector<HTMLLinkElement>('link[rel~="icon"]')?.getAttribute('href')).toBe('/brand/icon.svg')
    expect(doc.querySelector<HTMLLinkElement>('link[rel="apple-touch-icon"]')?.getAttribute('href')).toBe('/brand/apple-touch-icon.png')
  })

  it('uses PNG faviconUrl for apple-touch-icon and does not overwrite apple-touch-icon with SVG', () => {
    const docPng = document.implementation.createHTMLDocument('AgentWorks')
    docPng.head.innerHTML = '<link rel="apple-touch-icon" href="/apple-touch-icon.png" />'
    applyRuntimeBranding({ faviconUrl: '/brand/icon.png' }, docPng)
    expect(docPng.querySelector<HTMLLinkElement>('link[rel="apple-touch-icon"]')?.getAttribute('href')).toBe('/brand/icon.png')

    const docSvg = document.implementation.createHTMLDocument('AgentWorks')
    docSvg.head.innerHTML = '<link rel="apple-touch-icon" href="/apple-touch-icon.png" />'
    applyRuntimeBranding({ faviconUrl: '/brand/icon.svg' }, docSvg)
    expect(docSvg.querySelector<HTMLLinkElement>('link[rel="apple-touch-icon"]')?.getAttribute('href')).toBe('/apple-touch-icon.png')
  })
})

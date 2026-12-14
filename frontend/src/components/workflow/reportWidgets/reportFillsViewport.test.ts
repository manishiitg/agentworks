// @vitest-environment happy-dom
import { afterEach, expect, it } from 'vitest'
import { readReportDocumentState, reportFillsViewport } from './reportHostRuntime'

afterEach(() => { document.head.innerHTML = ''; document.body.innerHTML = '' })

// #5374: a page root sized `height: 100vh` always measures as tall as the frame, so sizing by content never grew it
// and the rest of the page stayed cut off. Such a page is fitted to the pane; a min-height page still grows.
function page(css: string) {
  document.head.innerHTML = `<style>${css}</style>`
  document.body.innerHTML = '<div class="app"><div class="chat">x</div></div>'
  const app = document.querySelector('.app') as HTMLElement
  app.getBoundingClientRect = () => ({ top: 0, bottom: window.innerHeight, height: window.innerHeight, left: 0, right: 0, width: 0, x: 0, y: 0, toJSON: () => ({}) })
  return reportFillsViewport(document)
}

it('fits a page whose root is as tall as the window to the pane', () => {
  expect(page('.app { display: grid; height: 100vh } .chat { overflow: auto }')).toBe(true)
})

it('keeps sizing a min-height page by its content', () => {
  expect(page('.app { min-height: 100vh }')).toBe(false)
})

it('does not count a fixed overlay as page height after switching to a shorter tab', () => {
  document.body.innerHTML = '<main>Short tab</main><aside style="position:fixed"></aside>'
  const [page, overlay] = Array.from(document.body.children)
  page.getBoundingClientRect = () => new DOMRect(0, 0, 600, 320)
  overlay.getBoundingClientRect = () => new DOMRect(0, 0, 600, 900)
  expect(readReportDocumentState(document).height).toBe(320)
})

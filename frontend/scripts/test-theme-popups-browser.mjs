// Run with node scripts/test-theme-popups-browser.mjs. Test actual paint and
// click order in Chromium: DOM-only tests cannot detect stacking contexts.
import assert from 'node:assert/strict'
import { readFile } from 'node:fs/promises'
import { chromium } from 'playwright'

const css = await Promise.all(['themes/app-tokens.css', 'components/appearance/appearanceMaterials.css']
  .map(path => readFile(new URL('../src/' + path, import.meta.url), 'utf8')))
const browser = await chromium.launch()
try {
  const page = await browser.newPage()
  await page.setContent(`<!doctype html><style>
    body{margin:0} [data-app-shell]{display:flex;height:100vh}
    [data-app-sidebar]{width:160px;position:relative;z-index:40}
    [data-app-main]{position:relative;flex:1}
    #popup{position:absolute;top:30px;left:10px;width:310px;height:140px;z-index:50}
    #composer{position:relative;height:200px;z-index:10}
    #dialog,#portal{position:fixed;inset:0;z-index:100}
    .bg-background{background-color:rgb(10, 20, 30)}
    ${css.join('\n')}
  </style><div id="root"><div data-app-shell>
    <div data-theme-image></div>
    <div data-app-sidebar><div id="popup" role="dialog" class="bg-surface-popover">Sidebar</div></div>
    <div data-app-main><div data-app-layer><div data-theme-decorations></div></div>
      <div><div id="composer" data-chat-composer-card>Chat</div>
        <div role="menu"><div id="inside" class="bg-background">Item</div></div>
        <div id="dialog" role="dialog" class="bg-surface-panel" hidden>Dialog</div>
      </div>
    </div>
  </div></div><div id="portal" role="menu" hidden>Portal</div>`)
  const hit = () => page.evaluate(() => document.elementFromPoint(220, 90)?.id)
  for (const width of [390, 1280]) {
    await page.setViewportSize({ width, height: 780 })
    for (const theme of ['default', 'backdrop', 'image', 'video', 'script', 'shader']) {
      await page.evaluate(theme => {
        const root = document.documentElement
        for (const name of ['backdrop', 'image', 'video', 'script', 'shader']) {
          root.toggleAttribute('data-appearance-' + name, name === theme || (name === 'backdrop' && theme !== 'default'))
        }
        const sheet = new CSSStyleSheet()
        if (theme !== 'default') sheet.replaceSync(`
          :root { --aw-popover-opacity:0; --aw-panel-opacity:0 }
          [data-app-main]{z-index:999!important;transform:translateZ(0)!important}
          [data-app-sidebar]{z-index:1!important;overflow:hidden!important}
          [data-theme-decorations]{position:fixed;inset:0;z-index:9999;pointer-events:auto!important}
        `)
        document.adoptedStyleSheets = [sheet]
      }, theme)
      assert.equal(await hit(), 'popup', theme)
      assert.equal(await page.locator('#inside').evaluate(el => getComputedStyle(el).backgroundColor), 'rgb(10, 20, 30)')
      for (const id of ['dialog', 'portal']) {
        await page.locator('#' + id).evaluate(el => { el.hidden = false })
        assert.equal(await hit(), id, theme)
        await page.locator('#' + id).evaluate(el => { el.hidden = true })
      }
      for (const id of ['dialog', 'popup']) {
        const color = await page.locator('#' + id).evaluate(el => getComputedStyle(el).backgroundColor)
        assert.match(color, theme === 'default' ? /^rgb\(/ : /, 0\.92\)$/)
      }
    }
  }
} finally {
  await browser.close()
}

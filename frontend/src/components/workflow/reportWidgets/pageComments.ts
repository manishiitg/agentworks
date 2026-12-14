import { readReportTabSelection, restoreReportTabSelection, type ReportTabSelection } from './reportTabSelection'
import { exclude, markedCrop, pinContext } from './commentContext'
// Runs inside an Artifact: marks the parts people commented on, and lets them choose a part to comment on (#7168).
// It works on any page, with nothing needed in it.

/** A part of the page: where it is, and enough of its words to find it again in a later version. */
export type CommentPlace = {
  /** Child positions from <html>. */
  path: number[]
  tab?: ReportTabSelection
  scope?: string
  location?: ReturnType<typeof pinContext>
  point?: { u: number; v: number }
  preview?: string
  tag: string
  /** The marked words (or the start of the part's own words), without spaces. */
  text?: string
  /** Set when the words themselves are marked, with the words just before them. */
  words?: { before: string }
  /** The words just after the part: a part that now starts with them has been removed. */
  after?: string
}
export type PageComments = {
  picking: boolean
  /** Comments can be spoken here. */
  voice: boolean
  /** pin is the letter on the mark; the comment being written has none. */
  marks: { id: string; pin?: string; place: CommentPlace; state: 'new' | 'sent' | 'answered'; active: boolean }[]
  reveal?: { id: string; token: number }
}
export type PageCommentEvent =
  | { type: 'picked'; place?: CommentPlace; quote: string; speak?: boolean }
  | { type: 'open'; id: string }
  | { type: 'cancel' }
  | { type: 'missing'; ids: string[] }
  | { type: 'at'; top: number }
  /** Where the active mark is in the page's window, for the box beside it; absent when none is. */
  | { type: 'anchor'; at?: PageCommentAnchor }
  /** A click on the page itself. */
  | { type: 'away' }
export type PageCommentAnchor = { left: number; top: number; bottom: number }

const MAX_WORDS = 300, MAX_START = 60, MAX_NEAR = 30
const HIDDEN = 'script, style, template, noscript'
const bare = (text: string) => text.replace(/\s+/g, '')
const tidy = (text: string) => text.replace(/\s+/g, ' ').trim()

type Words = { all: string; nodes: { node: Text; start: number }[] }

/** Every word on the page without its spaces, which differ between what is selected and what is written. */
function readWords(doc: Document): Words {
  const nodes: Words['nodes'] = []
  let all = ''
  const walker = doc.createTreeWalker(doc.body, 4 /* text */, { acceptNode: node => node.parentElement?.closest(HIDDEN) ? 2 : 1 })
  for (let node = walker.nextNode() as Text | null; node; node = walker.nextNode() as Text | null) {
    const text = bare(node.data)
    if (!text) continue
    nodes.push({ node, start: all.length })
    all += text
  }
  return { all, nodes }
}

/** The text node and offset of one character in the words. */
function pointAt(words: Words, index: number): { node: Text; offset: number } | null {
  let low = 0, high = words.nodes.length - 1
  while (low < high) {
    const middle = Math.ceil((low + high) / 2)
    if (words.nodes[middle].start <= index) low = middle
    else high = middle - 1
  }
  const found = words.nodes[low]
  if (!found) return null
  let left = index - found.start
  for (let offset = 0; offset < found.node.data.length; offset++) {
    if (/\s/.test(found.node.data[offset])) continue
    if (left-- === 0) return { node: found.node, offset }
  }
  return null
}

// A mockup can replace a panel in place. A child index alone is not
// identity, and matching a colon in a different tab is worse than no pin.
function scopeOf(element: Element): string | undefined {
  const parts: string[] = []
  for (let el: Element | null = element; el; el = el.parentElement) {
    const key = el.id || el.getAttribute('data-view') || el.getAttribute('data-section') || el.getAttribute('data-panel')
    if (key) parts.push(key.slice(0, 80))
    if (el.matches('section,article,[role="tabpanel"],[data-card],.card')) {
      const h = el.querySelector(':scope > :is(h1,h2,h3,h4,h5,h6,[role="heading"])')
      if (h && !h.closest(exclude)) parts.push(tidy(h.textContent ?? '').slice(0, 60))
    }
    const tab = Array.from(el.children).find(child => child.matches('[role="tablist"],.tabs'))?.querySelector('[aria-selected="true"],.on,.active')
    if (tab && !tab.closest(exclude)) parts.push((tab.getAttribute('data-tab') || tab.id || tidy(tab.textContent ?? '')).slice(0, 60))
    if (parts.length >= 5) break
  }
  return parts.join('/') || undefined
}

function inScope(element: Element, scope?: string): boolean {
  return !element.closest('[hidden],[aria-hidden="true"],[inert]') && (!scope || scopeOf(element) === scope)
}

function findWords(doc: Document, words: Words, text: string, before: string, scope?: string): Range | null {
  let best = -1, score = -1
  for (let at = words.all.indexOf(text); at >= 0; at = words.all.indexOf(text, at + 1)) {
    let same = 0
    while (same < before.length && words.all[at - 1 - same] === before[before.length - 1 - same]) same++
    if (text.length < 3 && (!before || same < Math.min(12, before.length))) continue
    const candidate = pointAt(words, at)?.node.parentElement
    if (!candidate || !inScope(candidate, scope)) continue
    if (same > score) { best = at; score = same }
  }
  if (best < 0) return null
  const start = pointAt(words, best), end = pointAt(words, best + text.length - 1)
  if (!start || !end) return null
  const range = doc.createRange()
  range.setStart(start.node, start.offset)
  range.setEnd(end.node, end.offset + 1)
  return range
}

/** Where a comment's part is in this version of the page; null when it is gone. */
export function findCommentPlace(doc: Document, place: CommentPlace, read: () => Words = () => readWords(doc)): Element | Range | null {
  if (place.words && place.text) {
    const range = findWords(doc, read(), place.text, place.words.before, place.scope)
    if (range) return range
    if (place.text.length < 3 && (place.words.before || !place.scope)) return null
  }
  const at = place.path.reduce<Element | null>((element, index) => element?.children[index] ?? null, doc.documentElement)
  const element = at && at.tagName.toLowerCase() === place.tag && inScope(at, place.scope) ? at : null
  if (place.words && place.text && place.text.length < 3 && !bare(element?.textContent ?? '').includes(place.text)) return null
  const starts = (candidate: Element, text: string) => bare(candidate.textContent ?? '').startsWith(text)
  if (!place.words && place.text) {
    if (element && starts(element, place.text)) return element
    const moved = Array.from(doc.body.querySelectorAll(place.tag)).find(candidate => starts(candidate, place.text!) && inScope(candidate, place.scope))
    if (moved) return moved
    if (place.point && (!element?.id || !place.scope)) return null
  }
  // Its words changed, which is what a comment usually asks for; the part after it moving up means it was removed.
  return element && !(place.after && starts(element, place.after)) ? element : null
}

// #8123: restore only explicit tab navigation, never an arbitrary button
// near the comment. A tab may mount its contents only after activation.
export function revealCommentPanel(doc: Document, place: CommentPlace) {
  const target = place.path.reduce<Element | null>((el, index) => el?.children[index] ?? null, doc.documentElement)
  const panel = target?.closest('[role="tabpanel"][id]')
  // Older scoped pins saved the active tab key with the panel, not a tab object.
  const candidates = Array.from(doc.querySelectorAll('button[data-tab]')).filter(button =>
    place.scope?.split('/').includes(button.getAttribute('data-tab')!) && button.closest('.tabs,[role="tablist"]'))
  const tab = place.tab ?? (panel && place.scope?.split('/').includes(panel.id)
    ? { attribute: 'aria-controls' as const, value: panel.id }
    : candidates.length === 1 ? { attribute: 'data-tab' as const, value: candidates[0].getAttribute('data-tab')! } : undefined)
  const current = readReportTabSelection(doc)
  if (tab && ['id', 'data-tab', 'aria-controls'].includes(tab.attribute) && tab.value &&
      (tab.attribute !== current?.attribute || tab.value !== current?.value)) {
    restoreReportTabSelection(doc, tab)
  }
}

export function expandCommentDetails(doc: Document, place: CommentPlace) {
  const at = findCommentPlace(doc, place)
  const element = at && ('startContainer' in at ? at.startContainer.parentElement : at)
  for (let parent = element?.closest('details'); parent; parent = parent.parentElement?.closest('details')) {
    parent.open = true
  }
}

function placeOf(doc: Document, element: Element): CommentPlace {
  const path: number[] = []
  for (let at = element; at !== doc.documentElement && at.parentElement; at = at.parentElement) path.unshift(Array.prototype.indexOf.call(at.parentElement.children, at))
  if (element === doc.body || element === doc.documentElement) return { path, tab: readReportTabSelection(doc) ?? undefined, scope: scopeOf(element), tag: element.localName }
  const rest = doc.createRange()
  rest.selectNodeContents(doc.body)
  rest.setStartAfter(element)
  return { path, tab: readReportTabSelection(doc) ?? undefined, scope: scopeOf(element), tag: element.tagName.toLowerCase(), after: bare(rest.toString()).slice(0, MAX_NEAR) || undefined }
}

export function elementCommentPlace(doc: Document, element: Element): CommentPlace {
  return { ...placeOf(doc, element), text: bare(element.textContent ?? '').slice(0, MAX_START) || undefined }
}

export function wordsCommentPlace(doc: Document, range: Range): CommentPlace | null {
  const common = range.commonAncestorContainer
  const element = common.nodeType === 1 ? common as Element : common.parentElement
  const text = bare(range.toString()).slice(0, MAX_WORDS)
  if (!element || !text || !doc.body.contains(element)) return null
  const before = doc.createRange()
  before.selectNodeContents(doc.body)
  before.setEnd(range.startContainer, range.startOffset)
  return { ...placeOf(doc, element), text, words: { before: bare(before.toString()).slice(-MAX_NEAR) } }
}

// Its own colours: a page may define the app's colour names its own way.
const STYLE = `
:host{--pen:42 94% 54%;--pop:0 0% 100%;--ink:220 10% 14%}
:host(.dark){--pop:225 9% 16%;--ink:220 14% 94%}
.box,.hover{position:absolute;border-radius:3px;pointer-events:none}
.box{background:hsl(var(--pen)/.17);border-bottom:2px solid hsl(var(--pen)/.75);border-radius:3px 3px 0 0}
.box.part{background:hsl(var(--pen)/.09);border:0;border-radius:5px;box-shadow:0 0 0 1.5px hsl(var(--pen)/.6)}
.box.active{background:hsl(var(--pen)/.26);border-color:hsl(var(--pen))}
.box.part.active{background:hsl(var(--pen)/.14);box-shadow:0 0 0 2px hsl(var(--pen))}
.hover{outline:2px solid hsl(var(--pen));outline-offset:2px}
button{all:unset;box-sizing:border-box;pointer-events:auto;cursor:pointer;font:600 13px/1 system-ui,-apple-system,sans-serif}
button:focus-visible{outline:2px solid hsl(var(--pen));outline-offset:2px}
svg{flex:none}
.pin{position:absolute;display:grid;place-items:center;width:26px;height:26px;border-radius:13px 13px 13px 4px;background:hsl(var(--pen));color:hsl(40 80% 10%);font-size:12px;font-weight:700;box-shadow:0 0 0 2px hsl(var(--pop)),0 3px 10px rgb(0 0 0/.28);transition:transform .16s cubic-bezier(.2,.9,.3,1.15)}
.pin:hover,.pin.active{transform:translateY(-2px) scale(1.08)}
.pin.answered{background:hsl(150 50% 38%);color:#fff}
.pin.sent::after{content:"";position:absolute;inset:-4px;border:2px solid hsl(var(--pen));border-radius:inherit;animation:ring 1.4s ease-out infinite}
.pin.still{pointer-events:none}
.bar{position:absolute;display:flex;align-items:center;padding:4px;border-radius:12px;background:hsl(var(--pop));color:hsl(var(--ink));pointer-events:auto;box-shadow:0 0 0 1px hsl(var(--ink)/.14),0 2px 6px rgb(0 0 0/.14),0 14px 40px rgb(0 0 0/.28);transform-origin:50% 120%;animation:pop .18s cubic-bezier(.2,.9,.3,1.15)}
.bar[hidden],.bar [hidden]{display:none}
.bar button{display:inline-flex;align-items:center;gap:7px;height:32px;padding:0 11px 0 9px;border-radius:8px;font-weight:500;white-space:nowrap}
.bar button:hover{background:hsl(var(--ink)/.1)}
.bar svg{color:hsl(var(--pen))}
.bar i{width:1px;height:18px;margin:0 3px;background:hsl(var(--ink)/.14)}
@keyframes pop{from{opacity:0;transform:translateY(6px) scale(.95)}}
@keyframes ring{to{inset:-11px;opacity:0}}
@media(prefers-reduced-motion:reduce){*,*::after{animation:none!important;transition:none!important}}
`
const icon = (paths: string, size: number) => `<svg width="${size}" height="${size}" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">${paths}</svg>`
const BAR = `<button type="button">${icon('<path d="M21 12a8 8 0 0 1-8 8H4l2.2-3A8 8 0 1 1 21 12Z"/><path d="M13 9v6M10 12h6"/>', 16)}Comment</button><i></i><button type="button">${icon('<rect x="9" y="2" width="6" height="12" rx="3"/><path d="M5 11a7 7 0 0 0 14 0M12 18v4"/>', 16)}Speak</button>`
const CHECK = icon('<path d="m5 12.5 4.5 4.5L19 7.5"/>', 15)

/** The page's own background is dark, whatever the app's theme is. */
function darkPage(doc: Document, win: Window): boolean {
  for (const element of [doc.body, doc.documentElement]) {
    const [red, green, blue, alpha = 1] = win.getComputedStyle(element).backgroundColor.match(/[\d.]+/g)?.map(Number) ?? []
    if (blue !== undefined && alpha > 0.5) return 0.3 * red + 0.59 * green + 0.11 * blue < 128
  }
  return doc.documentElement.classList.contains('dark')
}

export function installPageComments(doc: Document, notify: (event: PageCommentEvent) => void): (next: PageComments | undefined) => void {
  const win = doc.defaultView as Window & typeof globalThis
  let state: PageComments | undefined
  let found = new Map<string, Element | Range | null>()
  let hovered: Element | null = null
  let missing = ''
  let revealed: number | undefined
  let anchored = ''
  let frame = 0, stale = false
  // Fixed to the window, so the marks never change the page's size.
  const host = doc.createElement('div')
  host.setAttribute('data-aw-comments', '')
  host.style.cssText = 'all:initial;position:fixed;inset:0;overflow:clip;pointer-events:none;z-index:2147483646'
  const root = host.attachShadow({ mode: 'open' })
  const style = doc.createElement('style')
  style.textContent = STYLE
  const layer = doc.createElement('div')
  // What the selected words offer, above them.
  const bar = doc.createElement('div')
  bar.className = 'bar'
  bar.hidden = true
  bar.innerHTML = BAR
  const [comment, line, speak] = Array.from(bar.children) as HTMLElement[]
  root.append(style, layer, bar)
  const cursor = doc.createElement('style')
  cursor.textContent = '*{cursor:crosshair!important}'

  const box = (rect: DOMRect, className: string) => {
    const element = doc.createElement('div')
    element.className = className
    Object.assign(element.style, { left: `${rect.left}px`, top: `${rect.top}px`, width: `${rect.width}px`, height: `${rect.height}px` })
    layer.append(element)
  }
  const locate = () => {
    let words: Words | undefined
    found = new Map(state?.marks.map(mark => [mark.id, findCommentPlace(doc, mark.place, () => words ??= readWords(doc))]))
    const ids = [...found].filter(([, at]) => !at).map(([id]) => id)
    if (missing !== ids.join()) { missing = ids.join(); notify({ type: 'missing', ids }) }
  }
  const pointAt = (rect: DOMRect, point: NonNullable<CommentPlace['point']>) =>
    new win.DOMRect(rect.left + rect.width * point.u - 5, rect.top + rect.height * point.v - 5, 10, 10)
  const draw = () => {
    layer.replaceChildren()
    host.classList.toggle('dark', darkPage(doc, win))
    let anchor: PageCommentAnchor | undefined
    const used = new Map<string, number>()
    for (const mark of state?.marks ?? []) {
      const at = found.get(mark.id)
      if (!at) continue
      const node = at instanceof win.Element ? at : at.startContainer.parentElement
      if (!node || node.checkVisibility?.({ checkVisibilityCSS: true, checkOpacity: true }) === false) continue
      const rects = (at instanceof win.Range ? Array.from(at.getClientRects()) : [at.getBoundingClientRect()]).filter(rect => rect.width > 0 && rect.height > 0)
      if (!rects.length) continue
      if (mark.place.point) rects[0] = pointAt(rects[0], mark.place.point)
      for (const rect of rects.slice(0, 40)) box(rect, `box${at instanceof win.Range ? '' : ' part'}${mark.active ? ' active' : ''}`)
      if (mark.active) anchor = { left: rects[0].left, top: rects[0].top, bottom: rects[rects.length - 1].bottom }
      if (!mark.pin) continue
      const last = rects[0], key = `${Math.round(last.right)},${Math.round(last.top)}`
      const beside = used.get(key) ?? 0
      used.set(key, beside + 1)
      const pin = doc.createElement('button')
      pin.type = 'button'
      pin.className = `pin ${mark.state}${mark.active ? ' active' : ''}${state?.picking ? ' still' : ''}`
      if (mark.state === 'answered') pin.innerHTML = CHECK
      else pin.textContent = mark.pin
      pin.setAttribute('aria-label', mark.state === 'answered' ? 'Comment, answered' : 'Comment')
      pin.style.left = `${Math.max(2, Math.min(last.right + beside * 30, doc.documentElement.clientWidth - 32))}px`
      pin.style.top = `${Math.max(2, last.top - 18)}px`
      pin.addEventListener('click', () => notify({ type: 'open', id: mark.id }))
      layer.append(pin)
    }
    if (hovered && state?.picking) box(hovered.getBoundingClientRect(), 'hover')
    const now = JSON.stringify(anchor ?? null)
    if (now !== anchored) { anchored = now; notify({ type: 'anchor', at: anchor }) }
  }
  const redraw = (changed = false) => {
    if (!state) return
    stale ||= changed
    frame ||= win.requestAnimationFrame(() => {
      frame = 0
      if (stale) { stale = false; locate() }
      draw()
    })
  }
  const selected = () => {
    const selection = doc.getSelection()
    if (!state || state.picking || !selection || selection.isCollapsed || !selection.rangeCount) return null
    const range = selection.getRangeAt(0)
    return bare(range.toString()) && doc.body.contains(range.commonAncestorContainer) ? range : null
  }
  const showBar = () => {
    const rects = Array.from(selected()?.getClientRects() ?? []).filter(rect => rect.width > 1 && rect.height > 1)
    bar.hidden = !rects.length
    if (!rects.length) return
    line.hidden = speak.hidden = !state?.voice
    const first = rects.reduce((top, rect) => rect.top < top.top ? rect : top), above = first.top - bar.offsetHeight - 10
    bar.style.left = `${Math.max(8, Math.min(first.left + first.width / 2 - bar.offsetWidth / 2, doc.documentElement.clientWidth - bar.offsetWidth - 8))}px`
    bar.style.top = `${above >= 4 ? above : Math.min(Math.max(...rects.map(rect => rect.bottom)) + 10, win.innerHeight - bar.offsetHeight - 8)}px`
  }
  showBar()
  // The words stay selected while the bar is pressed.
  bar.addEventListener('pointerdown', event => event.preventDefault())
  bar.addEventListener('mousedown', event => event.preventDefault())
  let pickingID = 0
  const capture = async (element: Element, place: CommentPlace, x: number, y: number, quote: string, speak = false) => {
    const id = ++pickingID
    if (element.closest(exclude) || element.querySelector(exclude)) {
      delete place.text
      delete place.words
      quote = ''
    }
    if (doc.body.querySelector('[data-private],[data-theme-message-body],[data-theme-message-role],[contenteditable],textarea')) {
      delete place.after
      if (place.words) place.words.before = ''
    }
    try {
      place.location = pinContext(element, x, y)
      place.preview = await Promise.race([markedCrop(doc, x, y), new Promise<undefined>(resolve => win.setTimeout(() => resolve(undefined), 900))])
    } catch { /* Text and position still travel when pixels are unavailable. */ }
    if (id !== pickingID || !state) return
    notify({ type: 'picked', place, quote: /[\p{L}\p{N}]/u.test(quote) ? quote : place.location?.context.slice(0, 240) || quote, speak })
  }
  const pick = (aloud: boolean) => {
    const range = selected()
    const place = range && wordsCommentPlace(doc, range)
    if (!range || !place) return
    const quote = tidy(doc.getSelection()?.toString() ?? '')
    const rect = range.getClientRects()[0] ?? range.getBoundingClientRect()
    const node = range.startContainer
    const element = node instanceof win.Element ? node : node.parentElement ?? doc.body
    doc.getSelection()?.removeAllRanges()
    void capture(element, place, rect.left + rect.width / 2, rect.top + rect.height / 2, quote.slice(0, MAX_WORDS), aloud)
  }
  comment.addEventListener('click', () => pick(false))
  speak.addEventListener('click', () => pick(true))
  doc.addEventListener('selectionchange', () => showBar())

  const part = (event: Event) => {
    const element = event.target
    return element instanceof win.Element && element !== doc.documentElement && element !== doc.body && element !== host ? element : null
  }
  win.addEventListener('pointermove', event => {
    if (!state?.picking) return
    const element = part(event)
    if (element !== hovered) { hovered = element; redraw() }
  }, true)
  for (const type of ['pointerdown', 'mousedown', 'pointerup', 'mouseup', 'click', 'auxclick']) win.addEventListener(type, event => {
    if (!state?.picking) return
    event.preventDefault()
    event.stopImmediatePropagation()
    if (type !== 'click') return
    const element = part(event) ?? doc.documentElement
    const { clientX: x, clientY: y } = event as MouseEvent
    const r = element.getBoundingClientRect()
    const place = element === doc.documentElement ? placeOf(doc, element) : elementCommentPlace(doc, element)
    place.point = { u: (x - r.left) / (r.width || 1), v: (y - r.top) / (r.height || 1) }
    const control = element.closest('button,a,label,[role="button"]')
    const words = control && !control.querySelector(exclude) ? control.textContent : ''
    void capture(element, place, x, y, tidy(words || element.getAttribute('alt') || element.getAttribute('aria-label') || '').slice(0, 200))
  }, true)
  win.addEventListener('click', event => {
    if (!restoring && state && !state.picking && event.target !== host && !selected() && state.marks.some(mark => mark.active)) notify({ type: 'away' })
  })
  win.addEventListener('keydown', event => { if (state?.picking && event.key === 'Escape') { ++pickingID; event.preventDefault(); notify({ type: 'cancel' }) } }, true)
  win.addEventListener('scroll', () => { redraw(); showBar() }, { capture: true, passive: true })
  win.addEventListener('resize', () => redraw())
  doc.addEventListener('load', () => redraw(), true)
  doc.addEventListener('transitionend', () => redraw(), true)
  doc.addEventListener('toggle', () => redraw(), true)
  let watching = false

  let restoring = false
  return next => {
    state = next
    if (!state) { host.remove(); cursor.remove(); return }
    if (!host.isConnected) doc.documentElement.append(host)
    if (!watching) {
      watching = true
      new ResizeObserver(() => redraw()).observe(doc.documentElement)
      new MutationObserver(records => redraw(records.some(record => record.attributeName !== 'style'))).observe(doc.body, { childList: true, subtree: true, characterData: true, attributes: true, attributeFilter: ['class', 'style', 'hidden', 'open', 'aria-selected', 'aria-hidden', 'inert', 'data-view', 'data-section', 'data-panel'] })
    }
    if (state.picking) doc.head.append(cursor)
    else { cursor.remove(); hovered = null }
    showBar()
    locate()
    draw()
    if (state.reveal && state.reveal.token !== revealed) {
      revealed = state.reveal.token
      const { id, token } = state.reveal
      const place = state.marks.find(mark => mark.id === id && mark.active)?.place
      if (!place) return
      restoring = true
      try { revealCommentPanel(doc, place) } finally { restoring = false }
      let attempts = 0
      const jump = () => {
        if (state?.reveal?.token !== token || !state.marks.some(mark => mark.id === id && mark.active)) return
        expandCommentDetails(doc, place)
        locate()
        const at = found.get(id)
        const element = at instanceof win.Element ? at : at?.startContainer.parentElement
        if (!at || !element || !at.getClientRects().length || element.checkVisibility?.({ checkVisibilityCSS: true }) === false) {
          if (++attempts < 8) win.setTimeout(jump, 75)
          else console.info('[ARTIFACT_COMMENTS] event=jump id=%s reason=not_visible', id)
          return
        }
        element.scrollIntoView({ block: 'center', behavior: 'instant' })
        const point = place.point
        if (point) win.scrollBy({ top: pointAt(at.getBoundingClientRect(), point).top - win.innerHeight / 2, behavior: 'instant' })
        notify({ type: 'at', top: point ? pointAt(at.getBoundingClientRect(), point).top : at.getBoundingClientRect().top })
        console.info('[ARTIFACT_COMMENTS] event=jump id=%s visible=true', id)
        redraw()
      }
      win.requestAnimationFrame(jump)
    }
  }
}

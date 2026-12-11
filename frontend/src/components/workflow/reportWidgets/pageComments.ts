// Runs inside an Artifact: marks the parts people commented on, and lets them choose a part to comment on (#7168).
// It works on any page, with nothing needed in it.

/** A part of the page: where it is, and enough of its words to find it again in a later version. */
export type CommentPlace = {
  /** Child positions from <html>. */
  path: number[]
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
  /** number 0 is the comment being written: marked, without a pin. */
  marks: { id: string; number: number; place: CommentPlace; done: boolean; active: boolean }[]
  reveal?: { id: string; token: number }
}
export type PageCommentEvent =
  | { type: 'picked'; place?: CommentPlace; quote: string }
  | { type: 'open'; id: string }
  | { type: 'cancel' }
  | { type: 'missing'; ids: string[] }
  | { type: 'at'; top: number }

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

function findWords(doc: Document, words: Words, text: string, before: string): Range | null {
  let best = -1, score = -1
  for (let at = words.all.indexOf(text); at >= 0; at = words.all.indexOf(text, at + 1)) {
    let same = 0
    while (same < before.length && words.all[at - 1 - same] === before[before.length - 1 - same]) same++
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
    const range = findWords(doc, read(), place.text, place.words.before)
    if (range) return range
  }
  const at = place.path.reduce<Element | null>((element, index) => element?.children[index] ?? null, doc.documentElement)
  const element = at?.tagName.toLowerCase() === place.tag ? at : null
  const starts = (candidate: Element, text: string) => bare(candidate.textContent ?? '').startsWith(text)
  if (!place.words && place.text) {
    if (element && starts(element, place.text)) return element
    const moved = Array.from(doc.body.querySelectorAll(place.tag)).find(candidate => starts(candidate, place.text!))
    if (moved) return moved
  }
  // Its words changed, which is what a comment usually asks for; the part after it moving up means it was removed.
  return element && !(place.after && starts(element, place.after)) ? element : null
}

function placeOf(doc: Document, element: Element): CommentPlace {
  const path: number[] = []
  for (let at = element; at !== doc.documentElement && at.parentElement; at = at.parentElement) path.unshift(Array.prototype.indexOf.call(at.parentElement.children, at))
  const rest = doc.createRange()
  rest.selectNodeContents(doc.body)
  rest.setStartAfter(element)
  return { path, tag: element.tagName.toLowerCase(), after: bare(rest.toString()).slice(0, MAX_NEAR) || undefined }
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

const STYLE = `
.box,.hover{position:absolute;border-radius:3px;pointer-events:none}
.box{background:hsl(var(--primary,16 52% 50%)/.18)}
.box.active,.hover{outline:2px solid hsl(var(--primary,16 52% 50%));outline-offset:2px}
button{all:unset;position:absolute;box-sizing:border-box;pointer-events:auto;cursor:pointer;background:hsl(var(--primary,16 52% 50%));color:hsl(var(--primary-foreground,45 30% 98%));font:700 11px/18px system-ui,sans-serif;text-align:center}
button:focus-visible{outline:2px solid hsl(var(--foreground,40 8% 12%));outline-offset:2px}
.pin{min-width:22px;height:22px;padding:0 6px;border-radius:11px 11px 11px 3px;border:2px solid hsl(var(--background,48 33% 97%))}
.pin.done{background:hsl(var(--muted-foreground,40 6% 38%));color:hsl(var(--background,48 33% 97%))}
.pin.still{pointer-events:none}
.float{height:32px;padding:0 12px;border-radius:6px;font:500 13px/32px system-ui,sans-serif;box-shadow:0 4px 14px rgb(0 0 0/.2)}
`

export function installPageComments(doc: Document, notify: (event: PageCommentEvent) => void): (next: PageComments | undefined) => void {
  const win = doc.defaultView as Window & typeof globalThis
  let state: PageComments | undefined
  let found = new Map<string, Element | Range | null>()
  let hovered: Element | null = null
  let missing = ''
  let revealed: number | undefined
  let frame = 0, stale = false
  // Fixed to the window, so the marks never change the page's size.
  const host = doc.createElement('div')
  host.setAttribute('data-aw-comments', '')
  host.style.cssText = 'all:initial;position:fixed;inset:0;overflow:clip;pointer-events:none;z-index:2147483646'
  const root = host.attachShadow({ mode: 'open' })
  const style = doc.createElement('style')
  style.textContent = STYLE
  const layer = doc.createElement('div')
  const float = doc.createElement('button')
  float.className = 'float'
  float.type = 'button'
  float.textContent = 'Comment'
  float.hidden = true
  root.append(style, layer, float)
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
  const draw = () => {
    layer.replaceChildren()
    const used = new Map<string, number>()
    for (const mark of state?.marks ?? []) {
      const at = found.get(mark.id)
      if (!at) continue
      const rects = (at instanceof win.Range ? Array.from(at.getClientRects()) : [at.getBoundingClientRect()]).filter(rect => rect.width > 0 && rect.height > 0)
      if (!rects.length) continue
      for (const rect of rects.slice(0, 40)) box(rect, mark.active ? 'box active' : 'box')
      if (!mark.number) continue
      const last = rects[0], key = `${Math.round(last.right)},${Math.round(last.top)}`
      const beside = used.get(key) ?? 0
      used.set(key, beside + 1)
      const pin = doc.createElement('button')
      pin.type = 'button'
      pin.className = `pin${mark.done ? ' done' : ''}${state?.picking ? ' still' : ''}`
      pin.textContent = String(mark.number)
      pin.setAttribute('aria-label', `Comment ${mark.number}`)
      pin.style.left = `${Math.max(0, Math.min(last.right - 2 + beside * 24, doc.documentElement.clientWidth - 26))}px`
      pin.style.top = `${Math.max(0, last.top - 16)}px`
      pin.addEventListener('click', () => notify({ type: 'open', id: mark.id }))
      layer.append(pin)
    }
    if (hovered && state?.picking) box(hovered.getBoundingClientRect(), 'hover')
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
  const showFloat = () => {
    const rects = Array.from(selected()?.getClientRects() ?? [])
    const last = rects[rects.length - 1]
    float.hidden = !last
    float.style.display = last ? '' : 'none'
    if (!last) return
    float.style.left = `${Math.max(8, Math.min(last.left, doc.documentElement.clientWidth - 100))}px`
    float.style.top = `${Math.min(last.bottom + 8, win.innerHeight - 40)}px`
  }
  showFloat()
  float.addEventListener('pointerdown', event => event.preventDefault())
  float.addEventListener('mousedown', event => event.preventDefault())
  float.addEventListener('click', () => {
    const range = selected()
    const place = range && wordsCommentPlace(doc, range)
    if (!range || !place) return
    const quote = tidy(doc.getSelection()?.toString() ?? '')
    doc.getSelection()?.removeAllRanges()
    notify({ type: 'picked', place, quote: quote.slice(0, MAX_WORDS) })
  })
  doc.addEventListener('selectionchange', () => showFloat())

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
    const element = part(event)
    if (!element) { notify({ type: 'picked', quote: '' }); return }
    const words = element instanceof win.HTMLElement ? element.innerText : element.textContent
    notify({ type: 'picked', place: elementCommentPlace(doc, element), quote: tidy(words || element.getAttribute('alt') || element.getAttribute('aria-label') || '').slice(0, 200) })
  }, true)
  win.addEventListener('keydown', event => { if (state?.picking && event.key === 'Escape') { event.preventDefault(); notify({ type: 'cancel' }) } }, true)
  win.addEventListener('scroll', () => { redraw(); showFloat() }, { capture: true, passive: true })
  win.addEventListener('resize', () => redraw())
  doc.addEventListener('load', () => redraw(), true)
  doc.addEventListener('transitionend', () => redraw(), true)
  doc.addEventListener('toggle', () => redraw(), true)
  let watching = false

  let opened = false
  return next => {
    // A version that opens later does not jump back to a part shown earlier.
    if (!opened) { opened = true; revealed = next?.reveal?.token }
    state = next
    if (!state) { host.remove(); cursor.remove(); return }
    if (!host.isConnected) doc.documentElement.append(host)
    if (!watching) {
      watching = true
      new ResizeObserver(() => redraw()).observe(doc.documentElement)
      new MutationObserver(records => redraw(records.some(record => record.type !== 'attributes'))).observe(doc.body, { childList: true, subtree: true, characterData: true, attributes: true, attributeFilter: ['class', 'style', 'hidden', 'open'] })
    }
    if (state.picking) doc.head.append(cursor)
    else { cursor.remove(); hovered = null }
    showFloat()
    locate()
    draw()
    if (state.reveal && state.reveal.token !== revealed) {
      revealed = state.reveal.token
      const at = found.get(state.reveal.id)
      if (!at) return
      const element = at instanceof win.Element ? at : at.startContainer.parentElement
      element?.scrollIntoView({ block: 'center' })
      notify({ type: 'at', top: at.getBoundingClientRect().top })
      redraw()
    }
  }
}

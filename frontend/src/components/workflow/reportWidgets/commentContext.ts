// This code runs inside the opaque Artifact. Never capture the browser, the chat
// containing the Artifact, nested frames, form contents or comment overlays.
export const exclude = 'script,style,template,noscript,iframe,object,embed,input,textarea,select,[contenteditable],[data-private],[data-aw-comments],[data-theme-message-body],[data-theme-message-role],[hidden]'
const card = 'article,li,tr,section,aside,[role="group"],[role="listitem"],[data-card],[class*="card" i]'
const heading = 'h1,h2,h3,h4,h5,h6,[role="heading"]'
const clean = (s: string) => s.replace(/\s+/g, ' ').trim()
const meaningful = (s: string) => /[\p{L}\p{N}]/u.test(s)

function visibleText(el: Element) {
  const doc = el.ownerDocument
  const words: string[] = []
  const walker = doc.createTreeWalker(el, 4)
  for (let n = walker.nextNode(); n && words.length < 80; n = walker.nextNode()) {
    const parent = n.parentElement
    if (!parent || parent.closest(exclude) || !n.textContent?.trim()) continue
    const style = doc.defaultView!.getComputedStyle(parent)
    if (style.display === 'none' || style.visibility && style.visibility !== 'visible' || style.opacity === '0' ||
        !parent.getClientRects().length) continue
    words.push(clean(n.textContent).slice(0, 350))
  }
  return words.join(' ').slice(0, 450)
}

export function pinContext(target: Element, x: number, y: number) {
  const doc = target.ownerDocument
  const win = doc.defaultView!
  const nearby = Array.from(doc.querySelectorAll(heading + ',button,a,[role="button"],label,p,' + card))
    .map(el => {
      const r = el.getBoundingClientRect()
      return { el, distance: Math.hypot(Math.max(r.left-x, x-r.right, 0), Math.max(r.top-y, y-r.bottom, 0)) }
    }).filter(({ el, distance }) => distance < 235 && !el.closest(exclude) && el.getClientRects().length)
    .sort((a,b) => a.distance - b.distance)
  const isPage = target === doc.body || target === doc.documentElement
  const focus = isPage || target.closest(exclude) ? nearby[0]?.el : target
  let group = focus?.closest(card)
  let text = group && group !== doc.body ? visibleText(group) : ''
  if (!meaningful(text)) {
    for (group = focus?.parentElement; group && group !== doc.body; group = group.parentElement) {
      text = visibleText(group)
      if (meaningful(text) && text.length >= 10) break
    }
  }
  if (!meaningful(text) && focus) text = visibleText(focus)
  const labels: string[] = []
  for (const { el } of nearby.slice(0, 20)) {
    const label = visibleText(el) || clean(el.getAttribute('aria-label') || '')
    if (meaningful(label) && !text.includes(label) && !labels.includes(label) && label.length <= 100) labels.push(label)
    if (labels.length === 5) break
  }
  const title = nearby.find(({el}) => el.matches(heading))?.el
  const section = title && visibleText(title).slice(0, 100)
  const context = [...new Set([section, text, ...labels].filter(Boolean))].join(' · ').slice(0, 650)
  return { context, x: Math.round(x + win.scrollX), y: Math.round(y + win.scrollY), width: win.innerWidth, height: win.innerHeight }
}

// Render only the small region around the pin. Rasterize a self-contained
// SVG, not a second active page (no scripts, URLs, credentials or permissions).
export async function markedCrop(doc: Document, x: number, y: number): Promise<string | undefined> {
  const win = doc.defaultView!
  const w = Math.min(480, win.innerWidth), h = Math.min(260, win.innerHeight)
  if (!w || !h) return
  const left = Math.max(0, Math.min(x-w/2, win.innerWidth-w))
  const top = Math.max(0, Math.min(y-h/2, win.innerHeight-h))
  const canvas = doc.createElement('canvas')
  canvas.width = w; canvas.height = h
  const ctx = canvas.getContext('2d')
  if (!ctx || doc.body.getElementsByTagName('*').length > 3000) return
  const copy = (element: Element): Element | null => {
    if (element.matches(exclude)) return null
    const css = win.getComputedStyle(element)
    if (css.display === 'none') return null
    const node: Element = element.namespaceURI === 'http://www.w3.org/2000/svg'
      ? doc.createElementNS(element.namespaceURI, element.localName)
      : doc.createElement('div')
    if (node.namespaceURI === 'http://www.w3.org/2000/svg') {
      for (const a of Array.from(element.attributes)) {
        if (/^(d|viewBox|x|y|cx|cy|r|rx|ry|points|x1|x2|y1|y2|width|height|transform)$/.test(a.name)) node.setAttribute(a.name, a.value)
      }
    }
    const rules: string[] = []
    const bounds = element.getBoundingClientRect()
    // Preserve layout of off-crop leaves without cloning their pixels or text.
    const outside = bounds.right < left || bounds.left > left+w || bounds.bottom < top || bounds.top > top+h
    if (outside && !element.childElementCount && css.display !== 'inline') {
      node.setAttribute('style', 'visibility:hidden;display:'+css.display+';width:'+bounds.width+'px;height:'+bounds.height+'px;margin:'+css.margin+';position:'+css.position)
      return node
    }
    for (let i=0; i<css.length; i++) {
      const key = css.item(i)
      if (key.startsWith('--') || key.startsWith('-') || /^(animation|transition|cursor|content)/.test(key)) continue
      const value = css.getPropertyValue(key)
      if (!/url\(|image-set\(/i.test(value)) rules.push(key + ':' + value)
    }
    if (element instanceof HTMLCanvasElement || element instanceof HTMLImageElement) {
      try {
        const image = doc.createElement('canvas')
        image.width = Math.min(480, element.width); image.height = Math.min(260, element.height)
        image.getContext('2d')?.drawImage(element, 0, 0, image.width, image.height)
        rules.push('background-size:100% 100%', 'background-image:url(' + image.toDataURL() + ')')
      } catch { /* Cross-origin pixels stay out. */ }
    }
    node.setAttribute('style', rules.join(';'))
    for (const child of Array.from(element.childNodes)) {
      if (child.nodeType === 3) node.append(doc.createTextNode(child.textContent || ''))
      else if (child instanceof Element) {
        const part = copy(child)
        if (part) node.append(part)
      }
    }
    return node
  }
  const body = copy(doc.body)
  if (!body) return
  const wrapper = doc.createElement('div')
  wrapper.style.cssText = 'width:' + win.innerWidth + 'px;height:' + win.innerHeight + 'px;display:flow-root'
  wrapper.append(body)
  const content = new XMLSerializer().serializeToString(wrapper)
  const svg = '<svg xmlns="http://www.w3.org/2000/svg" width="'+w+'" height="'+h+'"><foreignObject x="'+(-left-win.scrollX)+'" y="'+(-top-win.scrollY)+'" width="'+doc.documentElement.scrollWidth+'" height="'+doc.documentElement.scrollHeight+'">'+content+'</foreignObject></svg>'
  const img = new Image()
  img.src = 'data:image/svg+xml;charset=utf-8,' + encodeURIComponent(svg)
  await img.decode()
  ctx.fillStyle = '#fff'; ctx.fillRect(0,0,w,h)
  ctx.fillStyle = win.getComputedStyle(doc.documentElement).backgroundColor; ctx.fillRect(0,0,w,h)
  ctx.drawImage(img,0,0)
  ctx.beginPath(); ctx.arc(x-left,y-top,8,0,2*Math.PI)
  ctx.lineWidth = 5; ctx.strokeStyle = '#fff'; ctx.stroke()
  ctx.lineWidth = 3; ctx.strokeStyle = '#dc2626'; ctx.stroke()
  for (const quality of [0.82,0.58,0.35]) {
    const jpeg = canvas.toDataURL('image/jpeg', quality).split(',')[1]
    if (jpeg && jpeg.length <= 40000) return jpeg
  }
}

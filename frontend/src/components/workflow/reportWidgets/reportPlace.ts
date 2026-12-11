// Runs inside a dashboard page: where the person is in it, so a newly saved version can take over without moving
// them or losing what they are doing (#7153).

/** Each scrolled element, as child positions from <html>; an empty path is the page itself. */
export type ReportScroll = { path: number[]; top: number }[]

const MAX_SCROLLED = 8
const IN_USE_MS = 10_000
const RESTORE_MS = 4_000

export function readReportScroll(doc: Document): ReportScroll {
  const found: ReportScroll = []
  const top = doc.scrollingElement?.scrollTop ?? 0
  if (top > 0) found.push({ path: [], top })
  for (const element of Array.from(doc.body?.querySelectorAll('*') ?? [])) {
    if (found.length >= MAX_SCROLLED) break
    if (element.scrollTop <= 0) continue
    const path: number[] = []
    for (let at: Element = element; at !== doc.documentElement && at.parentElement; at = at.parentElement) {
      path.unshift(Array.prototype.indexOf.call(at.parentElement.children, at))
    }
    found.push({ path, top: element.scrollTop })
  }
  return found
}

/** Call as the page grows; it stops once every place is reached, the person moves, or the page has had long enough. */
export function reportScrollRestorer(doc: Document, places: ReportScroll): () => void {
  let left = places
  let until = 0
  const stop = () => { left = [] }
  for (const type of ['wheel', 'touchstart', 'pointerdown', 'keydown']) doc.addEventListener(type, stop, { once: true, capture: true, passive: true })
  return () => {
    if (!left.length) return
    until ||= Date.now() + RESTORE_MS
    if (Date.now() > until) { left = []; return }
    left = left.filter(({ path, top }) => {
      const element = path.reduce<Element | null>((at, index) => at?.children[index] ?? null, doc.documentElement)
      const target = path.length ? element : doc.scrollingElement
      if (!target) return true
      target.scrollTop = top
      return Math.abs(target.scrollTop - top) > 1
    })
  }
}

/** Whether replacing the page now would interrupt someone: they typed or chose something in it, are clicking in it, or
 * something is playing. */
export function trackReportUse(doc: Document, motionPlaying: () => boolean): () => boolean {
  let touched = 0
  let edited = false
  const touch = (event: Event) => { if (event.isTrusted) touched = Date.now() }
  doc.addEventListener('pointerdown', touch, true)
  doc.addEventListener('keydown', touch, true)
  for (const type of ['input', 'change']) doc.addEventListener(type, event => { if (event.isTrusted) edited = true }, true)
  return () => edited || Date.now() - touched < IN_USE_MS || motionPlaying()
    || Array.from(doc.querySelectorAll<HTMLMediaElement>('video, audio')).some(media => !media.paused && !media.ended && !(media.muted && media.loop))
}

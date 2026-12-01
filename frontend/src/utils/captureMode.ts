/**
 * Screenshot / capture mode (`?capture=1`).
 *
 * Designed for automated ad, documentation, and QA captures:
 * - Shows only the currently open project in the sidebar (no other/client projects)
 * - Masks email addresses (`••••@••••`) across rendered text and accessible labels
 * - Disables CSS animations, transitions, and blinking carets via `[data-capture-mode="true"]`
 * - Hides retry/error lines older than the last assistant reply in chat transcripts
 */

export const CAPTURE_MASKED_EMAIL = '••••@••••'

const EMAIL_PATTERN = /[A-Za-z0-9._%+-]+@[A-Za-z0-9.-]+\.[A-Za-z]{2,}/g

let stickyCaptureMode: boolean | null = null

export function readCaptureQueryParam(search?: string): boolean | null {
  const raw = search ?? (typeof window !== 'undefined' ? window.location.search : '')
  if (!raw) return null
  const params = new URLSearchParams(raw)
  const value = params.get('capture')
  if (value === null) return null
  const normalized = value.trim().toLowerCase()
  if (normalized === '1' || normalized === 'true' || normalized === 'yes') return true
  if (normalized === '0' || normalized === 'false' || normalized === 'no') return false
  return null
}

export function isCaptureMode(): boolean {
  const fromUrl = readCaptureQueryParam()
  if (fromUrl !== null) {
    stickyCaptureMode = fromUrl
    return fromUrl
  }
  return stickyCaptureMode === true
}

export function resetCaptureModeForTest(): void {
  stickyCaptureMode = null
}

export function maskCaptureEmails(text: string): string {
  if (!text || !text.includes('@')) return text
  return text.replace(EMAIL_PATTERN, CAPTURE_MASKED_EMAIL)
}

const SKIP_TAGS = new Set(['SCRIPT', 'STYLE', 'NOSCRIPT', 'TEXTAREA', 'INPUT'])
const MASKED_ATTRS = ['title', 'aria-label', 'placeholder'] as const

function maskTextNode(node: Text): void {
  const value = node.nodeValue
  if (!value || !value.includes('@')) return
  const masked = maskCaptureEmails(value)
  if (masked !== value) node.nodeValue = masked
}

function maskElementAttributes(el: Element): void {
  for (const attr of MASKED_ATTRS) {
    const value = el.getAttribute(attr)
    if (!value || !value.includes('@')) continue
    const masked = maskCaptureEmails(value)
    if (masked !== value) el.setAttribute(attr, masked)
  }
}

export function maskCaptureEmailsInNode(root: Node): void {
  if (root.nodeType === Node.TEXT_NODE) {
    const parentTag = root.parentElement?.tagName
    if (!parentTag || !SKIP_TAGS.has(parentTag)) maskTextNode(root as Text)
    return
  }
  if (root.nodeType === Node.ELEMENT_NODE) {
    const el = root as Element
    if (SKIP_TAGS.has(el.tagName)) {
      maskElementAttributes(el)
      return
    }
    maskElementAttributes(el)
    for (const child of Array.from(el.childNodes)) {
      maskCaptureEmailsInNode(child)
    }
    return
  }
  if (root.nodeType === Node.DOCUMENT_FRAGMENT_NODE || root.nodeType === Node.DOCUMENT_NODE) {
    for (const child of Array.from(root.childNodes)) {
      maskCaptureEmailsInNode(child)
    }
  }
}

/**
 * Activates `?capture=1` DOM effects (root attribute + email masking MutationObserver).
 * No-op when capture mode is off. Returns a cleanup callback.
 */
export function installCaptureMode(): () => void {
  if (typeof document === 'undefined' || !isCaptureMode()) return () => {}

  document.documentElement.dataset.captureMode = 'true'
  if (document.body) maskCaptureEmailsInNode(document.body)

  const observer = new MutationObserver(records => {
    for (const record of records) {
      if (record.type === 'characterData' && record.target.nodeType === Node.TEXT_NODE) {
        maskCaptureEmailsInNode(record.target)
      } else if (record.type === 'attributes' && record.target.nodeType === Node.ELEMENT_NODE) {
        maskElementAttributes(record.target as Element)
      } else if (record.type === 'childList') {
        for (const added of Array.from(record.addedNodes)) {
          maskCaptureEmailsInNode(added)
        }
      }
    }
  })

  if (document.body) {
    observer.observe(document.body, {
      childList: true,
      subtree: true,
      characterData: true,
      attributes: true,
      attributeFilter: [...MASKED_ATTRS],
    })
  }

  return () => {
    observer.disconnect()
    delete document.documentElement.dataset.captureMode
  }
}

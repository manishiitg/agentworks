import { useLayoutEffect, type RefObject } from 'react'

/** Chrome for iOS floats an Autofill/keyboard pill bar (~54-58px) over the bottom of the visual viewport (#6488). */
export const CHROME_IOS_KEYBOARD_OVERLAY_INSET_PX = 60

export function isChromeIOSUserAgent(userAgent: string): boolean {
  return /CriOS\//i.test(userAgent)
}

const NON_TEXT_INPUT_TYPES = new Set([
  'button',
  'checkbox',
  'color',
  'file',
  'hidden',
  'image',
  'radio',
  'range',
  'reset',
  'submit',
])

function isEditableElement(el: Element | null): boolean {
  if (!el) return false
  if (el instanceof HTMLTextAreaElement) return !el.disabled && !el.readOnly
  if (el instanceof HTMLInputElement) {
    return !el.disabled && !el.readOnly && !NON_TEXT_INPUT_TYPES.has((el.type || 'text').toLowerCase())
  }
  return (el as HTMLElement).isContentEditable === true
}

/** Size the phone shell to the visible browser area, including keyboard resizes. */
export function useAppViewport(ref: RefObject<HTMLElement | null>) {
  useLayoutEffect(() => {
    const shell = ref.current
    if (!shell) return
    const phone = window.matchMedia('(max-width: 767px)')
    const viewport = window.visualViewport
    let maxHeight = 0
    let lastWidth = window.innerWidth
    let focusOutTimer: number | null = null
    const clear = () => {
      shell.style.removeProperty('--app-viewport-height')
      shell.style.removeProperty('--app-viewport-top')
      shell.style.removeProperty('--app-keyboard-overlay-inset')
      delete shell.dataset.keyboardOpen
    }
    const update = () => {
      if (!phone.matches) { clear(); return }
      // Let pinch zoom magnify the existing page instead of reflowing it.
      if (viewport && Math.abs(viewport.scale - 1) > 0.01) return
      const height = viewport?.height ?? window.innerHeight
      if (height <= 0) return
      if (window.innerWidth !== lastWidth) {
        lastWidth = window.innerWidth
        maxHeight = 0
      }
      const editable = isEditableElement(document.activeElement)
      if (!editable || height > maxHeight) {
        maxHeight = Math.max(maxHeight, height)
      }
      const shrunk = Math.max(window.innerHeight - height, maxHeight - height)
      const chromeIOS = isChromeIOSUserAgent(navigator.userAgent || '')
      const keyboardOpen = editable && (shrunk > 100 || chromeIOS)

      shell.style.setProperty('--app-viewport-height', `${height}px`)
      shell.style.setProperty('--app-viewport-top', `${viewport?.offsetTop ?? 0}px`)
      if (keyboardOpen) {
        shell.dataset.keyboardOpen = 'true'
      } else {
        delete shell.dataset.keyboardOpen
      }
      if (chromeIOS && editable) {
        shell.style.setProperty('--app-keyboard-overlay-inset', `${CHROME_IOS_KEYBOARD_OVERLAY_INSET_PX}px`)
      } else {
        shell.style.removeProperty('--app-keyboard-overlay-inset')
      }
    }
    const onFocusIn = () => {
      if (focusOutTimer !== null) {
        window.clearTimeout(focusOutTimer)
        focusOutTimer = null
      }
      update()
    }
    const onFocusOut = () => {
      if (focusOutTimer !== null) window.clearTimeout(focusOutTimer)
      focusOutTimer = window.setTimeout(() => {
        focusOutTimer = null
        update()
      }, 0)
    }
    update()
    phone.addEventListener('change', update)
    window.addEventListener('resize', update)
    viewport?.addEventListener('resize', update)
    viewport?.addEventListener('scroll', update)
    document.addEventListener('focusin', onFocusIn)
    document.addEventListener('focusout', onFocusOut)
    return () => {
      if (focusOutTimer !== null) window.clearTimeout(focusOutTimer)
      phone.removeEventListener('change', update)
      window.removeEventListener('resize', update)
      viewport?.removeEventListener('resize', update)
      viewport?.removeEventListener('scroll', update)
      document.removeEventListener('focusin', onFocusIn)
      document.removeEventListener('focusout', onFocusOut)
      clear()
    }
  }, [ref])
}

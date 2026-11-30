/**
 * The image page for one chat visual (#4984). An agent opens it with its own
 * browser tool and screenshots it. The visual travels in the URL fragment,
 * which browsers never send to the server; the page reads nothing else.
 */
export const CHAT_VISUAL_IMAGE_PATH = '/render/chat-visual'
// Layout width before the page scales the visual to fill the browser window.
export const CHAT_VISUAL_IMAGE_WIDTH = 880
const CHAT_VISUAL_IMAGE_MAX_FRAGMENT = 96_000

/** Decode the base64url JSON fragment the server wrote; null when unreadable. */
export function decodeChatVisualImageFragment(hash: string): unknown {
  const encoded = hash.replace(/^#/, '')
  if (!encoded || encoded.length > CHAT_VISUAL_IMAGE_MAX_FRAGMENT || !/^[A-Za-z0-9_-]+$/.test(encoded)) return null
  try {
    let base64 = encoded.replace(/-/g, '+').replace(/_/g, '/')
    while (base64.length % 4) base64 += '='
    const bytes = Uint8Array.from(atob(base64), char => char.charCodeAt(0))
    return JSON.parse(new TextDecoder().decode(bytes))
  } catch {
    return null
  }
}

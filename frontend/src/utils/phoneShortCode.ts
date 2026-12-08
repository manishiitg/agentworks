export const PHONE_SHORT_CODE_ALPHABET = 'ABCDEFGHJKLMNPQRSTUVWXYZ23456789'
export const PHONE_SHORT_CODE_LENGTH = 8

/**
 * Formats user input as `XXXX-XXXX` while typing an 8-character Mac pairing code.
 */
export function formatPhoneShortCodeInput(raw: string): string {
  const cleaned = raw.toUpperCase().replace(/[^A-Z0-9]/g, '').slice(0, PHONE_SHORT_CODE_LENGTH)
  if (cleaned.length <= 4) return cleaned
  return `${cleaned.slice(0, 4)}-${cleaned.slice(4)}`
}

/**
 * Strips spaces/hyphens, uppercases, and returns the 8-character normalized code
 * when every character belongs to the server's unambiguous 32-character alphabet.
 */
export function normalizePhoneShortCode(raw: string): string | null {
  const cleaned = raw.toUpperCase().replace(/[\s-]+/g, '')
  if (cleaned.length !== PHONE_SHORT_CODE_LENGTH) return null
  for (let i = 0; i < cleaned.length; i++) {
    if (!PHONE_SHORT_CODE_ALPHABET.includes(cleaned[i])) return null
  }
  return cleaned
}

/**
 * Returns true when running inside an installed Home Screen Web App (standalone/fullscreen).
 */
export function isStandaloneWebApp(): boolean {
  if (typeof window === 'undefined') return false
  return Boolean(
    window.matchMedia?.('(display-mode: standalone)').matches ||
    window.matchMedia?.('(display-mode: fullscreen)').matches ||
    (navigator as Navigator & { standalone?: boolean }).standalone === true,
  )
}

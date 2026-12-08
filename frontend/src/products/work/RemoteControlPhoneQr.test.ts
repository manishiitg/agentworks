import { describe, expect, it } from 'vitest'
import { extractPhoneLoginCodeFromHash } from '../../pages/PhoneAuthCallback'
import { productReturnPath } from '../../utils/productRoutes'
import {
  PHONE_SHORT_CODE_ALPHABET,
  formatPhoneShortCodeInput,
  normalizePhoneShortCode,
} from '../../utils/phoneShortCode'
import {
  formatPhoneQrCountdown,
  phoneQrHostLabel,
  phoneReturnDestination,
} from './RemoteControlPhoneQr'

describe('Remote Control phone QR sign-in helpers', () => {
  it('extracts valid base64url codes from the URL fragment and rejects malformed values', () => {
    const valid = 'AbCdEfGhIjKlMnOpQrStUvWxYz0123456789_-abcd'
    expect(extractPhoneLoginCodeFromHash(`#${valid}`)).toBe(valid)
    expect(extractPhoneLoginCodeFromHash(valid)).toBe(valid)
    expect(extractPhoneLoginCodeFromHash(`#code=${valid}`)).toBe(valid)
    expect(extractPhoneLoginCodeFromHash('')).toBeNull()
    expect(extractPhoneLoginCodeFromHash('#short')).toBeNull()
    expect(extractPhoneLoginCodeFromHash('#invalid?query=1234567890')).toBeNull()
    expect(extractPhoneLoginCodeFromHash('#has spaces inside 1234567890')).toBeNull()
  })

  it('builds a Needs-you mobile return path that survives productReturnPath validation', () => {
    const dest = phoneReturnDestination('demo-project-123')
    expect(dest).toBe('/projects/demo-project-123?mobile_tab=needs')
    expect(productReturnPath(dest)).toBe('/projects/demo-project-123?mobile_tab=needs')
    expect(productReturnPath('/projects/demo-project-123?mobile_tab=evil')).toBeNull()
    expect(productReturnPath('https://evil.example/projects/1?mobile_tab=needs')).toBeNull()
  })

  it('formats countdown timers and extracts display hosts cleanly', () => {
    expect(formatPhoneQrCountdown(120_000)).toBe('2:00')
    expect(formatPhoneQrCountdown(61_100)).toBe('1:02')
    expect(formatPhoneQrCountdown(9_001)).toBe('0:10')
    expect(formatPhoneQrCountdown(0)).toBe('0:00')
    expect(formatPhoneQrCountdown(-500)).toBe('0:00')

    expect(phoneQrHostLabel('https://agents.example.com/auth/phone#abc')).toBe('agents.example.com')
    expect(phoneQrHostLabel('not-a-url')).toBe('')
  })

  it('formats and validates 8-character Mac pairing short codes cleanly', () => {
    expect(formatPhoneShortCodeInput('k7m9p2w4')).toBe('K7M9-P2W4')
    expect(formatPhoneShortCodeInput('k7m9-p2w4-extra')).toBe('K7M9-P2W4')
    expect(formatPhoneShortCodeInput('ab12')).toBe('AB12')

    expect(normalizePhoneShortCode('k7m9-p2w4')).toBe('K7M9P2W4')
    expect(normalizePhoneShortCode(' k7m9 p2w4 ')).toBe('K7M9P2W4')
    expect(PHONE_SHORT_CODE_ALPHABET).toHaveLength(32)
    expect(normalizePhoneShortCode('K7M9-P2W')).toBeNull()
    expect(normalizePhoneShortCode('K7M9-O2W4')).toBeNull() // O excluded
    expect(normalizePhoneShortCode('K7M9-02W4')).toBeNull() // 0 excluded
    expect(normalizePhoneShortCode('K7M9-12W4')).toBeNull() // 1 excluded
    expect(normalizePhoneShortCode('K7M9-I2W4')).toBeNull() // I excluded
    expect(normalizePhoneShortCode('K7M9-L2W4')).toBe('K7M9L2W4') // L included in 32-char alphabet
  })
})

// A dashboard's own --report-* look, read inside its page and sent to the host
// so native UI beside it (the function form) follows it.
export type ReportTheme = { vars: Record<string, string>; mode?: 'light' | 'dark' }

// Only these theme tokens can be set, and only to a colour (hex or "H S% L%"); never URLs or arbitrary CSS.
const COLOR_TOKENS = new Set(['background', 'foreground', 'card', 'card-foreground', 'popover', 'popover-foreground', 'primary', 'primary-foreground', 'secondary', 'secondary-foreground', 'muted', 'muted-foreground', 'accent', 'accent-foreground', 'border', 'input', 'ring', 'destructive', 'destructive-foreground'])

function hexToTriplet(hex: string): string {
  const full = hex.length === 3 ? hex.split('').map(c => c + c).join('') : hex
  const r = parseInt(full.slice(0, 2), 16) / 255, g = parseInt(full.slice(2, 4), 16) / 255, b = parseInt(full.slice(4, 6), 16) / 255
  const max = Math.max(r, g, b), min = Math.min(r, g, b), l = (max + min) / 2
  const d = max - min
  let h = 0, sat = 0
  if (d) {
    sat = l > 0.5 ? d / (2 - max - min) : d / (max + min)
    h = max === r ? (g - b) / d + (g < b ? 6 : 0) : max === g ? (b - r) / d + 2 : (r - g) / d + 4
    h *= 60
  }
  return `${Math.round(h)} ${Math.round(sat * 100)}% ${Math.round(l * 100)}%`
}

function colorToken(value: unknown): string | null {
  if (typeof value !== 'string') return null
  const text = value.trim()
  if (/^\d{1,3}(\.\d+)?\s+\d{1,3}(\.\d+)?%\s+\d{1,3}(\.\d+)?%$/.test(text)) return text
  const hex = /^#([0-9a-f]{3}|[0-9a-f]{6})$/i.exec(text)
  if (hex) return hexToTriplet(hex[1])
  const rgb = /^rgba?\(\s*(\d{1,3})\s*[,\s]\s*(\d{1,3})\s*[,\s]\s*(\d{1,3})\s*(?:[,/]\s*[\d.]+%?\s*)?\)$/i.exec(text)
  if (rgb && [rgb[1], rgb[2], rgb[3]].every(n => Number(n) <= 255)) return hexToTriplet([rgb[1], rgb[2], rgb[3]].map(n => Number(n).toString(16).padStart(2, '0')).join(''))
  return null
}

/** A dashboard can set its own look once, in its CSS, and the function form
 * follows it: --report-background, --report-foreground, --report-primary,
 * --report-border, --report-muted and so on (colours), and --report-radius. */
export function readReportTheme(get: (name: string) => string): ReportTheme {
  const vars: Record<string, string> = {}
  for (const name of COLOR_TOKENS) {
    const token = colorToken(get(`--report-${name}`))
    if (token) vars[`--${name}`] = token
  }
  const radius = get('--report-radius').trim()
  if (/^\d{1,2}(\.\d+)?(px|rem)$/.test(radius)) vars['--radius'] = radius
  const mode = get('--report-mode').trim().toLowerCase()
  return { vars, mode: mode === 'light' || mode === 'dark' ? mode : undefined }
}
